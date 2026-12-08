package billing

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/promo"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
)

// A late refund that failed is tried again by the reconcile pass from its mark on the
// payment. A mark the database did not take, or a claim it did not let go, is told in the
// log: without the mark the refund is never tried again, and nothing else would say so.
func TestLateRefundStepsNotTakenAreLogged(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	pc, err := e.st.Q.CreatePromoCode(ctx, db.CreatePromoCodeParams{Code: "UNMARKED", Type: "percent", Value: 10,
		Currency: "XTR", PerUserLimit: 1, DiscountTtl: 30, TariffIds: "[]", Enabled: 1, CreatedAt: e.now.Unix()})
	must(t, err)
	e.s.d.Promo = promo.New(e.st, func() time.Time { return e.now })
	p, err := e.s.Invoice(ctx, InvoiceRequest{TgID: 555, TariffID: e.sale.ID, Provider: Stars, PromoCode: pc.Code})
	must(t, err)
	e.now = e.now.Add(31 * time.Second)
	e.tg.refundErr = errors.New("Telegram unavailable")
	faulty, err := storetest.WithFault(ctx, e.st, func(query string) error {
		if strings.HasPrefix(query, "-- name: SetPaymentError ") || strings.HasPrefix(query, "-- name: ReleaseLatePromoRefundClaim ") {
			return errors.New("disk full")
		}
		return nil
	})
	must(t, err)
	defer faulty.Close()
	e.s.d.Store = faulty
	if err := e.s.StarsPaid(ctx, 555, p.Payload, "late-charge", p.Currency, p.Amount); err == nil || !strings.Contains(err.Error(), "Telegram unavailable") {
		t.Fatalf("a refund Telegram did not take: %v", err)
	}
	for _, want := range []string{"billing: late promo refund not marked failed", "billing: late promo refund claim not released",
		"payment=" + strconv.FormatInt(p.ID, 10), "disk full"} {
		if !strings.Contains(e.logs.String(), want) {
			t.Errorf("no %q in the log: %s", want, e.logs.String())
		}
	}
}
