package billing

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	"mikan/internal/pace"
	"mikan/internal/panel/events/feed"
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
	if err := s.expireInvoices(ctx, now); err != nil {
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

// expireBatch is how many invoices one transaction expires.
const expireBatch = 100

// expireInvoices closes the invoices nobody paid for pendingTTL and tells of each in the
// transaction that closes it, a batch at a time.
func (s *Service) expireInvoices(ctx context.Context, now time.Time) error {
	for {
		var expired []db.Payment
		err := s.d.Store.TxRC(ctx, func(q *db.Queries) error {
			var err error
			if expired, err = q.ExpirePayments(ctx, db.ExpirePaymentsParams{Before: now.Add(-pendingTTL).Unix(), Lim: expireBatch}); err != nil {
				return err
			}
			slices.SortFunc(expired, func(a, b db.Payment) int { return cmp.Compare(a.ID, b.ID) })
			items := make([]feed.Item, len(expired))
			for i, p := range expired {
				items[i] = expiredItem(p)
			}
			return feed.EmitBatch(ctx, q, now, items)
		})
		if err != nil {
			return err
		}
		if len(expired) > 0 {
			s.d.Events.Kick()
		}
		if len(expired) < expireBatch {
			return nil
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
		if leftToAdmin(p.Error) {
			continue // the admin's now: nothing a pass can do (a refund closes it)
		}
		if err := s.Apply(ctx, p.ID); errors.Is(err, promo.ErrReservationExpired) && s.d.Promo != nil && p.ExternalID.Valid {
			if _, refundErr := s.refundLatePromoPayment(ctx, p.ID, p.ExternalID.String); refundErr != nil {
				s.d.Log.Error("billing: reconcile late promo refund", "payment", p.ID, "err", refundErr)
			}
		}
	}
	return true
}

// leftToAdmin says whether a paid payment with error code is no longer tried: a paid trial its
// method cannot refund (TrialRefundByHand), and an invoice out of date by the time it was paid
// (deviceTermExtended, renewalDevicesAdded), which waits for the admin's refund.
func leftToAdmin(code string) bool {
	return code == TrialRefundByHand || code == deviceTermExtended || code == renewalDevicesAdded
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
		if _, refused := adapterRefusal(err); !refused {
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
