package app

import (
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mikan/internal/panel/billing"
	"mikan/internal/panel/settings"
)

// The payments of protocol v3 end to end (§8.14): the bot's invoice, the provider's notification and the
// subscription go through every part of the panel an official adapter meets.

// signedNotice is the header of a notification of ext that carries the provider's signature.
func signedNotice(header, ext, key string) map[string]string {
	keyed := func(k []byte) string {
		mac := hmac.New(sha256.New, k)
		mac.Write(noticeOf(ext))
		return hex.EncodeToString(mac.Sum(nil))
	}
	switch header {
	case "X-Sign-Md5":
		sum := md5.Sum([]byte(string(noticeOf(ext)) + ":" + key))
		return map[string]string{header: hex.EncodeToString(sum[:])}
	case "X-Sign-Hashed":
		hashed := sha256.Sum256([]byte(key))
		return map[string]string{header: keyed(hashed[:])}
	case "X-Sign-Hmac":
		return map[string]string{header: keyed([]byte(key))}
	}
	return map[string]string{header: key}
}

// The admin enters the key, switches the method on, and a buyer pays: of three notifications at once the
// subscription is given one time. The provider has the key with every request, and says it back; nobody
// else has it.
func TestPaymentOfV3EndToEnd(t *testing.T) {
	w := newPayWorld(t)
	a := w.newAdapter().start()
	if w.offered() {
		t.Fatal("a method nobody has filled in is offered")
	}
	w.enable()
	if m := w.method(); !m.Available || !w.offered() || m.WebhookURL != w.webhookURL() {
		t.Fatalf("switched on: %+v", m)
	}
	p := w.buy(555)
	if got := w.notify(p.ExternalID.String, providerIP, nil); got.Code != http.StatusOK || w.count(`SELECT count(*) FROM tg_links`) != 0 {
		t.Fatalf("a notification of an invoice not paid yet: %d", got.Code)
	}
	w.provider.paid(p.ExternalID.String)
	var sent sync.WaitGroup
	for i := range 3 { // from addresses of the provider's own: one has two places a second
		sent.Go(func() {
			if got := w.notify(p.ExternalID.String, fmt.Sprintf("185.71.76.%d", 10+i), nil); got.Code != http.StatusOK {
				t.Errorf("a notification: %d %s", got.Code, got.Body)
			}
		})
	}
	sent.Wait()
	w.sold(p)
	// What the provider wrote of the payment went to the adapter whole, and is counted (§6.9).
	w.p.addonActivity.Flush()
	if n := w.count(`SELECT count(*) FROM addon_activity WHERE iid = $1 AND kind = 'read' AND what = 'payment.provider' AND objects = calls`, shopIID); n != 1 {
		t.Errorf("the notifications are %d rows of what the adapter read", n)
	}
	if w.provider.keyed.Load() == 0 {
		t.Error("the provider never had the key")
	}
	w.wantNoKey(a)
}

// The adapter tells the provider's notification by its signature, by the key in a header or by the
// address it came from, and the panel checks what takes the key. Forged ones, one after another, are
// refused and do not close the way to the real one.
func TestNotificationsOfV3AreChecked(t *testing.T) {
	w := newPayWorld(t)
	a := w.newAdapter().start()
	w.enable()
	type notice struct {
		ip     string
		header map[string]string
	}
	// told is the answer to n of the invoice ext, sent again when the adapter had its fill of them.
	told := func(ext string, n notice) (got *httptest.ResponseRecorder) {
		w.until("the answer to a notification", func() bool {
			got = w.notify(ext, n.ip, n.header)
			return got.Code != http.StatusServiceUnavailable
		})
		return got
	}
	bySignature := func(header string) func(ext string) (own, forged notice) {
		return func(ext string) (own, forged notice) {
			return notice{senderIP, signedNotice(header, ext, shopKey)}, notice{senderIP, signedNotice(header, ext, "another key")}
		}
	}
	for i, c := range []struct {
		name string
		sent func(ext string) (own, forged notice)
	}{
		{"MD5", bySignature("X-Sign-Md5")},
		{"HMAC with the hash of the key", bySignature("X-Sign-Hashed")},
		{"HMAC", bySignature("X-Sign-Hmac")},
		{"the key in a header", bySignature("X-Secret")},
		{"the address", func(string) (own, forged notice) {
			return notice{ip: providerIP}, notice{senderIP, map[string]string{"X-Forwarded-For": providerIP, "X-Real-Ip": providerIP}}
		}},
	} {
		p := w.buy(600 + int64(i))
		w.provider.paid(p.ExternalID.String)
		own, forged := c.sent(p.ExternalID.String)
		for range 2 {
			if got := told(p.ExternalID.String, forged); got.Code != http.StatusForbidden {
				t.Errorf("%s, forged: %d %s", c.name, got.Code, got.Body)
			}
		}
		if n := w.count(`SELECT count(*) FROM payments WHERE id = $1 AND status = $2`, p.ID, billing.PaymentPending); n != 1 {
			t.Errorf("%s: a forged notification changed the payment", c.name)
		}
		if got := told(p.ExternalID.String, own); got.Code != http.StatusOK {
			t.Errorf("%s: %d %s", c.name, got.Code, got.Body)
		}
		w.sold(p)
	}
	w.wantNoKey(a)
}

