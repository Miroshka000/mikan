package billing

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/events"
	"mikan/internal/panel/promo"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
)

// discounted is an open invoice of account 555 with a discount that runs out in 30 seconds.
func (e *env) discounted(provider string) db.Payment {
	e.t.Helper()
	ctx := context.Background()
	pc, err := e.st.Q.CreatePromoCode(ctx, db.CreatePromoCodeParams{Code: "SHORT", Type: "percent", Value: 10,
		PerUserLimit: 1, DiscountTtl: 30, TariffIds: "[]", Enabled: 1, CreatedAt: e.now.Unix()})
	must(e.t, err)
	e.s.d.Promo = promo.New(e.st, func() time.Time { return e.now })
	p, err := e.s.Invoice(ctx, InvoiceRequest{TgID: 555, TariffID: e.sale.ID, Provider: provider, PromoCode: pc.Code})
	must(e.t, err)
	return p
}

// A late discounted payment that went back is told refunded once, whoever closes it first: the
// panel that sent the money back, or Telegram's word of the refund.
func TestLateRefundIsToldOnce(t *testing.T) {
	const charge = "late-charge"
	for _, c := range []struct {
		name    string
		prepare func(e *env)
		pay     func(e *env, p db.Payment) error
		want    []string
	}{
		{"the panel is first", func(*env) {}, nil, []string{events.PaymentCreated, events.PaymentRefunded}},
		{"Telegram is first", func(e *env) {
			e.tg.onRefund = func() { must(e.t, e.s.StarsRefunded(e.t.Context(), 555, charge)) }
		}, nil, []string{events.PaymentCreated, events.PaymentRefunded}},
		{"the refund is not taken for a day", func(e *env) { e.tg.refundErr = errors.New("Telegram unavailable") },
			func(e *env, p db.Payment) error {
				if err := e.s.StarsPaid(e.t.Context(), 555, p.Payload, charge, p.Currency, p.Amount); err == nil {
					return errors.New("the refund went through")
				}
				e.now = e.now.Add(pendingTTL)
				e.s.Reconcile(e.t.Context())
				e.tg.refundErr = nil
				return nil
			}, []string{events.PaymentCreated, events.PaymentExpired, events.PaymentRefunded}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			hub := events.NewHub()
			e.s.d.Events = hub
			p := e.discounted(Stars)
			c.prepare(e)
			e.now = e.now.Add(31 * time.Second)
			woken := hub.Wait()
			if c.pay != nil {
				must(t, c.pay(e, p))
				woken = hub.Wait()
				e.s.Reconcile(t.Context())
			} else {
				must(t, e.s.StarsPaid(t.Context(), 555, p.Payload, charge, p.Currency, p.Amount))
			}
			select {
			case <-woken:
			default:
				t.Error("a waiting reader is not woken")
			}
			must(t, e.s.StarsRefunded(t.Context(), 555, charge))
			e.s.Reconcile(t.Context())
			if got := typesOf(e.events()); !slices.Equal(got, c.want) {
				t.Fatalf("told %v, want %v", got, c.want)
			}
			want := paymentOf(p)
			if told := e.told(events.PaymentRefunded); told[0].Payment != want || told[0].UserID != 0 || told[0].TgID != 555 {
				t.Fatalf("told %+v, want %+v", told[0], want)
			}
		})
	}
}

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
