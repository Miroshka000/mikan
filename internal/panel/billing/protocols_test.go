package billing

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3pay"
	"mikan/internal/panel/addons/v3pay/v3paytest"
	"mikan/internal/panel/addons/v3secrets"
	"mikan/internal/panel/events"
	"mikan/internal/panel/promo"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

// The payments go the same way whatever protocol their adapter speaks: every test here runs over
// both.

// till is a payment adapter of a test, with its provider behind it.
type till interface {
	// set changes what the provider says of an invoice.
	set(ext string, change func(*adapterStatus))
	// orders are the invoices it was asked for, refunds the money it was asked to give back.
	orders() []adapterOrder
	refunds() []adapterRefund
	// offer switches the method on or off, stop ends the adapter.
	offer(on bool)
	stop()
}

// kassa is an official adapter as the tests of both protocols have it.
type kassa struct {
	id string
	// host is where its pages of payment are, secret the name of its key, values its form.
	host, secret, values string
	noRefund, telegram   bool
}

var (
	yookassa  = kassa{id: legacyYooKassa, host: "yoomoney.ru", secret: "secret_key", values: `{"shop_id": "12"}`}
	cryptobot = kassa{id: legacyCryptoBot, host: "t.me", secret: "token", values: `{}`, noRefund: true}
	tribute   = kassa{id: "tribute", host: "web.tribute.tg", secret: "api_key", values: `{}`, noRefund: true, telegram: true}
)

// protocolsEnv is newEnv with protocol v3 on and the marketplace of v1 beside it.
func protocolsEnv(t *testing.T) (*env, string, *inbox.Dispatcher) {
	t.Helper()
	e, _, dir := adapterEnv(t, "none")
	clock := func() time.Time { return e.now }
	in := v3paytest.NewInbox()
	pay := v3pay.New(v3pay.Deps{Store: v3store.NewPayments(e.st.Q, v3store.NewHostTable()), Secrets: e.secretsV3(),
		Inbox: in, Log: slog.New(slog.DiscardHandler), Now: clock})
	e.s.d.Methods, e.s.d.Known = pay, pay.Known
	return e, dir, in
}

func (e *env) secretsV3() *v3secrets.Service {
	e.t.Helper()
	keys, err := v3secrets.NewKeyring(strings.Repeat("0a", 32))
	must(e.t, err)
	return v3secrets.NewService(keys, v3store.NewSecrets(e.st.Q, func() time.Time { return e.now }))
}

// overBoth runs test over both protocols with the adapter k running and switched on.
func overBoth(t *testing.T, k kassa, test func(t *testing.T, e *env, a till)) {
	t.Helper()
	t.Run("v1", func(t *testing.T) {
		e, dir, _ := protocolsEnv(t)
		a := &tillV1{stubAdapter: newStub(k.id), e: e, dir: dir}
		a.noRefund, a.telegram = k.noRefund, k.telegram
		if !k.noRefund {
			a.answer("/v1/info", describes(k.id, `{"en":"Fake"}`, []string{"webhook", capRefund, capReceiptEmail}, []string{"RUB"}))
		}
		runStubs(t, dir, a.stubAdapter)
		e.switchOn(k.id)
		test(t, e, a)
	})
	t.Run("v3", func(t *testing.T) {
		e, _, in := protocolsEnv(t)
		test(t, e, runV3(e, in, k))
	})
}

// tillV1 is an adapter the marketplace runs.
type tillV1 struct {
	*stubAdapter
	e   *env
	dir string
}

func (a *tillV1) set(ext string, change func(*adapterStatus)) {
	a.stubAdapter.set(ext, func(s *addons.Status) {
		st := adapterStatus(*s)
		change(&st)
		*s = addons.Status(st)
	})
}

func (a *tillV1) orders() []adapterOrder {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []adapterOrder
	for _, r := range a.invoices {
		out = append(out, adapterOrder{PaymentID: r.PaymentID, Key: r.IdempotencyKey, Amount: r.Amount, Currency: r.Currency, Description: r.Description,
			ReturnURL: r.ReturnURL, WebhookURL: r.WebhookURL, ReceiptEmail: r.ReceiptEmail, BrowserCheckout: r.BrowserCheckout, TgID: r.TgID})
	}
	return out
}

