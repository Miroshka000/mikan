package api

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"mikan/internal/egress"
	"mikan/internal/panel/addons/inbox"
)

// newAdapterWorld is newFetchWorld whose addon is a payment adapter by its grant: its key goes to the
// provider as the password of Basic, whose user is the field shop_id of the form. The key is secretValue,
// and the shop 100.
func newAdapterWorld(t *testing.T, provider http.HandlerFunc) *fetchWorld {
	t.Helper()
	w := newFetchWorld(t, provider)
	m := toolManifest()
	m["settings"] = json.RawMessage(`{"type": "object", "properties": {"shop_id": {"type": "string", "title": {"en": "Shop ID"}}}, "required": ["shop_id"]}`)
	m["egress"] = json.RawMessage(`[{"host": "` + fetchHost + `", "ports": [` + w.port + `]}]`)
	m["secrets"] = json.RawMessage(`{"secret_key": {"title": {"en": "Secret key"}, "hosts": ["` + fetchHost + `"], "inject": {"basic": {"user": {"setting": "shop_id"}}}}}`)
	m["contributes"] = json.RawMessage(`{"payment": {"currencies": ["RUB"], "capabilities": ["webhook"], "api_hosts": ["` + fetchHost + `"], "checkout_hosts": ["pay.example.com"]}}`)
	w.localManifest(m)
	w.exec(`UPDATE addon_grants_v3 SET payment_provider = TRUE`)
	expect(t, "the settings", w.save(1, `{"shop_id": "100"}`, `, "secrets": {"secret_key": "`+secretValue+`"}`), http.StatusOK, "")
	return w
}

// The admin changes the shop with its key: while the adapter looks at the form its request that names the
// item goes with both new halves, one that does not with both saved, and so does the item's own once the
// verdict is in.
func TestAdapterTriesTheShopWithItsKey(t *testing.T) {
	const typed = "typed-and-not-saved"
	seen := make(chan string, 3)
	w := newAdapterWorld(t, func(_ http.ResponseWriter, r *http.Request) {
		shop, key, _ := r.BasicAuth()
		seen <- shop + ":" + key
	})
	var item string
	fetch := func(what string, headers ...string) {
		t.Helper()
		expect(t, what, w.fetch(fetchHost, `, "secrets": ["secret_key"]`, headers...), http.StatusOK, "")
	}
	w.reviewer.during = func(p inbox.Proposal) {
		item = p.ItemID
		fetch("with the item", "Mikan-Item", item)
		fetch("without it")
	}
	w.reviewer.verdict = inbox.Verdict{}
	expect(t, "the save", w.save(2, `{"shop_id": "200"}`, `, "secrets": {"secret_key": "`+typed+`"}`), http.StatusUnprocessableEntity, "validation")
	fetch("after the verdict", "Mikan-Item", item)
	for _, want := range []string{"200:" + typed, "100:" + secretValue, "100:" + secretValue} {
		if got := <-seen; got != want {
			t.Errorf("the provider got %q, want %q", got, want)
		}
	}
}

// The adapter checks a notification by its provider's algorithm while it has the item in hand, eight times
// at most. By any other item, or none, the algorithm is unknown, and the notifications leave the failures
// of the hour alone.
func TestAdapterChecksANotification(t *testing.T) {
	w := newAdapterWorld(t, func(http.ResponseWriter, *http.Request) {})
	const forged = `{"data": "199.00:88123", "alg": "md5-colon-secret", "mac": "00"}`
	verify := func(item, body string) addonAnswer {
		return w.addon(http.MethodPost, secretsPath+"secret_key/verify", body, "Mikan-Item", item)
	}
	unknown := func(what string, got addonAnswer) {
		t.Helper()
		expect(t, what, got, http.StatusUnprocessableEntity, "validation")
		if at := refusalDetails(t, got); at["body.alg"] != "enum" {
			t.Errorf("%s: refused %v", what, at)
		}
	}
	// inHand has the adapter take an item of kind, which it holds until answer.
	inHand := func(id, kind string) (answer func()) {
		t.Helper()
		polled := w.polling(`{"lanes": ["payments"], "max": 1, "wait_ms": 20000}`)
		w.served("payments")
		asked := w.asks(inbox.Request{ID: id, Lane: "payments", Kind: kind, Deadline: 30 * time.Second})
		items := polledItems(t, within(t, polled))
		if len(items) != 1 || items[0].Kind != kind {
			t.Fatalf("the adapter polled %+v", items)
		}
		return func() {
			t.Helper()
			expect(t, "the answer", w.addon(http.MethodPost, addonInboxPath+"/"+items[0].Lease, `{"ok": true, "result": {}}`), http.StatusNoContent, "")
			if got := <-asked; got.err != nil {
				t.Errorf("the item ended in %v", got.err)
			}
		}
	}

	answerStatus := inHand("pay_status_1", "payment.status")
	unknown("an item of another kind", verify("pay_status_1", forged))
	answerStatus()
	answer := inHand("pay_webhook_1", "payment.webhook")
	unknown("no item", verify("", forged))
	unknown("another algorithm", verify("pay_webhook_1", `{"data": "", "alg": "md5", "mac": "00"}`))
	sum := md5.Sum([]byte("199.00:88123:" + secretValue))
	if got := verify("pay_webhook_1", `{"data": "199.00:88123", "alg": "md5-colon-secret", "mac": "`+hex.EncodeToString(sum[:])+`"}`); !strings.Contains(got.body, `"valid":true`) {
		t.Errorf("a signature of the provider's: %d %s", got.status, got.body)
	}
	for range 7 {
		if got := verify("pay_webhook_1", forged); !strings.Contains(got.body, `"valid":false`) {
			t.Fatalf("a forged one: %d %s", got.status, got.body)
		}
	}
	unknown("the ninth check", verify("pay_webhook_1", forged))
	answer()
	unknown("an item answered", verify("pay_webhook_1", forged))

	const wrong = `{"data": "text", "alg": "hmac-sha256", "mac": "00"}`
	for range egress.VerifyFailuresMax {
		if got := verify("", wrong); !strings.Contains(got.body, `"valid":false`) {
			t.Fatalf("a wrong signature of no item: %d %s", got.status, got.body)
		}
	}
	expect(t, "past the limit", verify("", wrong), http.StatusTooManyRequests, "rate_limited")
}
