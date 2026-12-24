package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/v3pay"
	"mikan/internal/panel/addons/v3pay/v3paytest"
	"mikan/internal/panel/settings"
)

// An adapter installed by v3 is asked by v3 alone, silent or not, whatever still runs under its
// name; the others of v1 go on beside it.
func TestInstalledAdapterNeverGoesToV1(t *testing.T) {
	e, dir, in := protocolsEnv(t)
	ctx := t.Context()
	old, other := newStub("yookassa"), newStub("other")
	runStubs(t, dir, old, other)
	e.switchOn("yookassa")
	e.switchOn("other")
	old.turn.Lock()
	clear(old.calls)
	old.turn.Unlock()

	a := runV3(e, in, yookassa)
	if av := e.s.Available(ctx); !slices.Equal(av.Addons, []string{"other", "yookassa"}) {
		t.Fatalf("on offer: %v", av.Addons)
	}
	want := []AddonCheckout{{"yookassa", "ЮKassa", true}, {"other", "Fake", false}, {"ghost", "ghost", false}}
	if got := e.s.AddonCheckouts(ctx, []string{"yookassa", "other", "ghost"}, "ru"); !slices.Equal(got, want) {
		t.Fatalf("at the checkout: %+v", got)
	}
	p := e.invoice(555, 0, "addon:yookassa")
	a.stop()
	if av := e.s.Available(ctx); !slices.Equal(av.Addons, []string{"other"}) {
		t.Fatalf("on offer without a poll: %v", av.Addons)
	}
	if code := e.hook("yookassa", e.token, "203.0.113.9", notice(p), signed); code != http.StatusServiceUnavailable {
		t.Fatalf("the webhook: %d", code)
	}
	e.s.Reconcile(ctx)
	if err := e.s.refundCharge(ctx, p, p.ExternalID.String, "key"); err == nil {
		t.Fatal("refunded by nobody")
	}
	// Nor while the panel cannot read whose it is.
	undo := e.failing("ListAddonsOnV3", errors.New("the database is down"))
	defer undo()
	if code := e.hook("yookassa", e.token, "203.0.113.9", notice(p), signed); code != http.StatusServiceUnavailable {
		t.Fatalf("the webhook of an unknown protocol: %d", code)
	}
	old.turn.Lock()
	defer old.turn.Unlock()
	if len(old.calls) != 0 {
		t.Fatalf("the adapter of v1 was asked %v", old.calls)
	}
}

// The container of v1 answers until the host takes it away. What is saved for it once the adapter has gone
// over would bring the provider's key back into the open, where nothing reads it.
func TestTheSettingsOfAMovedAdapterStayWhereTheyAre(t *testing.T) {
	e, dir, _ := protocolsEnv(t)
	ctx := t.Context()
	runStubs(t, dir, newStub("yookassa"))
	e.switchOn("yookassa")
	must(t, e.st.Q.DropAdapterSettingsV1(ctx, "yookassa"))
	e.installV3(yookassa)
	if _, err := e.s.SetAddonConfig(ctx, "yookassa", true, addons.Settings{"shop_id": "13", "secret_key": adapterSecret}); !errors.Is(err, ErrAddonMoved) {
		t.Errorf("saved for the adapter of v1: %v", err)
	}
	if c, err := e.s.AddonConfig(ctx, "yookassa"); err != nil || c.Enabled || len(c.Values) != 0 {
		t.Errorf("the key is in the open again: %t, %v", len(c.Values) != 0, err)
	}
}

