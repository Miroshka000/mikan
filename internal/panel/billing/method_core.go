package billing

import (
	"context"
	"database/sql"
	"errors"

	"mikan/internal/panel/store/db"
)

// The panel's own ways to pay.

// starsMethod is Telegram Stars, through the panel's bot; tg is nil while the bot is off.
type starsMethod struct{ tg Telegram }

// errStarsBotOff: the Stars cannot go back while the bot is off.
var errStarsBotOff = errors.New("cannot refund a Stars payment: Telegram bot is unavailable")

func (starsMethod) refunds(context.Context) (bool, error) { return true, nil }

func (m starsMethod) open(ctx context.Context, p db.Payment, title, desc string) (sql.NullString, string, error) {
	if m.tg == nil {
		return sql.NullString{}, "", ErrProviderOff
	}
	url, err := m.tg.InvoiceLink(ctx, title, desc, p.Payload, p.Amount)
	return sql.NullString{}, url, err
}

func (m starsMethod) refund(ctx context.Context, p db.Payment, externalID, _ string) error {
	if m.tg == nil {
		return errStarsBotOff
	}
	return m.tg.RefundStars(ctx, p.TgID, externalID)
}

// balanceMethod is the account's balance. Its money moves only on the panel's own transactions:
// openPayment charges it at once (chargeBalance), and what marks a payment refunded puts the
// money back (refundToBalance).
type balanceMethod struct{}

func (balanceMethod) refunds(context.Context) (bool, error) { return true, nil }

func (balanceMethod) open(context.Context, db.Payment, string, string) (sql.NullString, string, error) {
	return sql.NullString{}, "", ErrProviderOff
}

func (balanceMethod) refund(context.Context, db.Payment, string, string) error { return nil }
