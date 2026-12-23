package v3store

import (
	"testing"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/events"
)

// What the events of money and codes are about is the payment, the top-up or the code itself:
// an installation with the selector own gets those of what it made, and a top-up is no payment
// of the same number.
func TestFeedGivesOwnPaymentsAndCodes(t *testing.T) {
	w := newFeedWorld(t)
	exec(t, w.st, `INSERT INTO addon_object_access (iid, kind, object_id, source, expires_at)
		VALUES ('subs', 'payment', '7', 'own', NULL), ('subs', 'topup', '8', 'own', NULL), ('subs', 'promocode', '9', 'own', NULL),
		  ('other', 'payment', '8', 'own', NULL)`)
	w.start()
	payment := func(typ, kind string, id int64) int64 {
		return w.emitData(typ, 0, 100, events.Payment{PaymentID: id, Kind: kind})
	}
	own := []int64{payment(events.PaymentCreated, "new", 7), payment(events.PaymentExpired, "new", 7), payment(events.PaymentCreated, "topup", 8)}
	payment(events.PaymentCreated, "topup", 7)
	payment(events.PaymentCreated, "new", 8)
	own = append(own, w.emitData(topup, 0, 100, events.Topup{TopupID: 8}))
	w.emitData(topup, 0, 100, events.Topup{TopupID: 7})
	own = append(own, w.emitData(events.PromoRedeemed, 0, 100, events.Promo{PromoID: 9}))
	w.emitData(events.PromoRedeemed, 0, 100, events.Promo{PromoID: 7})

	filter := v3auth.EventFilter{Own: []string{events.PaymentCreated, events.PaymentExpired, topup, events.PromoRedeemed}}
	wantBatch(t, "own payments, top-ups and codes", w.take(w.look(filter)), own...)
}

// The account a subscription moved from reaches an installation by its handle.
func TestFeedNamesTheAccountBefore(t *testing.T) {
	w := newFeedWorld(t)
	w.start()
	w.emitData(events.AccountLinked, 0, 100, events.Linked{Via: "transfer", FromTgID: 101})
	w.emitData(events.PaymentPaid, 0, 101, events.Payment{PaymentID: 7})
	batch := w.take(w.look(everything(events.AccountLinked, paid)))
	if len(batch.Events) != 2 {
		t.Fatalf("batch: %+v", batch)
	}
	if moved, before := batch.Events[0], batch.Events[1]; before.Account == "" || moved.FromAccount != before.Account || moved.Account == before.Account || before.FromAccount != "" {
		t.Fatalf("moved %+v, the account before %+v", moved, before)
	}
}
