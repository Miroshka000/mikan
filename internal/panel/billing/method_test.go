package billing

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/addons"
	"mikan/internal/panel/promo"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
)

const noBot = "cannot refund a Stars payment: Telegram bot is unavailable"

// bare: err is want with nothing around it. ErrProviderOff wrapped tells the buyer something else
// (Refusal), and the API reads the errors of a refund by what they are.
func bare(err, want error) bool { return errors.Is(err, want) && err.Error() == want.Error() }

// row is a payment as another version of the panel, or an attempt that broke off, left it.
func (e *env) row(provider, status, external string) db.Payment {
	e.t.Helper()
	ctx := context.Background()
	p, err := e.st.Q.CreatePayment(ctx, db.CreatePaymentParams{Provider: provider, Payload: secure.Token(32), TgID: 555, Kind: "new",
		TariffID: sql.NullInt64{Int64: e.sale.ID, Valid: true}, TariffName: e.sale.Name, Amount: 19900, Currency: "RUB", CreatedAt: e.now.Unix()})
	must(e.t, err)
	_, err = e.st.DB.ExecContext(ctx, "UPDATE payments SET status = $1, external_id = NULLIF($2, '') WHERE id = $3", status, external, p.ID)
	must(e.t, err)
	return e.payment(p.ID)
}

// paidThrough is an applied payment of account tg made through the adapter a.
func (e *env) paidThrough(a *stubAdapter, tg int64) db.Payment {
	e.t.Helper()
	p := e.invoice(tg, 0, "addon:"+a.id)
	a.set(p.ExternalID.String, func(s *addons.Status) { s.Status = "paid" })
	e.s.Reconcile(context.Background())
	got := e.payment(p.ID)
	if got.Status != PaymentApplied {
		e.t.Fatalf("a payment through %s: %+v", a.id, got)
	}
	return got
}

// failing is the store with the statement query failing with err.
func (e *env) failing(query string, err error) (undo func()) {
	e.t.Helper()
	was := e.s.d.Store
	faulty, ferr := storetest.WithFault(context.Background(), e.st, func(q string) error {
		if strings.HasPrefix(q, "-- name: "+query+" ") {
			return err
		}
		return nil
	})
	must(e.t, ferr)
	e.s.d.Store = faulty
	return func() { e.s.d.Store = was; faulty.Close() }
}

// A payment whose method is not there opens no invoice and fails with why.
func TestInvoiceOfAMethodNotThere(t *testing.T) {
	e, a, dir := stubEnv(t)
	const broken = "setting addon.fake: unexpected end of JSON input"
	for _, c := range []struct {
		name, provider string
		break_         func() (undo func())
		code, log      string
	}{
		{"not running", "addon:fake", func() func() { return stopAdapter(t, dir, "fake") }, "addon_unreachable", "addon_not_installed"},
		{"never installed", "addon:ghost", nil, "addon_unreachable", "addon_not_installed"},
		{"its settings are unreadable", "addon:fake", func() func() { return e.breakSettings("fake") }, broken, broken},
		{"no marketplace", "addon:fake", e.noMarketplace, "addon_off", "addon_off"},
		{"the bot is off", Stars, func() func() { e.s.SetTelegram(nil); return func() { e.s.SetTelegram(e.tg) } }, "provider_off", "provider_off"},
		{"built into the panel before 0.4.4", "yookassa", nil, "provider_off", "provider_off"},
		{"no name of an adapter", "addon:No Such", nil, "provider_off", "provider_off"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := t.Context()
			p := e.row(c.provider, PaymentPending, "")
			if c.break_ != nil {
				defer c.break_()()
			}
			e.logs.Reset()
			_, err := e.s.openPayment(ctx, p, "VPN", "30 days")
			if !errors.Is(err, ErrProviderOff) || err.Error() != "provider_off: "+c.code {
				t.Fatalf("the buyer's side: %v", err)
			}
			if got := e.payment(p.ID); got.Status != PaymentFailed || got.Error != c.code || got.ExternalID.Valid {
				t.Fatalf("the payment: %+v", got)
			}
			want := fmt.Sprintf(`level=WARN msg="billing: invoice" provider=%s payment=%d err=%s`, logValue(c.provider), p.ID, logValue(c.log))
			if got := e.logged(); !slices.Equal(got, []string{want}) {
				t.Fatalf("the log: %q, want %q", got, want)
			}
		})
	}
	if n := a.asked("/v1/invoices"); n != 0 {
		t.Fatalf("the adapter asked for %d invoices", n)
	}
}

