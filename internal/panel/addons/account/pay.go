package account

import (
	"context"
	"time"

	"mikan/internal/panel/billing"
	"mikan/internal/panel/model"
	"mikan/internal/panel/store/db"
)

// Purchase is what an account asks for, in the words of the offers.
type Purchase struct {
	Kind  string // billing.Kind*
	Offer string // Offer.ID
	User  int64  // the subscription of a renewal, a package and a device, 0 for the rest
}

// invoicePending and invoicePaid are how an invoice stands for its buyer.
const (
	invoicePending = "pending"
	invoicePaid    = "paid"
)

// AccountInvoice is an invoice of the account, or a payment from its balance that waits for the
// subscriber's yes and is none yet.
type AccountInvoice struct {
	Payment   int64      `json:"payment,omitempty" doc:"id платежа; у confirmation_pending его ещё нет"`
	Status    string     `json:"status" enum:"pending,paid,confirmation_pending" doc:"pending — ждёт оплаты по pay_url, paid — баланс списан, confirmation_pending — панель спросила подписчика"`
	Title     string     `json:"title" doc:"Что куплено"`
	Amount    Money      `json:"amount"`
	PayURL    string     `json:"pay_url,omitempty" doc:"Адрес оплаты, только у pending"`
	ExpiresAt *time.Time `json:"expires_at,omitempty" doc:"До какого времени ждёт оплаты или ответа"`
}

// AccountGiven is a subscription given for nothing.
type AccountGiven struct {
	User    int64  `json:"user" doc:"id новой подписки"`
	Summary string `json:"summary" doc:"Срок и пределы одной строкой на языке бота"`
}

// Order is p of the account tgID as billing takes it. ErrNotFound: there is no such offer, it is of
// another kind, or the subscription is not the account's. That the panel sells it now is billing's to
// say.
func (s *Service) Order(ctx context.Context, tgID int64, p Purchase) (billing.Order, error) {
	ref, err := ParseOffer(p.Offer)
	if err != nil {
		return billing.Order{}, err
	}
	o := billing.Order{Kind: ref.Kind, UserID: p.User, TariffID: ref.TariffID, TermDays: ref.TermDays, PackageID: ref.PackageID}
	if o.Kind == billing.KindNew && p.User != 0 {
		o.Kind = billing.KindRenew
	}
	forOne := o.Kind == billing.KindRenew || o.Kind == billing.KindPackage || o.Kind == billing.KindDevice
	if o.Kind != p.Kind || forOne != (p.User != 0) {
		return billing.Order{}, ErrNotFound
	}
	if forOne {
		if _, err := s.Owned(ctx, tgID, p.User); err != nil {
			return billing.Order{}, err
		}
	}
	return o, nil
}

// Invoice opens the invoice of o for the account tgID by method (PayMethod.Method). The balance pays
// it at once.
func (s *Service) Invoice(ctx context.Context, tgID int64, o billing.Order, method string) (AccountInvoice, error) {
	provider := method
	if method != billing.Stars && method != billing.Balance {
		provider = billing.AddonPrefix + method
	}
	p, err := s.d.Billing.OrderInvoice(asSubscriber(ctx), tgID, o, provider)
	if err != nil {
		return AccountInvoice{}, err
	}
	if p.Status == billing.PaymentRefunded {
		// What it was for could not be given any more, and the balance has its money again.
		if o.Kind == billing.KindTrial {
			return AccountInvoice{}, billing.ErrTrialUsed
		}
		return AccountInvoice{}, billing.ErrNotForSale
	}
	out := AccountInvoice{Payment: p.ID, Status: invoicePaid, Title: p.TariffName, Amount: MoneyOf(p.Amount, p.Currency)}
	if p.Status == billing.PaymentPending {
		ends := billing.InvoiceEnds(p).UTC()
		out.Status, out.PayURL, out.ExpiresAt = invoicePending, p.PayUrl, &ends
	}
	return out, nil
}

// Trial gives the account tgID the free trial.
func (s *Service) Trial(ctx context.Context, tgID int64) (AccountGiven, error) {
	u, err := s.d.Billing.Trial(asSubscriber(ctx), tgID)
	return s.given(ctx, u, err)
}

// FreePlan gives the account tgID the free plan. Who is in the channel is asked as Member asks.
func (s *Service) FreePlan(ctx context.Context, tgID int64) (AccountGiven, error) {
	var inChannel billing.MemberCheck
	if s.d.Channel != nil {
		inChannel = s.inChannel
	}
	u, err := s.d.Billing.FreePlanBy(asSubscriber(ctx), tgID, inChannel)
	return s.given(ctx, u, err)
}

// given tells of u, which billing has just given. It is given whatever its tariff says: one that does
// not read leaves the summary out.
func (s *Service) given(ctx context.Context, u db.User, err error) (AccountGiven, error) {
	if err != nil {
		return AccountGiven{}, err
	}
	out := AccountGiven{User: u.ID}
	t, err := s.d.Store.Q.GetTariff(ctx, u.TariffID.Int64)
	if err != nil {
		s.d.Log.Warn("addon accounts: the tariff of a subscription just given does not read", "user", u.ID, "err", err)
		return out, nil
	}
	out.Summary = model.Describe(model.Tariff(t), t.DurationDays, s.d.Lang(ctx))
	return out, nil
}
