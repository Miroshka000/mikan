package v3secrets

import (
	"encoding/base64"
	"encoding/hex"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/egress"
	"mikan/internal/panel/addons/netfetch"
	"mikan/internal/panel/addons/spec"
	addonspec "mikan/spec/addons"
)

// inHand are the notifications subs has in hand by their ids, with the uses of each.
type inHand map[string]int

func (h inHand) UseItem(iid, itemID, kind string, limit int) bool {
	used, ok := h[itemID]
	if !ok || iid != "subs" || kind != paymentNotification || used >= limit {
		return false
	}
	h[itemID]++
	return true
}

// paymentWorld is useWorld whose addon takes payments and has the notifications items in hand.
func paymentWorld(t *testing.T, items ...string) (w *world, uses *Uses, blocked *[]string) {
	t.Helper()
	w, uses, blocked = useWorld(t)
	hand := inHand{}
	for _, item := range items {
		hand[item] = 0
	}
	uses.items = hand
	return w, uses, blocked
}

func adapter(item string) User { return User{IID: "subs", Item: item, PaymentProvider: true} }

// The algorithms of the payment adapters, their vectors and the checks a notification gets are those of
// points.yaml, and a signature is taken in any case of hex and in base64.
func TestPaymentAlgorithmsAreTheContracts(t *testing.T) {
	c, err := addonspec.Load()
	if err != nil {
		t.Fatal(err)
	}
	point, _ := c.Points.Points.Get("payment.provider")
	algs := slices.Sorted(maps.Keys(paymentMACs))
	if want := slices.Sorted(slices.Values(point.Verify.Algs.Keys)); !slices.Equal(algs, want) || point.Verify.PerItemMax != paymentChecksMax {
		t.Errorf("%q, %d checks an item; the contract has %q and %d", algs, paymentChecksMax, want, point.Verify.PerItemMax)
	}
	if spec.InboxKinds[paymentNotification].Point != "payment.provider" {
		t.Errorf("%s is no kind of the point", paymentNotification)
	}

	w, uses, _ := paymentWorld(t)
	seen := map[string]bool{}
	for i, v := range point.Verify.Vectors {
		seen[v.Alg] = true
		w.mustPut(uses.secrets, "subs", map[string]string{"webhook": v.Secret})
		data := []byte(v.Data)
		mac, err := hex.DecodeString(v.MAC)
		if v.DataBase64 != "" && err == nil {
			data, err = base64.StdEncoding.DecodeString(v.DataBase64)
		}
		if err != nil {
			t.Fatal(err)
		}
		item := "pay_" + strconv.Itoa(i)
		uses.items.(inHand)[item] = 0
		for _, s := range []Signature{{MAC: v.MAC}, {MAC: strings.ToUpper(v.MAC)}, {MAC: base64.StdEncoding.EncodeToString(mac), Encoding: "base64"}} {
			s.Alg, s.Data = v.Alg, data
			if ok, err := uses.Verify(t.Context(), adapter(item), "webhook", s); !ok || err != nil {
				t.Errorf("vector %d, %q: %v %v", i, s.MAC, ok, err)
			}
		}
		if ok, err := uses.Verify(t.Context(), adapter(item), "webhook", Signature{Alg: v.Alg, Data: append(data, ' '), MAC: v.MAC}); ok || err != nil {
			t.Errorf("vector %d of other data: %v %v", i, ok, err)
		}
	}
	if len(seen) != len(algs) {
		t.Errorf("the vectors are of %v alone", seen)
	}
}

// An algorithm of the payment adapters is as unknown as a made-up one to any other addon, and to an
// adapter without a notification in hand or past the checks it gets. No signature is made with it.
func TestPaymentAlgorithmsAreForANotification(t *testing.T) {
	_, uses, _ := paymentWorld(t, "pay_1")
	community := adapter("pay_1")
	community.PaymentProvider = false
	for alg := range paymentMACs {
		_, unknown := uses.Verify(t.Context(), adapter("pay_1"), "webhook", Signature{Alg: "md5", MAC: "00"})
		refused := func(what string, user User) {
			t.Helper()
			_, err := uses.Verify(t.Context(), user, "webhook", Signature{Alg: alg, MAC: "00"})
			var wrong *netfetch.FieldError
			if !errors.As(err, &wrong) || wrong.Field != "alg" || wrong.Error() != unknown.Error() {
				t.Errorf("%s, %s: %v, want %v", alg, what, err, unknown)
			}
		}
		refused("another addon", community)
		refused("no item", adapter(""))
		refused("an item not in hand", adapter("pay_2"))
		uses.items.(inHand)["pay_1"] = 0
		for range paymentChecksMax {
			if ok, err := uses.Verify(t.Context(), adapter("pay_1"), "webhook", Signature{Alg: alg, MAC: "00"}); ok || err != nil {
				t.Fatalf("%s: %v %v", alg, ok, err)
			}
		}
		refused("one check too many", adapter("pay_1"))
		if _, err := uses.MAC(t.Context(), adapter("pay_1"), "socket", Signature{Alg: alg}); err == nil {
			t.Errorf("%s signs", alg)
		}
	}
}

// Forged notifications do not hold up the real ones, whatever algorithm the provider signs with. A check
// that names no notification, one past those a notification gets, and one of the value itself go by the
// failures of the hour, as any addon's.
func TestForgedNotificationsDoNotLockVerify(t *testing.T) {
	const forged = 50
	items := make([]string, 0, forged+2)
	for i := range forged {
		items = append(items, "pay_"+strconv.Itoa(i))
	}
	items = append(items, "pay_real", "pay_used")
	_, uses, blocked := paymentWorld(t, items...)
	signed := Signature{Alg: "hmac-sha256", Data: []byte("what do ya want for nothing?"), MAC: jefe["hmac-sha256"]}
	wrong := Signature{Alg: "hmac-sha256", MAC: "00"}
	verify := func(item string, s Signature) (bool, error) {
		return uses.Verify(t.Context(), adapter(item), "webhook", s)
	}
	for i, item := range items {
		s := wrong
		if i%2 == 0 {
			s.Alg = "md5-colon-secret"
		}
		if ok, err := verify(item, s); ok || err != nil {
			t.Fatalf("forged notification %d: %v %v", i, ok, err)
		}
	}
	if ok, err := verify("", signed); !ok || err != nil {
		t.Errorf("after them: %v %v", ok, err)
	}

	uses.items.(inHand)["pay_used"] = paymentChecksMax
	general := []func() (bool, error){
		func() (bool, error) { return verify("", wrong) },
		func() (bool, error) { return verify("pay_used", wrong) },
		func() (bool, error) {
			return verify("pay_real", Signature{Alg: egress.VerifyEqual, Data: []byte("a guess")})
		},
	}
	for i := range egress.VerifyFailuresMax {
		if ok, err := general[i%len(general)](); ok || err != nil {
			t.Fatalf("failure %d: %v %v", i, ok, err)
		}
	}
	for i, check := range general {
		_, err := check()
		wantRefusal(t, "past the limit "+strconv.Itoa(i), err, addonauth.CodeRateLimited, egress.VerifyLimit)
	}
	if len(*blocked) != 1 {
		t.Errorf("the admin heard %v", *blocked)
	}
	if ok, err := verify("pay_real", signed); !ok || err != nil {
		t.Errorf("a real notification meanwhile: %v %v", ok, err)
	}
}
