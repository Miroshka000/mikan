package billing

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"mikan/internal/panel/action"
	"mikan/internal/panel/addons"
	"mikan/internal/panel/events"
	"mikan/internal/panel/promo"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

func TestOfferID(t *testing.T) {
	for _, c := range []struct {
		kind string
		want string
	}{{KindNew, "t_3_30"}, {KindRenew, "t_3_30"}, {KindPackage, "p_4"}, {KindDevice, "d"}, {KindTrial, "trial"}, {KindFree, "free"}, {KindTopup, ""}, {"", ""}} {
		if got := OfferID(c.kind, 3, 30, 4); got != c.want {
			t.Errorf("the offer of %q is %q, want %q", c.kind, got, c.want)
		}
	}
	// A payment whose tariff, term or package is not known names no offer rather than a wrong one.
	id := sql.NullInt64{Int64: 3, Valid: true}
	for _, p := range []db.Payment{{Kind: KindNew, TermDays: id}, {Kind: KindRenew, TariffID: id}, {Kind: KindPackage}} {
		if got := offerOf(p); got != "" {
			t.Errorf("the offer of %+v is %q", p, got)
		}
	}
}

// An event is written in the transaction of what it tells: where the feed does not take it,
// nothing of the change stands either, so no change of money goes untold.
func TestNothingChangesUntold(t *testing.T) {
	order := func(e *env) WebOrder {
		return WebOrder{Key: strings.Repeat("1", 64), Email: "buyer@example.com", TariffID: e.sale.ID, Provider: "addon:fake"}
	}
	for _, c := range []struct {
		what string
		// prepare makes what the change starts from and returns the change.
		prepare func(e *env, a *stubAdapter) func() error
	}{
		{"an invoice is made", func(e *env, _ *stubAdapter) func() error {
			return func() error {
				return firstErr(e.s.Invoice(e.t.Context(), InvoiceRequest{TgID: 555, TariffID: e.sale.ID, Provider: Stars}))
			}
		}},
		{"an order of the website is made", func(e *env, _ *stubAdapter) func() error {
			return func() error { return firstErr(e.s.WebInvoice(e.t.Context(), order(e))) }
		}},
		{"an invoice fails", func(e *env, _ *stubAdapter) func() error {
			p := e.invoice(555, 0, Stars)
			return func() error { return firstErr(e.s.markFailed(e.t.Context(), p.ID, events.FailedError)) }
		}},
		{"an order of the website fails", func(e *env, a *stubAdapter) func() error {
			must(e.t, firstErr(e.s.WebInvoice(e.t.Context(), order(e))))
			e.unopened(e.lastPayment().ID)
			a.answer("/v1/invoices", reply(502, `{"code":"provider_unavailable","message":"try later"}`))
			return func() error { return firstErr(e.s.WebInvoice(e.t.Context(), order(e))) }
		}},
		{"a top-up is sent", func(e *env, _ *stubAdapter) func() error {
			must(e.t, firstErr(e.s.StartTopup(e.t.Context(), 555, 2500)))
			return func() error {
				return firstErr(e.s.SubmitTopup(e.t.Context(), 555, AnyDraft, Picture{FileID: "photo-1"}))
			}
		}},
		{"a payment is applied", func(e *env, _ *stubAdapter) func() error {
			p := e.row(Stars, PaymentPaid, "ch-paid")
			return func() error { return e.s.Apply(e.t.Context(), p.ID) }
		}},
		{"a payment is refunded", func(e *env, _ *stubAdapter) func() error {
			p := e.buy(0, "ch-refund")
			return func() error { return firstErr(e.s.Refund(e.t.Context(), p.ID)) }
		}},
		{"a late discounted payment goes back", func(e *env, _ *stubAdapter) func() error {
			p := e.discounted(Stars)
			e.now = e.now.Add(31 * time.Second)
			return func() error { return e.s.StarsPaid(e.t.Context(), 555, p.Payload, "ch-late", p.Currency, p.Amount) }
		}},
	} {
		t.Run(c.what, func(t *testing.T) {
			e, a := shopEnv(t)
			change := c.prepare(e, a)
			was, told := e.shopState(), len(e.events())
			down := errors.New("the feed is full")
			undo := e.failing("AddAddonEvent", down)
			err := change()
			undo()
			if !errors.Is(err, down) {
				t.Fatalf("the event was not written, and the change answers %v", err)
			}
			if got := e.shopState(); got != was || len(e.events()) != told {
				t.Fatalf("untold: %s, was %s", got, was)
			}
		})
	}
}

