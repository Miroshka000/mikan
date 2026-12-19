package api

import (
	"context"
	"net/http"
	"slices"
	"testing"
	"time"

	"mikan/internal/panel/billing"
)

func TestPaymentSettingsTrialTestTGIDs(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	h, st, users := lifecycleEnv(t, &now)
	h.d.Billing = billing.New(billing.Deps{Store: st, Settings: h.d.Settings, Users: users, Log: h.d.Log, Now: h.d.Now})
	ctx := context.Background()

	// Bad (non-positive) ID is rejected.
	bad := []int64{123, 0}
	var in patchPaymentSettingsInput
	in.Body.TrialTestTGIDs = &bad
	if _, err := h.updatePaymentSettings(ctx, &in); err == nil {
		t.Fatal("expected bad_tg_id error")
	} else if status, loc, code := refusalOf(err); status != http.StatusUnprocessableEntity || loc != "body.trial_test_tg_ids" || code != "bad_tg_id" {
		t.Errorf("got (%d, %s, %s), want (422, body.trial_test_tg_ids, bad_tg_id)", status, loc, code)
	}

	// Valid IDs are deduplicated and preserved even when trial_tariff_id is 0.
	ids := []int64{1017218498, 42, 1017218498}
	zero := int64(0)
	in.Body.TrialTariffID = &zero
	in.Body.TrialTestTGIDs = &ids
	out, err := h.updatePaymentSettings(ctx, &in)
	if err != nil {
		t.Fatalf("update payment settings: %v", err)
	}
	want := []int64{1017218498, 42}
	if !slices.Equal(out.Body.TrialTestTGIDs, want) {
		t.Fatalf("got %v, want %v", out.Body.TrialTestTGIDs, want)
	}

	got, err := h.getPaymentSettings(ctx, nil)
	if err != nil {
		t.Fatalf("get payment settings: %v", err)
	}
	if !slices.Equal(got.Body.TrialTestTGIDs, want) {
		t.Fatalf("persisted %v, want %v", got.Body.TrialTestTGIDs, want)
	}
}
