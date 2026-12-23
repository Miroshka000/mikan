package api

import (
	"context"
	"net/http"
	"testing"
	"time"
)

func TestCustomUserWithoutTariff(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	h, st, _ := lifecycleEnv(t, &now)
	ctx := context.Background()

	limit := int64(25 << 30)
	devices := int64(3)
	speed := int64(100)
	reset := "month_start"
	exp := now.Add(36*time.Hour + 17*time.Minute).Truncate(time.Second)

	var in createUserInput
	in.Body.Name = "NoTariff"
	in.Body.TrafficLimit = &limit
	in.Body.DeviceLimit = &devices
	in.Body.SpeedLimit = &speed
	in.Body.ResetStrategy = &reset
	in.Body.ExpiresAt = &exp

	created, err := h.createUser(ctx, &in)
	if err != nil {
		t.Fatalf("create user without tariff: %v", err)
	}
	u := created.Body
	if u.TariffID != nil {
		t.Errorf("tariff_id = %v, want nil", *u.TariffID)
	}
	if u.TrafficLimit == nil || *u.TrafficLimit != limit {
		t.Errorf("traffic_limit = %v, want %d", u.TrafficLimit, limit)
	}
	if u.ResetStrategy != reset {
		t.Errorf("reset_strategy = %q, want %q", u.ResetStrategy, reset)
	}
	if u.ExpiresAt == nil || !u.ExpiresAt.Equal(exp) {
		t.Errorf("expires_at = %v, want %v", u.ExpiresAt, exp)
	}

	// Providing both term_days and expires_at is refused.
	days := int64(10)
	var bad createUserInput
	bad.Body.Name = "Conflict"
	bad.Body.TermDays = &days
	bad.Body.ExpiresAt = &exp
	if _, err := h.createUser(ctx, &bad); err == nil {
		t.Fatal("expected error when both term_days and expires_at are provided")
	} else if status, loc, code := refusalOf(err); status != http.StatusUnprocessableEntity || loc != "body.expires_at" || code != "expiry_conflict" {
		t.Errorf("got (%d, %s, %s), want (422, body.expires_at, expiry_conflict)", status, loc, code)
	}

	// Batch without tariff succeeds.
	var batchIn createUsersBatchInput
	batchIn.Body.Count = 2
	batchIn.Body.NamePattern = "custom-{n}"
	batchIn.Body.Start = 1
	batchIn.Body.TrafficLimit = &limit
	batchIn.Body.TermDays = &days
	batchOut, err := h.createUsersBatch(ctx, &batchIn)
	if err != nil {
		t.Fatalf("batch without tariff: %v", err)
	}
	if len(batchOut.Body.Users) != 2 {
		t.Fatalf("got %d users, want 2", len(batchOut.Body.Users))
	}

	// Template without tariff succeeds and round-trips tariff_id: null.
	var tplIn createUserTemplateInput
	tplIn.Body.Name = "NoTariffTpl"
	tplIn.Body.TrafficLimit = &limit
	tplOut, err := h.createUserTemplate(ctx, &tplIn)
	if err != nil {
		t.Fatalf("template without tariff: %v", err)
	}
	if tplOut.Body.TariffID != nil {
		t.Errorf("template tariff_id = %v, want nil", *tplOut.Body.TariffID)
	}

	// Detach tariff from an existing client via clear_tariff while keeping limits.
	var tariffID int64
	if err := st.DB.QueryRowContext(ctx, `INSERT INTO tariffs (name, traffic_limit, duration_days, created_at) VALUES ('Base', $1, 30, $2) RETURNING id`, limit, now.Unix()).Scan(&tariffID); err != nil {
		t.Fatal(err)
	}
	var withTariff createUserInput
	withTariff.Body.Name = "WithTariff"
	withTariff.Body.TariffID = tariffID
	u2, err := h.createUser(ctx, &withTariff)
	if err != nil {
		t.Fatalf("create user with tariff: %v", err)
	}
	var patch patchUserInput
	patch.ID = u2.Body.ID
	patch.Body.ClearTariff = true
	both := patch
	both.Body.TariffID = &tariffID
	if _, err := h.updateUser(ctx, &both); err == nil {
		t.Error("a tariff and none at once are taken")
	} else if status, loc, code := refusalOf(err); status != http.StatusUnprocessableEntity || loc != "body.clear_tariff" || code != "tariff_conflict" {
		t.Errorf("a tariff and none at once: (%d, %s, %s)", status, loc, code)
	}
	detached, err := h.updateUser(ctx, &patch)
	if err != nil {
		t.Fatalf("clear_tariff: %v", err)
	}
	if detached.Body.TariffID != nil {
		t.Errorf("detached tariff_id = %v, want nil", *detached.Body.TariffID)
	}
	if detached.Body.TrafficLimit == nil || *detached.Body.TrafficLimit != limit {
		t.Errorf("detached traffic_limit = %v, want %d", detached.Body.TrafficLimit, limit)
	}
}
