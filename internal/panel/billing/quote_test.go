package billing

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

// newcomer is an account without a subscription, who may still take the trial.
const newcomer = 556

// orderEnv is a shop of everything there is to order, with a balance in dollars: 555 has a subscription
// with a device bought on top of its tariff, and both accounts have 50 $.
func orderEnv(t *testing.T) (*env, map[string]Order) {
	t.Helper()
	e, u, pack := packageEnv(t)
	ctx := context.Background()
	must(t, e.st.Q.SetTariffExtraDevices(ctx, db.SetTariffExtraDevicesParams{DevicePriceStars: sql.NullInt64{Int64: 40, Valid: true},
		DevicePriceRub: sql.NullInt64{Int64: 4900, Valid: true}, DeviceExtraMax: 3, ID: e.sale.ID}))
	must(t, firstErr(e.st.Q.AddUserExtraDevice(ctx, db.AddUserExtraDeviceParams{UpdatedAt: 1, ID: u.ID})))
	c := e.s.Config(ctx)
	c.Enabled, c.Stars, c.AllowNew, c.ExtraDevicesKeep = true, true, true, true
	c.TrialTariffID, c.TrialStars, c.TrialRub = e.sale.ID, 5, 1000
	c.Balance = BalanceConfig{Enabled: true, Currency: "USD", Rate: 95, Details: "Card 0000"}
	must(t, settings.Set(ctx, settings.New(e.st.Q), KeyConfig, c))
	for _, tgID := range []int64{555, newcomer} {
		must(t, firstErr(e.s.AdjustBalance(ctx, tgID, 5000, 1, "gift")))
	}
	return e, map[string]Order{
		KindNew:     {Kind: KindNew, TariffID: e.sale.ID, TermDays: 30},
		KindRenew:   {Kind: KindRenew, UserID: u.ID, TariffID: e.sale.ID, TermDays: 30},
		KindPackage: {Kind: KindPackage, UserID: u.ID, PackageID: pack.ID},
		KindDevice:  {Kind: KindDevice, UserID: u.ID},
		KindTrial:   {Kind: KindTrial},
	}
}

func buyerOf(o Order) int64 {
	if o.Kind == KindTrial {
		return newcomer
	}
	return 555
}

// agree has the balance pay for o as the buyer's yes does.
func (e *env) agree(tgID int64, o Order, price Quoted) (p db.Payment, err error) {
	ctx := context.Background()
	err = e.st.TxRC(ctx, func(q *db.Queries) error { p, err = e.s.PayFromBalance(ctx, q, tgID, o, price); return err })
	if err == nil {
		err = e.s.Apply(ctx, p.ID)
	}
	return p, err
}

func (e *env) quote(tgID int64, o Order) Quoted {
	e.t.Helper()
	cost, err := e.s.Quote(context.Background(), e.st.Q, tgID, o)
	must(e.t, err)
	return cost
}

func (e *env) balance(tgID int64) int64 {
	e.t.Helper()
	n, err := e.s.BalanceOf(context.Background(), tgID)
	must(e.t, err)
	return n
}

// What an order is told to cost is what its invoice takes from the balance, and what the yes takes, for
// every kind of order; Stars open an invoice of each.
func TestQuoteIsThePriceOfTheInvoice(t *testing.T) {
	for _, kind := range []string{KindNew, KindRenew, KindPackage, KindDevice, KindTrial} {
		t.Run(kind, func(t *testing.T) {
			e, orders := orderEnv(t)
			ctx, o := context.Background(), orders[kind]
			tgID := buyerOf(o)
			stars, err := e.s.OrderInvoice(ctx, tgID, o, Stars)
			if err != nil || stars.Kind != kind || stars.Status != PaymentPending || stars.PayUrl == "" {
				t.Errorf("by Stars: %+v %v", stars, err)
			}
			cost := e.quote(tgID, o)
			before := e.balance(tgID)
			agreed, err := e.agree(tgID, o, cost)
			must(t, err)
			if taken := before - e.balance(tgID); taken != cost.Amount || agreed.Amount != cost.Amount || agreed.Currency != "USD" || agreed.TariffName != cost.Title || cost.Summary == "" {
				t.Errorf("told %+v, took %d as %+v", cost, taken, agreed)
			}
			if got := e.payment(agreed.ID); got.Status != PaymentApplied || got.Kind != kind || got.Provider != Balance || len(e.told("payment.paid")) != 1 {
				t.Errorf("after the yes: %+v", got)
			}
			// Another panel, as the yes changed what there is to buy.
			e, orders = orderEnv(t)
			p, err := e.s.OrderInvoice(ctx, tgID, orders[kind], Balance)
			if err != nil || p.Amount != cost.Amount || p.TariffName != cost.Title || p.TariffID != agreed.TariffID || p.TermDays != agreed.TermDays || p.PackageID != agreed.PackageID {
				t.Errorf("the invoice takes %+v %v, the yes %+v", p, err, agreed)
			}
		})
	}
}

