package account

import (
	"context"

	"mikan/internal/panel/billing"
	"mikan/internal/panel/store/db"
)

// StartTopup opens a top-up of the account tgID by a transfer, in place of the draft it had; amount
// nil: the subscriber has not named it yet.
func (s *Service) StartTopup(ctx context.Context, tgID int64, amount *Money) (AccountTopup, error) {
	minor := int64(0)
	if amount != nil {
		minor = amount.Minor
	}
	return s.topup(ctx, amount, func(ctx context.Context) (db.Topup, error) { return s.d.Billing.StartTopup(ctx, tgID, minor) })
}

// SetTopupAmount gives the draft id of the account tgID its amount.
func (s *Service) SetTopupAmount(ctx context.Context, tgID, id int64, amount Money) (AccountTopup, error) {
	return s.topup(ctx, &amount, func(ctx context.Context) (db.Topup, error) {
		return s.d.Billing.SetTopupAmount(ctx, tgID, id, amount.Minor)
	})
}

// CancelTopup drops the draft id of the account tgID.
func (s *Service) CancelTopup(ctx context.Context, tgID, id int64) error {
	return s.d.Billing.CancelTopup(asSubscriber(ctx), tgID, id)
}

// SubmitTopup sends the draft id of the account tgID to the admin with the picture of its transfer.
// Whose picture it is the caller has checked.
func (s *Service) SubmitTopup(ctx context.Context, tgID, id int64, photo billing.Picture) (AccountTopup, error) {
	t, err := s.d.Billing.SubmitTopup(asSubscriber(ctx), tgID, id, photo)
	if err != nil {
		return AccountTopup{}, err
	}
	return topupOf(t, ""), nil
}

// topup does change, whose amount must be in the balance's currency, and tells of the draft it leaves
// with how to pay it.
func (s *Service) topup(ctx context.Context, amount *Money, change func(ctx context.Context) (db.Topup, error)) (AccountTopup, error) {
	cfg, on, err := s.balanceConfig(ctx)
	switch {
	case err != nil:
		return AccountTopup{}, err
	case !on:
		return AccountTopup{}, billing.ErrBalanceOff
	case amount != nil && amount.Currency != cfg.Currency:
		return AccountTopup{}, billing.ErrTopupCurrency
	}
	t, err := change(asSubscriber(ctx))
	if err != nil {
		return AccountTopup{}, err
	}
	return topupOf(t, cfg.Details), nil
}
