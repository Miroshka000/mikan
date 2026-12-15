package billing

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"mikan/internal/panel/domain"
)

func TestRefundRestoresFUPAndBoostOverrides(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	u := e.subscriber(10 * 24 * 3600)

	off := &domain.UserFUPConfig{Mode: domain.PolicyModeOff}
	offBoost := &domain.UserBoostConfig{Mode: domain.PolicyModeOff}
	var err error
	if u, err = e.s.d.Users.Update(ctx, u.ID, domain.Patch{FUP: off, Boost: offBoost}); err != nil {
		t.Fatal(err)
	}

	p := e.buy(u.ID, "ch-speed-revert")
	afterBuy := e.user(u.ID)
	if afterBuy.Fup.Valid || afterBuy.Boost.Valid {
		t.Fatalf("purchase must reset user fup/boost overrides: fup=%v boost=%v", afterBuy.Fup, afterBuy.Boost)
	}

	rv, err := e.s.Refund(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !rv.TariffRestored {
		t.Fatalf("expected tariff restored on refund: %+v", rv)
	}
	restored := e.user(u.ID)
	if domain.DecodeUserFUP(restored.Fup).Mode != domain.PolicyModeOff || domain.DecodeUserBoost(restored.Boost).Mode != domain.PolicyModeOff {
		t.Fatalf("refund must restore prior fup/boost overrides: fup=%v boost=%v", restored.Fup, restored.Boost)
	}
}

func TestRefundRemovesPaymentAutoBoostAndKeepsManualBoost(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	u := e.subscriber(10 * 24 * 3600)

	dur := int64(60)
	boostJSON, err := domain.EncodeTariffBoost(&domain.TariffBoostConfig{
		Unlimited: true, DurationMinutes: dur, Triggers: domain.BoostTriggers{OnRenew: true, OnSwitch: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.DB.ExecContext(ctx, "UPDATE tariffs SET speed_limit = 100, boost = $1 WHERE id = $2", boostJSON.String, e.sale.ID); err != nil {
		t.Fatal(err)
	}

	// Purchase grants the tariff's auto-boost; immediate refund must remove it.
	p1 := e.buy(u.ID, "ch-boost-refund-1")
	if b, err := e.st.Q.GetUserBoost(ctx, u.ID); err != nil || b.Source != domain.BoostSourceTariff {
		t.Fatalf("expected tariff auto-boost after purchase: %+v %v", b, err)
	}
	if _, err := e.s.Refund(ctx, p1.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.Q.GetUserBoost(ctx, u.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("refund must remove payment's auto-boost, err=%v", err)
	}

	// If an admin later grants a manual boost, refunding the payment must preserve the manual boost.
	p2 := e.buy(u.ID, "ch-boost-refund-2")
	if _, err := e.s.d.Users.GrantBoost(ctx, u.ID, domain.BoostGrantInput{Unlimited: true, DurationMinutes: &dur}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.Refund(ctx, p2.ID); err != nil {
		t.Fatal(err)
	}
	if b, err := e.st.Q.GetUserBoost(ctx, u.ID); err != nil || b.Source != domain.BoostSourceManual {
		t.Fatalf("refund must preserve later manual boost: %+v %v", b, err)
	}
}
