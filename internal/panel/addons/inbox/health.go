package inbox

import (
	"context"
	"slices"
	"time"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
)

// sessionStale is how old the last handshake of a running installation may be: an SDK makes the
// next one within its token's 15 minutes (§12.4).
const sessionStale = 20 * time.Minute

// DegradedReason is why an installation that runs counts as degraded (§11.4).
type DegradedReason string

const (
	// DegradedSession: it has made no handshake for over 20 minutes.
	DegradedSession DegradedReason = "session_stale"
	// DegradedLane: a lane it was given takes no work, so whoever waits for the addon there gets
	// none (Health.Lanes tells which).
	DegradedLane DegradedReason = "lane_silent"
	// DegradedMigration: its data were not moved after an update (Health.Migration).
	DegradedMigration DegradedReason = "migrate_failed"
	// DegradedReported: the addon says so itself (Health.Report).
	DegradedReported DegradedReason = "reported"
	// DegradedCheck: its last check failed (Health.Check).
	DegradedCheck DegradedReason = "check_failed"
	// DegradedRestarts: its container was started over twice or more within ten minutes. At five the
	// host stops it (crashloop).
	DegradedRestarts DegradedReason = "restarts"
	// DegradedMemory: its container ran out of memory within ten minutes.
	DegradedMemory DegradedReason = "out_of_memory"
	// DegradedIsolation: the host has stopped its container, as the firewall tables that hold the
	// addons apart are gone and cannot be put back. It starts again once they are.
	DegradedIsolation DegradedReason = "not_isolated"
)

// Health is how an installation does (§12.4): what the panel knows of its process, and what of
// that makes it degraded. The panel works it out when asked and stores none of it.
type Health struct {
	v3auth.Runtime
	// Lanes are those the last handshake gave that somebody waits in for the addon.
	Lanes []LaneHealth
	// Degraded is empty for an installation that does well, and for one that is not to run.
	Degraded []DegradedReason
}

// LaneHealth is a lane of an installation. Works: a poll serves it or did less than 5 seconds
// ago, or the addon has an item of it in hand.
type LaneHealth struct {
	Lane  string
	Works bool
}

// Shown is how the admin sees an installation the panel has in state (§11.4): one that runs with
// errors is degraded.
func (h Health) Shown(state v3auth.InstallState) v3auth.InstallState {
	if state == v3auth.InstallRunning && len(h.Degraded) > 0 {
		return v3auth.InstallDegraded
	}
	return state
}

// HostHealth is what the host finds wrong with the container of an installation that runs,
// DegradedRestarts, DegradedMemory and DegradedIsolation (§12.4: v3host.Reader.Degraded); none for one
// it finds well or knows nothing of.
type HostHealth func(iid string) []DegradedReason

// HealthStore is what the health of installations takes from the panel's database
// (v3store.Runtimes).
type HealthStore interface {
	// List is what the panel knows of the processes of iids, in one query. One it knows nothing of
	// is not there.
	List(ctx context.Context, iids []string) ([]v3auth.Runtime, error)
}

// Healths tells how installations do.
type Healths struct {
	inbox *Dispatcher
	store HealthStore
	host  HostHealth
	clock Clock
}

// NewHealths goes by the polls of d, by what store keeps and by host, nil for none.
func NewHealths(d *Dispatcher, store HealthStore, host HostHealth, clock Clock) *Healths {
	return &Healths{inbox: d, store: store, host: host, clock: clock}
}

// Health is how iid does. An installation the panel knows nothing of, as one that has made no
// handshake yet, has the zero one.
func (h *Healths) Health(ctx context.Context, iid string) (Health, error) {
	healths, err := h.HealthList(ctx, []string{iid})
	return healths[iid], err
}

// HealthList is how iids do, by iid, in one query whatever their number. An installation the
// panel knows nothing of is not there.
func (h *Healths) HealthList(ctx context.Context, iids []string) (map[string]Health, error) {
	runtimes, err := h.store.List(ctx, iids)
	if err != nil {
		return nil, err
	}
	now := h.clock.Now()
	healths := make(map[string]Health, len(runtimes))
	for _, rt := range runtimes {
		healths[rt.IID] = h.of(rt, now)
	}
	return healths, nil
}

// of is the health of the installation rt is of, at now.
func (h *Healths) of(rt v3auth.Runtime, now time.Time) Health {
	health := Health{Runtime: rt, Lanes: h.lanes(rt)}
	// One that is stopped, suspended or not started yet has no process to do well or badly.
	if rt.State != v3auth.InstallRunning && rt.State != v3auth.InstallPendingConsent {
		return health
	}
	for _, trouble := range []struct {
		reason DegradedReason
		found  bool
	}{
		{DegradedSession, now.Sub(rt.Session.At) > sessionStale},
		{DegradedLane, slices.ContainsFunc(health.Lanes, func(l LaneHealth) bool { return !l.Works })},
		{DegradedMigration, rt.Migration.Failed()},
		{DegradedReported, rt.Report.Status == v3auth.ReportDegraded},
		{DegradedCheck, rt.Check.Status == v3auth.CheckFail},
	} {
		if trouble.found {
			health.Degraded = append(health.Degraded, trouble.reason)
		}
	}
	if h.host != nil {
		health.Degraded = append(health.Degraded, h.host(rt.IID)...)
	}
	return health
}

// lanes are the lanes of the installation the panel keeps in memory, in which a caller waits for
// the addon: a payment adapter has payments and no interactive. The events lane is not among
// them: an addon may take its time over a batch, and what it has not read waits for it
// (Runtime.UnreadSince).
func (h *Healths) lanes(rt v3auth.Runtime) []LaneHealth {
	var lanes []LaneHealth
	for _, lane := range spec.LaneOrder {
		if inMemory(lane) && slices.Contains(rt.Session.Lanes, lane) {
			lanes = append(lanes, LaneHealth{Lane: lane, Works: h.inbox.Works(rt.IID, rt.Session.Epoch, lane)})
		}
	}
	return lanes
}
