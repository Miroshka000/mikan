package billing

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"mikan/internal/panel/promo"
	"mikan/internal/panel/store/db"
)

// Telegram Stars' side of a payment: the check before the buyer pays, the payment received,
// and a second charge for a paid invoice given back.

// PreCheckout is Telegram asking whether a Stars payment may go ahead.
func (s *Service) PreCheckout(ctx context.Context, tgID int64, payload, currency string, amount int64) error {
	p, err := s.d.Store.Q.GetPaymentByPayload(ctx, payload)
	if err != nil || p.Provider != Stars || p.Status != PaymentPending || p.TgID != tgID || p.Currency != currency || p.Amount != amount {
		return ErrBadPayment
	}
	if s.d.Promo != nil {
		if r, e := s.d.Promo.GetPaymentRedemption(ctx, p.ID); e == nil && r.ExpiresAt.Valid && s.d.Now().Unix() >= r.ExpiresAt.Int64 {
			return ErrBadPayment
		}
	}
	if p.Kind == KindPackage {
		return s.packageOnSale(ctx, p)
	}
	if p.Kind == KindDevice {
		return s.deviceOnSale(ctx, p)
	}
	if p.Kind == KindTrial {
		// The trial's tariff is seldom on sale itself: the price is the trial's. What has
		// to hold is the offer, as at the invoice: a priced trial on this very tariff,
		// and an account that may still be given it. Stars are not taken otherwise.
		if t, ok := s.TrialTariff(ctx); !ok || !s.Config(ctx).TrialPaid() || t.ID != p.TariffID.Int64 {
			return ErrTrialOff
		}
		allowed, err := s.trialAllowed(ctx, s.d.Store.Q, tgID)
		if err != nil {
			return err
		}
		if !allowed {
			return ErrTrialUsed
		}
		return nil
	}
	t, err := s.d.Store.Q.GetTariff(ctx, p.TariffID.Int64)
	if err != nil || t.Archived != 0 || t.OnSale == 0 {
		return ErrNotForSale
	}
	// The invoice keeps the term and the price it was made for, as with every other
	// provider: a term edited or taken off since then is still the one paid for. Not the
	// devices a renewal keeps: one that would keep more than it priced is out of date.
	return s.renewalOnSale(ctx, p)
}

// StarsPaid records a successful_payment from the bot's own update stream and applies it.
// Only a payment that matches no invoice is ErrBadPayment: a database that failed to
// answer is returned as it is, so the bot offers the payment again instead of losing it.
func (s *Service) StarsPaid(ctx context.Context, tgID int64, payload, chargeID, currency string, amount int64) error {
	p, err := s.d.Store.Q.GetPaymentByPayload(ctx, payload)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("stars payment lookup: %w", err)
	}
	if err != nil || p.Provider != Stars || p.TgID != tgID || p.Currency != currency || p.Amount != amount || chargeID == "" {
		s.d.Log.Error("billing: stars payment does not match an invoice", "tg", tgID, "amount", amount)
		return ErrBadPayment
	}
	err = s.paid(ctx, p, chargeID)
	if err == nil {
		return nil
	}
	// Saved with this charge: the reconcile pass applies or refunds it from here.
	if cur, e := s.d.Store.Q.GetPayment(ctx, p.ID); e == nil && cur.ExternalID.Valid && cur.ExternalID.String == chargeID {
		return fmt.Errorf("%w: %w", ErrRecorded, err)
	}
	return err
}

// paid marks the payment paid (once) and applies it.
func (s *Service) paid(ctx context.Context, p db.Payment, externalID string) error {
	if s.d.Promo != nil {
		if handled, err := s.refundIfPaidLate(ctx, p, externalID); err != nil || handled {
			return err
		}
	}
	n, err := s.d.Store.Q.MarkPaymentPaid(ctx, db.MarkPaymentPaidParams{ExternalID: sql.NullString{String: externalID, Valid: true},
		PaidAt: sql.NullInt64{Int64: s.d.Now().Unix(), Valid: true}, ID: p.ID})
	if err != nil {
		return err
	}
	if n == 1 {
		s.d.Log.Info("billing: paid", "payment", p.ID, "provider", p.Provider, "amount", p.Amount, "currency", p.Currency)
	} else if second, err := s.secondCharge(ctx, p, externalID); err != nil || second {
		return err
	} else if cur, err := s.d.Store.Q.GetPayment(ctx, p.ID); err != nil {
		return err
	} else if cur.Status == PaymentFailed || cur.Status == PaymentRefunded {
		// The provider took the money of a payment the panel had closed (canceled at the
		// provider, refunded): nothing is given for it, and the admin sees it, to refund it
		// or to give by hand what was paid for.
		s.d.Log.Error("billing: paid after the payment was closed", "payment", p.ID, "provider", p.Provider, "status", cur.Status)
		return s.d.Store.Q.SetPaymentError(ctx, db.SetPaymentErrorParams{Error: "paid_after_close", ID: p.ID})
	}
	err = s.Apply(ctx, p.ID)
	if errors.Is(err, promo.ErrReservationExpired) && s.d.Promo != nil {
		handled, refundErr := s.refundLatePromoPayment(ctx, p.ID, externalID)
		if refundErr != nil {
			return refundErr
		}
		if handled {
			return nil
		}
	}
	return err
}

// refundIfPaidLate gives the money of p back, before it is marked paid, when it came after
// its promo discount ran out (promo.PaidLate): at that price it buys nothing. It says
// whether p was handled so (refundLatePromoPayment), and then nothing more is done for it.
func (s *Service) refundIfPaidLate(ctx context.Context, p db.Payment, externalID string) (bool, error) {
	r, err := s.d.Promo.GetPaymentRedemption(ctx, p.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !promo.PaidLate(r, paymentTime(p, s.d.Now().Unix())) {
		return false, nil
	}
	return s.refundLatePromoPayment(ctx, p.ID, externalID)
}

// secondCharge handles a report of an invoice already paid with another charge: a second
// tap or a second device paid the same Stars invoice. That charge gave nothing, so its
// Stars go back; another provider's is logged for the admin.
func (s *Service) secondCharge(ctx context.Context, p db.Payment, externalID string) (bool, error) {
	cur, err := s.d.Store.Q.GetPayment(ctx, p.ID)
	if err != nil {
		return false, err
	}
	if !cur.ExternalID.Valid || cur.ExternalID.String == externalID {
		return false, nil
	}
	if p.Provider != Stars {
		s.d.Log.Error("billing: a second charge for a paid invoice", "payment", p.ID, "provider", p.Provider, "charge", externalID)
		return true, nil
	}
	tg := s.telegram()
	if tg == nil {
		return true, errors.New("cannot refund a second Stars charge: Telegram bot is unavailable")
	}
	if err := tg.RefundStars(ctx, p.TgID, externalID); err != nil {
		return true, err
	}
	s.d.Log.Warn("billing: a second charge for a paid invoice refunded", "payment", p.ID, "charge", externalID)
	return true, nil
}
