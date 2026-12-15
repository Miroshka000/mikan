package domain

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"mikan/internal/panel/store/db"
)

func i64(v int64) *int64 { return &v }
func iPtr(v int) *int    { return &v }

func TestValidateFUPAndBoost(t *testing.T) {
	base := i64(100)
	valid := FUPConfig{
		WindowMinutes: 60,
		Tiers: []FUPTier{
			{ThresholdBytes: 5 * GiB, SpeedMbps: 50},
			{ThresholdBytes: 15 * GiB, SpeedMbps: 10},
		},
		HysteresisPercent: 80,
		CooldownMinutes:   iPtr(5),
		Scope:             FUPScopeAll,
	}
	if _, err := ValidateFUP(valid, base); err != nil {
		t.Fatalf("valid FUP rejected: %v", err)
	}
	// Omitted cooldown defaults to 5; explicit 0 is preserved.
	omitted := FUPConfig{WindowMinutes: 60, Tiers: []FUPTier{{ThresholdBytes: GiB, SpeedMbps: 20}}}
	normOmitted, err := ValidateFUP(omitted, base)
	if err != nil || normOmitted.Cooldown() != FUPDefaultCooldown {
		t.Fatalf("omitted cooldown must default to %d, got %d (%v)", FUPDefaultCooldown, normOmitted.Cooldown(), err)
	}
	zeroCD := omitted
	zeroCD.CooldownMinutes = iPtr(0)
	normZero, err := ValidateFUP(zeroCD, base)
	if err != nil || normZero.Cooldown() != 0 || normZero.CooldownMinutes == nil || *normZero.CooldownMinutes != 0 {
		t.Fatalf("explicit zero cooldown must stay 0, got %+v (%v)", normZero.CooldownMinutes, err)
	}
	// Works when base speed is unlimited (nil).
	if _, err := ValidateFUP(valid, nil); err != nil {
		t.Fatalf("FUP without base speed rejected: %v", err)
	}
	// Reject tier >= base speed, non-ascending thresholds, non-descending speeds.
	bad := valid
	bad.Tiers = []FUPTier{{ThresholdBytes: 5 * GiB, SpeedMbps: 100}}
	if _, err := ValidateFUP(bad, base); err == nil {
		t.Fatal("tier speed equal to base must be rejected")
	}
	bad.Tiers = []FUPTier{{ThresholdBytes: 10 * GiB, SpeedMbps: 50}, {ThresholdBytes: 10 * GiB, SpeedMbps: 20}}
	if _, err := ValidateFUP(bad, base); err == nil {
		t.Fatal("non-ascending thresholds must be rejected")
	}
	bad.Tiers = []FUPTier{{ThresholdBytes: 5 * GiB, SpeedMbps: 20}, {ThresholdBytes: 10 * GiB, SpeedMbps: 30}}
	if _, err := ValidateFUP(bad, base); err == nil {
		t.Fatal("non-descending speeds must be rejected")
	}

	// Valid tariff boost.
	b := TariffBoostConfig{
		SpeedMbps: 200, DurationMinutes: 60, VolumeBytes: 10 * GiB, ExcludeFUP: true,
		Triggers: BoostTriggers{OnCreate: true},
	}
	if _, err := ValidateTariffBoost(b, base); err != nil {
		t.Fatalf("valid boost rejected: %v", err)
	}
	// Reject finite boost <= base speed or on unlimited base.
	bBad := b
	bBad.SpeedMbps = 100
	if _, err := ValidateTariffBoost(bBad, base); err == nil {
		t.Fatal("boost speed <= base must be rejected")
	}
	if _, err := ValidateTariffBoost(b, nil); err == nil {
		t.Fatal("finite boost on unlimited base must be rejected")
	}
	// Unlimited boost passes regardless of base.
	bUnlim := b
	bUnlim.Unlimited = true
	bUnlim.SpeedMbps = 0
	if _, err := ValidateTariffBoost(bUnlim, base); err != nil {
		t.Fatalf("unlimited boost rejected: %v", err)
	}
	if _, err := ValidateTariffBoost(bUnlim, nil); err != nil {
		t.Fatalf("unlimited boost on unlimited base rejected: %v", err)
	}
	// Reject boost with neither duration nor volume, or no triggers.
	bNoBound := bUnlim
	bNoBound.DurationMinutes = 0
	bNoBound.VolumeBytes = 0
	if _, err := ValidateTariffBoost(bNoBound, base); err == nil {
		t.Fatal("unbounded boost must be rejected")
	}
	bNoTrig := bUnlim
	bNoTrig.Triggers = BoostTriggers{}
	if _, err := ValidateTariffBoost(bNoTrig, base); err == nil {
		t.Fatal("triggerless boost must be rejected")
	}
}

