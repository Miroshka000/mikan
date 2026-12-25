package billing

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"mikan/internal/panel/model"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// An order of an addon for the subscriber who talks to it: any of the offers by one name. The
// invoices of the shop make its payment, but for one from the balance that the subscriber has to
// agree to first: what that costs is told before (Quote), and is taken with their yes
// (PayFromBalance).

// ErrPriceChanged: the order costs another sum than its buyer agreed to pay.
var ErrPriceChanged = errors.New("price_changed")

// Order is what an account buys: an offer (OfferID) and the subscription it is for.
type Order struct {
	Kind      string `json:"kind"`           // KindNew, KindRenew, KindPackage, KindDevice, KindTrial
	UserID    int64  `json:"user,omitempty"` // 0 for a new subscription
	TariffID  int64  `json:"tariff,omitempty"`
	TermDays  int64  `json:"days,omitempty"`
	PackageID int64  `json:"package,omitempty"`
}

// InvoiceEnds is when p, which nobody paid, is no longer to be paid.
func InvoiceEnds(p db.Payment) time.Time { return time.Unix(p.CreatedAt, 0).Add(pendingTTL) }

// OrderInvoice opens the payment of o by provider for the account tgID, as the shop does for its kind.
func (s *Service) OrderInvoice(ctx context.Context, tgID int64, o Order, provider string) (db.Payment, error) {
	switch o.Kind {
	case KindNew, KindRenew:
		return s.Invoice(ctx, InvoiceRequest{TgID: tgID, UserID: o.UserID, TariffID: o.TariffID, TermDays: &o.TermDays, Provider: provider})
	case KindPackage:
		return s.PackageInvoice(ctx, PackageRequest{TgID: tgID, UserID: o.UserID, PackageID: o.PackageID, Provider: provider})
	case KindDevice:
		return s.DeviceInvoice(ctx, DeviceRequest{TgID: tgID, UserID: o.UserID, Provider: provider})
	case KindTrial:
		return s.TrialInvoice(ctx, tgID, provider)
	}
	return db.Payment{}, ErrNotForSale
}

// Quoted is what an order costs from the balance.
type Quoted struct {
	Title    string // as the payment has it
	Summary  string // the term and the limits in a line, in Lang
	Lang     string // the bot's language
	Amount   int64
	Currency string
	// After is the newest payment of the account when it was told the price: the yes to it is to a
	// purchase that none of those up to it is.
	After int64
	// tariffID and termDays are as the payment keeps them: a device has the tariff alone, a package
	// neither. keptDevices are the bought devices a renewal keeps (tariffOrder).
	tariffID, termDays, keptDevices sql.NullInt64
}

// Quote is what o costs the account tgID from its balance now, read through q. It is the price of an
// invoice and refuses what one refuses (OrderInvoice), and asks no provider.
func (s *Service) Quote(ctx context.Context, q *db.Queries, tgID int64, o Order) (Quoted, error) {
	// The shop with the balance as its only way to pay: without a bot and adapters nothing is asked
	// over the network, and every read goes to q, as a transaction of the caller's needs.
	alone := &Service{d: Deps{Store: &store.Store{Q: q}, Settings: settings.New(q), Log: s.d.Log, Now: s.d.Now, MaxLinks: s.d.MaxLinks}}
	lang, err := alone.d.Settings.Lang(ctx)
	if err != nil {
		return Quoted{}, err
	}
	// Before the price is read: a payment made meanwhile is of the same purchase.
	after, err := q.LastPaymentOf(ctx, tgID)
	if err != nil {
		return Quoted{}, err
	}
	cost, err := alone.quoteOrder(ctx, tgID, o, lang)
	cost.After, cost.Lang = after, lang
	return cost, err
}

func (s *Service) quoteOrder(ctx context.Context, tgID int64, o Order, lang string) (Quoted, error) {
	switch o.Kind {
	case KindNew, KindRenew:
		return s.quoteTariff(ctx, tgID, o, lang)
	case KindPackage:
		return s.quotePackage(ctx, tgID, o, lang)
	case KindDevice:
		return s.quoteDevice(ctx, tgID, o, lang)
	case KindTrial:
		return s.quoteTrial(ctx, tgID, lang)
	}
	return Quoted{}, ErrNotForSale
}