// Behind the admin's own proxy the address a notification came from is the one the proxy wrote, the last
// of X-Forwarded-For: a sender who names the provider before it is still a stranger.
func TestNotificationsOfV3BehindAProxy(t *testing.T) {
	w := newPayWorld(t, func(o *Options) { o.TrustProxy = true })
	w.newAdapter().start()
	w.enable()
	p := w.buy(555)
	w.provider.paid(p.ExternalID.String)
	for _, c := range []struct {
		forwarded string
		code      int
	}{
		{providerIP + ", " + senderIP, http.StatusForbidden},
		{senderIP + ", " + providerIP, http.StatusOK},
	} {
		if got := w.notify(p.ExternalID.String, "127.0.0.1", map[string]string{"X-Forwarded-For": c.forwarded}); got.Code != c.code {
			t.Errorf("forwarded for %s: %d %s", c.forwarded, got.Code, got.Body)
		}
	}
	w.sold(p)
}

// The provider of an adapter that has its settings and is not moved to v3 yet is told to send the
// notification again; an address of nobody's is 404 (§8.14).
func TestNotificationOfAnAdapterNotMoved(t *testing.T) {
	w := newUnsoldWorld(t)
	if err := settings.Set(t.Context(), w.p.Settings, "addon.cardlink", billing.AddonConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		id, again string
		code      int
	}{
		{"cardlink", "30", http.StatusServiceUnavailable},
		{"ghost", "", http.StatusNotFound},
	} {
		got := w.notifyAt(w.p.Billing.AddonWebhookURL(t.Context(), c.id, ""), "ext-1", senderIP, nil)
		if got.Code != c.code || got.Header().Get("Retry-After") != c.again {
			t.Errorf("%s: %d, again in %q", c.id, got.Code, got.Header().Get("Retry-After"))
		}
	}
}

// The admin gives the money back with two presses at once: the provider has both under one key and with
// the sum of the payment, and the subscription is taken back one time.
func TestRefundOfV3EndToEnd(t *testing.T) {
	w := newRefundWorld(t)
	a := w.newAdapter()
	var asked atomic.Int32
	a.before = func(kind string) {
		if kind != "payment.refund" {
			return
		}
		// Neither is answered before both are here, so no press finds the payment refunded already.
		asked.Add(1)
		for end := time.Now().Add(10 * time.Second); asked.Load() < 2 && time.Now().Before(end); {
			time.Sleep(5 * time.Millisecond)
		}
	}
	a.start()
	w.enable()
	p := w.buy(555)
	w.provider.paid(p.ExternalID.String)
	if got := w.notify(p.ExternalID.String, providerIP, nil); got.Code != http.StatusOK {
		t.Fatalf("the notification: %d %s", got.Code, got.Body)
	}
	w.sold(p)
	id := strconv.FormatInt(p.ID, 10)
	codes := make(chan int, 2)
	for range cap(codes) {
		go func() {
			code := 0
			defer func() { codes <- code }()
			resp, _ := w.do(http.MethodPost, "/"+adminPath+"/api/v1/payments/"+id+"/refund", nil, map[string]string{"X-CSRF-Token": w.csrf})
			code = resp.StatusCode
		}()
	}
	for range cap(codes) {
		if code := <-codes; code != http.StatusOK {
			t.Errorf("a refund: %d", code)
		}
	}
	want := providerRefund{Key: "mikan-refund-" + id, Invoice: p.ExternalID.String, Amount: p.Amount, Currency: p.Currency}
	if got := w.provider.refunds(); len(got) != 2 || got[0] != want || got[1] != want {
		t.Errorf("the provider was asked for %+v, want %+v twice", got, want)
	}
	if n := w.count(`SELECT count(*) FROM payments p JOIN users u ON u.id = p.user_id WHERE p.id = $1 AND p.status = $2 AND u.status = 'disabled'`, p.ID, billing.PaymentRefunded); n != 1 {
		t.Error("the payment is not refunded, or its subscription is on")
	}
	if n := w.count(`SELECT count(*) FROM addon_events WHERE type = 'payment.refunded'`); n != 1 {
		t.Errorf("the refund is told %d times", n)
	}
	if n := w.count(`SELECT count(*) FROM audit_log WHERE action = 'payment.refund'`); n == 0 {
		t.Error("the refund is not in the audit log")
	}
	w.wantNoKey(a)
}