func TestSpeedTrackerMultiTierHysteresisCooldownAndBoostPriority(t *testing.T) {
	ctx := context.Background()
	tr := NewSpeedTracker()
	t0 := time.Unix(1_800_000_000, 0)
	fup := &FUPConfig{
		WindowMinutes:     10,
		HysteresisPercent: 80,
		CooldownMinutes:   iPtr(5),
		Scope:             FUPScopeAll,
		Tiers: []FUPTier{
			{ThresholdBytes: 1000, SpeedMbps: 50},
			{ThresholdBytes: 2000, SpeedMbps: 10},
		},
	}
	if err := tr.SyncConfigs(ctx, nil, map[int64]FUPConfig{7: *fup}, t0); err != nil {
		t.Fatal(err)
	}
	u := db.User{ID: 7, SpeedLimit: sql.NullInt64{Int64: 100, Valid: true}}

	// Users without FUP are not tracked (zero memory overhead).
	if tr.RecordAndEvaluate(99, 5000, 0, t0) || len(tr.users) != 0 {
		t.Fatalf("non-FUP user must not be tracked: %v", tr.users)
	}

	// Below first threshold: normal shelf 100 Mbps.
	if tr.RecordAndEvaluate(7, 500, 0, t0) {
		t.Fatal("500 bytes must not trigger tier change")
	}
	st := tr.ResolveSpeed(u, fup, nil, t0)
	if st.Mode != SpeedModeNormal || st.EffectiveMbps != 100 || st.FUPTier != -1 {
		t.Fatalf("normal expected: %+v", st)
	}

	// Traffic pushes total to 1100 >= 1000 -> tier 0 (50 Mbps).
	if !tr.RecordAndEvaluate(7, 400, 200, t0.Add(time.Minute)) {
		t.Fatal("crossing tier 0 must report changed=true")
	}
	st = tr.ResolveSpeed(u, fup, nil, t0.Add(time.Minute))
	if st.Mode != SpeedModeFUP || st.EffectiveMbps != 50 || st.FUPTier != 0 {
		t.Fatalf("tier 0 expected: %+v", st)
	}

	// Active boost overrides FUP (priority: boost > FUP > base).
	boost := &db.UserBoost{UserID: 7, SpeedMbps: 300, ExpiresAt: sql.NullInt64{Int64: t0.Add(30 * time.Minute).Unix(), Valid: true}}
	st = tr.ResolveSpeed(u, fup, boost, t0.Add(time.Minute))
	if st.Mode != SpeedModeBoost || st.EffectiveMbps != 300 || st.ActiveBoost == nil {
		t.Fatalf("boost priority expected: %+v", st)
	}
	// Unlimited boost sets EffectiveMbps = 0.
	unlimBoost := &db.UserBoost{UserID: 7, Unlimited: true, RemainingBytes: sql.NullInt64{Int64: 5000, Valid: true}}
	st = tr.ResolveSpeed(u, fup, unlimBoost, t0.Add(time.Minute))
	if st.Mode != SpeedModeBoost || st.EffectiveMbps != 0 {
		t.Fatalf("unlimited boost expected: %+v", st)
	}

	// More traffic pushes total to 2100 >= 2000 -> tier 1 (10 Mbps) immediately.
	if !tr.RecordAndEvaluate(7, 1000, 0, t0.Add(2*time.Minute)) {
		t.Fatal("crossing tier 1 must report changed=true")
	}
	st = tr.ResolveSpeed(u, fup, nil, t0.Add(2*time.Minute))
	if st.Mode != SpeedModeFUP || st.EffectiveMbps != 10 || st.FUPTier != 1 {
		t.Fatalf("tier 1 expected: %+v", st)
	}

	// At t0+11m: t0 bucket (500) slides out -> 1600 (<= 80% of 2000), cooldown passed -> step down to tier 0.
	if !tr.ReevaluateAll(t0.Add(11 * time.Minute)) {
		t.Fatal("expected step down from tier 1 to tier 0")
	}
	st = tr.ResolveSpeed(u, fup, nil, t0.Add(11*time.Minute))
	if st.Mode != SpeedModeFUP || st.FUPTier != 0 || st.EffectiveMbps != 50 {
		t.Fatalf("step down to tier 0 expected: %+v", st)
	}

	// Cooldown/tier-speed edit while usage is in window must keep FUPWindowUsed=1000 and apply 25 Mbps.
	fupEdited := &FUPConfig{
		WindowMinutes:     10,
		HysteresisPercent: 80,
		CooldownMinutes:   iPtr(10),
		Scope:             FUPScopeAll,
		Tiers: []FUPTier{
			{ThresholdBytes: 1000, SpeedMbps: 25},
			{ThresholdBytes: 2000, SpeedMbps: 10},
		},
	}
	if st = tr.ResolveSpeed(u, fupEdited, nil, t0.Add(11*time.Minute)); st.Mode != SpeedModeFUP || st.FUPTier != 0 || st.EffectiveMbps != 25 || st.FUPWindowUsed != 1000 {
		t.Fatalf("cooldown/tier edit must preserve window=1000 and apply 25 Mbps: %+v", st)
	}

	// At t0+13m: cooldown from t0+11m (5m) holds tier 0 even though usage fell to 0.
	if tr.ReevaluateAll(t0.Add(13 * time.Minute)) {
		t.Fatal("cooldown must hold tier 0")
	}
	if st = tr.ResolveSpeed(u, fup, nil, t0.Add(13*time.Minute)); st.FUPTier != 0 {
		t.Fatalf("tier 0 must stay during cooldown: %+v", st)
	}
	if st = tr.ResolveSpeed(u, fupEdited, nil, t0.Add(13*time.Minute)); st.Mode != SpeedModeFUP || st.FUPTier != 0 || st.EffectiveMbps != 25 {
		t.Fatalf("cooldown/tier edit during cooldown must keep tier 0 and apply 25 Mbps: %+v", st)
	}

	// At t0+17m: all buckets slid out (0 <= 800) and cooldown elapsed -> returns to normal and prunes empty track.
	if !tr.ReevaluateAll(t0.Add(17 * time.Minute)) {
		t.Fatal("expected return to normal shelf")
	}
	st = tr.ResolveSpeed(u, fup, nil, t0.Add(17*time.Minute))
	if st.Mode != SpeedModeNormal || st.FUPTier != -1 || st.EffectiveMbps != 100 {
		t.Fatalf("return to normal shelf expected: %+v", st)
	}
	if len(tr.users) != 0 {
		t.Fatalf("idle normal track must be pruned, got %v", tr.users)
	}
}

