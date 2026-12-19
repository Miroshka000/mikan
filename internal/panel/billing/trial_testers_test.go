package billing

import (
	"context"
	"errors"
	"testing"

	"mikan/internal/panel/settings"
)

func TestTrialTesterRepeatsFreeTrial(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	trial := e.offerTrial()

	const testerID = int64(1017218498)
	const normalID = int64(2000000002)
	cfg := Config{Stars: true, AllowNew: true, TrialTariffID: trial.ID, TrialTestTGIDs: []int64{testerID}}
	must(t, settings.Set(ctx, e.s.d.Settings, KeyConfig, cfg))

	u1, err := e.s.Trial(ctx, testerID)
	must(t, err)
	u2, err := e.s.Trial(ctx, testerID)
	must(t, err)
	if u1.ID == u2.ID {
		t.Fatalf("expected two distinct subscriptions, got same id %d", u1.ID)
	}
	if !e.s.TrialOpen(ctx, testerID) {
		t.Fatal("tester should still have TrialOpen=true after claiming trial")
	}
	if n, err := e.st.Q.CountTrials(ctx); err != nil || n != 0 {
		t.Fatalf("trials count=%d err=%v, want 0 (testers must not record in trials)", n, err)
	}

	// Normal account can only take trial once.
	_, err = e.s.Trial(ctx, normalID)
	must(t, err)
	if _, err := e.s.Trial(ctx, normalID); !errors.Is(err, ErrTrialUsed) {
		t.Fatalf("second normal trial err=%v, want ErrTrialUsed", err)
	}

	// Once removed from TrialTestTGIDs, the former tester is blocked (already a client).
	cfg.TrialTestTGIDs = nil
	must(t, settings.Set(ctx, e.s.d.Settings, KeyConfig, cfg))
	if _, err := e.s.Trial(ctx, testerID); !errors.Is(err, ErrTrialUsed) {
		t.Fatalf("former tester trial err=%v, want ErrTrialUsed", err)
	}
}