func (s *Service) quoteTariff(ctx context.Context, tgID int64, o Order, lang string) (Quoted, error) {
	t, term, amount, currency, kept, err := s.tariffOrder(ctx, o.UserID, o.TariffID, &o.TermDays, Balance, s.Available(ctx))
	if err != nil {
		return Quoted{}, err
	}
	if _, err := s.checkBuyer(ctx, InvoiceRequest{TgID: tgID, UserID: o.UserID}); err != nil {
		return Quoted{}, err
	}
	return Quoted{Title: t.Name, Summary: model.Describe(model.Tariff(t), term.Days, lang), Amount: amount, Currency: currency,
		tariffID: idOf(t.ID), termDays: sql.NullInt64{Int64: term.Days, Valid: true}, keptDevices: kept}, nil
}

func (s *Service) quotePackage(ctx context.Context, tgID int64, o Order, lang string) (Quoted, error) {
	if err := s.owns(ctx, tgID, o.UserID); err != nil {
		return Quoted{}, err
	}
	offers, av, err := s.PackageOffers(ctx, o.UserID)
	if err != nil {
		return Quoted{}, err
	}
	i := slices.IndexFunc(offers, func(p PackageOffer) bool { return p.Package.ID == o.PackageID })
	if i < 0 {
		return Quoted{}, ErrNotForSale
	}
	p := offers[i].Package
	return fromBalance(av, p.PriceRub, Quoted{Title: p.Name, Summary: model.DescribePackage(model.TrafficPackage(p), offers[i].Pool, lang)})
}

func (s *Service) quoteDevice(ctx context.Context, tgID int64, o Order, lang string) (Quoted, error) {
	if err := s.owns(ctx, tgID, o.UserID); err != nil {
		return Quoted{}, err
	}
	d, av, ok, err := s.DeviceOfferFor(ctx, o.UserID)
	if err != nil {
		return Quoted{}, err
	}
	if !ok {
		return Quoted{}, ErrNotForSale
	}
	u, err := s.d.Store.Q.GetUser(ctx, o.UserID)
	if err != nil {
		return Quoted{}, err
	}
	return fromBalance(av, sql.NullInt64{Int64: d.Rub, Valid: d.Rub > 0},
		Quoted{Title: model.DescribeDevice(lang), Summary: model.DescribeDeviceOffer(d.Model(), lang), tariffID: u.TariffID})
}

func (s *Service) quoteTrial(ctx context.Context, tgID int64, lang string) (Quoted, error) {
	c := s.Config(ctx)
	t, ok := s.TrialTariff(ctx)
	if !ok || !c.TrialPaid() {
		return Quoted{}, ErrTrialOff
	}
	allowed, err := s.trialAllowed(ctx, s.d.Store.Q, tgID)
	if err != nil {
		return Quoted{}, err
	}
	if !allowed {
		return Quoted{}, ErrTrialUsed
	}
	return fromBalance(s.Available(ctx), trialPrice(c.TrialRub), Quoted{Title: t.Name, Summary: model.Describe(model.Tariff(t), t.DurationDays, lang),
		tariffID: idOf(t.ID), termDays: sql.NullInt64{Int64: t.DurationDays, Valid: true}})
}

// fromBalance is what with the price rub (kopecks) in the balance's currency; ErrProviderOff when the
// balance does not pay for it.
func fromBalance(av Available, rub sql.NullInt64, what Quoted) (Quoted, error) {
	var ok bool
	if what.Amount, what.Currency, ok = av.price(Balance, sql.NullInt64{}, rub); !ok {
		return Quoted{}, ErrProviderOff
	}
	return what, nil
}