func TestSpeedTrackerGuardsReadOnlyAndBucketSizing(t *testing.T) {
	ctx := context.Background()
	tr := NewSpeedTracker()
	t0 := time.Unix(1_800_000_000, 0)
	fup := &FUPConfig{
		WindowMinutes: 1440, CooldownMinutes: iPtr(60), Scope: FUPScopeMain,
		Tiers: []FUPTier{{ThresholdBytes: 1000, SpeedMbps: 50}},
	}
	if err := tr.SyncConfigs(ctx, nil, map[int64]FUPConfig{9: *fup}, t0); err != nil {
		t.Fatal(err)
	}
	// Pool traffic (5000) is ignored under scope=main; 24h window uses 96 15-min buckets, not 1440.
	tr.RecordAndEvaluate(9, 400, 5000, t0)
	if got := len(tr.users[9].buckets); got != 96 {
		t.Fatalf("24h window bucket count = %d, want 96", got)
	}
	if got := tr.users[9].sumAt(t0.Unix() / 60); got != 400 {
		t.Fatalf("scope=main must ignore pool bytes: got %d, want 400", got)
	}
	// Push into tier 0 (50 Mbps).
	tr.RecordAndEvaluate(9, 700, 0, t0)

	// Guard 1: FUP tier (50) must never RAISE a slower client's own limit (30).
	slowUser := db.User{ID: 9, SpeedLimit: sql.NullInt64{Int64: 30, Valid: true}}
	st := tr.ResolveSpeed(slowUser, fup, nil, t0)
	if st.Mode != SpeedModeNormal || st.EffectiveMbps != 30 {
		t.Fatalf("FUP tier 50 must not raise base speed 30: %+v", st)
	}

	// Guard 2: Finite boost (150) must never LOWER a faster client's own limit (200),
	// yet ActiveBoost must still be returned for UI visibility/revocation.
	fastUser := db.User{ID: 9, SpeedLimit: sql.NullInt64{Int64: 200, Valid: true}}
	weakBoost := &db.UserBoost{UserID: 9, SpeedMbps: 150, ExpiresAt: sql.NullInt64{Int64: t0.Add(time.Hour).Unix(), Valid: true}}
	st = tr.ResolveSpeed(fastUser, nil, weakBoost, t0)
	if st.Mode != SpeedModeNormal || st.EffectiveMbps != 200 || st.ActiveBoost == nil {
		t.Fatalf("weak boost must keep 200 Mbps and still expose ActiveBoost: %+v", st)
	}

	// Guard 3: Finite boost (100) must never CAP an unlimited user (no FUP active).
	unlimUser := db.User{ID: 9}
	st = tr.ResolveSpeed(unlimUser, nil, weakBoost, t0)
	if st.Mode != SpeedModeNormal || st.EffectiveMbps != 0 || st.ActiveBoost == nil {
		t.Fatalf("finite boost must not cap unlimited user without FUP: %+v", st)
	}
	// When FUP (50 Mbps) IS active on that unlimited user, a 150 Mbps boost IS faster than 50 Mbps -> applies!
	st = tr.ResolveSpeed(unlimUser, fup, weakBoost, t0)
	if st.Mode != SpeedModeBoost || st.EffectiveMbps != 150 {
		t.Fatalf("150 Mbps boost must beat 50 Mbps FUP tier: %+v", st)
	}

	// Nil receiver works cleanly for read-only views without allocating a tracker.
	var nilTr *SpeedTracker
	st = nilTr.ResolveSpeed(fastUser, fup, nil, t0)
	if st.Mode != SpeedModeNormal || st.EffectiveMbps != 200 {
		t.Fatalf("nil tracker ResolveSpeed: %+v", st)
	}

	// Delayed older minute cannot overwrite a newer bucket in the ring buffer.
	t24hMin := t0.Add(24*time.Hour).Unix() / 60
	tr.users[9].addLocked(t24hMin, 200, t24hMin)
	before := tr.users[9].sumAt(t24hMin)
	tr.users[9].addLocked(t0.Unix()/60, 99999, t24hMin)
	if after := tr.users[9].sumAt(t24hMin); after != before {
		t.Fatalf("stale minute replay altered window sum: before=%d after=%d", before, after)
	}

	// Regression: retrying applyWarmup after live batches already recorded 600 bytes must
	// replace the track from durable rows (600), not double-count to 1200.
	cfg60 := FUPConfig{WindowMinutes: 60, Scope: FUPScopeAll, Tiers: []FUPTier{{ThresholdBytes: 1000, SpeedMbps: 15}}}.Normalized()
	tr3 := NewSpeedTracker()
	if err := tr3.SyncConfigs(ctx, nil, map[int64]FUPConfig{12: cfg60}, t0); err != nil {
		t.Fatal(err)
	}
	tr3.RecordAndEvaluate(12, 600, 0, t0)
	startGen, _ := tr3.warmupStart()
	rc3 := tr3.beginCapture()
	entered, stale := tr3.applyWarmup(
		startGen,
		map[int64]FUPConfig{12: cfg60},
		[]db.FupTrafficMinute{{UserID: 12, Minute: t0.Unix() / 60, MainBytes: 600, AllBytes: 600}},
		rc3, t0, t0.Unix()/60,
	)
	if stale || entered || tr3.users[12].sumAt(t0.Unix()/60) != 600 {
		t.Fatalf("warmup retry must replace track with 600 bytes without throttling: stale=%v entered=%v bytes=%d", stale, entered, tr3.users[12].sumAt(t0.Unix()/60))
	}
}

