package domain

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"mikan/internal/keyhash"
	"mikan/internal/panel/store/db"
)

// ErrWarmupStale is returned when FUP configs kept changing concurrently during warmup;
// callers leave warmup unfinished and retry on the next maintenance pass.
var ErrWarmupStale = errors.New("fup warmup superseded by newer config")

// SpeedMode describes which layer currently determines a user's effective speed.
const (
	SpeedModeNormal = "normal"
	SpeedModeFUP    = "fup"
	SpeedModeBoost  = "boost"
)

// SpeedState is the computed effective speed and FUP/boost telemetry for one user.
type SpeedState struct {
	EffectiveMbps int64 // 0 = unlimited
	Mode          string
	FUPWindowUsed int64
	FUPWindowMin  int
	FUPTier       int   // -1 = none
	FUPTierSpeed  int64 // 0 when FUPTier < 0
	ActiveBoost   *db.UserBoost
}

type windowBucket struct {
	step  int64
	bytes int64
}

// userSpeedTrack holds one FUP-enabled user's rolling usage in a ring buffer sized to its
// window (at most 96 buckets = ~1.5 KB) with an incrementally maintained window sum.
type userSpeedTrack struct {
	buckets   []windowBucket
	stepMin   int64 // minutes per bucket (1, 5, or 15)
	cfg       FUPConfig
	sum       int64
	tier      int // -1 = normal shelf
	enteredAt time.Time
	cfgHash   uint64
}

type rebuildDelta struct {
	userID    int64
	minute    int64
	mainBytes int64
	poolBytes int64
}

type rebuildCapture struct {
	deltas []rebuildDelta
}

// SpeedTracker maintains rolling traffic windows in memory ONLY for users with an active
// Fair Usage Policy (FUP) and evaluates FUP tiers with hysteresis and cooldown.
// It is the single owner of published active FUP configs and their generation; reads
// (ResolveSpeed, ResolveEffectiveSpeed, ActiveConfigs) never mutate tracker state.
type SpeedTracker struct {
	mu        sync.Mutex
	warmed    bool
	gen       uint64
	active    map[int64]FUPConfig
	activePub atomic.Pointer[map[int64]FUPConfig]
	users     map[int64]*userSpeedTrack
	captures  map[*rebuildCapture]struct{}
}

// NewSpeedTracker creates an empty SpeedTracker.
func NewSpeedTracker() *SpeedTracker {
	return &SpeedTracker{users: map[int64]*userSpeedTrack{}}
}

// ActiveConfigs returns the last published read-only map of normalized active FUP configs
// and whether a map has been published yet (false distinguishes "not yet published" from a
// published empty map on panels with no FUP users).
func (st *SpeedTracker) ActiveConfigs() (map[int64]FUPConfig, bool) {
	if st == nil {
		return nil, false
	}
	p := st.activePub.Load()
	if p == nil {
		return nil, false
	}
	return *p, true
}

func sameFUPConfig(a, b FUPConfig) bool {
	an, bn := a.Normalized(), b.Normalized()
	return an.WindowMinutes == bn.WindowMinutes &&
		an.HysteresisPercent == bn.HysteresisPercent &&
		an.Cooldown() == bn.Cooldown() &&
		an.Scope == bn.Scope &&
		slices.Equal(an.Tiers, bn.Tiers)
}

func sameFUPMap(published, next map[int64]FUPConfig) bool {
	nextCount := 0
	for uid, cfg := range next {
		if len(cfg.Tiers) == 0 {
			continue
		}
		nextCount++
		old, ok := published[uid]
		if !ok || !sameFUPConfig(old, cfg) {
			return false
		}
	}
	return nextCount == len(published)
}

func (st *SpeedTracker) publishActiveLocked(active map[int64]FUPConfig) {
	if st.activePub.Load() != nil && sameFUPMap(st.active, active) {
		return
	}
	pub := make(map[int64]FUPConfig, len(active))
	for uid, cfg := range active {
		if len(cfg.Tiers) > 0 {
			pub[uid] = cfg.Normalized()
		}
	}
	st.active = pub
	st.activePub.Store(&pub)
	st.gen++
}