// The admin's refund of a payment through an adapter: the adapter gives the money back under
// the payment's own key, then the panel takes back what it gave. Until the adapter did, nothing
// changes; after it, a failure of the panel's own says the money is gone.
func TestRefundThroughAnAdapter(t *testing.T) {
	e, a, dir := stubEnv(t)
	ctx := context.Background()
	p := e.paidThrough(a, 555)
	a.asked("/v1/refund")
	for _, c := range []struct {
		name   string
		answer http.HandlerFunc
		break_ func() (undo func())
		asked  int
		want   string // the error; a prefix of it, where the rest is the system's
	}{
		{name: "not running", break_: func() func() { return stopAdapter(t, dir, "fake") }, want: "addon_not_installed"},
		{name: "its settings are unreadable", break_: func() func() { return e.breakSettings("fake") }, want: "setting addon.fake: unexpected end of JSON input"},
		{name: "no marketplace", break_: e.noMarketplace, want: "not_refundable"},
		{name: "refused", answer: reply(409, `{"code":"already","message":"done before"}`), asked: 1, want: "adapter 409 already: done before"},
		{name: "its provider is down", answer: reply(502, `{"code":"provider_unavailable","message":"try later"}`), asked: 1, want: "adapter 502 provider_unavailable: try later"},
		{name: "no answer", answer: hangUp, asked: 1, want: "addon_unreachable: Post "},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := t.Context()
			a.answer("/v1/refund", c.answer)
			if c.break_ != nil {
				defer c.break_()()
			}
			e.logs.Reset()
			_, err := e.s.Refund(ctx, p.ID)
			if err == nil || !strings.HasPrefix(err.Error(), c.want) || errors.Is(err, ErrRefundNotApplied) || errors.Is(err, ErrNotRefunable) != (c.want == "not_refundable") {
				t.Fatalf("refund: %v, want %q", err, c.want)
			}
			if n := a.asked("/v1/refund"); n != c.asked {
				t.Fatalf("asked %d times, want %d", n, c.asked)
			}
			if got := e.payment(p.ID); got != p || len(e.logged()) != 0 {
				t.Fatalf("the payment: %+v", got)
			}
		})
	}
	var body map[string]any
	a.answer("/v1/refund", func(w http.ResponseWriter, r *http.Request) {
		body = nil
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
	})
	down := errors.New("disk full")
	undo := e.failing("MarkPaymentRefunded", down)
	if _, err := e.s.Refund(ctx, p.ID); !errors.Is(err, ErrRefundNotApplied) || !errors.Is(err, down) {
		t.Fatalf("given back but not taken back: %v", err)
	}
	undo()
	rv, err := e.s.Refund(ctx, p.ID)
	if err != nil || rv.Action != "disabled" || e.payment(p.ID).Status != PaymentRefunded {
		t.Fatalf("refund: %+v %v %s", rv, err, e.payment(p.ID).Status)
	}
	want := map[string]any{"settings": map[string]any{"shop_id": "12", "secret_key": adapterSecret}, "external_id": p.ExternalID.String,
		"amount": 19900.0, "idempotency_key": "mikan-refund-" + strconv.FormatInt(p.ID, 10)}
	if n := a.asked("/v1/refund"); n != 2 || !reflect.DeepEqual(body, want) {
		t.Fatalf("asked %d times, last for %v, want %v", n, body, want)
	}
	if _, err := e.s.Refund(ctx, p.ID); !errors.Is(err, ErrNotRefunable) || a.asked("/v1/refund") != 0 {
		t.Fatalf("refunded twice: %v", err)
	}
}

