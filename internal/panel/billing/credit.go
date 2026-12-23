package billing

import (
	"context"
	"errors"

	"mikan/internal/panel/action"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

// ErrCreditCurrency: a credit in a currency the balances are not kept in.
var ErrCreditCurrency = errors.New("the balances are kept in another currency")

// Credit is money an addon puts on an account's balance: a cashback, a gift card.
type Credit struct {
	TgID     int64
	Amount   int64 // in minor units of Currency, above zero
	Currency string
	// From is the addon's name as the account reads it in the history of its balance.
	From string
}

// CreditBalance puts c on its account's balance and tells what it spends of the addon's budget, in
// one transaction. The balance must be on and kept in the currency of c as that transaction reads the
// settings (ErrBalanceOff, ErrCreditCurrency). The history has it as a top-up of no request.
func (s *Service) CreditBalance(ctx context.Context, c Credit) error {
	now := s.d.Now().Unix()
	return s.d.Store.Tx(ctx, func(q *db.Queries) error {
		cfg, err := LoadConfig(ctx, settings.New(q))
		switch {
		case err != nil:
			return err
		case !cfg.Balance.On():
			return ErrBalanceOff
		case c.Currency != cfg.Balance.Currency:
			return ErrCreditCurrency
		}
		action.Spend(ctx, action.Money, c.Amount)
		if _, err := q.CreditBalance(ctx, db.CreditBalanceParams{TgID: c.TgID, Amount: c.Amount, UpdatedAt: now}); err != nil {
			return err
		}
		return q.AddBalanceOp(ctx, db.AddBalanceOpParams{TgID: c.TgID, Amount: c.Amount, Kind: OpTopup, Note: c.From, CreatedAt: now})
	})
}
