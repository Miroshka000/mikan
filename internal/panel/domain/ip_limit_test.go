package domain

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"mikan/internal/panel/store/db"
)

func TestEffectiveIPLimitModes(t *testing.T) {
	u := db.User{
		DeviceMode:  DeviceModeBound,
		DeviceLimit: sql.NullInt64{Int64: 3, Valid: true},
		IpLimit:     sql.NullInt64{Int64: 5, Valid: true},
	}
	if got := EffectiveIPLimit(u); got != 5 {
		t.Fatalf("bound with ip_limit=5: got %d, want 5", got)
	}
	u.IpLimit = sql.NullInt64{}
	if got := EffectiveIPLimit(u); got != 0 {
		t.Fatalf("bound with ip_limit=NULL: got %d, want 0", got)
	}
	u.DeviceLimit = sql.NullInt64{}
	u.IpLimit = sql.NullInt64{Int64: 4, Valid: true}
	if got := EffectiveIPLimit(u); got != 4 {
		t.Fatalf("bound with device_limit=NULL ip_limit=4: got %d, want 4", got)
	}
	u.DeviceMode = DeviceModeOnline
	u.DeviceLimit = sql.NullInt64{Int64: 2, Valid: true}
	if got := EffectiveIPLimit(u); got != 2 {
		t.Fatalf("online with device_limit=2: got %d, want 2", got)
	}
}

func TestIPLimitApplyTariffPatchAndExtraDevices(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, users, _ := setup(t, &now)
	ctx := context.Background()
	tariffs, _ := st.Q.ListTariffs(ctx)
	tr := tariffs[1]

	tr, err := st.Q.UpdateTariff(ctx, db.UpdateTariffParams{
		Name: tr.Name, TrafficLimit: tr.TrafficLimit, DurationDays: tr.DurationDays,
		DeviceLimit: sql.NullInt64{Int64: 3, Valid: true}, IpLimit: sql.NullInt64{Int64: 5, Valid: true},
		SpeedLimit: tr.SpeedLimit, ResetStrategy: tr.ResetStrategy,
		PriceLabel: tr.PriceLabel, Sort: tr.Sort, ID: tr.ID,
	})
	if err != nil {
		t.Fatal(err)
	}

	u, err := users.Create(ctx, CreateInput{Name: "alice", TariffID: tr.ID})
	if err != nil {
		t.Fatal(err)
	}
	if !u.IpLimit.Valid || u.IpLimit.Int64 != 5 {
		t.Fatalf("new user ip_limit: %+v, want 5", u.IpLimit)
	}

	// Extra device increases both device_limit and ip_limit.
	until := sql.NullInt64{Int64: now.Add(24 * time.Hour).Unix(), Valid: true}
	u, err = st.Q.AddUserExtraDevice(ctx, db.AddUserExtraDeviceParams{ID: u.ID, Until: until, UpdatedAt: now.Unix()})
	if err != nil {
		t.Fatal(err)
	}
	if u.DeviceLimit.Int64 != 4 || u.IpLimit.Int64 != 6 || u.ExtraDevices != 1 {
		t.Fatalf("extra device must bump device_limit & ip_limit: dev=%v ip=%v extra=%d", u.DeviceLimit, u.IpLimit, u.ExtraDevices)
	}

	// ApplyTariffToAll(devices) preserves extra_devices on top of both device_limit and ip_limit.
	if _, err := st.DB.ExecContext(ctx, "UPDATE tariffs SET device_limit = 2, ip_limit = 4 WHERE id = $1", tr.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := users.ApplyTariffToAll(ctx, tr.ID, TariffParts{Devices: true}); err != nil {
		t.Fatal(err)
	}
	u, _ = st.Q.GetUser(ctx, u.ID)
	if u.DeviceLimit.Int64 != 3 || u.IpLimit.Int64 != 5 {
		t.Fatalf("ApplyTariffToAll must keep extra_devices: dev=%v ip=%v", u.DeviceLimit, u.IpLimit)
	}

	// Switching tariff via Patch retains unexpired extra_devices on both limits too.
	u, err = users.Update(ctx, u.ID, Patch{TariffID: &tr.ID})
	if err != nil {
		t.Fatal(err)
	}
	if u.DeviceLimit.Int64 != 3 || u.IpLimit.Int64 != 5 {
		t.Fatalf("patchTariff must keep unexpired extra_devices: dev=%v ip=%v", u.DeviceLimit, u.IpLimit)
	}

	// Re-applying the same tariff retains term-bound extra_devices (ExtraDevicesUntil IS NULL).
	if err := st.Q.SetUserExtraDevices(ctx, db.SetUserExtraDevicesParams{ExtraDevices: 1, Until: sql.NullInt64{}, ID: u.ID}); err != nil {
		t.Fatal(err)
	}
	u, err = users.Update(ctx, u.ID, Patch{TariffID: &tr.ID})
	if err != nil {
		t.Fatal(err)
	}
	if u.ExtraDevices != 1 || u.DeviceLimit.Int64 != 3 || u.IpLimit.Int64 != 5 {
		t.Fatalf("patchTariff on same tariff must keep term-bound extra_devices: extra=%d dev=%v ip=%v", u.ExtraDevices, u.DeviceLimit, u.IpLimit)
	}

	// Switching bound -> online -> bound keeps the stored ip_limit while online mode ignores it.
	online := DeviceModeOnline
	u, err = users.Update(ctx, u.ID, Patch{DeviceMode: &online})
	if err != nil {
		t.Fatal(err)
	}
	if !u.IpLimit.Valid || u.IpLimit.Int64 != 5 {
		t.Fatalf("online mode must keep stored ip_limit=5, got %+v", u.IpLimit)
	}
	if got := EffectiveIPLimit(u); got != 3 {
		t.Fatalf("online EffectiveIPLimit must use device_limit=3, got %d", got)
	}
	bound := DeviceModeBound
	u, err = users.Update(ctx, u.ID, Patch{DeviceMode: &bound})
	if err != nil {
		t.Fatal(err)
	}
	if !u.IpLimit.Valid || u.IpLimit.Int64 != 5 || EffectiveIPLimit(u) != 5 {
		t.Fatalf("returning to bound must restore effective ip_limit=5, got %+v (eff=%d)", u.IpLimit, EffectiveIPLimit(u))
	}
}