// A provider sends its notification again while the adapter is moving to v3, waits for the consent
// or is suspended, and while the database does not say what the panel needs of it: the payment is not
// lost.
func TestWebhookOfAMethodNotInForce(t *testing.T) {
	down := errors.New("the database is down")
	for _, c := range []struct {
		name string
		make func(e *env)
		code int
	}{
		{"before the move", func(e *env) {
			must(e.t, settings.Set(e.t.Context(), e.s.d.Settings, "addon.yookassa", AddonConfig{Enabled: true}))
		}, http.StatusServiceUnavailable},
		{"the move failed", func(e *env) { e.moved("failed", "broken") }, http.StatusServiceUnavailable},
		{"gone before the move", func(e *env) {
			must(e.t, settings.Set(e.t.Context(), e.s.d.Settings, "addon.yookassa", AddonConfig{Enabled: true}))
			e.moved("leftover", "")
		}, http.StatusNotFound},
		{"suspended", func(e *env) {
			e.installV3(yookassa)
			e.exec(`UPDATE addon_grants_v3 SET state = 'suspended', suspend_reason = 'admin', suspended_at = 1`)
		}, http.StatusServiceUnavailable},
		{"without a consent", func(e *env) {
			e.installV3(yookassa)
			e.exec(`DELETE FROM addon_grants_v3`)
		}, http.StatusServiceUnavailable},
		{"removed", func(e *env) {
			e.installV3(yookassa)
			e.exec(`UPDATE addon_installs SET state = 'removed', removed_at = 1`)
			e.exec(`DELETE FROM addon_grants_v3`)
		}, http.StatusNotFound},
		{"the token is not read", func(e *env) {
			e.t.Cleanup(e.failing("GetSetting", down))
			e.s.d.Settings = settings.New(e.s.d.Store.Q)
		}, http.StatusServiceUnavailable},
		{"nobody tells whose it is", func(e *env) {
			e.s.d.Known = func(context.Context, string) (bool, error) { return false, down }
		}, http.StatusServiceUnavailable},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, _, _ := protocolsEnv(t)
			c.make(e)
			got := e.notify("yookassa", e.token, "203.0.113.9", []byte(`{}`), signed)
			if again := got.Header().Get("Retry-After") == "30"; got.Code != c.code || again != (c.code == http.StatusServiceUnavailable) {
				t.Fatalf("%d with Retry-After %q, want %d", got.Code, got.Header().Get("Retry-After"), c.code)
			}
		})
	}
}

func (e *env) exec(query string, args ...any) {
	e.t.Helper()
	if _, err := e.st.DB.ExecContext(e.t.Context(), query, args...); err != nil {
		e.t.Fatalf("%s: %v", query, err)
	}
}

// moved is the move of yookassa to v3 with an outcome.
func (e *env) moved(outcome, code string) {
	e.t.Helper()
	const run = "0123456789abcdef0123456789abcdef"
	e.exec(`INSERT INTO addon_migration_runs (id, release, basis, ack, holder, started_at) VALUES ($1, '0.5.4.0', 'update', 'terminal', 'none', 1)`, run)
	e.exec(`INSERT INTO addon_migrations (iid, run_id, outcome, code, protocol, at) VALUES ('yookassa', $1, $2, $3, 1, 1)`, run, outcome, code)
}

// An invoice the adapter does not open fails with a code the admin has a text for.
func TestInvoiceNotOpenedByV3(t *testing.T) {
	e, _, in := protocolsEnv(t)
	a := runV3(e, in, yookassa)
	for i, c := range []struct {
		name   string
		answer inbox.Answer
		code   string
	}{
		{"refused", v3paytest.Fail("bad_credentials", false), "bad_credentials"},
		{"its provider is down", v3paytest.Fail("provider_unavailable", true), "provider_unavailable"},
		{"a page elsewhere", v3paytest.OK(json.RawMessage(`{"external_id": "x", "pay_url": "https://evil.example/1"}`)), "checkout_host_denied"},
		{"nonsense", v3paytest.OK(json.RawMessage(`{}`)), "adapter_bad_answer"},
	} {
		a.answer("payment.invoice", c.answer)
		_, err := e.s.Invoice(t.Context(), InvoiceRequest{TgID: int64(1000 + i), TariffID: e.sale.ID, Provider: "addon:yookassa"})
		if !errors.Is(err, ErrProviderOff) || err.Error() != "provider_off: "+c.code {
			t.Errorf("%s: %v", c.name, err)
		}
		if p := e.lastPayment(); p.Status != PaymentFailed || p.Error != c.code || p.PayUrl != "" {
			t.Errorf("%s: the payment %+v", c.name, p)
		}
	}
}