// Invoices whose end the feed did not take stay open, and the next pass closes and tells of each
// once.
func TestInvoicesExpireOnlyTold(t *testing.T) {
	e, _ := shopEnv(t)
	ctx := context.Background()
	ids := []int64{e.invoice(555, 0, Stars).ID, e.invoice(556, 0, Stars).ID}
	must(t, firstErr(e.s.WebInvoice(ctx, WebOrder{Key: strings.Repeat("1", 64), Email: "buyer@example.com", TariffID: e.sale.ID, Provider: "addon:fake"})))
	unopened := e.lastPayment().ID // the general pass leaves it to expireWebInvoices
	e.unopened(unopened)
	ids = append(ids, unopened)
	e.now = e.now.Add(pendingTTL + time.Minute)
	was := e.shopState()
	undo := e.failing("AddAddonEvents", errors.New("the feed is full"))
	e.s.Reconcile(ctx)
	undo()
	if got := e.shopState(); got != was {
		t.Fatalf("untold: %s, was %s", got, was)
	}
	for range 2 {
		e.s.Reconcile(ctx)
	}
	var told []int64
	for _, x := range e.told(events.PaymentExpired) {
		told = append(told, x.PaymentID)
	}
	slices.Sort(told)
	if !slices.Equal(told, ids) {
		t.Fatalf("told of %v, want %v", told, ids)
	}
	for _, id := range ids {
		if got := e.payment(id).Status; got != PaymentExpired {
			t.Errorf("payment %d is %s", id, got)
		}
	}
}

// shopEnv sells in every way at once: Stars, an adapter, the balance, the website and promo codes.
func shopEnv(t *testing.T) (*env, *stubAdapter) {
	t.Helper()
	e, a, _ := stubEnv(t)
	ctx := context.Background()
	cfg := e.s.Config(ctx)
	cfg.Website = true
	cfg.Balance = BalanceConfig{Enabled: true, Currency: "USD", Rate: 95, Details: "Card 0000", Min: 100, Max: 10000}
	must(t, settings.Set(ctx, e.s.d.Settings, KeyConfig, cfg))
	e.s.d.CheckoutBase = func(context.Context) string { return "https://edge.example/sub/" }
	e.s.d.Promo = promo.New(e.st, func() time.Time { return e.now })
	return e, a
}

// shopState is every payment and top-up with its status, and how many subscriptions there are.
func (e *env) shopState() string {
	e.t.Helper()
	var state string
	must(e.t, e.st.DB.QueryRowContext(context.Background(), `SELECT concat(
		'payments ', (SELECT string_agg(id || ' ' || status, ', ' ORDER BY id) FROM payments),
		'; top-ups ', (SELECT string_agg(id || ' ' || status, ', ' ORDER BY id) FROM topups),
		'; subscriptions ', (SELECT count(*) FROM users))`).Scan(&state))
	return state
}

// unopened leaves the order as a panel stopped before the provider answered: open, with no invoice.
func (e *env) unopened(id int64) {
	e.t.Helper()
	_, err := e.st.DB.ExecContext(context.Background(), "UPDATE payments SET pay_url = '', external_id = NULL WHERE id = $1", id)
	must(e.t, err)
}