// A payment the panel cannot give back is ErrNotRefunable, with nobody asked: the admin
// refunds it in the provider's dashboard and marks it.
func TestRefundOfWhatCannotGoBack(t *testing.T) {
	e, _, dir := adapterEnv(t, "fake")
	ctx := context.Background()
	a := newStub("fake")
	a.noRefund = true
	runStubs(t, dir, a)
	e.switchOn("fake")
	through := e.paidThrough(a, 555)
	for _, c := range []struct {
		name string
		p    db.Payment
	}{
		{"an adapter without refunds", through},
		{"built into the panel before 0.4.4", e.row("yookassa", PaymentApplied, "yk-1")},
		{"no name of an adapter", e.row("addon:No Such", PaymentPaid, "x-1")},
		{"no id at the provider", e.row(Stars, PaymentApplied, "")},
		{"not paid", e.row(Stars, PaymentPending, "ch-1")},
	} {
		if _, err := e.s.Refund(ctx, c.p.ID); !bare(err, ErrNotRefunable) {
			t.Errorf("%s: %v", c.name, err)
		}
		if got := e.payment(c.p.ID); got != c.p {
			t.Errorf("%s: the payment %+v", c.name, got)
		}
	}
	if n := a.asked("/v1/refund"); n != 0 || len(e.tg.refunds) != 0 {
		t.Fatalf("the adapter asked %d times, Telegram for %v", n, e.tg.refunds)
	}
	must(t, e.s.RefundedByHand(ctx, through.ID))
	if got := e.payment(through.ID); got.Status != PaymentRefunded {
		t.Fatalf("refunded in the dashboard: %+v", got)
	}
	// Stars go back through the bot: with it off the method is off, and nothing changes.
	stars := e.row(Stars, PaymentApplied, "ch-2")
	e.s.SetTelegram(nil)
	if _, err := e.s.Refund(ctx, stars.ID); !bare(err, ErrProviderOff) {
		t.Fatalf("Stars with the bot off: %v", err)
	}
	if got := e.payment(stars.ID); got != stars {
		t.Fatalf("Stars with the bot off: %+v", got)
	}
}