// A silent method is asked once a pass, however many invoices are open; one that refuses an invoice
// is asked about the others. Its description needs no answer: a code is taken by it, and the invoice
// then says the method is off.
func TestSilentAdapterOfV3(t *testing.T) {
	e, _, in := protocolsEnv(t)
	a := runV3(e, in, yookassa)
	first := e.invoice(555, 0, "addon:yookassa")
	e.invoice(556, 0, "addon:yookassa")
	a.answer("payment.status", v3paytest.Fail("provider_unavailable", true))
	e.s.Reconcile(t.Context())
	if n := a.got("payment.status"); n != 1 {
		t.Fatalf("down, it was asked %d times", n)
	}
	if got := e.notify("yookassa", e.token, "203.0.113.9", notice(first), signed); got.Code != http.StatusServiceUnavailable || got.Header().Get("Retry-After") != "30" {
		t.Fatalf("the status is not known: %d", got.Code)
	}
	a.answer("payment.status", v3paytest.Fail("not_found", false))
	e.s.Reconcile(t.Context())
	if n := a.got("payment.status"); n != 4 {
		t.Fatalf("refusing, it was asked %d times", n-2)
	}
	a.stop()
	_, err := e.s.Invoice(t.Context(), InvoiceRequest{TgID: 557, TariffID: e.sale.ID, Provider: "addon:yookassa", PromoCode: e.promoCode("SALE")})
	if !bare(err, ErrProviderOff) {
		t.Fatalf("with a code: %v", err)
	}
}

// Headers over the bound of the contract refuse the notification itself.
func TestWebhookWithTooManyHeaders(t *testing.T) {
	e, _, in := protocolsEnv(t)
	a := runV3(e, in, yookassa)
	many := map[string]string{}
	for i := range 65 {
		many[fmt.Sprintf("X-H%d", i)] = "1"
	}
	if code := e.hook("yookassa", e.token, "203.0.113.9", []byte(`{}`), many); code != http.StatusBadRequest || a.got("payment.webhook") != 0 {
		t.Fatalf("%d", code)
	}
}

// An adapter is given so many notifications a second, each let go at once or not; another has a count of
// its own. An address of the server's own network is a proxy's: it has no smaller part.
func TestNotificationsOfASecond(t *testing.T) {
	const proxy = "172.17.0.1"
	var n notices
	began := time.Unix(1_800_000_000, 0)
	for _, c := range []struct {
		id    string
		after time.Duration
		sent  int
		taken int
	}{
		{"yookassa", 0, v3pay.WebhooksPerSecond - 1, v3pay.WebhooksPerSecond - 1},
		{"yookassa", 900 * time.Millisecond, 3, 1},
		{"cryptobot", 900 * time.Millisecond, 1, 1},
		{"yookassa", time.Second, v3pay.WebhooksPerSecond, v3pay.WebhooksPerSecond - 1},
		{"yookassa", 3 * time.Second, v3pay.WebhooksPerSecond + 1, v3pay.WebhooksPerSecond},
	} {
		taken := 0
		for range c.sent {
			if done, ok := n.take(c.id, proxy, at(began.Add(c.after))); ok {
				taken++
				done(true)
			}
		}
		if taken != c.taken {
			t.Errorf("%s after %v: %d of %d taken, want %d", c.id, c.after, taken, c.sent, c.taken)
		}
	}
}