func (st *SpeedTracker) removeLocked(userID int64) bool {
	tr := st.users[userID]
	if tr == nil {
		return false
	}
	hadTier := tr.tier >= 0
	delete(st.users, userID)
	return hadTier
}

func (st *SpeedTracker) beginCaptureLocked() *rebuildCapture {
	if st.captures == nil {
		st.captures = map[*rebuildCapture]struct{}{}
	}
	rc := &rebuildCapture{}
	st.captures[rc] = struct{}{}
	return rc
}

func (st *SpeedTracker) beginCapture() *rebuildCapture {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.beginCaptureLocked()
}

func (st *SpeedTracker) endCapture(rc *rebuildCapture) {
	if rc == nil {
		return
	}
	st.mu.Lock()
	delete(st.captures, rc)
	st.mu.Unlock()
}

func applyCaptureDeltas(rebuilt map[int64]*userSpeedTrack, deltas []rebuildDelta, nowMin int64) {
	for _, d := range deltas {
		tr := rebuilt[d.userID]
		if tr == nil {
			continue
		}
		amt := d.mainBytes + d.poolBytes
		if tr.cfg.Scope == FUPScopeMain {
			amt = d.mainBytes
		}
		if amt > 0 {
			tr.addLocked(d.minute, amt, max(nowMin, d.minute))
		}
	}
}

func fupBucketSpec(windowMinutes int) (stepMin int64, slots int) {
	switch {
	case windowMinutes <= 60:
		stepMin = 1
	case windowMinutes <= 360:
		stepMin = 5
	default:
		stepMin = 15
	}
	slots = (windowMinutes + int(stepMin) - 1) / int(stepMin)
	if slots < 1 {
		slots = 1
	}
	return stepMin, slots
}

func newUserSpeedTrack(c FUPConfig, hash uint64) *userSpeedTrack {
	stepMin, slots := fupBucketSpec(c.WindowMinutes)
	return &userSpeedTrack{
		buckets: make([]windowBucket, slots),
		stepMin: stepMin,
		cfg:     c,
		tier:    -1,
		cfgHash: hash,
	}
}

func sameCounting(tr *userSpeedTrack, c FUPConfig) bool {
	return tr != nil && tr.cfg.WindowMinutes == c.WindowMinutes && tr.cfg.Scope == c.Scope
}

func (tr *userSpeedTrack) expireLocked(curStep int64) {
	minStep := curStep - int64(len(tr.buckets)) + 1
	for i := range tr.buckets {
		b := &tr.buckets[i]
		if b.bytes > 0 && b.step < minStep {
			tr.sum -= b.bytes
			*b = windowBucket{}
		}
	}
	if tr.sum < 0 {
		tr.sum = 0
	}
}

func (tr *userSpeedTrack) addLocked(minute, amt, nowMin int64) {
	if minute < 0 || amt <= 0 {
		return
	}
	curStep := nowMin / tr.stepMin
	step := minute / tr.stepMin
	minStep := curStep - int64(len(tr.buckets)) + 1
	if step < minStep || step > curStep {
		return
	}
	tr.expireLocked(curStep)
	idx := int(step % int64(len(tr.buckets)))
	b := &tr.buckets[idx]
	if b.step > step && b.bytes > 0 {
		// Never let a delayed older replay overwrite a newer bucket in the same ring slot.
		return
	}
	if b.step != step {
		tr.sum -= b.bytes
		*b = windowBucket{step: step}
	}
	b.bytes += amt
	tr.sum += amt
}

func (tr *userSpeedTrack) sumAt(nowMin int64) int64 {
	if tr == nil || len(tr.buckets) == 0 {
		return 0
	}
	curStep := nowMin / tr.stepMin
	minStep := curStep - int64(len(tr.buckets)) + 1
	sum := tr.sum
	for i := range tr.buckets {
		b := &tr.buckets[i]
		if b.bytes > 0 && (b.step < minStep || b.step > curStep) {
			sum -= b.bytes
		}
	}
	if sum < 0 {
		return 0
	}
	return sum
}