// reckoned is ctx of a call whose action a ledger takes down.
func reckoned() (context.Context, *action.Ledger) {
	l := &action.Ledger{}
	return action.With(context.Background(), action.Call{Actor: action.Addon, Ledger: l}), l
}

// An invoice is told once, as it is made: given again it is no new one, though it is the
// caller's all the same, and one that is not made tells nothing.
func TestInvoiceIsToldOnce(t *testing.T) {
	e := newEnv(t)
	e.s.d.Promo = promo.New(e.st, func() time.Time { return e.now })
	u := e.subscriber(10 * 24 * time.Hour)
	req := InvoiceRequest{TgID: 555, UserID: u.ID, TariffID: e.sale.ID, Provider: Stars}
	var p db.Payment
	for range 2 {
		ctx, ledger := reckoned()
		var err error
		p, err = e.s.Invoice(ctx, req)
		must(t, err)
		if got := ledger.Created(); !slices.Equal(got, []action.Object{{Kind: "payment", ID: p.ID}}) || ledger.Undone() {
			t.Fatalf("made %+v, undone %v", got, ledger.Undone())
		}
	}
	req.PromoCode = "NOSUCH"
	if _, err := e.s.Invoice(context.Background(), req); !errors.Is(err, promo.ErrNotFound) {
		t.Fatalf("an unknown code: %v", err)
	}
	told := e.told(events.PaymentCreated)
	want := events.Payment{PaymentID: p.ID, Kind: KindRenew, Provider: Stars, Amount: p.Amount, Currency: p.Currency, TariffID: e.sale.ID, TariffName: e.sale.Name,
		TermDays: 30, Offer: "t_" + strconv.FormatInt(e.sale.ID, 10) + "_30", ExpiresAt: e.now.Add(pendingTTL).Unix()}
	if len(told) != 1 || told[0].Payment != want || told[0].UserID != u.ID || told[0].TgID != 555 {
		t.Fatalf("told %+v, want %+v", told, want)
	}
}

// Why an invoice failed is told in one word of three, once; the call is undone, and neither the
// provider's words nor how to pay leave the panel.
func TestFailedInvoiceIsTold(t *testing.T) {
	for _, c := range []struct {
		name, provider, reason string
		answer                 http.HandlerFunc
	}{
		{"refused by the provider", "addon:fake", events.FailedDeclined, reply(422, `{"code":"bad_credentials","message":"no such shop"}`)},
		{"the provider is down", "addon:fake", events.FailedError, reply(502, `{"code":"provider_unavailable","message":"try later"}`)},
		{"too little on the balance", Balance, events.FailedDeclined, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, a, _ := stubEnv(t)
			cfg := e.s.Config(context.Background())
			cfg.Balance = BalanceConfig{Enabled: true, Currency: "RUB", Rate: 1, Details: "Card 0000"}
			must(t, settings.Set(context.Background(), e.s.d.Settings, KeyConfig, cfg))
			a.answer("/v1/invoices", c.answer)
			ctx, ledger := reckoned()
			if _, err := e.s.Invoice(ctx, InvoiceRequest{TgID: 555, TariffID: e.sale.ID, Provider: c.provider}); err == nil {
				t.Fatal("the invoice opened")
			}
			p := e.lastPayment()
			told := e.told(events.PaymentFailed)
			if len(told) != 1 || told[0].Reason != c.reason || told[0].PaymentID != p.ID || told[0].TgID != 555 || !ledger.Undone() {
				t.Fatalf("told %+v, undone %v", told, ledger.Undone())
			}
			e.quiet(p, "bad_credentials", "no such shop", "provider_unavailable", "try later")
			e.s.failPayment(ctx, p.ID, errors.New("again"))
			if n := len(e.told(events.PaymentFailed)); n != 1 {
				t.Fatalf("a payment failed already is told %d times", n)
			}
		})
	}
}

