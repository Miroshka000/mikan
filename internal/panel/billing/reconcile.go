package billing

import (
	"context"
	"errors"
	"time"

	"mikan/internal/pace"
	"mikan/internal/panel/addons"
	"mikan/internal/panel/model"
	"mikan/internal/panel/promo"
	"mikan/internal/panel/store/db"
)

// The background pass over the payments (Run): the paid ones not applied, the late promo
// refunds, the open invoices the adapters are asked about, and the ones nobody paid.

// Run reconciles in the background: applies paid payments that failed to apply, asks the
// adapters about open invoices (a webhook may never come) and expires invoices nobody paid.
func (s *Service) Run(ctx context.Context) {
	pace.Tick(ctx, reconcileEvery, s.Reconcile)
}

// Reconcile is one pass of Run.
func (s *Service) Reconcile(ctx context.Context) {
	now := s.d.Now()
	if !s.applyPaid(ctx) || !s.retryLatePromoRefunds(ctx) || !s.checkOpenInvoices(ctx, now) {
		return
	}
	if _, err := s.d.Store.Q.ExpirePayments(ctx, now.Add(-pendingTTL).Unix()); err != nil {
		s.d.Log.Error("billing: expire", "err", err)
	}
	s.expireWebInvoices(ctx, now)
	if s.d.Promo != nil {
		// Unreleased, the uses those invoices hold stay taken until a pass gets through.
		if err := s.d.Promo.ReleaseExpired(ctx, now.Unix()); err != nil {
			s.d.Log.Error("billing: release expired promo reservations", "err", err)
		}
	}
}

// applyPaid applies the payments paid but not applied: they are tried for as long as they
// stay so, the buyer paid, and the admin sees why on the Payments page. false: the pass
// stops here.
func (s *Service) applyPaid(ctx context.Context) bool {
	paid, err := s.d.Store.Q.ListPaidPayments(ctx)
	if err != nil {
		s.d.Log.Error("billing: reconcile", "err", err)
		return false
	}
	for _, p := range paid {
		if ctx.Err() != nil {
			return false
		}
		if p.Error == TrialRefundByHand {
			continue // the admin's now: nothing a pass can do (RefundedByHand closes it)
		}
		if err := s.Apply(ctx, p.ID); errors.Is(err, promo.ErrReservationExpired) && s.d.Promo != nil && p.ExternalID.Valid {
			if _, refundErr := s.refundLatePromoPayment(ctx, p.ID, p.ExternalID.String); refundErr != nil {
				s.d.Log.Error("billing: reconcile late promo refund", "payment", p.ID, "err", refundErr)
			}
		}
	}
	return true
}

// retryLatePromoRefunds tries again the refunds of late promo payments that failed. false:
// the pass stops here.
func (s *Service) retryLatePromoRefunds(ctx context.Context) bool {
	q := s.d.Store.Q
	failedRefunds, err := q.ListLatePromoRefunds(ctx)
	if err != nil {
		s.d.Log.Error("billing: reconcile late promo refunds", "err", err)
		return true
	}
	if s.d.Promo == nil {
		return true
	}
	for _, id := range failedRefunds {
		if ctx.Err() != nil {
			return false
		}
		p, err := q.GetPayment(ctx, id)
		if err != nil {
			s.d.Log.Error("billing: load late promo refund", "payment", id, "err", err)
			continue
		}
		if !p.ExternalID.Valid {
			continue
		}
		if _, err := s.refundLatePromoPayment(ctx, p.ID, p.ExternalID.String); err != nil {
			s.d.Log.Error("billing: retry late promo refund", "payment", p.ID, "err", err)
		}
	}
	return true
}

// checkOpenInvoices asks the adapters about their pending invoices while they are open
// (pendingTTL). false: the pass stops here.
func (s *Service) checkOpenInvoices(ctx context.Context, now time.Time) bool {
	open, err := s.d.Store.Q.ListPendingPayments(ctx, now.Add(-pendingTTL).Unix())
	if err != nil {
		s.d.Log.Error("billing: reconcile", "err", err)
		return false
	}
	// A provider that failed to answer is not asked about its other invoices this pass:
	// each call may take AdapterTimeout, and the next pass comes in a minute.
	down := map[string]bool{}
	for _, p := range open {
		if ctx.Err() != nil {
			return false
		}
		if model.AddonID(p.Provider) == "" || !p.ExternalID.Valid || !dueCheck(p, now) || down[p.Provider] {
			continue
		}
		// A refused amount is logged where it is found; the rest (the adapter or the provider
		// is down, the credentials stopped working) would leave the invoice pending unseen.
		err := s.checkAddonPayment(ctx, p)
		if err == nil || errors.Is(err, ErrBadPayment) {
			continue
		}
		s.d.Log.Warn("billing: invoice check", "payment", p.ID, "provider", p.Provider, "err", err)
		var ae *addons.Error
		if !errors.As(err, &ae) || ae.Status >= 500 {
			down[p.Provider] = true
		}
	}
	return true
}

// dueCheck spreads the asking out: an invoice is asked about every minute while the buyer
// is likely paying it, then every ten minutes until it expires (a webhook comes anyway).
func dueCheck(p db.Payment, now time.Time) bool {
	if now.Sub(time.Unix(p.CreatedAt, 0)) < 15*time.Minute {
		return true
	}
	return (now.Unix()/60+p.ID)%10 == 0
}
