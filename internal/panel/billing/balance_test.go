package billing

import (
	"context"
	"errors"
	"testing"
	"time"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/promo"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
)

// balanceEnv: the balance on in dollars at 95 ₽ for 1 $, top-ups from 1 $ to 100 $.
func balanceEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	ctx := context.Background()
	c := e.s.Config(ctx)
	c.Balance = BalanceConfig{Enabled: true, Currency: "USD", Rate: 95, Details: "Card 0000", Min: 100, Max: 10000}
	must(t, settings.Set(ctx, settings.New(e.st.Q), KeyConfig, c))
	return e
}

// A top-up goes on the balance once the admin approves it, and only once; a rejected one
// gives nothing. The account is told either way.
func TestTopup(t *testing.T) {
	e := balanceEnv(t)
	ctx := context.Background()
	var told []db.Topup
	e.s.d.TopupWaiting = func(_ context.Context, t db.Topup) { told = append(told, t) }
	if _, err := e.s.StartTopup(ctx, 555, 50); !errors.Is(err, ErrTopupAmount) {
		t.Fatalf("under the minimum: %v", err)
	}
	if _, err := e.s.SubmitTopup(ctx, 555, AnyDraft, Picture{FileID: "photo-1"}); !errors.Is(err, ErrTopupNone) {
		t.Fatalf("a screenshot without a top-up: %v", err)
	}
	must(t, firstErr(e.s.StartTopup(ctx, 555, 0)))
	if _, err := e.s.SubmitTopup(ctx, 555, AnyDraft, Picture{FileID: "photo-1"}); !errors.Is(err, ErrTopupNone) {
		t.Fatalf("a screenshot before the amount: %v", err)
	}
	if _, err := e.s.SetTopupAmount(ctx, 555, AnyDraft, 20000); !errors.Is(err, ErrTopupAmount) {
		t.Fatalf("over the maximum: %v", err)
	}
	must(t, firstErr(e.s.SetTopupAmount(ctx, 555, AnyDraft, 2500)))
	sent, err := e.s.SubmitTopup(ctx, 555, AnyDraft, Picture{FileID: "photo-1"})
	if err != nil || sent.Status != TopupPending || len(told) != 1 || told[0].Amount != 2500 {
		t.Fatalf("submitted: %+v %v, told %+v", sent, err, told)
	}
	if _, ok := e.s.TopupDraft(ctx, 555); ok {
		t.Fatal("still a draft")
	}
	got, balance, err := e.s.DecideTopup(ctx, sent.ID, true, 1, "")
	if err != nil || got.Status != TopupApproved || balance != 2500 {
		t.Fatalf("approve: %+v %d %v", got, balance, err)
	}
	if _, _, err := e.s.DecideTopup(ctx, sent.ID, true, 1, ""); !errors.Is(err, ErrTopupGone) {
		t.Fatalf("approved twice: %v", err)
	}
	if n, _ := e.s.BalanceOf(ctx, 555); n != 2500 {
		t.Fatalf("balance: %d", n)
	}
	must(t, firstErr(e.s.StartTopup(ctx, 555, 1000)))
	second, err := e.s.SubmitTopup(ctx, 555, AnyDraft, Picture{FileID: "photo-2"})
	must(t, err)
	if _, balance, err := e.s.DecideTopup(ctx, second.ID, false, 1, "no transfer"); err != nil || balance != 2500 {
		t.Fatalf("reject: %d %v", balance, err)
	}
	evs, _ := e.st.Q.ListAddonEvents(ctx, db.ListAddonEventsParams{Lim: 100})
	var topups int
	for _, ev := range evs {
		if ev.Type == "balance.topup" && ev.TgID.Int64 == 555 {
			topups++
		}
	}
	if topups != 2 {
		t.Fatalf("the account is told of each decision: %d", topups)
	}
}

