package domain

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
)

func TestFUPBoostLifecycleWarmupAndSetBasedReset(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, users, ch := setup(t, &now)
	ctx := context.Background()
	tariffs, _ := st.Q.ListTariffs(ctx)
	tr := tariffs[1]

	fupCfg := FUPConfig{
		WindowMinutes: 60,
		Tiers:         []FUPTier{{ThresholdBytes: 5 * GiB, SpeedMbps: 20}},
	}
	fupRaw, err := EncodeFUP(&fupCfg)
	if err != nil {
		t.Fatal(err)
	}
	boostRaw, err := EncodeTariffBoost(&TariffBoostConfig{
		SpeedMbps: 200, DurationMinutes: 60, VolumeBytes: 2 * GiB, ExcludeFUP: true,
		Triggers: BoostTriggers{OnCreate: true, OnReset: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	tr, err = st.Q.UpdateTariff(ctx, db.UpdateTariffParams{
		Name: tr.Name, TrafficLimit: tr.TrafficLimit, DurationDays: tr.DurationDays,
		DeviceLimit: sql.NullInt64{Int64: 3, Valid: true}, IpLimit: sql.NullInt64{Int64: 5, Valid: true},
		SpeedLimit: sql.NullInt64{Int64: 100, Valid: true}, ResetStrategy: tr.ResetStrategy,
		PriceLabel: tr.PriceLabel, Sort: tr.Sort, ID: tr.ID, Fup: fupRaw, Boost: boostRaw,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Create triggers on_create auto-boost.
	u, err := users.Create(ctx, CreateInput{Name: "alice", TariffID: tr.ID})
	if err != nil {
		t.Fatal(err)
	}
	b, err := st.Q.GetUserBoost(ctx, u.ID)
	if err != nil || b.Source != BoostSourceTariff || b.SpeedMbps != 200 {
		t.Fatalf("on_create auto-boost missing: %+v %v", b, err)
	}

	// Manual 7-day boost is preserved when a shorter 60m tariff reset trigger fires.
	longDur := int64(7 * 24 * 60)
	if _, err := users.GrantBoost(ctx, u.ID, BoostGrantInput{SpeedMbps: 300, DurationMinutes: &longDur}); err != nil {
		t.Fatal(err)
	}
	if err := st.TxRC(ctx, func(q *db.Queries) error { return startPeriods(ctx, q, []int64{u.ID}, now) }); err != nil {
		t.Fatal(err)
	}
	b, err = st.Q.GetUserBoost(ctx, u.ID)
	if err != nil || b.Source != BoostSourceManual || b.SpeedMbps != 300 {
		t.Fatalf("longer manual boost must survive tariff reset trigger: %+v %v", b, err)
	}

	// Revoking manual boost lets set-based startPeriods grant the tariff reset boost.
	if removed, err := users.RevokeBoost(ctx, u.ID); err != nil || !removed {
		t.Fatalf("revoke boost: %v %v", removed, err)
	}
	if err := st.TxRC(ctx, func(q *db.Queries) error { return startPeriods(ctx, q, []int64{u.ID}, now) }); err != nil {
		t.Fatal(err)
	}
	b, err = st.Q.GetUserBoost(ctx, u.ID)
	if err != nil || b.Source != BoostSourceTariff || b.SpeedMbps != 200 {
		t.Fatalf("set-based startPeriods must grant on_reset boost: %+v %v", b, err)
	}

	// ApplyTariffToAll(speed) resets per-user FUP override back to inherit.
	if _, err := users.Update(ctx, u.ID, Patch{FUP: &UserFUPConfig{Mode: PolicyModeOff}}); err != nil {
		t.Fatal(err)
	}
	if _, err := users.ApplyTariffToAll(ctx, tr.ID, TariffParts{Speed: true}); err != nil {
		t.Fatal(err)
	}
	u, _ = st.Q.GetUser(ctx, u.ID)
	if u.Fup.Valid || u.Boost.Valid {
		t.Fatalf("ApplyTariffToAll(speed) must reset user overrides: fup=%v boost=%v", u.Fup, u.Boost)
	}

	// Manual boost capped by volume (1000 bytes) + exclude_fup=true.
	dur, vol := int64(60), int64(1000)
	if _, err := users.GrantBoost(ctx, u.ID, BoostGrantInput{SpeedMbps: 150, DurationMinutes: &dur, VolumeBytes: &vol, ExcludeFUP: true}); err != nil {
		t.Fatal(err)
	}
	if ch.policies == 0 {
		t.Fatal("granting boost must notify nodes")
	}
	var out TrafficOutcome
	fupSet := map[int64]bool{u.ID: true}
	if err := st.TxRC(ctx, func(q *db.Queries) error {
		var err error
		out, err = CountTraffic(ctx, q, TrafficBatch{Main: map[int64]Bytes{u.ID: {Up: 100, Down: 300}}, FUPUsers: fupSet}, now)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if !out.ExcludeFUP[u.ID] || out.BoostChanged {
		t.Fatalf("unexpected outcome after partial spend: %+v", out)
	}
	if err := st.TxRC(ctx, func(q *db.Queries) error {
		var err error
		out, err = CountTraffic(ctx, q, TrafficBatch{Main: map[int64]Bytes{u.ID: {Up: 200, Down: 500}}, FUPUsers: fupSet}, now)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if !out.BoostChanged {
		t.Fatalf("exhausting boost must mark BoostChanged=true: %+v", out)
	}
	if _, err := st.Q.GetUserBoost(ctx, u.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("exhausted boost must be deleted, err=%v", err)
	}

	// WarmupActive must exclude boost-excluded traffic and restore post-boost traffic only for FUP users.
	tracker := NewSpeedTracker()
	if _, err := tracker.WarmupActive(ctx, st.Q, now); err != nil {
		t.Fatal(err)
	}
	if got := tracker.ResolveSpeed(u, &fupCfg, nil, now).FUPWindowUsed; got != 0 {
		t.Fatalf("boost-excluded traffic must not warm up FUP, got %d", got)
	}
	if err := st.TxRC(ctx, func(q *db.Queries) error {
		_, err := CountTraffic(ctx, q, TrafficBatch{Main: map[int64]Bytes{u.ID: {Up: 250, Down: 750}}, FUPUsers: fupSet}, now)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	tracker2 := NewSpeedTracker()
	if _, err := tracker2.WarmupActive(ctx, st.Q, now); err != nil {
		t.Fatal(err)
	}
	if got := tracker2.ResolveSpeed(u, &fupCfg, nil, now).FUPWindowUsed; got != 1000 {
		t.Fatalf("warmed window bytes = %d, want 1000", got)
	}

	// Non-FUP traffic batch (FUPUsers == nil) writes zero fup_traffic_minute rows.
	u2, err := users.Create(ctx, CreateInput{Name: "nofup", TariffID: tariffs[0].ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.TxRC(ctx, func(q *db.Queries) error {
		_, err := CountTraffic(ctx, q, TrafficBatch{Main: map[int64]Bytes{u2.ID: {Down: 5000}}}, now)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var cnt int
	if err := st.DB.QueryRowContext(ctx, "SELECT count(*) FROM fup_traffic_minute WHERE user_id = $1", u2.ID).Scan(&cnt); err != nil {
		t.Fatal(err)
	}
	if cnt != 0 {
		t.Fatalf("non-FUP user must not get fup_traffic_minute rows, got %d", cnt)
	}

	// Changing speed_limit on a user with stored custom FUP/boost overrides must not be blocked.
	customFUP := &UserFUPConfig{Mode: PolicyModeCustom, FUP: &FUPConfig{WindowMinutes: 60, Tiers: []FUPTier{{ThresholdBytes: 1000, SpeedMbps: 50}}}}
	customBoost := &UserBoostConfig{Mode: PolicyModeCustom, Boost: &TariffBoostConfig{SpeedMbps: 150, DurationMinutes: dur, Triggers: BoostTriggers{OnRenew: true}}}
	if _, err := users.Update(ctx, u.ID, Patch{FUP: customFUP, Boost: customBoost}); err != nil {
		t.Fatal(err)
	}
	s40 := int64(40)
	if _, err := users.Update(ctx, u.ID, Patch{SpeedLimit: &s40}); err != nil {
		t.Fatalf("lowering speed below stored custom FUP tier must succeed: %v", err)
	}
	if _, err := users.Update(ctx, u.ID, Patch{ClearSpeedLimit: true}); err != nil {
		t.Fatalf("clearing speed with stored custom finite boost must succeed: %v", err)
	}

	// Re-applying the user's own tariff must fire OnRenew (not OnSwitch).
	switchOnly, err := EncodeTariffBoost(&TariffBoostConfig{Unlimited: true, DurationMinutes: dur, Triggers: BoostTriggers{OnSwitch: true}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.ExecContext(ctx, "UPDATE tariffs SET boost = $1 WHERE id = $2", switchOnly.String, tr.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := users.Update(ctx, u.ID, Patch{TariffID: &tr.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Q.GetUserBoost(ctx, u.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("re-applying same tariff must not trigger OnSwitch boost, err=%v", err)
	}
}

// A batch stored while the warmup reads the users is in the history rows the warmup reads
// next, whether it is stamped with the warmup's minute or a later one, and the warmup must
// count it once: counted twice, it would throttle a client still under its threshold; lost,
// it would leave one over its threshold unthrottled.
func TestWarmupCountsBatchStoredWhileUsersAreReadOnce(t *testing.T) {
	for _, tc := range []struct {
		name  string
		after time.Duration // how long after the warmup's now the batch is stamped
	}{
		{"same minute", 0},
		{"next minute", time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Unix(1_800_000_000, 0)
			st, users, _ := setup(t, &now)
			ctx := context.Background()
			tariffs, _ := st.Q.ListTariffs(ctx)
			tf := tariffs[1]
			cfg := FUPConfig{WindowMinutes: 60, Tiers: []FUPTier{{ThresholdBytes: 1000, SpeedMbps: 15}}}
			fupRaw, err := EncodeFUP(&cfg)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.Q.UpdateTariff(ctx, db.UpdateTariffParams{
				Name: tf.Name, TrafficLimit: tf.TrafficLimit, DurationDays: tf.DurationDays,
				DeviceLimit: tf.DeviceLimit, IpLimit: tf.IpLimit,
				SpeedLimit: sql.NullInt64{Int64: 100, Valid: true}, ResetStrategy: tf.ResetStrategy,
				PriceLabel: tf.PriceLabel, Sort: tf.Sort, ID: tf.ID, Fup: fupRaw,
			}); err != nil {
				t.Fatal(err)
			}
			created, err := users.Create(ctx, CreateInput{Name: "alice", TariffID: tf.ID})
			if err != nil {
				t.Fatal(err)
			}
			u, err := st.Q.GetUser(ctx, created.ID)
			if err != nil {
				t.Fatal(err)
			}
			tracker := NewSpeedTracker()
			// The first snapshot has published the map, so batches are recorded while the warmup runs.
			if err := tracker.SyncConfigs(ctx, st.Q, map[int64]FUPConfig{u.ID: cfg}, now); err != nil {
				t.Fatal(err)
			}
			store := func(bytes int64, at time.Time) {
				if err := st.Q.AddFUPTrafficMinuteBatch(ctx, db.AddFUPTrafficMinuteBatchParams{
					UserIds: []int64{u.ID}, Minute: at.Unix() / 60, MainBytes: []int64{bytes}, AllBytes: []int64{bytes},
				}); err != nil {
					t.Fatal(err)
				}
				tracker.RecordAndEvaluate(u.ID, bytes, 0, at)
			}
			store(300, now)
			at := now.Add(tc.after)
			stored := false
			faulty, err := storetest.WithFault(ctx, st, func(query string) error {
				if !stored && strings.HasPrefix(query, "-- name: ListUsers ") {
					stored = true
					store(400, at) // committed and recorded while the warmup reads the users
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			defer faulty.Close()
			if _, err := tracker.WarmupActive(ctx, faulty.Q, now); err != nil {
				t.Fatal(err)
			}
			if !stored {
				t.Fatal("the warmup did not read the users")
			}
			if s := tracker.ResolveSpeed(u, &cfg, nil, at); s.FUPWindowUsed != 700 || s.Mode != SpeedModeNormal {
				t.Fatalf("700 bytes under a threshold of 1000 must count once and leave the client unthrottled: %+v", s)
			}
			store(400, at)
			if s := tracker.ResolveSpeed(u, &cfg, nil, at); s.FUPWindowUsed != 1100 || s.Mode != SpeedModeFUP {
				t.Fatalf("1100 bytes over a threshold of 1000 must throttle the client: %+v", s)
			}
		})
	}
}