// The yes takes the price it was given to and nothing else, and a refusal leaves everything as it was.
func TestPayFromBalanceRefusals(t *testing.T) {
	e, orders := orderEnv(t)
	ctx, renew := context.Background(), orders[KindRenew]
	cost := e.quote(555, renew)
	other := func(change func(o *Order)) Order { o := renew; change(&o); return o }
	for name, c := range map[string]struct {
		tgID int64
		o    Order
		want error
	}{
		"another's subscription": {tgID: newcomer, o: renew, want: ErrNotYours},
		"no such term":           {tgID: 555, o: other(func(o *Order) { o.TermDays = 31 }), want: ErrNotForSale},
		"no such tariff":         {tgID: 555, o: other(func(o *Order) { o.TariffID = 9999 }), want: ErrNotForSale},
		"no such package":        {tgID: 555, o: other(func(o *Order) { o.Kind, o.PackageID = KindPackage, 9999 }), want: ErrNotForSale},
		"a trial of a customer":  {tgID: 555, o: Order{Kind: KindTrial}, want: ErrTrialUsed},
		"no kind of an order":    {tgID: 555, o: Order{Kind: KindFree}, want: ErrNotForSale},
	} {
		if _, err := e.agree(c.tgID, c.o, cost); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	cheaper := cost
	cheaper.Amount--
	if _, err := e.agree(555, renew, cheaper); !errors.Is(err, ErrPriceChanged) {
		t.Errorf("at another price: %v", err)
	}
	must(t, firstErr(e.s.AdjustBalance(ctx, 555, cost.Amount-1-e.balance(555), 1, "spent")))
	if left := e.balance(555); left != cost.Amount-1 {
		t.Fatalf("the balance is %d, want one less than %d", left, cost.Amount)
	}
	if _, err := e.agree(555, renew, cost); !errors.Is(err, ErrBalanceLow) {
		t.Errorf("one short: %v", err)
	}
	if left := e.balance(555); left != cost.Amount-1 || len(e.told("payment.created")) != 0 {
		t.Errorf("refused, the balance is %d and the events tell of %d payments", left, len(e.told("payment.created")))
	}
	must(t, firstErr(e.s.AdjustBalance(ctx, 555, 1000, 1, "gift")))
	for range maxPerHour {
		must(t, firstErr(e.st.Q.CreatePayment(ctx, db.CreatePaymentParams{Provider: Stars, Payload: secure.Token(32), TgID: 555, Kind: KindNew,
			TariffID: idOf(e.sale.ID), TariffName: "x", Amount: 1, Currency: "XTR", CreatedAt: e.now.Unix()})))
	}
	if _, err := e.agree(555, renew, cost); !errors.Is(err, ErrTooMany) {
		t.Errorf("past the hourly limit: %v", err)
	}
}

// One purchase is charged once, whichever way it is made twice: the yes after the same bought in the
// Mini App, the yes while an invoice has yet to be charged, and all of it at once.
func TestOnePurchaseIsChargedOnce(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []string{KindNew, KindRenew} {
		t.Run(kind+" after an invoice", func(t *testing.T) {
			e, orders := orderEnv(t)
			o := orders[kind]
			cost, before := e.quote(555, o), e.balance(555)
			first, err := e.s.OrderInvoice(ctx, 555, o, Balance)
			must(t, err)
			if again, err := e.s.OrderInvoice(ctx, 555, o, Balance); err != nil || again.ID != first.ID {
				t.Errorf("a second tap made payment %d beside %d: %v", again.ID, first.ID, err)
			}
			if p, err := e.agree(555, o, cost); err != nil || p.ID != first.ID {
				t.Errorf("the yes made payment %d beside %d: %v", p.ID, first.ID, err)
			}
			if taken := before - e.balance(555); taken != cost.Amount {
				t.Errorf("%d is taken, the price is %d", taken, cost.Amount)
			}
		})
	}
	t.Run("an invoice not charged yet", func(t *testing.T) {
		e, orders := orderEnv(t)
		o := orders[KindRenew]
		cost, before := e.quote(555, o), e.balance(555)
		waiting, err := e.st.Q.CreatePayment(ctx, db.CreatePaymentParams{Provider: Balance, Payload: "waiting", TgID: 555, Kind: KindRenew, UserID: idOf(o.UserID),
			TariffID: idOf(o.TariffID), TariffName: cost.Title, Amount: cost.Amount, Currency: cost.Currency, CreatedAt: e.now.Unix(), TermDays: sql.NullInt64{Int64: 30, Valid: true}})
		must(t, err)
		if p, err := e.agree(555, o, cost); err != nil || p.ID != waiting.ID {
			t.Errorf("the yes made payment %d beside %d: %v", p.ID, waiting.ID, err)
		}
		if charged, err := e.s.chargeBalance(ctx, waiting); !charged || err != nil {
			t.Errorf("the invoice, paid meanwhile, is told as charged %v: %v", charged, err)
		}
		if taken := before - e.balance(555); taken != cost.Amount {
			t.Errorf("%d is taken, the price is %d", taken, cost.Amount)
		}
	})
	t.Run("at once", func(t *testing.T) {
		e, orders := orderEnv(t)
		o := orders[KindRenew]
		cost, before := e.quote(555, o), e.balance(555)
		var all sync.WaitGroup
		for i := range 6 {
			all.Go(func() {
				// A yes that meets a charge half done fails, and the press comes again.
				err := errors.New("not asked")
				for try := 0; err != nil && try < 10; try++ {
					if i%2 == 0 {
						_, err = e.agree(555, o, cost)
					} else {
						_, err = e.s.OrderInvoice(ctx, 555, o, Balance)
					}
				}
				if err != nil {
					t.Error(err)
				}
			})
		}
		all.Wait()
		if taken := before - e.balance(555); taken != cost.Amount {
			t.Errorf("%d is taken, the price is %d", taken, cost.Amount)
		}
	})
}

// A picture of a transfer is good for one top-up of the whole panel, and after a refusal for another of
// the same account alone.
func TestTopupPictureCountsOnce(t *testing.T) {
	e := balanceEnv(t)
	ctx := context.Background()
	send := func(tgID int64, unique string) (db.Topup, error) {
		draft, err := e.s.StartTopup(ctx, tgID, 2500)
		must(t, err)
		return e.s.SubmitTopup(ctx, tgID, draft.ID, Picture{FileID: "file-" + unique, UniqueID: unique})
	}
	first, err := send(555, "shot")
	must(t, err)
	for _, tgID := range []int64{555, newcomer} {
		if _, err := send(tgID, "shot"); !errors.Is(err, ErrPhotoUsed) {
			t.Errorf("waiting for the admin, sent again by %d: %v", tgID, err)
		}
	}
	must(t, func() error { _, _, err := e.s.DecideTopup(ctx, first.ID, false, 1, ""); return err }())
	if _, err := send(newcomer, "shot"); !errors.Is(err, ErrPhotoUsed) {
		t.Errorf("another's rejected one: %v", err)
	}
	again, err := send(555, "shot")
	if err != nil {
		t.Fatalf("its own rejected one: %v", err)
	}
	must(t, func() error { _, _, err := e.s.DecideTopup(ctx, again.ID, true, 1, ""); return err }())
	if _, err := send(555, "shot"); !errors.Is(err, ErrPhotoUsed) {
		t.Errorf("an approved one: %v", err)
	}
	// The bot of protocol 2 tells no unique id: its pictures are not compared.
	for range 2 {
		must(t, firstErr(send(newcomer, "")))
	}
}

// A top-up named by its id is the account's own draft.
func TestTopupByItsID(t *testing.T) {
	e := balanceEnv(t)
	ctx := context.Background()
	draft, err := e.s.StartTopup(ctx, 555, 0)
	must(t, err)
	shot := Picture{FileID: "f", UniqueID: "u"}
	acts := map[string]func(tgID, id int64) error{
		"amount": func(tgID, id int64) error { return firstErr(e.s.SetTopupAmount(ctx, tgID, id, 2500)) },
		"submit": func(tgID, id int64) error { return firstErr(e.s.SubmitTopup(ctx, tgID, id, shot)) },
		"cancel": func(tgID, id int64) error { return e.s.CancelTopup(ctx, tgID, id) },
	}
	if err := acts["submit"](555, draft.ID); !errors.Is(err, ErrTopupNone) {
		t.Errorf("without an amount: %v", err)
	}
	refused := func(what string, tgID, id int64, want error) {
		t.Helper()
		for name, act := range acts {
			if err := act(tgID, id); !errors.Is(err, want) {
				t.Errorf("%s, %s: %v, want %v", name, what, err, want)
			}
		}
	}
	refused("another's", newcomer, draft.ID, domain.ErrNotFound)
	refused("none", 555, draft.ID+100, domain.ErrNotFound)
	must(t, acts["amount"](555, draft.ID))
	must(t, acts["submit"](555, draft.ID))
	refused("sent already", 555, draft.ID, ErrTopupGone)
}