// One address takes a part of an adapter's places, a smaller one for a minute after a refused
// notification, and leaves the rest to the others.
func TestNotificationsOfOneAddress(t *testing.T) {
	var n notices
	began := time.Unix(1_800_000_000, 0)
	const stranger, provider = "198.51.100.7", "185.71.76.9"
	for _, c := range []struct {
		ip      string
		after   time.Duration
		refused bool
		taken   int
	}{
		{stranger, 0, true, v3pay.WebhooksPerSecondOfAddress},
		{provider, 0, false, v3pay.WebhooksPerSecondOfAddress},
		{stranger, time.Second, false, v3pay.WebhooksPerSecondOfRefused},
		{provider, time.Second, false, v3pay.WebhooksPerSecondOfAddress},
		{stranger, v3pay.WebhookRefusedFor, false, v3pay.WebhooksPerSecondOfAddress},
		{"2001:db8:1:2::1", 2 * v3pay.WebhookRefusedFor, false, v3pay.WebhooksPerSecondOfAddress},
		{"2001:db8:1:2:3::4", 2 * v3pay.WebhookRefusedFor, false, 0},
		{"2001:db8:1:3::1", 2 * v3pay.WebhookRefusedFor, false, v3pay.WebhooksPerSecondOfAddress},
	} {
		var held []func(bool)
		for range v3pay.WebhooksPerSecond {
			if done, ok := n.take("yookassa", c.ip, at(began.Add(c.after))); ok {
				held = append(held, done)
			}
		}
		for _, done := range held {
			done(c.refused)
		}
		if len(held) != c.taken {
			t.Errorf("%s after %v: %d taken, want %d", c.ip, c.after, len(held), c.taken)
		}
	}

	// A slow adapter holds them: seconds go by, and the address has no more than its part in hand.
	n = notices{}
	inHand := map[string]int{}
	for i := range 2 * v3pay.WebhooksMax {
		for _, ip := range []string{stranger, provider} {
			if _, ok := n.take("yookassa", ip, at(began.Add(time.Duration(i)*time.Second))); ok {
				inHand[ip]++
			}
		}
	}
	if inHand[stranger] != v3pay.WebhooksMaxOfAddress || inHand[provider] != v3pay.WebhooksMax-v3pay.WebhooksMaxOfAddress {
		t.Errorf("in hand: %v", inHand)
	}
}

// However many notifications come at once, and whether the adapter is slow over them or over the
// invoices they name, a buyer still gets an invoice; the provider sends the rest again.
func TestNotificationsLeaveRoomForBuyers(t *testing.T) {
	const sent, soon = 40, 10 * time.Second
	for _, slow := range []string{"payment.webhook", "payment.status"} {
		t.Run(slow, func(t *testing.T) {
			e, _, in := protocolsEnv(t)
			a := runV3(e, in, yookassa)
			e.unhurried()
			p := e.invoice(555, 0, "addon:yookassa")
			a.silence(slow, true)
			answers := make(chan *httptest.ResponseRecorder, sent)
			for i := range sent {
				go func() { answers <- e.notify("yookassa", e.token, fmt.Sprintf("203.0.113.%d", i), notice(p), signed) }()
			}
			late := time.After(soon)
			for i := range sent - v3pay.WebhooksMax {
				select {
				case got := <-answers:
					if got.Code != http.StatusServiceUnavailable || got.Header().Get("Retry-After") != "30" {
						t.Fatalf("one too many: %d", got.Code)
					}
				case <-late:
					t.Errorf("%d notifications wait for the adapter, want %d", sent-i, v3pay.WebhooksMax)
				}
				if t.Failed() {
					break
				}
			}
			e.invoice(556, 0, "addon:yookassa")

			// Those that waited give their places back.
			a.stop()
			for range v3pay.WebhooksMax {
				<-answers
			}
			a.silence(slow, false)
			v3paytest.Run(t, in, "yookassa", a.reply)
			if code := e.hook("yookassa", e.token, "203.0.113.9", notice(p), signed); code != http.StatusOK {
				t.Fatalf("after them: %d", code)
			}
		})
	}
}

func at(now time.Time) func() time.Time { return func() time.Time { return now } }

// The minute a refused sender has less begins as the adapter refuses it, however long that took.
func TestRefusalCountsFromTheAnswer(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	var n notices
	done, ok := n.take("yookassa", "203.0.113.7", func() time.Time { return now })
	if !ok {
		t.Fatal("the first has no place")
	}
	now = now.Add(30 * time.Second)
	done(true)
	now = now.Add(v3pay.WebhookRefusedFor - time.Second)
	for i, want := range []bool{true, false} {
		if _, ok := n.take("yookassa", "203.0.113.7", func() time.Time { return now }); ok != want {
			t.Errorf("notification %d after it: %t", i+1, ok)
		}
	}
}
