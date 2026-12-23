package billing

import (
	"context"
	"errors"
	"strconv"
	"time"

	"mikan/internal/panel/action"
	"mikan/internal/panel/events"
	"mikan/internal/panel/events/feed"
	"mikan/internal/panel/store/db"
)

// The objects an addon makes in the shop, as action.Created names them.
const (
	objectPayment = "payment"
	objectTopup   = "topup"
)

// paymentOf is what every event of p tells of it.
func paymentOf(p db.Payment) events.Payment {
	return events.Payment{PaymentID: p.ID, Kind: p.Kind, Provider: p.Provider, Amount: p.Amount, Currency: p.Currency,
		TariffID: p.TariffID.Int64, TariffName: p.TariffName, PackageID: p.PackageID.Int64, TermDays: p.TermDays.Int64, Offer: offerOf(p)}
}

// emitPayment writes a payment's event in the caller's transaction, once per payment and type.
// data is paymentOf(p) with what this very event says besides.
func emitPayment(ctx context.Context, q *db.Queries, now time.Time, typ string, p db.Payment, userID int64, data events.Payment) error {
	return feed.Emit(ctx, q, now, typ, userID, p.TgID, data, paymentKey(typ, p.ID))
}

func paymentKey(typ string, id int64) string { return typ + ":" + strconv.FormatInt(id, 10) }

// emitPaid tells that p was applied to subscription userID; created: it made it.
func emitPaid(ctx context.Context, q *db.Queries, now time.Time, p db.Payment, userID int64, created bool) error {
	data := paymentOf(p)
	data.Created = created
	return emitPayment(ctx, q, now, events.PaymentPaid, p, userID, data)
}

// emitRefunded tells that the money of p went back; userID is the subscription it had gone to, 0
// for none, disabled: that one was turned off, and byHand: the admin returned the money
// themselves.
func emitRefunded(ctx context.Context, q *db.Queries, now time.Time, p db.Payment, userID int64, disabled, byHand bool) error {
	data := paymentOf(p)
	data.Disabled, data.ByHand = disabled, byHand
	return emitPayment(ctx, q, now, events.PaymentRefunded, p, userID, data)
}

// emitCreated tells that p was made, in the transaction that makes it: the events, and whoever
// reckons the call (action.Created).
func emitCreated(ctx context.Context, q *db.Queries, now time.Time, p db.Payment) error {
	action.Created(ctx, objectPayment, p.ID)
	data := paymentOf(p)
	if p.Provider != Balance { // the balance pays at once: there is no invoice to run out
		data.ExpiresAt = p.CreatedAt + int64(pendingTTL/time.Second)
	}
	return emitPayment(ctx, q, now, events.PaymentCreated, p, p.UserID.Int64, data)
}

// emitFailed tells that p failed, in the transaction that moved it from pending: a web order
// tried again may fail once more, for another reason.
func emitFailed(ctx context.Context, q *db.Queries, now time.Time, p db.Payment, reason string) error {
	data := paymentOf(p)
	data.Reason = reason
	return feed.Emit(ctx, q, now, events.PaymentFailed, p.UserID.Int64, p.TgID, data, paymentKey(events.PaymentFailed, p.ID)+":"+reason)
}

// failReason is why an invoice that did not open failed, for the events: the cause's own words
// are the admin's alone (keepPaymentError).
func failReason(cause error) string {
	if _, refused := adapterRefusal(cause); refused || errors.Is(cause, ErrBalanceLow) {
		return events.FailedDeclined
	}
	return events.FailedError
}

// expiredItem is the event of p, which nobody paid in time.
func expiredItem(p db.Payment) feed.Item {
	return feed.Item{Type: events.PaymentExpired, UserID: p.UserID.Int64, TgID: p.TgID, Data: paymentOf(p), Dedupe: paymentKey(events.PaymentExpired, p.ID)}
}

// emitTopupSent tells that a top-up waits for the admin, as a payment made. Its id is of the
// top-ups, which are numbered apart from the payments.
func emitTopupSent(ctx context.Context, q *db.Queries, now time.Time, t db.Topup) error {
	return feed.Emit(ctx, q, now, events.PaymentCreated, 0, t.TgID, events.Payment{PaymentID: t.ID, Kind: KindTopup, Provider: Balance,
		Amount: t.Amount, Currency: t.Currency}, paymentKey(events.PaymentCreated+":"+KindTopup, t.ID))
}

// emitTrialNotGiven tells that the trial payment p cannot be given, once per payment. refund
// is events.RefundedAuto or events.RefundedManually.
func emitTrialNotGiven(ctx context.Context, q *db.Queries, now time.Time, p db.Payment, refund string) error {
	return feed.Emit(ctx, q, now, events.TrialNotGiven, 0, p.TgID, events.NotGiven{PaymentID: p.ID, Provider: p.Provider, Amount: p.Amount,
		Currency: p.Currency, TariffID: p.TariffID.Int64, TermDays: p.TermDays.Int64, Reason: events.TrialUsed, Refund: refund},
		events.TrialNotGiven+":"+strconv.FormatInt(p.ID, 10))
}

// emitTrialStarted tells that tgID took its trial as subscription u; paid is the payment that
// bought it, 0 for the free trial. Once per subscription.
func emitTrialStarted(ctx context.Context, q *db.Queries, now time.Time, userID, tgID, tariffID, paid int64) error {
	return feed.Emit(ctx, q, now, events.TrialStarted, userID, tgID, events.Trial{TariffID: tariffID, Paid: paid != 0, PaymentID: paid},
		events.TrialStarted+":"+strconv.FormatInt(userID, 10))
}