func TestSpeedTrackerConcurrencyAndAtomicityRegressions(t *testing.T) {
	ctx := context.Background()
	t0 := time.Unix(1_800_000_000, 0)
	nowMin := t0.Unix() / 60

	// 0. ActiveConfigs distinguishes "not yet published" from a published empty map.
	fresh := NewSpeedTracker()
	if _, ready := fresh.ActiveConfigs(); ready {
		t.Fatal("fresh tracker must report ready=false before first publish")
	}
	if err := fresh.SyncConfigs(ctx, nil, nil, t0); err != nil {
		t.Fatal(err)
	}
	if cfgs, ready := fresh.ActiveConfigs(); !ready || len(cfgs) != 0 {
		t.Fatalf("after empty publish expected ready=true len=0, got ready=%v len=%d", ready, len(cfgs))
	}

	// 1. Delayed batch cannot revert a newer published threshold (200), whether a track existed or not.
	tr := NewSpeedTracker()
	cfg200 := FUPConfig{WindowMinutes: 60, CooldownMinutes: iPtr(5), Scope: FUPScopeAll, Tiers: []FUPTier{{ThresholdBytes: 200, SpeedMbps: 15}}}.Normalized()
	if err := tr.SyncConfigs(ctx, nil, map[int64]FUPConfig{1: cfg200, 2: cfg200}, t0); err != nil {
		t.Fatal(err)
	}
	tr.RecordAndEvaluate(2, 50, 0, t0) // existing track under 200
	if tr.RecordAndEvaluate(1, 100, 0, t0) {
		t.Fatal("100 bytes must not enter tier on user 1 under active threshold 200")
	}
	if tr.RecordAndEvaluate(2, 50, 0, t0) {
		t.Fatal("100 bytes total must not enter tier on user 2 under active threshold 200")
	}
	u1 := db.User{ID: 1, SpeedLimit: sql.NullInt64{Int64: 100, Valid: true}}
	u2 := db.User{ID: 2, SpeedLimit: sql.NullInt64{Int64: 100, Valid: true}}
	if st := tr.ResolveEffectiveSpeed(u1, &cfg200, nil, t0); st.Mode != SpeedModeNormal || st.EffectiveMbps != 100 {
		t.Fatalf("user 1 must keep base speed: %+v", st)
	}
	if st := tr.ResolveEffectiveSpeed(u2, &cfg200, nil, t0); st.Mode != SpeedModeNormal || st.EffectiveMbps != 100 {
		t.Fatalf("user 2 must keep base speed: %+v", st)
	}

	// 2. Scope/window refill must preserve held tier and entry time for remaining cooldown.
	trCD := NewSpeedTracker()
	cfgAll := FUPConfig{WindowMinutes: 60, CooldownMinutes: iPtr(5), Scope: FUPScopeAll, Tiers: []FUPTier{{ThresholdBytes: 500, SpeedMbps: 20}}}.Normalized()
	cfgMain := FUPConfig{WindowMinutes: 60, CooldownMinutes: iPtr(5), Scope: FUPScopeMain, Tiers: []FUPTier{{ThresholdBytes: 500, SpeedMbps: 20}}}.Normalized()
	if err := trCD.SyncConfigs(ctx, nil, map[int64]FUPConfig{3: cfgAll}, t0); err != nil {
		t.Fatal(err)
	}
	if !trCD.RecordAndEvaluate(3, 0, 600, t0) {
		t.Fatal("pool traffic must enter tier 0 under scope=all")
	}
	t1 := t0.Add(time.Minute)
	rows := []db.FupTrafficMinute{{UserID: 3, Minute: nowMin, MainBytes: 0, AllBytes: 600}}
	trCD.applySyncConfigs(map[int64]FUPConfig{3: cfgMain}, []int64{3}, rows, nil, t1, t1.Unix()/60)
	u3 := db.User{ID: 3, SpeedLimit: sql.NullInt64{Int64: 100, Valid: true}}
	if st := trCD.ResolveEffectiveSpeed(u3, &cfgMain, nil, t1); st.Mode != SpeedModeFUP || st.EffectiveMbps != 20 {
		t.Fatalf("tier 0 must stay held during cooldown after scope edit: %+v", st)
	}
	t6 := t0.Add(6 * time.Minute)
	if !trCD.ReevaluateAll(t6) {
		t.Fatal("ReevaluateAll after cooldown must release tier 0")
	}
	if st := trCD.ResolveEffectiveSpeed(u3, &cfgMain, nil, t6); st.Mode != SpeedModeNormal || st.EffectiveMbps != 100 {
		t.Fatalf("expected base speed after cooldown: %+v", st)
	}

	// 3. Planning refills must not mutate live tracks (failed history query leaves tracks intact).
	trPlan := NewSpeedTracker()
	if err := trPlan.SyncConfigs(ctx, nil, map[int64]FUPConfig{10: cfgAll, 11: cfgAll}, t0); err != nil {
		t.Fatal(err)
	}
	trPlan.RecordAndEvaluate(10, 600, 0, t0)
	refillIDs, _, rcPlan := trPlan.planRefills(map[int64]FUPConfig{11: cfgMain})
	trPlan.endCapture(rcPlan)
	if len(refillIDs) != 1 || refillIDs[0] != 11 {
		t.Fatalf("expected refill for user 11 only, got %v", refillIDs)
	}
	if trPlan.users[10].sumAt(nowMin) != 600 {
		t.Fatalf("planRefills must not mutate user 10's track before query succeeds: got %d", trPlan.users[10].sumAt(nowMin))
	}

	// 4. Publishing the exact same FUP map must NOT bump gen or invalidate an in-flight warmup,
	// whereas a real config change MUST reject the stale warmup.
	trSame := NewSpeedTracker()
	if err := trSame.SyncConfigs(ctx, nil, map[int64]FUPConfig{20: cfgAll}, t0); err != nil {
		t.Fatal(err)
	}
	startGenSame, _ := trSame.warmupStart()
	rcSame := trSame.beginCapture()
	// Snapshot republishes identical map between warmupStart and applyWarmup.
	if err := trSame.SyncConfigs(ctx, nil, map[int64]FUPConfig{20: cfgAll}, t0); err != nil {
		t.Fatal(err)
	}
	if _, stale := trSame.applyWarmup(startGenSame, map[int64]FUPConfig{20: cfgAll}, nil, rcSame, t0, nowMin); stale || !trSame.warmed {
		t.Fatalf("identical snapshot publish must not make warmup stale: stale=%v warmed=%v", stale, trSame.warmed)
	}

	trWarm := NewSpeedTracker()
	startGen, _ := trWarm.warmupStart()
	rcWarm := trWarm.beginCapture()
	if err := trWarm.SyncConfigs(ctx, nil, map[int64]FUPConfig{20: cfgAll}, t0); err != nil {
		t.Fatal(err)
	}
	if _, stale := trWarm.applyWarmup(startGen, map[int64]FUPConfig{}, nil, rcWarm, t0, nowMin); !stale || trWarm.warmed {
		t.Fatalf("warmup with stale generation must be rejected: stale=%v warmed=%v", stale, trWarm.warmed)
	}
	if cfgs, ready := trWarm.ActiveConfigs(); !ready || cfgs[20].WindowMinutes != 60 {
		t.Fatalf("rejected stale warmup must not overwrite newer active FUP config: ready=%v cfgs=%+v", ready, cfgs)
	}

	// 5. Warmup retry replacing a compatible live track must preserve held tier and cooldown.
	trWarmCD := NewSpeedTracker()
	cfg5m := FUPConfig{WindowMinutes: 5, CooldownMinutes: iPtr(10), Scope: FUPScopeAll, Tiers: []FUPTier{{ThresholdBytes: 500, SpeedMbps: 20}}}.Normalized()
	if err := trWarmCD.SyncConfigs(ctx, nil, map[int64]FUPConfig{30: cfg5m}, t0); err != nil {
		t.Fatal(err)
	}
	if !trWarmCD.RecordAndEvaluate(30, 600, 0, t0) {
		t.Fatal("user 30 must enter tier 0 at t0")
	}
	// At t0+6m: the 600 bytes slid out of the 5m window, only 1 byte arrived at t0+5m,
	// yet 10m cooldown from t0 still holds tier 0 when warmup succeeds.
	t6m := t0.Add(6 * time.Minute)
	genCD, _ := trWarmCD.warmupStart()
	rcCD := trWarmCD.beginCapture()
	entered, stale := trWarmCD.applyWarmup(
		genCD,
		map[int64]FUPConfig{30: cfg5m},
		[]db.FupTrafficMinute{{UserID: 30, Minute: t0.Add(5*time.Minute).Unix() / 60, MainBytes: 1, AllBytes: 1}},
		rcCD, t6m, t6m.Unix()/60,
	)
	if stale || !entered {
		t.Fatalf("warmup retry must succeed and keep held tier during cooldown: stale=%v entered=%v", stale, entered)
	}
	u30 := db.User{ID: 30, SpeedLimit: sql.NullInt64{Int64: 100, Valid: true}}
	if st := trWarmCD.ResolveEffectiveSpeed(u30, &cfg5m, nil, t6m); st.Mode != SpeedModeFUP || st.EffectiveMbps != 20 {
		t.Fatalf("warmup retry must preserve held tier during remaining cooldown: %+v", st)
	}

	// 6. Batches recorded while WarmupActive reads history must NOT be lost across the swap
	// (300 bytes in DB read + 800 bytes recorded concurrently -> 1100 >= 1000, stays throttled after cooldown).
	trConcWarm := NewSpeedTracker()
	cfg1000 := FUPConfig{WindowMinutes: 60, CooldownMinutes: iPtr(5), Scope: FUPScopeAll, Tiers: []FUPTier{{ThresholdBytes: 1000, SpeedMbps: 15}}}.Normalized()
	if err := trConcWarm.SyncConfigs(ctx, nil, map[int64]FUPConfig{40: cfg1000}, t0); err != nil {
		t.Fatal(err)
	}
	trConcWarm.RecordAndEvaluate(40, 300, 0, t0)
	gen40, _ := trConcWarm.warmupStart()
	rc40 := trConcWarm.beginCapture()
	// DB read sees 300 bytes; before swap, 800 more bytes arrive (even across a minute boundary).
	trConcWarm.RecordAndEvaluate(40, 800, 0, t0.Add(time.Minute))
	entered, stale = trConcWarm.applyWarmup(
		gen40,
		map[int64]FUPConfig{40: cfg1000},
		[]db.FupTrafficMinute{{UserID: 40, Minute: nowMin, MainBytes: 300, AllBytes: 300}},
		rc40, t0, nowMin,
	)
	if stale || !entered {
		t.Fatalf("concurrent warmup must preserve 300+800 bytes and enter tier: stale=%v entered=%v", stale, entered)
	}
	// 6 minutes later (past 5m cooldown), window still holds 1100 >= 1000 so user stays throttled.
	trConcWarm.ReevaluateAll(t0.Add(6 * time.Minute))
	u40 := db.User{ID: 40, SpeedLimit: sql.NullInt64{Int64: 100, Valid: true}}
	if st := trConcWarm.ResolveEffectiveSpeed(u40, &cfg1000, nil, t0.Add(6*time.Minute)); st.Mode != SpeedModeFUP || st.EffectiveMbps != 15 || st.FUPWindowUsed != 1100 {
		t.Fatalf("concurrent warmup lost batch: %+v", st)
	}

	// 7. Batches recorded while SyncConfigs refill reads history (e.g. scope all -> main) must
	// NOT be lost, and pool bytes from concurrent batches must respect the new scope=main.
	trConcRefill := NewSpeedTracker()
	if err := trConcRefill.SyncConfigs(ctx, nil, map[int64]FUPConfig{41: cfg1000}, t0); err != nil {
		t.Fatal(err)
	}
	trConcRefill.RecordAndEvaluate(41, 300, 0, t0)
	cfg1000Main := FUPConfig{WindowMinutes: 60, CooldownMinutes: iPtr(5), Scope: FUPScopeMain, Tiers: []FUPTier{{ThresholdBytes: 1000, SpeedMbps: 15}}}.Normalized()
	refill41, _, rc41 := trConcRefill.planRefills(map[int64]FUPConfig{41: cfg1000Main})
	// Concurrent batch adds 800 main + 5000 pool during DB read.
	trConcRefill.RecordAndEvaluate(41, 800, 5000, t0)
	trConcRefill.applySyncConfigs(
		map[int64]FUPConfig{41: cfg1000Main},
		refill41,
		[]db.FupTrafficMinute{{UserID: 41, Minute: nowMin, MainBytes: 300, AllBytes: 300}},
		rc41, t0, nowMin,
	)
	u41 := db.User{ID: 41, SpeedLimit: sql.NullInt64{Int64: 100, Valid: true}}
	if st := trConcRefill.ResolveEffectiveSpeed(u41, &cfg1000Main, nil, t0); st.Mode != SpeedModeFUP || st.EffectiveMbps != 15 || st.FUPWindowUsed != 1100 {
		t.Fatalf("concurrent refill must keep 300+800 main bytes (ignoring 5000 pool): %+v", st)
	}
}