// quiet fails the test when an event of the feed holds what is p's secret, or one of words.
func (e *env) quiet(p db.Payment, words ...string) {
	e.t.Helper()
	for _, ev := range e.events() {
		for _, secret := range append(words, p.Payload, p.PayUrl, p.ExternalID.String) {
			if secret != "" && strings.Contains(ev.Data, secret) {
				e.t.Errorf("%s tells %q: %s", ev.Type, secret, ev.Data)
			}
		}
	}
}

// An invoice canceled at the provider is told canceled once, whatever asks about it again.
func TestCanceledInvoiceIsToldOnce(t *testing.T) {
	e, a, _ := stubEnv(t)
	p := e.invoice(555, 0, "addon:fake")
	a.set(p.ExternalID.String, func(s *addons.Status) { s.Status = "canceled" })
	for range 3 {
		must(t, e.s.checkAddon(context.Background(), p.Provider, p.ExternalID.String))
	}
	told := e.told(events.PaymentFailed)
	if len(told) != 1 || told[0].Reason != events.FailedCanceled || told[0].PaymentID != p.ID {
		t.Fatalf("told %+v", told)
	}
	e.quiet(p)
}

// Ten passes over invoices nobody paid tell of each once, in more than one batch; money that
// comes later is told paid, and an invoice paid in time never expires.
func TestExpiredInvoicesAreToldOnce(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	late, inTime := e.invoice(555, 0, Stars), e.invoice(556, 0, Stars)
	must(t, e.s.StarsPaid(ctx, 556, inTime.Payload, "ch-in-time", inTime.Currency, inTime.Amount))
	_, err := e.st.DB.ExecContext(ctx, `INSERT INTO payments (provider, payload, tg_id, kind, tariff_id, tariff_name, amount, currency, status, pay_url, created_at)
		SELECT 'stars', 'old ' || n, 900, 'new', $3::BIGINT, 'Month', 1, 'XTR', 'pending', 'https://t.me/$x', $1::BIGINT FROM generate_series(1, $2::INT) n`, e.now.Unix(), expireBatch, e.sale.ID)
	must(t, err)
	e.now = e.now.Add(pendingTTL + time.Minute)
	for range 10 {
		e.s.Reconcile(ctx)
	}
	told := e.told(events.PaymentExpired)
	ids := map[int64]bool{}
	for _, x := range told {
		ids[x.PaymentID] = true
	}
	if len(told) != expireBatch+1 || len(ids) != len(told) || !ids[late.ID] || ids[inTime.ID] {
		t.Fatalf("%d events of %d invoices", len(told), len(ids))
	}
	must(t, e.s.StarsPaid(ctx, 555, late.Payload, "ch-late", late.Currency, late.Amount))
	if paid := e.told(events.PaymentPaid); len(paid) != 2 || paid[1].PaymentID != late.ID {
		t.Fatalf("paid after it expired: %+v", paid)
	}
	e.quiet(late)
}

// An invoice paid at the moment it expires is told paid once, and expired at most once, before
// that: never of an invoice already paid.
func TestInvoicePaidAsItExpires(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	const buyers = 6
	open := make([]db.Payment, buyers)
	for i := range open {
		open[i] = e.invoice(int64(1000+i), 0, Stars)
	}
	e.now = e.now.Add(pendingTTL + time.Minute)
	var wg sync.WaitGroup
	for _, p := range open {
		wg.Go(func() {
			if err := e.s.StarsPaid(ctx, p.TgID, p.Payload, "ch-"+p.Payload, p.Currency, p.Amount); err != nil {
				t.Errorf("payment %d: %v", p.ID, err)
			}
		})
		wg.Go(func() {
			if err := e.s.expireInvoices(ctx, e.now); err != nil {
				t.Errorf("expire: %v", err)
			}
		})
	}
	wg.Wait()
	order := map[int64][]string{}
	for _, ev := range e.events() {
		if ev.Type == events.PaymentPaid || ev.Type == events.PaymentExpired {
			var p events.Payment
			must(t, json.Unmarshal([]byte(ev.Data), &p))
			order[p.PaymentID] = append(order[p.PaymentID], ev.Type)
		}
	}
	for _, p := range open {
		got := order[p.ID]
		if !slices.Equal(got, []string{events.PaymentPaid}) && !slices.Equal(got, []string{events.PaymentExpired, events.PaymentPaid}) {
			t.Errorf("payment %d (%s) is told %v", p.ID, e.payment(p.ID).Status, got)
		}
	}
}