// What an addon does to a draft is one transaction the companion of its call goes with
// (store.Companion): a companion that refuses leaves the draft as it was, and a call that finds
// no draft is refused with nothing for the companion to keep.
func TestTopupDraftChangesWithItsCompanion(t *testing.T) {
	e := balanceEnv(t)
	for i, c := range []struct {
		name   string
		change func(ctx context.Context, tgID int64) error
		left   bool // the draft is there after it
	}{
		{"its amount", func(ctx context.Context, tgID int64) error {
			return firstErr(e.s.SetTopupAmount(ctx, tgID, AnyDraft, 2500))
		}, true},
		{"cancelled", func(ctx context.Context, tgID int64) error { return e.s.CancelTopup(ctx, tgID, AnyDraft) }, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx, tgID := context.Background(), int64(700+i)
			none := &storetest.Companion{}
			if err := c.change(store.WithCompanion(ctx, none), tgID); !errors.Is(err, ErrTopupNone) || none.Commits != 0 {
				t.Errorf("without a draft: %v, the companion was told of %d commits", err, none.Commits)
			}
			before, err := e.s.StartTopup(ctx, tgID, 0)
			must(t, err)
			refused := errors.New("refused")
			refusing := &storetest.Companion{OnCommit: func(context.Context, *db.Queries) error { return refused }}
			if err := c.change(store.WithCompanion(ctx, refusing), tgID); !errors.Is(err, refused) {
				t.Errorf("refused by the companion: %v", err)
			}
			if after, ok := e.s.TopupDraft(ctx, tgID); !ok || after != before {
				t.Errorf("refused by the companion, the draft is %+v, was %+v", after, before)
			}
			done := &storetest.Companion{}
			if err := c.change(store.WithCompanion(ctx, done), tgID); err != nil || done.Commits != 1 {
				t.Errorf("%v, the companion was told of %d commits, want 1", err, done.Commits)
			}
			if _, ok := e.s.TopupDraft(ctx, tgID); ok != c.left {
				t.Errorf("a draft after it: %v, want %v", ok, c.left)
			}
		})
	}
}

// A top-up is decided against the balance's settings as the decision's transaction reads
// them: settings that cannot be read fail it with that reason, not as a currency the
// balances are no longer kept in, and the top-up waits for the admin. A currency changed
// since the top-up was asked refuses its approval.
func TestTopupDecisionReadsTheSettingsItDecidesBy(t *testing.T) {
	e := balanceEnv(t)
	ctx := context.Background()
	must(t, firstErr(e.s.StartTopup(ctx, 555, 2500)))
	sent, err := e.s.SubmitTopup(ctx, 555, AnyDraft, Picture{FileID: "photo-1"})
	must(t, err)
	c := e.s.Config(ctx)
	must(t, e.st.Q.SetSetting(ctx, db.SetSettingParams{Key: KeyConfig, Value: "{"}))
	if _, _, err := e.s.DecideTopup(ctx, sent.ID, true, 1, ""); err == nil || errors.Is(err, ErrTopupCurrency) {
		t.Fatalf("unreadable settings: %v", err)
	}
	if got, err := e.st.Q.GetTopup(ctx, sent.ID); err != nil || got.Status != TopupPending {
		t.Fatalf("after a failed decision: %+v %v", got, err)
	}
	c.Balance.Currency = "EUR"
	must(t, settings.Set(ctx, settings.New(e.st.Q), KeyConfig, c))
	if _, _, err := e.s.DecideTopup(ctx, sent.ID, true, 1, ""); !errors.Is(err, ErrTopupCurrency) {
		t.Fatalf("another currency now: %v", err)
	}
	if n, _ := e.s.BalanceOf(ctx, 555); n != 0 {
		t.Fatalf("credited: %d", n)
	}
}

