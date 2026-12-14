package billing

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/db"
)

func TestRefundRestoresIPLimit(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	u := e.subscriber(10 * 24 * 3600)

	ip7 := int64(7)
	var err error
	if u, err = e.s.d.Users.Update(ctx, u.ID, domain.Patch{IPLimit: &ip7}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.DB.ExecContext(ctx, "UPDATE tariffs SET ip_limit = 3 WHERE id = $1", e.sale.ID); err != nil {
		t.Fatal(err)
	}

	p := e.buy(u.ID, "ch-ip-revert")
	afterBuy := e.user(u.ID)
	if !afterBuy.IpLimit.Valid || afterBuy.IpLimit.Int64 != 3 {
		t.Fatalf("purchase must apply sale tariff ip_limit=3: %+v", afterBuy.IpLimit)
	}

	rv, err := e.s.Refund(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !rv.TariffRestored {
		t.Fatalf("expected tariff restored on refund: %+v", rv)
	}
	restored := e.user(u.ID)
	if !restored.IpLimit.Valid || restored.IpLimit.Int64 != 7 {
		t.Fatalf("refund must restore prior ip_limit=7: %+v", restored.IpLimit)
	}
}

func TestRestorePreLimitsIP(t *testing.T) {
	now := int64(1_800_000_000)
	d2, d5 := int64(2), int64(5)

	// Unchanged pre-0.5.4.0 bound payment: ip_limit == set.DeviceLimit -> restore prior.DeviceLimit.
	uBound := db.User{DeviceMode: domain.DeviceModeBound, IpLimit: sql.NullInt64{Int64: 5, Valid: true}}
	par := domain.UserParams(uBound, now)
	restorePreLimitsIP(&par, uBound,
		&userState{DeviceMode: domain.DeviceModeBound, DeviceLimit: &d2},
		&userState{DeviceMode: domain.DeviceModeBound, DeviceLimit: &d5},
	)
	if !par.IpLimit.Valid || par.IpLimit.Int64 != 2 {
		t.Fatalf("unchanged legacy bound ip_limit: got %+v, want 2", par.IpLimit)
	}

	// Unchanged pre-0.5.4.0 bound->online payment: migrated ip_limit is NULL -> restore prior.DeviceLimit.
	uOnline := db.User{DeviceMode: domain.DeviceModeOnline}
	parOnline := domain.UserParams(uOnline, now)
	restorePreLimitsIP(&parOnline, uOnline,
		&userState{DeviceMode: domain.DeviceModeBound, DeviceLimit: &d2},
		&userState{DeviceMode: domain.DeviceModeOnline, DeviceLimit: &d5},
	)
	if !parOnline.IpLimit.Valid || parOnline.IpLimit.Int64 != 2 {
		t.Fatalf("unchanged legacy bound->online ip_limit: got %+v, want 2", parOnline.IpLimit)
	}

	// Admin edited ip_limit after migration (8 != 5): preserve 8.
	uEdited := db.User{DeviceMode: domain.DeviceModeBound, IpLimit: sql.NullInt64{Int64: 8, Valid: true}}
	parEdited := domain.UserParams(uEdited, now)
	restorePreLimitsIP(&parEdited, uEdited,
		&userState{DeviceMode: domain.DeviceModeBound, DeviceLimit: &d2},
		&userState{DeviceMode: domain.DeviceModeBound, DeviceLimit: &d5},
	)
	if !parEdited.IpLimit.Valid || parEdited.IpLimit.Int64 != 8 {
		t.Fatalf("admin-edited legacy ip_limit must stay 8, got %+v", parEdited.IpLimit)
	}

	// Old JSON without limits decodes with Limits == nil.
	var old userState
	if err := json.Unmarshal([]byte(`{"status":"active","device_limit":2}`), &old); err != nil || old.Limits != nil {
		t.Fatalf("legacy userState decode: %+v %v", old, err)
	}
}