// An order of the website is told made once, failed once however often it is tried again, and
// expired only when it was still open.
func TestWebOrderEvents(t *testing.T) {
	e, a, _ := stubEnv(t)
	ctx := context.Background()
	cfg := e.s.Config(ctx)
	cfg.Website = true
	must(t, settings.Set(ctx, e.s.d.Settings, KeyConfig, cfg))
	e.s.d.CheckoutBase = func(context.Context) string { return "https://edge.example/sub/" }
	order := func(digit string) WebOrder {
		return WebOrder{Key: strings.Repeat(digit, 64), Email: "buyer@example.com", TariffID: e.sale.ID, Provider: "addon:fake"}
	}
	a.answer("/v1/invoices", reply(502, `{"code":"provider_unavailable","message":"try later"}`))
	for range 2 {
		if _, err := e.s.WebInvoice(ctx, order("1")); !errors.Is(err, ErrProviderOff) {
			t.Fatalf("the adapter is down: %v", err)
		}
	}
	failed := e.lastPayment()
	if _, err := e.s.WebInvoice(ctx, order("2")); !errors.Is(err, ErrProviderOff) {
		t.Fatalf("the adapter is down: %v", err)
	}
	retried := e.lastPayment()
	a.answer("/v1/invoices", nil)
	_, err := e.s.WebInvoice(ctx, order("2"))
	must(t, err)
	_, err = e.s.WebInvoice(ctx, order("3"))
	must(t, err)
	stopped := e.lastPayment()
	e.unopened(stopped.ID)
	e.now = e.now.Add(pendingTTL + time.Minute)
	for range 3 {
		e.s.Reconcile(ctx)
	}
	got := map[int64][]string{}
	for _, ev := range e.events() {
		var p events.Payment
		must(t, json.Unmarshal([]byte(ev.Data), &p))
		got[p.PaymentID] = append(got[p.PaymentID], ev.Type)
	}
	for _, c := range []struct {
		what string
		id   int64
		want []string
	}{
		{"failed twice", failed.ID, []string{events.PaymentCreated, events.PaymentFailed}},
		{"opened by a retry", retried.ID, []string{events.PaymentCreated, events.PaymentFailed, events.PaymentExpired}},
		{"never opened", stopped.ID, []string{events.PaymentCreated, events.PaymentExpired}},
	} {
		if !slices.Equal(got[c.id], c.want) || e.payment(c.id).Status != PaymentExpired {
			t.Errorf("an order %s is told %v and is %s, want %v", c.what, got[c.id], e.payment(c.id).Status, c.want)
		}
	}
	e.quiet(stopped, "buyer@example.com", "try later")
}

