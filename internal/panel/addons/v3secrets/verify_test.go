package v3secrets

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/egress"
	"mikan/internal/panel/addons/netfetch"
)

// oneBuild is the build of every installation.
type oneBuild Build

func (b oneBuild) Build(context.Context, string, string) (Build, error) { return Build(b), nil }

// useWorld is newWorld with the uses of the secrets of form by subs, whose
// value is the name twice, but for webhook: it is the key of the RFCs' second test of HMAC.
func useWorld(t *testing.T) (w *world, uses *Uses, blocked *[]string) {
	t.Helper()
	w, blocked = newWorld(t), new([]string)
	s := w.service("0a")
	w.declared = form.Secrets
	w.mustPut(s, "subs", map[string]string{"header": "headerheader", "webhook": "Jefe", "socket": "socketsocket"})
	values := map[string]any{"crm": "crm.acme.dev"}
	return w, NewUses(s, oneBuild{Manifest: form, Values: values, Opened: form.Settings.OpenedHosts(values)}, inHand{}, func() time.Time { return w.now },
		func(_ context.Context, iid, name string) { *blocked = append(*blocked, iid+"/"+name) }), blocked
}

func wantRefusal(t *testing.T, what string, err error, code addonauth.Code, value string) {
	t.Helper()
	var e *netfetch.Error
	if !errors.As(err, &e) || e.Code != code || e.Value != value {
		t.Errorf("%s: %v, want %s (%s)", what, err, code, value)
	}
}

// jefe are the signatures of "what do ya want for nothing?" by "Jefe": RFC 4231 and RFC 2202, test 2.
var jefe = map[string]string{
	"hmac-sha256": "5bdcc146bf60754e6a042426089575c75a003f089d2739839dec58b964ec3843",
	"hmac-sha1":   "effcdf6ae5eb2fa2d27416d5f184df9c259a7c79",
	"hmac-sha512": "164b7a7bfcf819e2e395fbe73b56e0a387bd64222e831fd610270cd7ea250554" +
		"9758bf75c05a994a6d034f65f8f0e6fdcaeab1a34d4a6b4b636e070a38bce737",
}

// Every algorithm of the contract takes a signature by the secret and no other, in each encoding it may
// be written in.
func TestVerifyTakesEveryAlgorithm(t *testing.T) {
	_, uses, _ := useWorld(t)
	user, data := User{IID: "subs"}, []byte("what do ya want for nothing?")
	for _, alg := range egress.VerifyAlgs {
		if alg == egress.VerifyEqual {
			continue
		}
		mac, err := hex.DecodeString(jefe[alg])
		if err != nil || len(mac) == 0 {
			t.Fatalf("%s has no signature: %v", alg, err)
		}
		for encoding, text := range map[string]string{
			"": jefe[alg], "hex": strings.ToUpper(jefe[alg]), "base64": base64.StdEncoding.EncodeToString(mac),
		} {
			if ok, err := uses.Verify(t.Context(), user, "webhook", Signature{Alg: alg, Data: data, MAC: text, Encoding: encoding}); !ok || err != nil {
				t.Errorf("%s in %q: %v %v", alg, encoding, ok, err)
			}
		}
		url := Signature{Alg: alg, Data: data, MAC: base64.RawURLEncoding.EncodeToString(mac), Encoding: "base64"}
		if ok, err := uses.Verify(t.Context(), user, "webhook", url); !ok || err != nil {
			t.Errorf("%s in base64url: %v %v", alg, ok, err)
		}
		if ok, err := uses.Verify(t.Context(), user, "webhook", Signature{Alg: alg, Data: []byte("what do ya want"), MAC: jefe[alg]}); ok || err != nil {
			t.Errorf("%s of other data: %v %v", alg, ok, err)
		}
	}
	if ok, err := uses.Verify(t.Context(), user, "webhook", Signature{Alg: egress.VerifyEqual, Data: []byte("Jefe")}); !ok || err != nil {
		t.Errorf("the value itself: %v %v", ok, err)
	}
	for name, s := range map[string]Signature{
		"no signature": {Alg: "hmac-sha256"}, "not hex": {Alg: "hmac-sha256", MAC: "sha256=00"}, "a part of the value": {Alg: egress.VerifyEqual, Data: []byte("Jef")},
	} {
		if ok, err := uses.Verify(t.Context(), user, "webhook", s); ok || err != nil {
			t.Errorf("%s: %v %v", name, ok, err)
		}
	}
	for field, s := range map[string]Signature{"alg": {Alg: "md5"}, "mac_encoding": {Alg: "hmac-sha256", Encoding: "raw"}, "mac": {Alg: egress.VerifyEqual, MAC: "00"}} {
		var wrong *netfetch.FieldError
		if _, err := uses.Verify(t.Context(), user, "webhook", s); !errors.As(err, &wrong) || wrong.Field != field {
			t.Errorf("a wrong %s: %v", field, err)
		}
	}
}