// The balance gets its money back on the transaction of the refund: one that fails left the
// money where it was, and does not say it is gone.
func TestRefundOnTheBalanceThatFailed(t *testing.T) {
	e := balanceEnv(t)
	ctx := context.Background()
	must(t, firstErr(e.s.AdjustBalance(ctx, 555, 500, 1, "gift")))
	p, err := e.s.Invoice(ctx, InvoiceRequest{TgID: 555, TariffID: e.sale.ID, Provider: Balance})
	must(t, err)
	down := errors.New("disk full")
	undo := e.failing("CreditBalance", down)
	if _, err := e.s.Refund(ctx, p.ID); !errors.Is(err, down) || errors.Is(err, ErrRefundNotApplied) {
		t.Fatalf("a refund that failed: %v", err)
	}
	undo()
	if n, _ := e.s.BalanceOf(ctx, 555); n != 290 || e.payment(p.ID).Status != PaymentApplied {
		t.Fatalf("after it: %d on the balance, the payment %s", n, e.payment(p.ID).Status)
	}
	if _, err := e.s.Refund(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if n, _ := e.s.BalanceOf(ctx, 555); n != 500 {
		t.Fatalf("after the refund: %d on the balance", n)
	}
}

// Money that goes back by itself (a late promo payment, a trial that may not be given) goes
// through the payment's own method, for the invoice's amount.
func TestRefundCharge(t *testing.T) {
	e, a, dir := stubEnv(t)
	ctx := context.Background()
	refund := func(provider string) string {
		if err := e.s.refundCharge(ctx, db.Payment{ID: 7, Provider: provider, TgID: 555, Amount: 19900, Currency: "RUB"}, "ext-7", "key-7"); err != nil {
			return err.Error()
		}
		return ""
	}
	check := func(why, got, want string) {
		t.Helper()
		if got != want {
			t.Errorf("%s: %q, want %q", why, got, want)
		}
	}
	check("Stars", refund(Stars), "")
	check("the balance", refund(Balance), "")
	check("the adapter", refund("addon:fake"), "")
	if !slices.Equal(e.tg.refunds, []string{"ext-7"}) || !slices.Equal(a.refunds, []string{"ext-7"}) || !slices.Equal(a.refundCalls, []string{"key-7"}) {
		t.Fatalf("Telegram gave back %v, the adapter %v under %v", e.tg.refunds, a.refunds, a.refundCalls)
	}
	check("built into the panel before 0.4.4", refund("cryptobot"), "cannot refund a payment from this provider")
	undo := e.noMarketplace()
	check("no marketplace", refund("addon:fake"), "addon_off")
	undo()
	defer stopAdapter(t, dir, "fake")()
	check("not running", refund("addon:fake"), "addon_not_installed")
	e.s.SetTelegram(nil)
	check("Stars with the bot off", refund(Stars), noBot)
}

// A late promo payment in Stars while the bot is off waits with its mark, and the pass that
// tries it again says what is in the way.
func TestLatePromoRefundWithTheBotOff(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	pc, err := e.st.Q.CreatePromoCode(ctx, db.CreatePromoCodeParams{Code: "LATE", Type: "percent", Value: 10,
		Currency: "XTR", PerUserLimit: 1, DiscountTtl: 30, TariffIds: "[]", Enabled: 1, CreatedAt: e.now.Unix()})
	must(t, err)
	e.s.d.Promo = promo.New(e.st, func() time.Time { return e.now })
	p, err := e.s.Invoice(ctx, InvoiceRequest{TgID: 555, TariffID: e.sale.ID, Provider: Stars, PromoCode: pc.Code})
	must(t, err)
	e.now = e.now.Add(31 * time.Second)
	e.s.SetTelegram(nil)
	if err := e.s.StarsPaid(ctx, 555, p.Payload, "ch-late", p.Currency, p.Amount); err == nil || !strings.HasSuffix(err.Error(), noBot) {
		t.Fatalf("a late payment with the bot off: %v", err)
	}
	if got := e.payment(p.ID); got.Status != PaymentPending || got.Error != "promo_late_refund_failed" {
		t.Fatalf("the payment: %+v", got)
	}
	e.logs.Reset()
	e.s.Reconcile(ctx)
	want := fmt.Sprintf(`level=ERROR msg="billing: retry late promo refund" payment=%d err=%q`, p.ID, noBot)
	if got := e.logged(); !slices.Equal(got, []string{want}) {
		t.Fatalf("the log: %q, want %q", got, want)
	}
	e.s.SetTelegram(e.tg)
	e.s.Reconcile(ctx)
	if got := e.payment(p.ID); got.Status != PaymentRefunded || !slices.Equal(e.tg.refunds, []string{"ch-late"}) {
		t.Fatalf("with the bot back: %+v %v", got, e.tg.refunds)
	}
}

// A paid trial that may not be given, when its method cannot give the money back now: one that
// was asked and failed is marked so, one that did not say what it can do waits, and one that
// never gives money back is left to the admin. The last does not need the adapter's settings.
func TestTrialRefundItsMethodDoesNotMake(t *testing.T) {
	e, _, dir := adapterEnv(t, "fake")
	a, without := newStub("fake"), newStub("without")
	without.noRefund = true
	runStubs(t, dir, a, without)
	e.switchOn("fake")
	e.switchOn("without")
	e.priceTrial()
	const broken = "setting addon.fake: unexpected end of JSON input"
	asked := func(p db.Payment, err string) []string {
		return []string{
			fmt.Sprintf(`level=ERROR msg="billing: refund of a trial that cannot be given" payment=%d provider=%s err=%s`, p.ID, p.Provider, logValue(err)),
			fmt.Sprintf(`level=ERROR msg="billing: refund of a trial" payment=%d err=%s`, p.ID, logValue(err)),
		}
	}
	waits := func(p db.Payment, err string) []string {
		return []string{fmt.Sprintf(`level=ERROR msg="billing: refund of a trial" payment=%d err=%s`, p.ID, logValue(err))}
	}
	byHand := func(p db.Payment, _ string) []string {
		return []string{fmt.Sprintf(`level=WARN msg="billing: a paid trial the account may not take waits for a refund by hand" payment=%d provider=%s tg=%d`, p.ID, p.Provider, p.TgID)}
	}
	for i, c := range []struct {
		name, provider string
		answer         http.HandlerFunc
		break_         func() (undo func())
		code, err      string
		log            func(p db.Payment, err string) []string
	}{
		{"Stars with the bot off", Stars, nil, func() func() { e.s.SetTelegram(nil); return func() { e.s.SetTelegram(e.tg) } }, "trial_refund_failed", noBot, asked},
		{"refused", "addon:fake", reply(409, `{"code":"closed","message":"too late"}`), nil, "trial_refund_failed", "adapter 409 closed: too late", asked},
		{"the settings are unreadable", "addon:fake", nil, func() func() { return e.breakSettings("fake") }, "trial_refund_failed", broken, asked},
		{"not running", "addon:fake", nil, func() func() { return stopAdapter(t, dir, "fake") }, "addon_unreachable", "addon_not_installed", waits},
		{"no refunds, the settings are unreadable", "addon:without", nil, func() func() { return e.breakSettings("without") }, TrialRefundByHand, "", byHand},
		{"no marketplace", "addon:fake", nil, e.noMarketplace, TrialRefundByHand, "", byHand},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := t.Context()
			tg := int64(900 + i)
			p, err := e.s.TrialInvoice(ctx, tg, c.provider)
			must(t, err)
			_, err = e.st.Q.TakeTrial(ctx, db.TakeTrialParams{TgID: tg, CreatedAt: e.now.Unix()})
			must(t, err)
			_, err = e.st.Q.MarkPaymentPaid(ctx, db.MarkPaymentPaidParams{ExternalID: sql.NullString{String: "ch-" + strconv.Itoa(i), Valid: true},
				PaidAt: sql.NullInt64{Int64: e.now.Unix(), Valid: true}, ID: p.ID})
			must(t, err)
			a.answer("/v1/refund", c.answer)
			if c.break_ != nil {
				defer c.break_()()
			}
			e.logs.Reset()
			err = e.s.Apply(ctx, p.ID)
			if c.err == "" && err != nil || c.err != "" && (err == nil || err.Error() != c.err) {
				t.Fatalf("applied: %v, want %q", err, c.err)
			}
			if got := e.payment(p.ID); got.Status != PaymentPaid || got.Error != c.code {
				t.Fatalf("the payment: %+v", got)
			}
			if got, want := e.logged(), c.log(p, c.err); !slices.Equal(got, want) {
				t.Fatalf("the log: %q, want %q", got, want)
			}
		})
	}
	if e.users() != 0 {
		t.Fatal("a trial that may not be given made a subscription")
	}
}