// The adapter goes to the hosts of its manifest and nowhere else, with the key or without it, and a
// redirect of the provider's leads the panel nowhere: the adapter gets it as it came.
func TestAdapterOfV3StaysAtItsProvider(t *testing.T) {
	w := newPayWorld(t)
	a := w.newAdapter().start()
	w.enable()
	for _, key := range []bool{true, false} {
		if _, refused := a.fetch(http.MethodGet, strangerHost, "/", "", "", key); !strings.HasPrefix(refused, "403 ") || !strings.Contains(refused, "egress_denied") {
			t.Errorf("a stranger's host, with the key %t: %q", key, refused)
		}
	}
	got, refused := a.fetch(http.MethodGet, providerHost, "/moved", "", "", true)
	if refused != "" || got.Status != http.StatusFound || len(got.Headers["Location"]) != 1 {
		t.Errorf("a redirect: %+v %s", got, refused)
	}
	if n := w.provider.stranger.Load(); n != 0 {
		t.Errorf("%d requests came to the stranger's server", n)
	}
	w.wantNoKey(a)
}

// What comes between the provider's notification and the word on its invoice, the end of the adapter or
// of the panel, loses no payment: the provider is told to send the notification again, and the next one
// is taken.
func TestInterruptedNotificationOfV3ComesAgain(t *testing.T) {
	for _, c := range []struct {
		name string
		// interrupt runs with the item of kind in the adapter's hands.
		kind      string
		interrupt func(w *payWorld, a *payAdapter)
		again     func(w *payWorld)
	}{
		{"the adapter is killed", "payment.webhook", func(w *payWorld, a *payAdapter) {
			a.kill()
			// Its lane is live for a while after the last poll: the item of the status would wait for the
			// next one until its deadline.
			for end := time.Now().Add(20 * time.Second); a.live() && time.Now().Before(end); {
				time.Sleep(10 * time.Millisecond)
			}
		}, func(*payWorld) {}},
		{"the panel is restarted", "payment.status", func(w *payWorld, _ *payAdapter) { w.p.closeAddonPolls() },
			func(w *payWorld) { w.restart("0a") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newPayWorld(t)
			a := w.newAdapter()
			var armed, hit bool // both are set while the adapter has nothing in hand
			a.before = func(kind string) {
				if armed && !hit && kind == c.kind {
					hit = true
					c.interrupt(w, a)
				}
			}
			a.start()
			w.enable()
			p := w.buy(555)
			w.provider.paid(p.ExternalID.String)
			armed = true
			if got := w.notify(p.ExternalID.String, providerIP, nil); got.Code != http.StatusServiceUnavailable || got.Header().Get("Retry-After") != "30" {
				t.Fatalf("the notification: %d %s", got.Code, got.Body)
			}
			a.kill()
			a.done.Wait()
			if !hit || w.count(`SELECT count(*) FROM tg_links`) != 0 {
				t.Fatalf("interrupted: %t, and the buyer has something already", hit)
			}
			c.again(w)
			a.start()
			if got := w.notify(p.ExternalID.String, providerIP, nil); got.Code != http.StatusOK {
				t.Fatalf("the notification again: %d %s", got.Code, got.Body)
			}
			w.sold(p)
		})
	}
}

// The admin suspends the adapter: within a second no buyer sees its method, and its request on the way
// is over.
func TestSuspendedAdapterOfV3SellsNothing(t *testing.T) {
	w := newPayWorld(t)
	a := w.newAdapter().start()
	w.enable()
	refused := make(chan string, 1)
	go func() {
		_, why := a.fetch(http.MethodGet, providerHost, "/slow", "", "", true)
		refused <- why
	}()
	select {
	case <-w.provider.arrived:
	case why := <-refused:
		t.Fatalf("the request does not come to the provider: %q", why)
	case <-time.After(10 * time.Second):
		t.Fatal("the request does not come to the provider")
	}
	at := time.Now()
	w.admin(http.MethodPost, "/addon-installs/"+shopIID+"/suspend", map[string]any{})
	if w.offered() {
		t.Error("the method is offered still")
	}
	select {
	case why := <-refused:
		if !strings.HasPrefix(why, "403 ") || !strings.Contains(why, "grant_suspended") {
			t.Errorf("the request on its way: %q", why)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the request on its way goes on")
	}
	// Under the time a lane is given to answer (5 s), and over what the admin's request takes on a busy machine.
	if took := time.Since(at); took > 4*time.Second {
		t.Errorf("the suspension took %s", took)
	}
	if m := w.method(); m.Available || m.Reason != "suspended" {
		t.Errorf("suspended: %+v", m)
	}
}

// Under another master key, as after a move without the secrets directory, the method is not offered,
// and a notification is not refused as forged: the provider is told to send it again.
func TestAdapterOfV3UnderAnotherMasterKey(t *testing.T) {
	w := newPayWorld(t)
	a := w.newAdapter().start()
	w.enable()
	p := w.buy(555)
	w.provider.paid(p.ExternalID.String)
	a.kill()
	a.done.Wait()
	w.restart("0b")
	a.start()
	if m := w.method(); m.Available || m.Reason != "secrets_reenter" || w.offered() {
		t.Errorf("under another key: %+v", m)
	}
	got := w.notify(p.ExternalID.String, senderIP, signedNotice("X-Secret", p.ExternalID.String, shopKey))
	if got.Code != http.StatusServiceUnavailable || got.Header().Get("Retry-After") != "30" {
		t.Errorf("the notification: %d %s", got.Code, got.Body)
	}
	w.wantNoKey(a)
}
