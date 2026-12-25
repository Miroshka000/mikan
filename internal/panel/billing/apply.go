package billing

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/db"
)

// How a paid payment becomes what it paid for (Apply): once, on the transaction that marks it
// applied.

// Apply turns a paid payment into the subscription. It runs once per payment: the status
// moves to applied on the transaction that creates or renews the user.
func (s *Service) Apply(ctx context.Context, id int64) error {
	// A payment is applied with the settings as they are; unreadable, it waits for the
	// next attempt rather than guessing.
	cfg, err := s.LoadConfig(ctx)
	if err != nil {
		return err
	}
	lang, _ := s.d.Settings.Lang(ctx)
	var a applied
	// The addons hear of it in the same transaction: never of a payment that rolled back.
	told := func(q *db.Queries) error {
		// A conflict runs this again: nothing from an attempt that rolled back may stay.
		a = applied{}
		if err := s.applyOn(ctx, q, id, cfg, lang, &a); err != nil || a.done {
			return err
		}
		if err := emitPaid(ctx, q, s.d.Now(), a.pay, a.user.ID, a.created); err != nil {
			return err
		}
		if a.pay.Kind == KindTrial {
			return emitTrialStarted(ctx, q, s.d.Now(), a.user.ID, a.pay.TgID, a.pay.TariffID.Int64, a.pay.ID)
		}
		return nil
	}
	err = s.d.Users.WithSlots(ctx, func() error { return s.d.Store.Tx(ctx, told) })
	if err == nil && !a.done {
		s.d.Events.Kick()
	}
	if errors.Is(err, ErrTrialUsed) {
		return s.refundUsedTrial(ctx, id, a.pay)
	}
	if err != nil {
		// Paid but not applied: the reconcile pass tries again, the admin sees why.
		s.keepPaymentError(ctx, id, err)
		s.d.Log.Error("billing: apply", "payment", id, "err", err)
		return err
	}
	if a.done {
		return nil
	}
	s.d.Users.Changed()
	s.d.Log.Info("billing: applied", "payment", id, "user", a.user.ID, "created", a.created)
	return nil
}

// applied is what an attempt of Apply did.
type applied struct {
	pay     db.Payment // as the attempt read it
	user    db.User    // the user the payment made or changed
	created bool       // the payment made the user
	done    bool       // the payment is not paid (any more): nothing to apply
}

// applyOn applies payment id on q's transaction, by its kind, into a.
func (s *Service) applyOn(ctx context.Context, q *db.Queries, id int64, cfg Config, lang string, a *applied) error {
	var err error
	if a.pay, err = q.GetPayment(ctx, id); err != nil {
		return err
	}
	if a.pay.Status != PaymentPaid {
		a.done = true
		return nil
	}
	switch a.pay.Kind {
	case KindPackage:
		if a.user, err = s.applyPackage(ctx, q, a.pay); err != nil {
			return err
		}
		if err := s.applyPromo(ctx, q, id, a.user.ID); err != nil {
			return err
		}
		return markApplied(ctx, q, id, a.user.ID, s.d.Now())
	case KindDevice:
		if a.user, err = s.applyDevice(ctx, q, a.pay); err != nil {
			return err
		}
		return markApplied(ctx, q, id, a.user.ID, s.d.Now())
	case KindTrial:
		if a.user, err = s.applyTrial(ctx, q, a.pay); err != nil {
			return err
		}
		a.created = true
		if err := markApplied(ctx, q, id, a.user.ID, s.d.Now()); err != nil {
			return err
		}
		afterBoost, err := loadBoostSnap(ctx, q, a.user.ID)
		if err != nil {
			return err
		}
		return q.SetPaymentRevert(ctx, db.SetPaymentRevertParams{Revert: purchaseRevert(true, false, db.User{}, a.user, nil, afterBoost), ID: id})
	}
	return s.applyPurchase(ctx, q, cfg, lang, a)
}

// applyPurchase applies the purchase or renewal of a tariff: the user made or renewed with
// the tariff's gifts, the order finished, and what it changed recorded for a refund.
func (s *Service) applyPurchase(ctx context.Context, q *db.Queries, cfg Config, lang string, a *applied) error {
	pay := a.pay
	userID, prior, hadPrior, err := renewal(ctx, q, pay)
	if err != nil {
		return err
	}
	// The bought devices it keeps are those its invoice priced: with more, bought since, it is
	// refused, and stays so (renewalDevicesAdded).
	if pay.Error == renewalDevicesAdded || hadPrior && renewalOutgrown(pay, prior, cfg.Model()) {
		return errRenewalDevicesAdded
	}
	var priorBoost *boostSnap
	if hadPrior {
		if priorBoost, err = loadBoostSnap(ctx, q, prior.ID); err != nil {
			return err
		}
	}
	web := strings.HasPrefix(pay.Payload, webPayloadPrefix)
	in, err := purchaseInput(ctx, q, pay, userID, cfg, lang, web)
	if err != nil {
		return err
	}
	if a.user, a.created, err = s.d.Users.Purchase(ctx, q, in); err != nil {
		return err
	}
	// The tariff's gifts come with every payment for it, on its transaction: a refund
	// takes them back with it (takeBack).
	if _, err := domain.GrantGifts(ctx, q, a.user, pay.TariffID.Int64, pay.ID, s.d.Now()); err != nil {
		return err
	}
	if err := s.finishOrder(ctx, q, pay, a.user, a.created, web); err != nil {
		return err
	}
	if err := s.applyPromo(ctx, q, pay.ID, a.user.ID); err != nil {
		return err
	}
	if err := markApplied(ctx, q, pay.ID, a.user.ID, s.d.Now()); err != nil {
		return err
	}
	afterBoost, err := loadBoostSnap(ctx, q, a.user.ID)
	if err != nil {
		return err
	}
	return q.SetPaymentRevert(ctx, db.SetPaymentRevertParams{Revert: purchaseRevert(a.created, hadPrior, prior, a.user, priorBoost, afterBoost), ID: pay.ID})
}