// Past ten noes an hour a secret answers neither yes nor no until the oldest is an hour old, and the
// admin hears of it once; another secret goes on.
func TestVerifyIsNoOracle(t *testing.T) {
	w, uses, blocked := useWorld(t)
	user := User{IID: "subs"}
	equal := func(name, guess string) (bool, error) {
		return uses.Verify(t.Context(), user, name, Signature{Alg: egress.VerifyEqual, Data: []byte(guess)})
	}
	start := w.now
	for i := range egress.VerifyFailuresMax {
		w.now = start.Add(time.Duration(i) * time.Minute)
		if ok, err := equal("webhook", "a guess"); ok || err != nil {
			t.Fatalf("guess %d: %v %v", i, ok, err)
		}
	}
	for range 2 {
		ok, err := equal("webhook", "Jefe") // the right one tells nothing either
		wantRefusal(t, "past the limit", err, addonauth.CodeRateLimited, egress.VerifyLimit)
		var e *netfetch.Error
		if errors.As(err, &e); ok || e.Wait != start.Add(egress.VerifyFailuresWindow).Sub(w.now) {
			t.Errorf("%v, wait %s", ok, e.Wait)
		}
	}
	if len(*blocked) != 1 || (*blocked)[0] != "subs/webhook" {
		t.Errorf("the admin heard %v", *blocked)
	}
	mac := hex.EncodeToString(macOf(macHashes["hmac-sha256"], "headerheader", nil))
	if ok, err := uses.Verify(t.Context(), user, "header", Signature{Alg: "hmac-sha256", MAC: mac}); !ok || err != nil {
		t.Errorf("another secret: %v %v", ok, err)
	}
	w.now = start.Add(egress.VerifyFailuresWindow)
	if ok, err := equal("webhook", "Jefe"); !ok || err != nil {
		t.Errorf("an hour after the first: %v %v", ok, err)
	}
	w.now = w.now.Add(egress.VerifyFailuresWindow)
	if _, err := equal("webhook", "Jefe"); err != nil || len(uses.failures.had) != 0 {
		t.Errorf("%v; %d secrets are still counted", err, len(uses.failures.had))
	}
}

// Who may do what with a secret goes by the manifest: a value and a signature of anything only with
// delivery: value, equal only without hosts, and a name that is not declared or not entered by its code.
func TestUsesGoByTheManifest(t *testing.T) {
	_, uses, _ := useWorld(t)
	ctx, user := t.Context(), User{IID: "subs"}
	if v, err := uses.Read(ctx, user, "socket"); v != "socketsocket" || err != nil {
		t.Errorf("the value: %q %v", v, err)
	}
	signed := Signature{Alg: "hmac-sha256", Data: []byte("1798272000.report")}
	mac := macOf(macHashes["hmac-sha256"], "socketsocket", signed.Data)
	if got, err := uses.MAC(ctx, user, "socket", signed); got != hex.EncodeToString(mac) || err != nil {
		t.Errorf("a signature: %q %v", got, err)
	}
	signed.Encoding = "base64"
	if got, err := uses.MAC(ctx, user, "socket", signed); got != base64.StdEncoding.EncodeToString(mac) || err != nil {
		t.Errorf("a signature in base64: %q %v", got, err)
	}
	var wrong *netfetch.FieldError
	if _, err := uses.MAC(ctx, user, "socket", Signature{Alg: egress.VerifyEqual}); !errors.As(err, &wrong) {
		t.Errorf("equal signs: %v", err)
	}

	_, read := uses.Read(ctx, user, "webhook")
	wantRefusal(t, "a value by reference", read, addonauth.CodeSecretRefOnly, "webhook")
	_, sign := uses.MAC(ctx, user, "header", signed)
	wantRefusal(t, "a signature by reference", sign, addonauth.CodeSecretRefOnly, "header")
	_, guess := uses.Verify(ctx, user, "header", Signature{Alg: egress.VerifyEqual, Data: []byte("headerheader")})
	wantRefusal(t, "equal with hosts", guess, addonauth.CodeSecretRefOnly, "header")
	_, open := uses.Of(user).Open(ctx, []string{"header", "nobody"})
	wantRefusal(t, "a name not declared", open, addonauth.CodeSecretUnknown, "nobody")
	_, open = uses.Of(user).Open(ctx, []string{"header", "query"})
	wantRefusal(t, "a name not entered", open, addonauth.CodeSecretUnset, "unset")
	_, open = uses.Of(User{IID: "shop"}).Open(ctx, []string{"header"})
	wantRefusal(t, "the secret of another", open, addonauth.CodeSecretUnset, "unset")
}

// A request that names the item of a configure goes by the form it offers: the secret and the host of
// its setting. The value read, a signature and an item of another go by what is saved (Р30).
func TestDraftIsForAReferenceAlone(t *testing.T) {
	_, uses, _ := useWorld(t)
	ctx := t.Context()
	value, typed := "typed-and-not-saved", map[string]any{"crm": "new.acme.dev"}
	defer uses.secrets.Offer("subs", "cfg1", typed, form.Settings.OpenedHosts(typed), ChangesOf(map[string]*string{"header": &value, "socket": &value}))()
	draft := User{IID: "subs", Item: "cfg1"}
	for _, c := range []struct {
		user        User
		value, host string
	}{{draft, value, "new.acme.dev"}, {User{IID: "subs"}, "headerheader", "crm.acme.dev"}, {User{IID: "subs", Item: "cfg2"}, "headerheader", "crm.acme.dev"}} {
		got, err := uses.Of(c.user).Open(ctx, []string{"header"})
		if err != nil || got[0].Value != c.value || len(got[0].Hosts) != 2 || got[0].Hosts[1] != c.host {
			t.Errorf("%+v: %v %v", c.user, got, err)
		}
	}
	mac := hex.EncodeToString(macOf(macHashes["hmac-sha256"], value, nil))
	if ok, err := uses.Verify(ctx, draft, "header", Signature{Alg: "hmac-sha256", MAC: mac}); !ok || err != nil {
		t.Errorf("a check by the draft: %v %v", ok, err)
	}
	if v, err := uses.Read(ctx, draft, "socket"); v != "socketsocket" || err != nil {
		t.Errorf("the addon reads %q %v", v, err)
	}
	if got, _ := uses.MAC(ctx, draft, "socket", Signature{Alg: "hmac-sha256"}); got == mac || got == "" {
		t.Errorf("the addon signs %q", got)
	}
}
