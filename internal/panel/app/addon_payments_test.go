package app

import (
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"mikan/internal/panel/billing"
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
	<-w.provider.arrived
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
	if took := time.Since(at); took > time.Second {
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
