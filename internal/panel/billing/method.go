package billing

import (
	"context"
	"database/sql"
	"errors"

	"mikan/internal/panel/model"
	"mikan/internal/panel/store/db"
)

// The ways to pay: the panel's own, Telegram Stars and the balance (method_core.go), and the
// payment adapters. A payment keeps the name of its way (Provider), and what billing does with
// the money goes by it.

// method is a way to pay.
type method interface {
	// refunds says whether the method gives money back; an error when it did not say.
	refunds(ctx context.Context) (bool, error)
	// open opens the provider's invoice for payment p: its id (none for Stars until paid) and
	// the URL the buyer pays at.
	open(ctx context.Context, p db.Payment, title, desc string) (externalID sql.NullString, payURL string, err error)
	// refund gives the money of p, which the provider knows by externalID, back to the buyer:
	// once per key, however often it is asked.
	refund(ctx context.Context, p db.Payment, externalID, key string) error
}

// method is the way to pay a provider's name stands for.
func (s *Service) method(provider string) method {
	switch provider {
	case Stars:
		return starsMethod{s.telegram()}
	case Balance:
		return balanceMethod{}
	}
	if id := model.AddonID(provider); id != "" {
		return adapterMethod{s: s, id: id}
	}
	return noMethod{}
}

// adapterMethod is a payment adapter.
type adapterMethod struct {
	s  *Service
	id string
}

func (m adapterMethod) refunds(ctx context.Context) (bool, error) {
	info, err := m.s.adapterInfo(ctx, m.id)
	if errors.Is(err, errAddonOff) {
		return false, nil
	}
	return info.can(capRefund), err
}

func (m adapterMethod) open(ctx context.Context, p db.Payment, title, desc string) (sql.NullString, string, error) {
	return m.s.openAddonInvoice(ctx, p, title+" — "+desc, "", "")
}

func (m adapterMethod) refund(ctx context.Context, p db.Payment, externalID, key string) error {
	a, err := m.s.adapter(ctx, m.id)
	if err != nil {
		return err
	}
	return a.refund(ctx, adapterRefund{PaymentID: p.ID, ExternalID: externalID, Amount: p.Amount, Currency: p.Currency, Key: key})
}

// noMethod is a name that stands for no way to pay: a provider the panel had built in before
// 0.4.4, whose payments are still in the history, or one a request made up.
type noMethod struct{}

func (noMethod) refunds(context.Context) (bool, error) { return false, nil }

func (noMethod) open(context.Context, db.Payment, string, string) (sql.NullString, string, error) {
	return sql.NullString{}, "", ErrProviderOff
}

func (noMethod) refund(context.Context, db.Payment, string, string) error {
	return errors.New("cannot refund a payment from this provider")
}
