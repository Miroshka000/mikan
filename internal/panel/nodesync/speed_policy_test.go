package nodesync

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/db"
)

func TestPoliciesFUPAndBoostLifecycle(t *testing.T) {
	s, node, st, users, now := setup(t)
	ctx := context.Background()
	tariffs, _ := st.Q.ListTariffs(ctx)
	tr := tariffs[1]

	fupRaw, err := domain.EncodeFUP(&domain.FUPConfig{
		WindowMinutes: 60,
		Tiers:         []domain.FUPTier{{ThresholdBytes: 1000, SpeedMbps: 15}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.ExecContext(ctx, "UPDATE tariffs SET speed_limit = 100, fup = $1 WHERE id = $2", fupRaw.String, tr.ID); err != nil {
		t.Fatal(err)
	}
	u, err := users.Create(ctx, domain.CreateInput{Name: "fupuser", TariffID: tr.ID})
	if err != nil {
		t.Fatal(err)
	}

	policyOf := func() nodeapi.Policy {
		t.Helper()
		s.m.changes.Add(1)
		snap, err := s.m.snapshot(ctx, s.id)
		if err != nil {
			t.Fatal(err)
		}
		defer s.m.unpin(s.id)
		_, ps, owners, _ := s.policiesFrom(snap)
		for _, p := range ps {
			if owners[p.Slot] == u.ID {
				return p
			}
		}
		t.Fatal("user policy not found")
		return nodeapi.Policy{}
	}

	// Base speed = 100 Mbps.
	if p := policyOf(); p.SpeedMbps != 100 {
		t.Fatalf("base speed expected 100, got %d", p.SpeedMbps)
	}

	// Batch traffic past FUP threshold -> Policy.SpeedMbps drops to 15 Mbps.
	s.m.recordSpeedOutcome(domain.TrafficOutcome{
		UserTraffic: map[int64]domain.TrafficDelta{u.ID: {Main: 1200}},
	}, *now)
	if p := policyOf(); p.SpeedMbps != 15 {
		t.Fatalf("FUP tier speed expected 15, got %d", p.SpeedMbps)
	}

	// Editing tariff FUP tier speed and cooldown must keep the rolling window and apply the new cap immediately.
	cd15 := 15
	editedFUP, err := domain.EncodeFUP(&domain.FUPConfig{
		WindowMinutes:   60,
		CooldownMinutes: &cd15,
		Tiers:           []domain.FUPTier{{ThresholdBytes: 1000, SpeedMbps: 10}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.ExecContext(ctx, "UPDATE tariffs SET fup = $1 WHERE id = $2", editedFUP.String, tr.ID); err != nil {
		t.Fatal(err)
	}
	if p := policyOf(); p.SpeedMbps != 10 {
		t.Fatalf("editing tariff FUP cooldown/tier must keep window and apply 10 Mbps, got %d", p.SpeedMbps)
	}

	// Active boost overrides FUP -> Policy.SpeedMbps jumps to 250 Mbps.
	dur := int64(10)
	if _, err := users.GrantBoost(ctx, u.ID, domain.BoostGrantInput{SpeedMbps: 250, DurationMinutes: &dur}); err != nil {
		t.Fatal(err)
	}
	if p := policyOf(); p.SpeedMbps != 250 {
		t.Fatalf("boost must override FUP: got %d, want 250", p.SpeedMbps)
	}

	// After boost expires, maintainSpeed cleans it up and speed returns to FUP tier (10 Mbps).
	*now = now.Add(11 * time.Minute)
	s.m.maintainSpeed(ctx, *now)
	if _, err := st.Q.GetUserBoost(ctx, u.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expired boost must be deleted by maintainSpeed, err=%v", err)
	}
	if p := policyOf(); p.SpeedMbps != 10 {
		t.Fatalf("after boost expiry FUP speed expected 10, got %d", p.SpeedMbps)
	}

	// After 70 more minutes (window + 15m cooldown), maintainSpeed relaxes tracked user back to 100 Mbps.
	*now = now.Add(70 * time.Minute)
	s.m.maintainSpeed(ctx, *now)
	if p := policyOf(); p.SpeedMbps != 100 {
		t.Fatalf("after FUP window & cooldown speed expected 100, got %d", p.SpeedMbps)
	}

	// Regression: widening window (5 -> 60m) after the 5m track aged out and was pruned must
	// still refill historical rows from fup_traffic_minute.
	cd0 := 0
	fup5, err := domain.EncodeFUP(&domain.FUPConfig{
		WindowMinutes: 5, CooldownMinutes: &cd0,
		Tiers: []domain.FUPTier{{ThresholdBytes: 1000, SpeedMbps: 15}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.ExecContext(ctx, "UPDATE tariffs SET fup = $1 WHERE id = $2", fup5.String, tr.ID); err != nil {
		t.Fatal(err)
	}
	_ = policyOf()
	if err := st.TxRC(ctx, func(q *db.Queries) error {
		out, err := domain.CountTraffic(ctx, q, domain.TrafficBatch{
			Main:     map[int64]domain.Bytes{u.ID: {Down: 1200}},
			FUPUsers: map[int64]bool{u.ID: true},
		}, *now)
		if err != nil {
			return err
		}
		s.m.recordSpeedOutcome(out, *now)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Advance 10 minutes: 5m track ages out and is pruned from SpeedTracker.
	*now = now.Add(10 * time.Minute)
	s.m.maintainSpeed(ctx, *now)
	if p := policyOf(); p.SpeedMbps != 100 {
		t.Fatalf("after 5m window aged out expected 100, got %d", p.SpeedMbps)
	}
	// Widen window to 60m: the 1200 bytes from 10m ago are back inside the window and must refill.
	fup60, err := domain.EncodeFUP(&domain.FUPConfig{
		WindowMinutes: 60, CooldownMinutes: &cd0,
		Tiers: []domain.FUPTier{{ThresholdBytes: 1000, SpeedMbps: 15}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.ExecContext(ctx, "UPDATE tariffs SET fup = $1 WHERE id = $2", fup60.String, tr.ID); err != nil {
		t.Fatal(err)
	}
	if p := policyOf(); p.SpeedMbps != 15 {
		t.Fatalf("widening 5m -> 60m after track pruned must refill 1200 bytes and apply 15 Mbps, got %d", p.SpeedMbps)
	}

	// Regression: after a panel restart, before either warmup or the first snapshot publishes
	// FUP eligibility, pullCounters must leave counters_seq untouched so the batch is re-offered
	// once eligibility is published and records its fup_traffic_minute rows.
	s.m.speed = domain.NewSpeedTracker()
	s.m.storeInterval = 0
	s.posKnown = false
	slots, err := st.Q.ListSlotUsers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var userSlot string
	for _, sl := range slots {
		if sl.UserID == u.ID {
			userSlot = sl.SlotName
			break
		}
	}
	*now = now.Add(2 * time.Hour)
	node.batch = nodeapi.Counters{
		Epoch: "restart-epoch",
		Seq:   1,
		Slots: map[string]nodeapi.Traffic{userSlot: {Down: 1500}},
	}
	s.pullCounters(ctx)
	if len(node.acked) != 0 {
		t.Fatalf("batch must not be acked before FUP eligibility is published: acked=%v", node.acked)
	}
	if _, err := st.Q.GetNodeState(ctx, stateKeyOf("counters_epoch", s.id)); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("counters_epoch must stay unset before FUP eligibility is published, err=%v", err)
	}
	// Publish eligibility via WarmupActive, then pull again: batch commits and records FUP usage.
	if _, err := s.m.speed.WarmupActive(ctx, st.Q, *now); err != nil {
		t.Fatal(err)
	}
	s.pullCounters(ctx)
	fup60Cfg := domain.FUPConfig{
		WindowMinutes: 60, CooldownMinutes: &cd0,
		Tiers: []domain.FUPTier{{ThresholdBytes: 1000, SpeedMbps: 15}},
	}
	if got := s.m.speed.ResolveEffectiveSpeed(u, &fup60Cfg, nil, *now).FUPWindowUsed; got != 1500 {
		t.Fatalf("after eligibility published, batch must record 1500 FUP bytes, got %d", got)
	}
}