// owns is ErrNotYours unless subscription userID is of the account tgID.
func (s *Service) owns(ctx context.Context, tgID, userID int64) error {
	link, err := s.d.Store.Q.GetTgLink(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && link.TgID != tgID {
		return ErrNotYours
	}
	return err
}

// PayFromBalance takes agreed, the price of o its buyer agreed to, off the balance of the account
// tgID, in the caller's READ COMMITTED transaction q: the payment it gives is paid. The caller has it
// applied once q is committed (Apply); the reconcile pass does it after a panel that did not get to. A
// payment from the balance for the very same made just now, after the buyer was told the price
// (Quoted.After), is given instead of a second one, as an invoice does.
//
// A refusal of the purchase (Refusal) and ErrPriceChanged change nothing, so q may commit after them;
// after any other error it must not.
func (s *Service) PayFromBalance(ctx context.Context, q *db.Queries, tgID int64, o Order, agreed Quoted) (db.Payment, error) {
	if err := q.LockBuyerInvoices(ctx, tgID); err != nil {
		return db.Payment{}, err
	}
	// Held from before the look for a payment of the same: a charge that runs is over then, and what
	// covers the price covers it when the money is taken.
	balance, err := q.LockBalance(ctx, tgID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return db.Payment{}, err
	}
	cost, err := s.Quote(ctx, q, tgID, o)
	if err != nil {
		return db.Payment{}, err
	}
	if cost.differs(agreed) {
		return db.Payment{}, ErrPriceChanged
	}
	now := s.d.Now()
	p, err := q.FindBalancePayment(ctx, db.FindBalancePaymentParams{TgID: tgID, Kind: o.Kind, Since: now.Add(-balanceRepeat).Unix(),
		UserID: idOf(o.UserID), TariffID: cost.tariffID, PackageID: idOf(o.PackageID), TermDays: cost.termDays, Amount: cost.Amount, After: agreed.After})
	fresh := errors.Is(err, sql.ErrNoRows)
	switch {
	case err != nil && !fresh:
		return db.Payment{}, err
	case err == nil && p.Status != PaymentPending:
		return p, nil
	case fresh:
		if err := underHourlyLimit(ctx, q, tgID, now); err != nil {
			return db.Payment{}, err
		}
	}
	if balance < cost.Amount {
		return db.Payment{}, ErrBalanceLow
	}
	if fresh {
		if p, err = createBalancePayment(ctx, q, tgID, o, cost, now.Unix()); err != nil {
			return db.Payment{}, err
		}
		if err := emitCreated(ctx, q, now, p); err != nil {
			return db.Payment{}, err
		}
	}
	// One an invoice made and has yet to charge is paid here, and that charge finds it paid.
	if err := takeFromBalance(ctx, q, p, now.Unix()); err != nil {
		return db.Payment{}, err
	}
	return q.GetPayment(ctx, p.ID)
}

// differs: the price, or what is bought for it, is not what the buyer agreed to. What he read in another
// language, which the admin has changed since, is not compared.
func (q Quoted) differs(agreed Quoted) bool {
	if q.Amount != agreed.Amount || q.Currency != agreed.Currency {
		return true
	}
	return q.Lang == agreed.Lang && (q.Title != agreed.Title || q.Summary != agreed.Summary)
}

func createBalancePayment(ctx context.Context, q *db.Queries, tgID int64, o Order, cost Quoted, now int64) (db.Payment, error) {
	payload, userID := secure.Token(32), idOf(o.UserID)
	if o.Kind == KindPackage {
		return q.CreatePackagePayment(ctx, db.CreatePackagePaymentParams{Provider: Balance, Payload: payload, TgID: tgID, UserID: userID,
			PackageID: idOf(o.PackageID), TariffName: cost.Title, Amount: cost.Amount, Currency: cost.Currency, CreatedAt: now})
	}
	return q.CreatePayment(ctx, db.CreatePaymentParams{Provider: Balance, Payload: payload, TgID: tgID, Kind: o.Kind, UserID: userID,
		TariffID: cost.tariffID, TariffName: cost.Title, Amount: cost.Amount, Currency: cost.Currency, CreatedAt: now, TermDays: cost.termDays,
		KeptDevices: cost.keptDevices})
}

// idOf is an id as a column that may have none keeps it: 0 is none.
func idOf(id int64) sql.NullInt64 { return sql.NullInt64{Int64: id, Valid: id != 0} }