// RecordAndEvaluate adds a committed batch's traffic for one user and updates its FUP tier
// against the currently published active FUP policy. Users with no active FUP are not
// tracked (and any prior track is dropped). Only SyncConfigs and Warmup change a track's
// active policy.
func (st *SpeedTracker) RecordAndEvaluate(userID int64, mainBytes, poolBytes int64, now time.Time) bool {
	nowMin := now.Unix() / 60
	st.mu.Lock()
	defer st.mu.Unlock()
	c, ok := st.active[userID]
	if !ok || len(c.Tiers) == 0 {
		return st.removeLocked(userID)
	}
	tr := st.users[userID]
	if tr == nil {
		tr = newUserSpeedTrack(c, fupConfigHash(c))
		st.users[userID] = tr
	}
	if len(st.captures) > 0 && (mainBytes > 0 || poolBytes > 0) {
		d := rebuildDelta{userID: userID, minute: nowMin, mainBytes: mainBytes, poolBytes: poolBytes}
		for rc := range st.captures {
			rc.deltas = append(rc.deltas, d)
		}
	}
	amt := mainBytes + poolBytes
	if tr.cfg.Scope == FUPScopeMain {
		amt = mainBytes
	}
	prev := tr.tier
	if amt > 0 {
		tr.addLocked(nowMin, amt, nowMin)
	} else {
		tr.expireLocked(nowMin / tr.stepMin)
	}
	next := stepFUPTier(tr, tr.cfg, tr.sum, now)
	return next != prev
}

// ReevaluateAll advances every tracked user's rolling window at now under a single lock,
// removing tracks whose user no longer has an active published FUP config and pruning idle
// normal tracks.
func (st *SpeedTracker) ReevaluateAll(now time.Time) bool {
	nowMin := now.Unix() / 60
	st.mu.Lock()
	defer st.mu.Unlock()
	changed := false
	for uid := range st.users {
		if c, ok := st.active[uid]; !ok || len(c.Tiers) == 0 {
			if st.removeLocked(uid) {
				changed = true
			}
			continue
		}
		if st.reevaluateLocked(uid, now, nowMin) {
			changed = true
		}
	}
	return changed
}

func (st *SpeedTracker) reevaluateLocked(userID int64, now time.Time, nowMin int64) bool {
	tr := st.users[userID]
	if tr == nil {
		return false
	}
	prev := tr.tier
	tr.expireLocked(nowMin / tr.stepMin)
	next := stepFUPTier(tr, tr.cfg, tr.sum, now)
	if next < 0 && tr.sum == 0 {
		delete(st.users, userID)
	}
	return next != prev
}

// SyncConfigs atomically reconciles in-memory FUP tracks and the published active FUP map
// against active:
//   - planning inspects live tracks and previously published configs without mutating either;
//   - when any user's window length or scope changed (including previously FUP-enabled users
//     whose short-window track aged out), history is queried from fup_traffic_minute before
//     any state changes, capturing concurrent batches so none are lost across the swap and
//     leaving live tracks and active configs intact if the query fails;
//   - on success, removals, in-place tier/hysteresis/cooldown updates, refills (preserving
//     held tier and entry time for remaining cooldown), and active-map publication happen
//     together under st.mu.
func (st *SpeedTracker) SyncConfigs(ctx context.Context, q *db.Queries, active map[int64]FUPConfig, now time.Time) error {
	nowMin := now.Unix() / 60
	refillIDs, maxWin, rc := st.planRefills(active)
	defer st.endCapture(rc)
	var rows []db.FupTrafficMinute
	if len(refillIDs) > 0 {
		sinceMin := nowMin - int64(maxWin) + 1
		var err error
		rows, err = q.ListRecentFUPTrafficMinutesForUsers(ctx, db.ListRecentFUPTrafficMinutesForUsersParams{
			SinceMinute: sinceMin,
			UserIds:     refillIDs,
		})
		if err != nil {
			return err
		}
	}
	st.applySyncConfigs(active, refillIDs, rows, rc, now, nowMin)
	return nil
}