func (a *tillV1) refunds() []adapterRefund {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []adapterRefund
	for i, key := range a.refundCalls {
		out = append(out, adapterRefund{ExternalID: a.fakeAdapter.refunds[i], Key: key})
	}
	return out
}

func (a *tillV1) offer(on bool) {
	a.e.t.Helper()
	_, err := a.e.s.SetAddonConfig(context.Background(), a.id, on, nil)
	must(a.e.t, err)
}

func (a *tillV1) stop() { stopAdapter(a.e.t, a.dir, a.id) }

// tillV3 is an installed adapter that polls the inbox.
type tillV3 struct {
	*v3paytest.Adapter
	e *env
	k kassa

	mu     sync.Mutex
	status map[string]adapterStatus
	asked  []adapterOrder
	gave   []adapterRefund
	// answers stand in the adapter's place, by the kind of the item.
	answers map[string]inbox.Answer
	// silent are the kinds of item it takes and never answers.
	silent map[string]bool
}

// installV3 puts k into the database with its form and its key, switched on.
func (e *env) installV3(k kassa) {
	e.t.Helper()
	v3paytest.Install(e.t, e.st, k.id)
	v3paytest.Save(e.t, e.st, k.id, k.values, true)
	must(e.t, e.secretsV3().Put(context.Background(), e.st.Q, k.id, map[string]string{k.secret: adapterSecret}, v3paytest.Secrets(e.t, k.id), 0))
}

func runV3(e *env, in *inbox.Dispatcher, k kassa) *tillV3 {
	e.t.Helper()
	e.installV3(k)
	a := &tillV3{e: e, k: k, status: map[string]adapterStatus{}, answers: map[string]inbox.Answer{}, silent: map[string]bool{}}
	a.Adapter = v3paytest.Run(e.t, in, k.id, a.reply)
	return a
}