// renewal is the user a renewal is for, and the user as it was (hadPrior), whose change is
// recorded for a refund; a user gone since the invoice is made anew.
func renewal(ctx context.Context, q *db.Queries, pay db.Payment) (userID int64, prior db.User, hadPrior bool, err error) {
	if pay.Kind != KindRenew || !pay.UserID.Valid {
		return 0, db.User{}, false, nil
	}
	userID = pay.UserID.Int64
	prior, err = q.GetUser(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return userID, db.User{}, false, nil
	}
	if err != nil {
		return 0, db.User{}, false, err
	}
	return userID, prior, true, nil
}

// purchaseInput is what a paid tariff makes of the user: a web order's user is named by
// the order in the panel's language, a Telegram buyer's by the account (buyerName).
func purchaseInput(ctx context.Context, q *db.Queries, pay db.Payment, userID int64, cfg Config, lang string, web bool) (domain.PurchaseInput, error) {
	in := domain.PurchaseInput{UserID: userID, TariffID: pay.TariffID.Int64, Term: pay.TermDays,
		TgID: pay.TgID, ResetTraffic: cfg.RenewResetsTraffic, KeepExtraDevices: cfg.ExtraDevicesKeep, PaymentID: pay.ID}
	if !web {
		in.Name = buyerName(ctx, q, pay.TgID)
		return in, nil
	}
	checkout, err := q.GetWebCheckout(ctx, pay.ID)
	if err != nil {
		return domain.PurchaseInput{}, err
	}
	in.Contact = checkout.ReceiptEmail
	in.Name, in.Note, in.Source = fmt.Sprintf("Web order %d", pay.ID), "Web checkout", domain.UserFromWeb
	if lang == "ru" {
		in.Name, in.Note = fmt.Sprintf("Заказ с сайта %d", pay.ID), "Покупка на сайте"
	}
	return in, nil
}

// finishOrder completes a web order, with the token of the user it made for the order's
// page, or links the user a Telegram account bought to that account.
func (s *Service) finishOrder(ctx context.Context, q *db.Queries, pay db.Payment, u db.User, created, web bool) error {
	if web {
		complete := db.CompleteWebCheckoutParams{PaymentID: pay.ID}
		if created {
			complete.TokenHash = tokenHash(u.SubToken)
		}
		return q.CompleteWebCheckout(ctx, complete)
	}
	if !created {
		return nil
	}
	if err := q.LinkTg(ctx, db.LinkTgParams{UserID: u.ID, TgID: pay.TgID, CreatedAt: s.d.Now().Unix()}); err != nil {
		return err
	}
	// Not ignored: a failed statement aborts the whole PostgreSQL transaction anyway.
	return q.SetTgCurrent(ctx, db.SetTgCurrentParams{Current: u.ID, TgID: pay.TgID})
}

// applyPromo spends the promo code a payment holds, if promo codes are on.
func (s *Service) applyPromo(ctx context.Context, q *db.Queries, id, userID int64) error {
	if s.d.Promo == nil {
		return nil
	}
	return s.d.Promo.ApplyPayment(ctx, q, id, userID)
}

// refundUsedTrial gives the money back for a trial the account may no longer be given:
// nothing was made, so the payment does not wait for an apply that never comes.
func (s *Service) refundUsedTrial(ctx context.Context, id int64, pay db.Payment) error {
	err := s.refundTrial(ctx, pay)
	if err == nil {
		return nil
	}
	// The admin sees why on the Payments page, as for an apply that failed; a refund the
	// provider refused has said so already (trial_refund_failed).
	if cur, qerr := s.d.Store.Q.GetPayment(ctx, id); qerr == nil && cur.Error == "" {
		s.keepPaymentError(ctx, id, err)
	}
	s.d.Log.Error("billing: refund of a trial", "payment", id, "err", err)
	return err
}

// markApplied moves a paid payment to applied on the transaction that applied it: the
// paid→applied step happens once, so a payment never applies twice.
func markApplied(ctx context.Context, q *db.Queries, id, userID int64, now time.Time) error {
	n, err := q.MarkPaymentApplied(ctx, db.MarkPaymentAppliedParams{UserID: sql.NullInt64{Int64: userID, Valid: true},
		AppliedAt: sql.NullInt64{Int64: now.Unix(), Valid: true}, ID: id})
	if err == nil && n != 1 {
		err = errors.New("payment changed while applying")
	}
	return err
}

// buyerName names a subscription bought by a Telegram account: its @username, its name,
// or its id.
func buyerName(ctx context.Context, q *db.Queries, tgID int64) string {
	if c, err := q.GetTgChat(ctx, tgID); err == nil {
		if c.Username != "" {
			return "@" + c.Username
		}
		if name := strings.TrimSpace(c.FirstName); name != "" {
			return name
		}
	}
	return fmt.Sprintf("tg %d", tgID)
}