// The balance pays a tariff at its ruble price in its own currency, at once; without
// enough the payment fails and nothing is taken. A refund puts the money back.
func TestPayFromBalance(t *testing.T) {
	e := balanceEnv(t)
	ctx := context.Background()
	u, err := e.s.d.Users.Create(ctx, domain.CreateInput{Name: "mine", TariffID: e.sale.ID})
	must(t, err)
	must(t, e.st.Q.LinkTg(ctx, db.LinkTgParams{UserID: u.ID, TgID: 555, CreatedAt: 1}))
	// 199 ₽ at 95 ₽ for 1 $ is 2.10 $ (rounded up).
	if _, err := e.s.Invoice(ctx, InvoiceRequest{TgID: 555, UserID: u.ID, TariffID: e.sale.ID, Provider: Balance}); !errors.Is(err, ErrBalanceLow) {
		t.Fatalf("an empty balance: %v", err)
	}
	if _, err := e.s.AdjustBalance(ctx, 555, 500, 1, "gift"); err != nil {
		t.Fatal(err)
	}
	p, err := e.s.Invoice(ctx, InvoiceRequest{TgID: 555, UserID: u.ID, TariffID: e.sale.ID, Provider: Balance})
	if err != nil || p.Status != PaymentApplied || p.Amount != 210 || p.Currency != "USD" {
		t.Fatalf("paid: %+v %v", p, err)
	}
	if n, _ := e.s.BalanceOf(ctx, 555); n != 290 {
		t.Fatalf("left: %d", n)
	}
	if _, err := e.s.Refund(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.Refund(ctx, p.ID); !errors.Is(err, ErrNotRefunable) {
		t.Fatalf("refunded twice: %v", err)
	}
	if n, _ := e.s.BalanceOf(ctx, 555); n != 500 {
		t.Fatalf("after the refund: %d", n)
	}
	if _, err := e.s.AdjustBalance(ctx, 555, -600, 1, "too much"); !errors.Is(err, ErrBalanceLow) {
		t.Fatalf("below zero: %v", err)
	}
	ops, _ := e.s.BalanceHistory(ctx, 555, 10)
	if len(ops) != 3 || ops[0].Kind != OpRefund || ops[1].Kind != OpSpend || ops[2].Kind != OpAdjust {
		t.Fatalf("history: %+v", ops)
	}
}

// A balance payment that comes after its discount ran out buys nothing: its money goes back
// on the balance, once, however many passes meet the payment again.
func TestLatePromoPaymentGoesBackOnTheBalance(t *testing.T) {
	e := balanceEnv(t)
	ctx := context.Background()
	pc, err := e.st.Q.CreatePromoCode(ctx, db.CreatePromoCodeParams{Code: "LATE", Type: "percent", Value: 10,
		PerUserLimit: 1, DiscountTtl: 30, TariffIds: "[]", Enabled: 1, CreatedAt: e.now.Unix()})
	must(t, err)
	e.s.d.Promo = promo.New(e.st, func() time.Time { return e.now })
	must(t, firstErr(e.s.AdjustBalance(ctx, 555, 500, 1, "gift")))
	// The discount is reserved at e.now; the balance is charged after the reservation ran out.
	reserved := e.now
	e.s.d.Now = func() time.Time { return reserved.Add(31 * time.Second) }
	p, err := e.s.Invoice(ctx, InvoiceRequest{TgID: 555, TariffID: e.sale.ID, Provider: Balance, PromoCode: pc.Code})
	must(t, err)
	if p.Status != PaymentPaid || p.Amount != 189 {
		t.Fatalf("charged late: %+v", p)
	}
	if n, _ := e.s.BalanceOf(ctx, 555); n != 311 {
		t.Fatalf("charged: %d", n)
	}
	e.s.Reconcile(ctx)
	if got := e.payment(p.ID); got.Status != PaymentRefunded {
		t.Fatalf("late payment: %q %q", got.Status, got.Error)
	}
	if n, _ := e.s.BalanceOf(ctx, 555); n != 500 {
		t.Fatalf("after the late refund: %d", n)
	}
	e.s.Reconcile(ctx)
	if handled, err := e.s.refundLatePromoPayment(ctx, p.ID, p.ExternalID.String); err != nil || !handled {
		t.Fatalf("met again: %v %v", handled, err)
	}
	if n, _ := e.s.BalanceOf(ctx, 555); n != 500 {
		t.Fatalf("given back twice: %d", n)
	}
	ops, err := e.s.BalanceHistory(ctx, 555, 10)
	must(t, err)
	if len(ops) != 3 || ops[0].Kind != OpRefund || ops[0].Amount != 189 || ops[1].Kind != OpSpend {
		t.Fatalf("history: %+v", ops)
	}
	if e.users() != 0 {
		t.Fatal("a late payment made a subscription")
	}
	// The code's use comes back with the money, on the same transaction.
	r, err := e.s.d.Promo.GetPaymentRedemption(ctx, p.ID)
	must(t, err)
	code, err := e.st.Q.GetPromoCode(ctx, pc.ID)
	must(t, err)
	if r.Status != promo.RedemptionReleased || code.UsedCount != 0 {
		t.Fatalf("the code after the refund: %q, %d uses", r.Status, code.UsedCount)
	}
}

func TestFromRub(t *testing.T) {
	for _, c := range []struct {
		cfg  BalanceConfig
		rub  int64
		want int64
	}{
		{BalanceConfig{Currency: "RUB", Rate: 7}, 19900, 19900},
		{BalanceConfig{Currency: "USD", Rate: 95}, 19900, 210},
		{BalanceConfig{Currency: "BYN", Rate: 30}, 9000, 300},
	} {
		if got := c.cfg.FromRub(c.rub); got != c.want {
			t.Errorf("%+v FromRub(%d) = %d, want %d", c.cfg, c.rub, got, c.want)
		}
	}
}

func firstErr[T any](_ T, err error) error { return err }