func (st *SpeedTracker) planRefills(active map[int64]FUPConfig) (refillIDs []int64, maxWin int, rc *rebuildCapture) {
	refillSet := map[int64]bool{}
	addRefill := func(uid int64, win int) {
		if !refillSet[uid] {
			refillSet[uid] = true
			refillIDs = append(refillIDs, uid)
		}
		maxWin = max(maxWin, win)
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	for uid, tr := range st.users {
		cfg, ok := active[uid]
		if !ok || len(cfg.Tiers) == 0 {
			continue
		}
		c := cfg.Normalized()
		if !sameCounting(tr, c) {
			addRefill(uid, c.WindowMinutes)
		}
	}
	collectCountingChanges(st.active, active, addRefill)
	if len(refillIDs) > 0 {
		rc = st.beginCaptureLocked()
	}
	return refillIDs, maxWin, rc
}

// collectCountingChanges marks previously FUP-enabled users whose window or scope changed
// for refill even if their older (shorter) track already aged out and was pruned.
func collectCountingChanges(prev, active map[int64]FUPConfig, addRefill func(uid int64, win int)) {
	for uid, cfg := range active {
		if len(cfg.Tiers) == 0 {
			continue
		}
		oldCfg, hadPrev := prev[uid]
		if !hadPrev || len(oldCfg.Tiers) == 0 {
			continue
		}
		oldNorm, c := oldCfg.Normalized(), cfg.Normalized()
		if oldNorm.WindowMinutes != c.WindowMinutes || oldNorm.Scope != c.Scope {
			addRefill(uid, c.WindowMinutes)
		}
	}
}

func (st *SpeedTracker) applySyncConfigs(active map[int64]FUPConfig, refillIDs []int64, rows []db.FupTrafficMinute, rc *rebuildCapture, now time.Time, nowMin int64) {
	byUser := groupFUPRows(rows, active)
	rebuilt := make(map[int64]*userSpeedTrack, len(refillIDs))
	for _, uid := range refillIDs {
		if cfg, ok := active[uid]; ok && len(cfg.Tiers) > 0 {
			rebuilt[uid] = rebuildTrackFromRows(cfg.Normalized(), byUser[uid], nowMin)
		}
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if rc != nil {
		delete(st.captures, rc)
		applyCaptureDeltas(rebuilt, rc.deltas, nowMin)
	}
	st.reconcileExistingLocked(active, rebuilt, now, nowMin)
	for uid, tr := range rebuilt {
		st.swapRefilledLocked(uid, tr, now)
	}
	st.publishActiveLocked(active)
}

func groupFUPRows(rows []db.FupTrafficMinute, active map[int64]FUPConfig) map[int64][]db.FupTrafficMinute {
	byUser := make(map[int64][]db.FupTrafficMinute)
	for _, r := range rows {
		if _, ok := active[r.UserID]; !ok || r.Minute < 0 {
			continue
		}
		byUser[r.UserID] = append(byUser[r.UserID], r)
	}
	return byUser
}

func (st *SpeedTracker) reconcileExistingLocked(active map[int64]FUPConfig, rebuilt map[int64]*userSpeedTrack, now time.Time, nowMin int64) {
	for uid, tr := range st.users {
		cfg, ok := active[uid]
		if !ok || len(cfg.Tiers) == 0 {
			st.removeLocked(uid)
			continue
		}
		if rebuilt[uid] != nil {
			continue
		}
		c := cfg.Normalized()
		if !sameCounting(tr, c) {
			continue
		}
		if h := fupConfigHash(c); tr.cfgHash != h {
			tr.cfg = c
			tr.cfgHash = h
			tr.expireLocked(nowMin / tr.stepMin)
			stepFUPTier(tr, c, tr.sum, now)
		}
	}
}

func (st *SpeedTracker) swapRefilledLocked(uid int64, tr *userSpeedTrack, now time.Time) {
	if old := st.users[uid]; old != nil && old.tier >= 0 {
		// Preserve held tier and entry time so scope/window edits respect remaining cooldown.
		tr.tier = old.tier
		tr.enteredAt = old.enteredAt
	}
	next := stepFUPTier(tr, tr.cfg, tr.sum, now)
	if next < 0 && tr.sum == 0 {
		delete(st.users, uid)
	} else {
		st.users[uid] = tr
	}
}

// rebuildTrackFromRows counts every row the history query returned. A row stamped after
// nowMin counts too, at its own minute: its batch was stored before the query, and a rebuild
// captures only the batches recorded from right before the query on, while the warmup reads
// the users between its now and that point, so nothing else would count such a batch.
func rebuildTrackFromRows(c FUPConfig, rows []db.FupTrafficMinute, nowMin int64) *userSpeedTrack {
	tr := newUserSpeedTrack(c, fupConfigHash(c))
	curStep := nowMin / tr.stepMin
	minStep := curStep - int64(len(tr.buckets)) + 1
	var later []db.FupTrafficMinute
	for _, r := range rows {
		if r.Minute > nowMin {
			later = append(later, r)
			continue
		}
		amt := fupRowBytes(c, r)
		if r.Minute < 0 || amt <= 0 {
			continue
		}
		step := r.Minute / tr.stepMin
		if step < minStep || step > curStep {
			continue
		}
		b := &tr.buckets[int(step%int64(len(tr.buckets)))]
		b.step = step
		b.bytes += amt
		tr.sum += amt
	}
	for _, r := range later {
		tr.addLocked(r.Minute, fupRowBytes(c, r), r.Minute)
	}
	return tr
}

func fupRowBytes(c FUPConfig, r db.FupTrafficMinute) int64 {
	if c.Scope == FUPScopeMain {
		return r.MainBytes
	}
	return r.AllBytes
}

// WarmupActive seeds rolling buckets from fup_traffic_minute ONLY for users whose effective
// FUP is configured, guarding publication with the shared config generation so a slower
// warmup can never overwrite a newer snapshot's published FUP map and capturing concurrent
// batches recorded while history is read so none are lost across the swap.
func (st *SpeedTracker) WarmupActive(ctx context.Context, q *db.Queries, now time.Time) (bool, error) {
	const maxAttempts = 3
	for range maxAttempts {
		entered, stale, err := st.warmupOnce(ctx, q, now)
		if err != nil {
			return false, err
		}
		if !stale {
			return entered, nil
		}
	}
	return false, ErrWarmupStale
}

func (st *SpeedTracker) warmupOnce(ctx context.Context, q *db.Queries, now time.Time) (entered, stale bool, err error) {
	startGen, already := st.warmupStart()
	if already {
		return false, false, nil
	}
	effByUser, userIDs, maxWin, err := loadActiveFUPUsers(ctx, q)
	if err != nil {
		return false, false, err
	}
	nowMin := now.Unix() / 60
	var rows []db.FupTrafficMinute
	var rc *rebuildCapture
	if len(userIDs) > 0 {
		// Capture from here, right before the history query, as planRefills does: a batch
		// stored while the users were read is in the rows already, even one stamped after
		// nowMin (see rebuildTrackFromRows), and would count twice.
		rc = st.beginCapture()
		defer st.endCapture(rc)
		sinceMin := nowMin - int64(maxWin) + 1
		rows, err = q.ListRecentFUPTrafficMinutesForUsers(ctx, db.ListRecentFUPTrafficMinutesForUsersParams{
			SinceMinute: sinceMin,
			UserIds:     userIDs,
		})
		if err != nil {
			return false, false, err
		}
	}
	entered, stale = st.applyWarmup(startGen, effByUser, rows, rc, now, nowMin)
	return entered, stale, nil
}

func (st *SpeedTracker) warmupStart() (gen uint64, warmed bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.gen, st.warmed
}

func loadActiveFUPUsers(ctx context.Context, q *db.Queries) (map[int64]FUPConfig, []int64, int, error) {
	spRows, err := q.ListTariffSpeedPolicies(ctx)
	if err != nil {
		return nil, nil, 0, err
	}
	tariffFUP := make(map[int64]*FUPConfig, len(spRows))
	for _, r := range spRows {
		if cfg := DecodeFUP(r.Fup); cfg != nil {
			tariffFUP[r.ID] = cfg
		}
	}
	users, err := q.ListUsers(ctx)
	if err != nil {
		return nil, nil, 0, err
	}
	effByUser := make(map[int64]FUPConfig)
	var ids []int64
	maxWin := 0
	for _, u := range users {
		var tf *FUPConfig
		if u.TariffID.Valid {
			tf = tariffFUP[u.TariffID.Int64]
		}
		eff := EffectiveFUP(u, tf)
		if eff == nil || len(eff.Tiers) == 0 {
			continue
		}
		norm := eff.Normalized()
		effByUser[u.ID] = norm
		ids = append(ids, u.ID)
		if norm.WindowMinutes > maxWin {
			maxWin = norm.WindowMinutes
		}
	}
	return effByUser, ids, maxWin, nil
}

func (st *SpeedTracker) applyWarmup(startGen uint64, effByUser map[int64]FUPConfig, rows []db.FupTrafficMinute, rc *rebuildCapture, now time.Time, nowMin int64) (entered, stale bool) {
	byUser := groupFUPRows(rows, effByUser)
	rebuilt := make(map[int64]*userSpeedTrack, len(byUser))
	for uid, urows := range byUser {
		rebuilt[uid] = rebuildTrackFromRows(effByUser[uid].Normalized(), urows, nowMin)
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if rc != nil {
		delete(st.captures, rc)
	}
	if st.warmed {
		return false, false
	}
	if st.gen != startGen {
		return false, true
	}
	if rc != nil {
		applyCaptureDeltas(rebuilt, rc.deltas, nowMin)
	}
	for uid := range st.users {
		if _, ok := effByUser[uid]; !ok {
			delete(st.users, uid)
		}
	}
	for uid, tr := range rebuilt {
		if st.swapWarmupLocked(uid, tr, now) {
			entered = true
		}
	}
	st.publishActiveLocked(effByUser)
	st.warmed = true
	return entered, false
}

func (st *SpeedTracker) swapWarmupLocked(uid int64, tr *userSpeedTrack, now time.Time) bool {
	// Replace any pre-existing live track with durable minute rows while preserving a
	// compatible live track's held tier and entry time for remaining cooldown.
	if old := st.users[uid]; old != nil && old.tier >= 0 && sameCounting(old, tr.cfg) {
		tr.tier = old.tier
		tr.enteredAt = old.enteredAt
	}
	tier := stepFUPTier(tr, tr.cfg, tr.sum, now)
	if tier >= 0 || tr.sum > 0 {
		st.users[uid] = tr
	} else {
		delete(st.users, uid)
	}
	return tier >= 0
}

func stepFUPTier(tr *userSpeedTrack, c FUPConfig, used int64, now time.Time) int {
	raw := rawFUPTier(c.Tiers, used)
	if tr.tier >= len(c.Tiers) {
		setFUPTier(tr, raw, now)
		return tr.tier
	}
	if raw > tr.tier {
		setFUPTier(tr, raw, now)
		return tr.tier
	}
	if raw < tr.tier {
		return relaxFUPTier(tr, c, used, now)
	}
	return tr.tier
}

func setFUPTier(tr *userSpeedTrack, tier int, now time.Time) {
	tr.tier = tier
	if tier >= 0 {
		tr.enteredAt = now
		return
	}
	tr.enteredAt = time.Time{}
}

func relaxFUPTier(tr *userSpeedTrack, c FUPConfig, used int64, now time.Time) int {
	cd := c.Cooldown()
	if cd > 0 && now.Sub(tr.enteredAt) < time.Duration(cd)*time.Minute {
		return tr.tier
	}
	next := relaxedFUPTier(c, tr.tier, used)
	if next != tr.tier {
		setFUPTier(tr, next, now)
	}
	return tr.tier
}

func rawFUPTier(tiers []FUPTier, used int64) int {
	tier := -1
	for i, t := range tiers {
		if used >= t.ThresholdBytes {
			tier = i
		}
	}
	return tier
}

func relaxedFUPTier(c FUPConfig, cur int, used int64) int {
	next := cur
	for next >= 0 {
		thr := c.Tiers[next].ThresholdBytes
		var release bool
		if c.HysteresisPercent >= 100 {
			release = used < thr
		} else {
			cutoff := thr/100*int64(c.HysteresisPercent) + thr%100*int64(c.HysteresisPercent)/100
			release = used <= cutoff
		}
		if !release {
			break
		}
		next--
	}
	return next
}

func fupConfigHash(c FUPConfig) uint64 {
	k := keyhash.New()
	k.Int(int64(c.WindowMinutes))
	k.Int(int64(c.HysteresisPercent))
	k.Int(int64(c.Cooldown()))
	k.String(c.Scope)
	k.Int(int64(len(c.Tiers)))
	for _, t := range c.Tiers {
		k.Int(t.ThresholdBytes)
		k.Int(t.SpeedMbps)
	}
	return k.Sum()
}

// ResolveSpeed computes the user's effective speed read-only without mutating tracker state.
// A nil receiver is valid (returns base speed and active boost with zero FUP usage).
// Rules:
//   - FUP only ever lowers speed: min(tier, base) when base is finite.
//   - Boost applies only when strictly faster than the pre-boost speed (unlimited is fastest).
//   - ActiveBoost is always populated when boost is active so the UI can display/revoke it.
func (st *SpeedTracker) ResolveSpeed(u db.User, tariffFUP *FUPConfig, boost *db.UserBoost, now time.Time) SpeedState {
	return st.ResolveEffectiveSpeed(u, EffectiveFUP(u, tariffFUP), boost, now)
}

// ResolveEffectiveSpeed computes the user's effective speed using a pre-resolved effective
// FUP config (allowing callers such as snapshot policy builders to stay aligned with the
// tracker's coherent active FUP state).
func (st *SpeedTracker) ResolveEffectiveSpeed(u db.User, effFUP *FUPConfig, boost *db.UserBoost, now time.Time) SpeedState {
	tier, used := st.readFUPState(u.ID, effFUP, now)
	return buildSpeedState(u, effFUP, tier, used, boost, now)
}

func (st *SpeedTracker) readFUPState(userID int64, effFUP *FUPConfig, now time.Time) (tier int, used int64) {
	if st == nil || effFUP == nil || len(effFUP.Tiers) == 0 {
		return -1, 0
	}
	c := effFUP.Normalized()
	h := fupConfigHash(c)
	st.mu.Lock()
	defer st.mu.Unlock()
	tr := st.users[userID]
	if !sameCounting(tr, c) {
		return -1, 0
	}
	used = tr.sumAt(now.Unix() / 60)
	if tr.cfgHash == h {
		if tr.tier >= 0 && tr.tier < len(c.Tiers) {
			return tr.tier, used
		}
		return -1, used
	}
	// Counting window and scope match while tiers/hysteresis/cooldown changed: evaluate on a
	// stack copy so ResolveSpeed stays read-only and never drops the existing window.
	cp := *tr
	return stepFUPTier(&cp, c, used, now), used
}

func buildSpeedState(u db.User, effFUP *FUPConfig, tier int, used int64, boost *db.UserBoost, now time.Time) SpeedState {
	state := SpeedState{Mode: SpeedModeNormal, FUPWindowUsed: used, FUPTier: tier}
	if effFUP != nil {
		state.FUPWindowMin = effFUP.Normalized().WindowMinutes
		if tier >= 0 && tier < len(effFUP.Tiers) {
			state.FUPTierSpeed = effFUP.Tiers[tier].SpeedMbps
		}
	}
	// Pre-boost speed: base shelf lowered by active FUP tier when slower.
	preUnlimited := !u.SpeedLimit.Valid
	var preMbps int64
	if u.SpeedLimit.Valid {
		preMbps = u.SpeedLimit.Int64
	}
	if tier >= 0 && effFUP != nil && tier < len(effFUP.Tiers) {
		tierSpeed := effFUP.Tiers[tier].SpeedMbps
		if preUnlimited || tierSpeed < preMbps {
			state.Mode = SpeedModeFUP
			preUnlimited = false
			preMbps = tierSpeed
		}
	}
	state.EffectiveMbps = preMbps
	if boost == nil || !BoostActive(*boost, now) {
		return state
	}
	b := *boost
	state.ActiveBoost = &b
	if b.Unlimited {
		if !preUnlimited {
			state.Mode = SpeedModeBoost
			state.EffectiveMbps = 0
		}
		return state
	}
	if !preUnlimited && b.SpeedMbps > preMbps {
		state.Mode = SpeedModeBoost
		state.EffectiveMbps = b.SpeedMbps
	}
	return state
}