// reply answers an item as fakeAdapter does a request.
func (a *tillV3) reply(kind string, raw json.RawMessage) (inbox.Answer, bool) {
	type amount struct {
		Minor    int64  `json:"minor"`
		Currency string `json:"currency"`
		Exp      int    `json:"exp"`
	}
	var in struct {
		PaymentID       int64               `json:"payment_id"`
		Key             string              `json:"idempotency_key"`
		Amount          amount              `json:"amount"`
		Description     string              `json:"description"`
		ReturnURL       string              `json:"return_url"`
		WebhookURL      string              `json:"webhook_url"`
		ReceiptEmail    string              `json:"receipt_email"`
		BrowserCheckout bool                `json:"browser_checkout"`
		TgID            int64               `json:"tg_id"`
		ExternalID      string              `json:"external_id"`
		Headers         map[string][]string `json:"headers"`
		Body            []byte              `json:"body_base64"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return v3paytest.Fail("bad_request", false), true
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.silent[kind] {
		return inbox.Answer{}, false
	}
	if answer, ok := a.answers[kind]; ok {
		return answer, true
	}
	switch kind {
	case "payment.invoice":
		a.asked = append(a.asked, adapterOrder{PaymentID: in.PaymentID, Key: in.Key, Amount: in.Amount.Minor, Currency: in.Amount.Currency, Description: in.Description,
			ReturnURL: in.ReturnURL, WebhookURL: in.WebhookURL, ReceiptEmail: in.ReceiptEmail, BrowserCheckout: in.BrowserCheckout, TgID: in.TgID})
		ext := "fk-" + strconv.FormatInt(in.PaymentID, 10)
		a.status[ext] = adapterStatus{Status: v3pay.StatusPending, Amount: in.Amount.Minor, Currency: in.Amount.Currency}
		return v3paytest.OK(map[string]string{"external_id": ext, "pay_url": "https://" + a.k.host + "/" + ext}), true
	case "payment.status":
		st, ok := a.status[in.ExternalID]
		if !ok {
			return v3paytest.Fail("not_found", false), true
		}
		return v3paytest.OK(map[string]any{"status": st.Status, "amount": amount{st.Amount, st.Currency, 2}}), true
	case "payment.refund":
		a.gave = append(a.gave, adapterRefund{ExternalID: in.ExternalID, Key: in.Key, Amount: in.Amount.Minor, Currency: in.Amount.Currency})
		return v3paytest.OK(struct{}{}), true
	case "payment.webhook":
		if !slices.Equal(in.Headers["X-Sig"], []string{"ok"}) {
			return v3paytest.Fail("bad_request", false), true
		}
		var notice struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(in.Body, &notice)
		return v3paytest.OK(map[string]string{"external_id": notice.ID}), true
	}
	return inbox.Answer{}, false
}

func (a *tillV3) set(ext string, change func(*adapterStatus)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	st := a.status[ext]
	change(&st)
	a.status[ext] = st
}

// answer puts an answer in the adapter's place for the items of kind.
func (a *tillV3) answer(kind string, answer inbox.Answer) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.answers[kind] = answer
}

// silence has it leave the items of kind unanswered, or answer them again.
func (a *tillV3) silence(kind string, on bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.silent[kind] = on
}

// got is how many items of kind came to it.
func (a *tillV3) got(kind string) int {
	n := 0
	for _, item := range a.Items() {
		if item.Kind == kind {
			n++
		}
	}
	return n
}

func (a *tillV3) orders() []adapterOrder {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.asked)
}

func (a *tillV3) refunds() []adapterRefund {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.gave)
}

func (a *tillV3) offer(on bool) {
	a.e.t.Helper()
	must(a.e.t, v3pay.SetEnabled(context.Background(), a.e.st.Q, a.k.id, on))
}

func (a *tillV3) stop() { a.Stop() }

var signed = map[string]string{"X-Sig": "ok"}

func notice(p db.Payment) []byte { return []byte(`{"id":"` + p.ExternalID.String + `"}`) }

func paid(s *adapterStatus) { s.Status = "paid" }

// refundedOnce fails the test unless a gave the money of p back once, under key. The amount is told
// by v3 alone: fakeAdapter keeps none.
func refundedOnce(t *testing.T, a till, p db.Payment, key string) {
	t.Helper()
	got := a.refunds()
	if len(got) != 1 || got[0].ExternalID != p.ExternalID.String || got[0].Key != key+strconv.FormatInt(p.ID, 10) {
		t.Fatalf("given back: %+v", got)
	}
	if _, v3 := a.(*tillV3); v3 && (got[0].Amount != p.Amount || got[0].Currency != p.Currency) {
		t.Fatalf("given back %d %s of %d %s", got[0].Amount, got[0].Currency, p.Amount, p.Currency)
	}
}

func (e *env) promoCode(code string) string {
	e.t.Helper()
	pc, err := e.st.Q.CreatePromoCode(context.Background(), db.CreatePromoCodeParams{Code: code, Type: "percent", Value: 10,
		Currency: "RUB", PerUserLimit: 1, DiscountTtl: 60, TariffIds: "[]", Enabled: 1, CreatedAt: e.now.Unix()})
	must(e.t, err)
	e.s.d.Promo = promo.New(e.st, func() time.Time { return e.now })
	return pc.Code
}

// The invoice is asked for once per purchase; a webhook proves nothing by itself, the status does:
// less money or another currency is not taken, the buyer's fee on top is, and it applies once.
func TestPaymentOverBothProtocols(t *testing.T) {
	overBoth(t, yookassa, func(t *testing.T, e *env, a till) {
		e.unhurried()
		p := e.invoice(555, 0, "addon:yookassa")
		if again := e.invoice(555, 0, "addon:yookassa"); again.ID != p.ID {
			t.Fatal("a second invoice for the same purchase")
		}
		asked := a.orders()
		if len(asked) != 1 || asked[0].Description == "" {
			t.Fatalf("asked for %+v", asked)
		}
		asked[0].Description = ""
		if want := (adapterOrder{PaymentID: p.ID, Key: "mikan-" + strconv.FormatInt(p.ID, 10), Amount: 19900, Currency: "RUB",
			ReturnURL: "https://t.me/mikan_test_bot", WebhookURL: "https://panel.example:2053/sub/pay/addon/yookassa/" + e.token}); asked[0] != want {
			t.Fatalf("asked for %+v, want %+v", asked[0], want)
		}
		before := e.users()
		for _, c := range []struct {
			name    string
			hdr     map[string]string
			change  func(*adapterStatus)
			code    int
			applied bool
		}{
			{"forged", nil, nil, http.StatusForbidden, false},
			{"not paid", signed, nil, http.StatusOK, false},
			{"less", signed, func(s *adapterStatus) { s.Status, s.Amount = "paid", 19899 }, http.StatusOK, false},
			{"another currency", signed, func(s *adapterStatus) { s.Amount, s.Currency = 19900, "USD" }, http.StatusOK, false},
			{"with a fee on top", signed, func(s *adapterStatus) { s.Amount, s.Currency = 20895, "RUB" }, http.StatusOK, true},
			{"again", signed, nil, http.StatusOK, true},
		} {
			if c.change != nil {
				a.set(p.ExternalID.String, c.change)
			}
			// The address set before 0.4.4 leads to the same adapter.
			for _, address := range []string{"addon/yookassa", "yookassa"} {
				if code := e.hook(address, e.token, "203.0.113.9", notice(p), c.hdr); code != c.code {
					t.Fatalf("%s at %s: %d, want %d", c.name, address, code, c.code)
				}
			}
			if got := e.payment(p.ID); (got.Status == PaymentApplied) != c.applied {
				t.Fatalf("%s: %s", c.name, got.Status)
			}
		}
		if e.users() != before+1 || len(e.told(events.PaymentPaid)) != 1 {
			t.Fatalf("%d subscriptions made, told %d times", e.users()-before, len(e.told(events.PaymentPaid)))
		}
		canceled, unasked := e.invoice(556, 0, "addon:yookassa"), e.invoice(557, 0, "addon:yookassa")
		a.set(canceled.ExternalID.String, func(s *adapterStatus) { s.Status = "canceled" })
		a.set(unasked.ExternalID.String, paid)
		e.s.Reconcile(t.Context())
		if e.payment(canceled.ID).Status != PaymentFailed || e.payment(unasked.ID).Status != PaymentApplied {
			t.Fatalf("without a webhook: %s %s", e.payment(canceled.ID).Status, e.payment(unasked.ID).Status)
		}
		if strings.Contains(e.logs.String(), adapterSecret) {
			t.Fatal("the adapter's secret is in the log")
		}
	})
}

// What the provider says of a payment that is over. Money returned at the provider takes the subscription
// back, once; money that comes for a closed payment buys nothing, and the admin sees it.
func TestClosedPaymentsOverBothProtocols(t *testing.T) {
	const late = "paid_after_close"
	type word struct{ says, status, error string }
	overBoth(t, yookassa, func(t *testing.T, e *env, a till) {
		e.unhurried()
		for i, c := range []struct {
			name  string
			words []word
			sold  int // subscriptions made, and as many refunds told
		}{
			{"given back at the provider", []word{{"paid", PaymentApplied, ""}, {"refunded", PaymentRefunded, ""}, {"refunded", PaymentRefunded, ""}, {"paid", PaymentRefunded, late}}, 1},
			{"given back and never seen paid", []word{{"refunded", PaymentPending, ""}}, 0},
			{"paid after it was canceled", []word{{"canceled", PaymentFailed, ""}, {"paid", PaymentFailed, late}}, 0},
		} {
			before, told := e.users(), len(e.told(events.PaymentRefunded))
			p := e.invoice(700+int64(i), 0, "addon:yookassa")
			for _, w := range c.words {
				a.set(p.ExternalID.String, func(s *adapterStatus) { s.Status = w.says })
				if code := e.hook("addon/yookassa", e.token, "203.0.113.9", notice(p), signed); code != http.StatusOK {
					t.Fatalf("%s, %s: %d", c.name, w.says, code)
				}
				if got := e.payment(p.ID); got.Status != w.status || got.Error != w.error {
					t.Fatalf("%s, %s: the payment is %s %q, want %s %q", c.name, w.says, got.Status, got.Error, w.status, w.error)
				}
			}
			if made, refunds := e.users()-before, len(e.told(events.PaymentRefunded))-told; made != c.sold || refunds != c.sold {
				t.Errorf("%s: %d subscriptions made, %d refunds told", c.name, made, refunds)
			}
			if c.sold > 0 && e.user(e.payment(p.ID).UserID.Int64).Status != "disabled" {
				t.Errorf("%s: the subscription is on still", c.name)
			}
		}
		if len(a.refunds()) != 0 {
			t.Errorf("the adapter was asked to give back %+v", a.refunds())
		}
	})
}

// The money goes back under the key of its reason, once.
func TestRefundsOverBothProtocols(t *testing.T) {
	ctx := context.Background()
	t.Run("the admin's", func(t *testing.T) {
		overBoth(t, yookassa, func(t *testing.T, e *env, a till) {
			p := e.invoice(555, 0, "addon:yookassa")
			a.set(p.ExternalID.String, paid)
			e.s.Reconcile(ctx)
			_, err := e.s.Refund(ctx, p.ID)
			must(t, err)
			refundedOnce(t, a, p, "mikan-refund-")
		})
	})
	t.Run("a trial taken meanwhile", func(t *testing.T) {
		overBoth(t, yookassa, func(t *testing.T, e *env, a till) {
			p := e.trialTakenMeanwhile("addon:yookassa")
			a.set(p.ExternalID.String, paid)
			must(t, e.s.checkAddon(ctx, p.Provider, p.ExternalID.String))
			refundedOnce(t, a, p, "mikan-trial-")
			if got := e.payment(p.ID); got.Status != PaymentRefunded || e.users() != 0 {
				t.Fatalf("the trial: %+v", got)
			}
		})
	})
	t.Run("a discount that ran out", func(t *testing.T) {
		overBoth(t, yookassa, func(t *testing.T, e *env, a till) {
			p, err := e.s.Invoice(ctx, InvoiceRequest{TgID: 555, TariffID: e.sale.ID, Provider: "addon:yookassa", PromoCode: e.promoCode("SHORT")})
			must(t, err)
			e.now = e.now.Add(time.Hour)
			a.set(p.ExternalID.String, paid)
			for range 2 {
				must(t, e.s.checkAddon(ctx, p.Provider, p.ExternalID.String))
			}
			refundedOnce(t, a, p, "mikan-promo-late-")
			if got := e.payment(p.ID); got.Status != PaymentRefunded || e.users() != 0 {
				t.Fatalf("the late payment: %+v", got)
			}
		})
	})
	t.Run("an adapter that gives none", func(t *testing.T) {
		overBoth(t, cryptobot, func(t *testing.T, e *env, a till) {
			req := InvoiceRequest{TgID: 556, TariffID: e.sale.ID, Provider: "addon:cryptobot", PromoCode: e.promoCode("NONE")}
			if _, err := e.s.Invoice(ctx, req); !errors.Is(err, promo.ErrRefundUnsupported) {
				t.Fatalf("a code was taken: %v", err)
			}
			p := e.trialTakenMeanwhile("addon:cryptobot")
			a.set(p.ExternalID.String, paid)
			must(t, e.s.checkAddon(ctx, p.Provider, p.ExternalID.String))
			if got := e.payment(p.ID); got.Error != TrialRefundByHand || len(a.refunds()) != 0 {
				t.Fatalf("left to the admin: %+v, asked %v", got, a.refunds())
			}
			if _, err := e.s.Refund(ctx, p.ID); !errors.Is(err, ErrNotRefunable) {
				t.Fatalf("refunded: %v", err)
			}
		})
	})
}

// trialTakenMeanwhile is an open invoice for the trial of an account that took its trial since.
func (e *env) trialTakenMeanwhile(provider string) db.Payment {
	e.t.Helper()
	ctx := context.Background()
	e.priceTrial()
	p, err := e.s.TrialInvoice(ctx, 919, provider)
	must(e.t, err)
	_, err = e.st.Q.TakeTrial(ctx, db.TakeTrialParams{TgID: 919, CreatedAt: e.now.Unix()})
	must(e.t, err)
	return p
}

// The website's order has the buyer's address for the receipt and brings them back to it; an
// adapter that needs the buyer's Telegram account is offered in Telegram alone, and gets it.
func TestWebAndTelegramOrdersOverBothProtocols(t *testing.T) {
	ctx := context.Background()
	website := func(e *env) {
		cfg := e.s.Config(ctx)
		cfg.Website = true
		must(e.t, settings.Set(ctx, e.s.d.Settings, KeyConfig, cfg))
		e.s.d.CheckoutBase = func(context.Context) string { return "https://edge.example/sub/" }
	}
	order := func(e *env, provider string) WebOrder {
		return WebOrder{Key: strings.Repeat("1", 64), Email: "buyer@example.com", TariffID: e.sale.ID, Provider: provider}
	}
	overBoth(t, yookassa, func(t *testing.T, e *env, a till) {
		website(e)
		p, err := e.s.WebInvoice(ctx, order(e, "addon:yookassa"))
		must(t, err)
		asked := a.orders()
		if len(asked) != 1 || asked[0].ReceiptEmail != "buyer@example.com" || asked[0].BrowserCheckout || asked[0].TgID != 0 ||
			asked[0].ReturnURL != "https://edge.example/sub/shop?checkout="+strings.TrimPrefix(p.Payload, "web_") {
			t.Fatalf("asked for %+v", asked)
		}
	})
	overBoth(t, tribute, func(t *testing.T, e *env, a till) {
		website(e)
		if _, err := e.s.WebInvoice(ctx, order(e, "addon:tribute")); !errors.Is(err, ErrProviderOff) {
			t.Fatalf("sold on the website: %v", err)
		}
		e.invoice(555, 0, "addon:tribute")
		if asked := a.orders(); len(asked) != 1 || asked[0].TgID != 555 {
			t.Fatalf("asked for %+v", asked)
		}
	})
}

// A method switched off makes no new invoice and finishes the ones it made.
func TestMethodSwitchedOffOverBothProtocols(t *testing.T) {
	overBoth(t, yookassa, func(t *testing.T, e *env, a till) {
		hooked, polled := e.invoice(555, 0, "addon:yookassa"), e.invoice(556, 0, "addon:yookassa")
		a.offer(false)
		if _, err := e.s.Invoice(t.Context(), InvoiceRequest{TgID: 557, TariffID: e.sale.ID, Provider: "addon:yookassa"}); !errors.Is(err, ErrProviderOff) {
			t.Fatalf("a new invoice: %v", err)
		}
		a.set(hooked.ExternalID.String, paid)
		a.set(polled.ExternalID.String, paid)
		if code := e.hook("addon/yookassa", e.token, "203.0.113.9", notice(hooked), signed); code != http.StatusOK || e.payment(hooked.ID).Status != PaymentApplied {
			t.Fatalf("the webhook: %d %s", code, e.payment(hooked.ID).Status)
		}
		e.s.Reconcile(t.Context())
		if got := e.payment(polled.ID).Status; got != PaymentApplied {
			t.Fatalf("the pass: %s", got)
		}
	})
}

// While the adapter is down it is not on offer, and its provider sends the notification again; 404
// is for a wrong address alone.
func TestAdapterDownOverBothProtocols(t *testing.T) {
	overBoth(t, yookassa, func(t *testing.T, e *env, a till) {
		p := e.invoice(555, 0, "addon:yookassa")
		large := []byte(`{"id":"` + strings.Repeat("x", v3pay.WebhookBodyMax) + `"}`)
		if code := e.hook("addon/yookassa", e.token, "203.0.113.9", large, signed); code != http.StatusRequestEntityTooLarge {
			t.Fatalf("a body over the bound: %d", code)
		}
		a.stop()
		cfg := Config{Enabled: true, Website: true}
		if av, web := e.s.Available(t.Context()), e.s.webAvailable(t.Context(), cfg); len(av.Addons)+len(web.Addons) != 0 {
			t.Fatalf("on offer: %v, on the website %v", av.Addons, web.Addons)
		}
		if _, err := e.s.Invoice(t.Context(), InvoiceRequest{TgID: 556, TariffID: e.sale.ID, Provider: "addon:yookassa"}); !errors.Is(err, ErrProviderOff) {
			t.Fatalf("an invoice: %v", err)
		}
		for _, c := range []struct {
			address, token string
			code           int
		}{
			{"addon/yookassa", e.token, http.StatusServiceUnavailable},
			{"yookassa", e.token, http.StatusServiceUnavailable},
			{"yookassa", strings.Repeat("w", webhookTokenLen), http.StatusNotFound},
			{"addon/ghost", e.token, http.StatusNotFound},
			{"cryptobot", e.token, http.StatusNotFound},
		} {
			got := e.notify(c.address, c.token, "203.0.113.9", notice(p), signed)
			again := ""
			if c.code == http.StatusServiceUnavailable {
				again = "30"
			}
			if got.Code != c.code || got.Header().Get("Retry-After") != again {
				t.Errorf("%s: %d, again in %q", c.address, got.Code, got.Header().Get("Retry-After"))
			}
		}
		if got := e.payment(p.ID); got.Status != PaymentPending {
			t.Fatalf("the payment: %s", got.Status)
		}
	})
}