// A promo code goes with a method that gives money back: a payment may come after the discount
// ran out. The method is asked before anything is opened, and one that did not say is not a
// refusal of the code.
func TestPromoCodeAsksWhatTheMethodCanDo(t *testing.T) {
	e, a, dir := stubEnv(t)
	ctx := context.Background()
	pc, err := e.st.Q.CreatePromoCode(ctx, db.CreatePromoCodeParams{Code: "SALE", Type: "percent", Value: 10,
		PerUserLimit: 1, TariffIds: "[]", Enabled: 1, CreatedAt: e.now.Unix()})
	must(t, err)
	e.s.d.Promo = promo.New(e.st, func() time.Time { return e.now })
	unsupported, off := promo.ErrRefundUnsupported.Error(), ErrProviderOff.Error()
	for _, c := range []struct {
		name, provider string
		break_         func() (undo func())
		want           string
	}{
		{"no such method", "paypal", nil, unsupported},
		{"built into the panel before 0.4.4", "yookassa", nil, unsupported},
		{"no marketplace", "addon:fake", e.noMarketplace, unsupported},
		{"not running", "addon:fake", func() func() { return stopAdapter(t, dir, "fake") }, "addon_not_installed"},
		{"another build that does not describe itself", "addon:fake", func() func() {
			a.answer("/v1/info", reply(503, `{"code":"starting","message":"wait"}`))
			undo := changeState(t, dir, func(st addons.State) {
				next := st.Adapters["fake"]
				next.Digest = "sha256:2"
				st.Adapters["fake"] = next
			})
			return func() { undo(); a.answer("/v1/info", nil) }
		}, "adapter 503 starting: wait"},
		// Past the promo check, but not on offer.
		{"its settings are unreadable", "addon:fake", func() func() { return e.breakSettings("fake") }, off},
		{"the balance is off", Balance, nil, off},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.break_ != nil {
				defer c.break_()()
			}
			_, err := e.s.Invoice(ctx, InvoiceRequest{TgID: 555, TariffID: e.sale.ID, Provider: c.provider, PromoCode: pc.Code})
			if err == nil || err.Error() != c.want || errors.Is(err, promo.ErrRefundUnsupported) != (c.want == unsupported) {
				t.Fatalf("%v, want %q", err, c.want)
			}
		})
	}
	var n int
	must(t, e.st.DB.QueryRowContext(ctx, "SELECT count(*) FROM payments").Scan(&n))
	if n != 0 {
		t.Fatalf("%d payments made", n)
	}
	p, err := e.s.Invoice(ctx, InvoiceRequest{TgID: 555, TariffID: e.sale.ID, Provider: "addon:fake", PromoCode: pc.Code})
	if err != nil || p.Amount != 17910 {
		t.Fatalf("with the code: %+v %v", p, err)
	}
}