// An order whose provider took all the time of the request is failed all the same, and says why.
func TestWebOrderOfASilentProvider(t *testing.T) {
	e, _, _ := stubEnv(t)
	cfg := e.s.Config(t.Context())
	cfg.Website = true
	must(t, settings.Set(t.Context(), e.s.d.Settings, KeyConfig, cfg))
	e.s.d.CheckoutBase = func(context.Context) string { return "https://edge.example/sub/" }
	must(t, firstErr(e.s.WebInvoice(t.Context(), WebOrder{Key: strings.Repeat("1", 64), Email: "buyer@example.com", TariffID: e.sale.ID, Provider: "addon:fake"})))
	p := e.lastPayment()
	e.unopened(p.ID)
	const lease = 1_900_000_000
	e.exec("INSERT INTO web_invoice_leases (payment_id, lease_until) VALUES ($1, $2)", p.ID, lease)
	late, end := context.WithCancel(t.Context())
	end()
	must(t, firstErr(e.s.finishWebInvoice(late, p, db.FinishWebInvoiceParams{PaymentID: p.ID, LeaseUntil: lease, Status: PaymentFailed, Error: "addon_timeout"}, ErrProviderOff)))
	if got := e.payment(p.ID); got.Status != PaymentFailed || got.Error != "addon_timeout" {
		t.Errorf("the order is %s with %q", got.Status, got.Error)
	}
}

// A top-up is told as it goes to the admin, not as a draft, and does not take the place of the
// payment with its number.
func TestTopupIsToldWhenSent(t *testing.T) {
	e := balanceEnv(t)
	must(t, firstErr(e.s.Invoice(context.Background(), InvoiceRequest{TgID: 555, TariffID: e.sale.ID, Provider: Stars})))
	ctx, _ := reckoned()
	must(t, firstErr(e.s.StartTopup(ctx, 555, 2500)))
	if n := len(e.told(events.PaymentCreated)); n != 1 {
		t.Fatalf("a draft is told: %d events", n)
	}
	ctx, ledger := reckoned()
	sent, err := e.s.SubmitTopup(ctx, 555, AnyDraft, Picture{FileID: "photo-1"})
	must(t, err)
	told := e.told(events.PaymentCreated)
	if len(told) != 2 || told[1].Payment != (events.Payment{PaymentID: sent.ID, Kind: KindTopup, Provider: Balance, Amount: 2500, Currency: "USD"}) || told[1].TgID != 555 {
		t.Fatalf("told %+v", told)
	}
	if got := ledger.Created(); !slices.Equal(got, []action.Object{{Kind: "topup", ID: sent.ID}}) {
		t.Fatalf("made %+v", got)
	}
}

// The code of a payment is told redeemed as the payment applies, not as it is reserved.
func TestDiscountIsToldWithItsPayment(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	pc, err := e.st.Q.CreatePromoCode(ctx, db.CreatePromoCodeParams{Code: "SALE25", Type: "percent", Value: 25, Currency: "XTR", PerUserLimit: 1, TariffIds: "[]", Enabled: 1, CreatedAt: e.now.Unix()})
	must(t, err)
	e.s.d.Promo = promo.New(e.st, func() time.Time { return e.now })
	p, err := e.s.Invoice(ctx, InvoiceRequest{TgID: 555, TariffID: e.sale.ID, Provider: Stars, PromoCode: pc.Code})
	must(t, err)
	if made := e.told(events.PaymentCreated); len(made) != 1 || made[0].Amount != 113 || len(ofType(e.events(), events.PromoRedeemed)) != 0 {
		t.Fatalf("events of the reservation: %v", typesOf(e.events()))
	}
	must(t, e.s.StarsPaid(ctx, 555, p.Payload, "ch-discount", "XTR", 113))
	must(t, e.s.Apply(ctx, p.ID))
	told := ofType(e.events(), events.PromoRedeemed)
	if len(told) != 1 {
		t.Fatalf("events after the payment: %v", typesOf(e.events()))
	}
	var got events.Promo
	must(t, json.Unmarshal([]byte(told[0].Data), &got))
	if want := (events.Promo{PromoID: pc.ID, Code: "SALE25", DiscountPct: 25, Discount: 37, Currency: "XTR", PaymentID: p.ID}); got != want {
		t.Fatalf("told %+v, want %+v", got, want)
	}
	if told[0].TgID.Int64 != 555 || told[0].UserID.Int64 != e.payment(p.ID).UserID.Int64 {
		t.Fatalf("told of %+v", told[0])
	}
}
