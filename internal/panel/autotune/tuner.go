package autotune

import (
	"context"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"

	"mikan/internal/nodeapi"
	"mikan/internal/pace"
	"mikan/internal/panel/devreport"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/nodesync"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// Nodes is what the tuner needs from the running nodes (nodesync.Manager).
type Nodes interface {
	Activity(ctx context.Context, id int64) (nodeapi.Activity, error)
	CheckTarget(ctx context.Context, id int64, req nodeapi.TargetCheckRequest) (nodeapi.TargetResult, error)
	ScanTargets(ctx context.Context, id int64, req nodeapi.TargetScanRequest) (nodeapi.TargetScan, error)
	Health(id int64) (nodesync.HealthView, bool)
	// Probe is a node's last look at the internet through one of its outbounds, as the way
	// through another node's relay; the node keeps an answer for a minute.
	Probe(ctx context.Context, id int64, proxy string) (nodeapi.ProbeResult, error)
}

// Options are the tuner's timings. The windows are long on purpose: a server whose
// traffic the DPI drops at random (every port loses some connections) must not look like
// a server with one blocked port.
type Options struct {
	Tick        time.Duration // detector round
	Window      time.Duration // how far back device activity counts
	Hold        time.Duration // an inbound stays cut off this long before anything changes
	Cooldown    time.Duration // no second change of the same kind of one inbound before this
	Escalate    time.Duration // a port move that did not help: another target after this
	CheckEvery  time.Duration // REALITY target checks
	TargetFails int           // failed target checks in a row before the target is replaced
	// At most MaxChanges automatic changes of one inbound per ChangesWindow: a protocol the
	// DPI recognizes by its traffic is not fixed by ports and targets.
	MaxChanges    int
	ChangesWindow time.Duration
	Abandon       time.Duration // a port given up on a node is not picked again for this long
	Busy          time.Duration // the nodes' listeners are looked at for a port another program holds
}

func DefaultOptions() Options {
	return Options{Tick: 5 * time.Minute, Window: 30 * time.Minute, Hold: 30 * time.Minute, Cooldown: 6 * time.Hour,
		Escalate: time.Hour, CheckEvery: 15 * time.Minute, TargetFails: 3, MaxChanges: 3, ChangesWindow: 48 * time.Hour,
		Abandon: 7 * 24 * time.Hour, Busy: 15 * time.Second}
}

// Scaled shortens every timing by f, for tests on a real stack.
func (o Options) Scaled(f float64) Options {
	s := func(d *time.Duration) { *d = time.Duration(float64(*d) * f) }
	for _, d := range []*time.Duration{&o.Tick, &o.Window, &o.Hold, &o.Cooldown, &o.Escalate, &o.CheckEvery, &o.ChangesWindow, &o.Abandon, &o.Busy} {
		s(d)
	}
	return o
}

// Status is the tuner's view of one inbound, for the admin.
type Status struct {
	// CutOff: devices that reach the node's other inbounds do not reach this one, as their
	// activity (Blocked, Reached) or the apps' reports (Reports) tell.
	CutOff  bool
	Since   time.Time // cut off since
	Blocked int       // devices cut off from it
	Reached int       // devices that reached it (of those that try every inbound)
	// Reports is what the mikan apps reported of it in the window (devreport), new every
	// round: its Top is never changed in place.
	Reports ReportVerdict
	// Stuck says why a cut-off inbound stays as it is: off (switched off), waiting (a
	// change was made, clients are catching up), no_port, no_target, exhausted.
	Stuck string
	// The REALITY target's last check; TargetAt is zero before the first one.
	TargetOK    bool
	TargetError string
	TargetAt    time.Time
}

// Tuner detects blocked inbounds and moves them. Rounds are serialized (stepMu): Run and
// anything that asks for one wait for each other.
type Tuner struct {
	st       *store.Store
	inbounds *domain.Inbounds // moves ports by the admin's rules, without a dry run on the node
	set      *settings.Settings
	nodes    Nodes
	changes  domain.Changes
	log      *slog.Logger
	now      func() time.Time
	o        Options
	pick     func(n int) int // index of the port to move to; random unless a test fixes it

	stepMu sync.Mutex    // one round at a time
	round  time.Duration // overrides roundTimeout; tests only

	mu    sync.Mutex
	state map[int64]*state // by inbound id
	busy  map[int64]string // by inbound id (a relay: minus the node's id): why a busy listener stays, as last logged
	// relayLeft are the ports each node's relay left lately, by node id: there is no event
	// table for them as there is for inbounds, so a restart forgets them.
	relayLeft map[int64]map[string]time.Time
	// relayFails are the failed checks in a row of each relay's own site, relayPicked when a
	// site next to its server was last looked for; relayBlocked since when its sources have
	// not reached it, relayMoved when its port was last moved for that; by node id.
	relayFails   map[int64]int
	relayPicked  map[int64]time.Time
	relayBlocked map[int64]time.Time
	relayMoved   map[int64]time.Time

	busyMu sync.Mutex // one MoveBusy at a time

	// What only a round touches: its own timings, and the targets that failed a check lately
	// (not picked again). The target checks of a round run side by side and note failures
	// under mu; a replacement reads them once the checks are over.
	failed    map[string]time.Time
	checkedAt time.Time
	// stockTried is when a site was last looked for for an inbound on the stock site
	// (leaveStockSite), by inbound id; under mu.
	stockTried map[int64]time.Time
	prunedAt   time.Time
}

type state struct {
	Status
	fails int // target checks failed in a row
	// activityCut: the devices' activity cut the inbound off when its node last told it.
	activityCut bool
}

func New(st *store.Store, set *settings.Settings, nodes Nodes, changes domain.Changes, log *slog.Logger, now func() time.Time, o Options) *Tuner {
	return &Tuner{st: st, inbounds: domain.NewInbounds(st, nil, now), set: set, nodes: nodes, changes: changes, log: log, now: now, o: o, pick: rand.IntN,
		state: map[int64]*state{}, busy: map[int64]string{}, relayLeft: map[int64]map[string]time.Time{}, failed: map[string]time.Time{}, stockTried: map[int64]time.Time{},
		relayFails: map[int64]int{}, relayPicked: map[int64]time.Time{}, relayBlocked: map[int64]time.Time{}, relayMoved: map[int64]time.Time{}}
}

// Status returns the tuner's view of an inbound; false before its first round.
func (t *Tuner) Status(id int64) (Status, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	s, ok := t.state[id]
	if !ok {
		return Status{}, false
	}
	return s.Status, true
}

func (t *Tuner) Run(ctx context.Context) {
	if t.o.Busy > 0 {
		var wg sync.WaitGroup
		defer wg.Wait()
		wg.Go(func() { pace.Tick(ctx, t.o.Busy, t.MoveBusy) })
	}
	pace.Tick(ctx, t.o.Tick, t.Step)
}

// roundTimeout is the most a round may take: a node that does not answer holds a check for
// 15 seconds and a scan for 45, and a round must end before the next tick for the
// detector to run on time.
func (t *Tuner) roundTimeout() time.Duration {
	if t.round > 0 {
		return t.round
	}
	return max(t.o.Tick, 2*time.Minute)
}

// Step runs a detector round over all nodes and, when due, a target round.
func (t *Tuner) Step(ctx context.Context) {
	t.stepMu.Lock()
	defer t.stepMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, t.roundTimeout())
	defer cancel()
	w, err := t.load(ctx)
	if err != nil {
		t.log.Error("autotune: load", "err", err)
		return
	}
	t.forget(w)
	checks := w.now.Sub(t.checkedAt) >= t.o.CheckEvery
	if checks {
		t.checkedAt = w.now
		t.checkTargets(ctx, w)
	}
	// After the inbounds' checks: a relay follows the site an inbound just moved to.
	t.relayTargets(ctx, w, checks)
	t.relayPorts(ctx, w)
	for _, n := range w.nodes {
		t.detect(ctx, w, n)
	}
	if w.now.Sub(t.prunedAt) >= 24*time.Hour {
		t.prunedAt = w.now
		if err := t.st.Q.PruneInboundEvents(ctx, w.now.Add(-30*24*time.Hour).Unix()); err != nil {
			t.log.Error("autotune: prune events", "err", err)
		}
		if err := t.st.Q.PruneSubFetches(ctx, w.now.Add(-fetchesKeep).Unix()); err != nil {
			t.log.Error("autotune: prune subscription fetches", "err", err)
		}
		if err := t.st.Q.PruneInboundReach(ctx, w.now.Add(-reachKeep).Unix()); err != nil {
			t.log.Error("autotune: prune reach", "err", err)
		}
		// With the reports switched off too: what was taken in ages out all the same.
		if err := t.st.Q.PruneDeviceReports(ctx, devreport.BucketOf(w.now.Add(-devreport.Keep))); err != nil {
			t.log.Error("autotune: prune device reports", "err", err)
		}
		t.mu.Lock()
		for dest, at := range t.failed {
			if w.now.Sub(at) >= 24*time.Hour {
				delete(t.failed, dest)
			}
		}
		t.mu.Unlock()
	}
}

// reachStep: a newer reach of the same inbound is written down only this much later; the
// detector needs "reached before", not the exact time.
const reachStep = time.Hour

// forget drops what the tuner knew about inbounds that are gone or switched off.
func (t *Tuner) forget(w *world) {
	live := map[int64]bool{}
	for _, n := range w.nodes {
		for _, in := range w.inbounds[n.ID] {
			if in.Enabled != 0 {
				live[in.ID] = true
			}
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for id := range t.state {
		if !live[id] {
			delete(t.state, id)
		}
	}
}

func (t *Tuner) stateLocked(id int64) *state {
	s := t.state[id]
	if s == nil {
		s = &state{}
		t.state[id] = s
	}
	return s
}

func (t *Tuner) setStuck(id int64, why string) {
	t.mu.Lock()
	t.stateLocked(id).Stuck = why
	t.mu.Unlock()
}

func (t *Tuner) detect(ctx context.Context, w *world, n db.Node) {
	var enabled []db.Inbound
	for _, in := range w.inbounds[n.ID] {
		if in.Enabled != 0 {
			enabled = append(enabled, in)
		}
	}
	if len(enabled) == 0 {
		return
	}
	since := w.now.Add(-t.o.Window)
	var verdicts map[int64]Verdict
	act, err := t.nodes.Activity(ctx, n.ID)
	known := err == nil
	// Whether a change may follow: the panel must reach the node, or the clients would get a
	// port or a site the node never does.
	reachable := known
	if known {
		t.recordReach(ctx, w, enabled, act)
		verdicts = Detect(Evidence{Inbounds: enabled, Users: w.users, Activity: act, Reach: w.reach, Since: since})
	} else {
		// A node older than 0.3 has no activity: the apps' reports are all there is to judge
		// by. One that does not answer tells none, and its inbounds wait for it: what the apps
		// say is noted, nothing changes.
		hv, ok := t.nodes.Health(n.ID)
		reachable = ok && hv.OK
		t.log.Debug("autotune: activity", "node", n.ID, "reachable", reachable, "err", err)
	}
	for _, x := range enabled {
		v, rep := verdicts[x.ID], reportVerdict(x, w.reports[x.ID], since.Unix())
		rep.Reached = v.Reached
		if !t.judge(x.ID, w.now, v, known, rep) || !reachable {
			continue
		}
		var why Why
		if v.CutOff() {
			why.Activity = &WhyActivity{Blocked: v.Blocked, Reached: v.Reached, Networks: v.Networks}
		}
		if rep.CutOff() {
			why.Reports = &WhyReports{OK: rep.OK, Blocked: rep.Blocked, Networks: rep.Networks, Handshake: rep.Handshake, Top: rep.Top}
		}
		t.remedy(ctx, w, n, x, rep, why)
	}
}

// judge notes an inbound's verdicts of the round, the activity's (v; known is false when
// the node did not tell it) and the apps' (rep), and says whether the inbound has been cut
// off for Hold: either cuts it off.
func (t *Tuner) judge(id int64, now time.Time, v Verdict, known bool, rep ReportVerdict) (due bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.stateLocked(id)
	s.Reports = rep
	if known {
		s.Blocked, s.Reached, s.activityCut = v.Blocked, v.Reached, v.CutOff()
	}
	cut := v.CutOff() || rep.CutOff()
	switch {
	case !cut && !known && s.activityCut:
		// The activity cut it off when the node last told it: a round the node does not
		// answer in changes nothing of that, as before the apps reported.
		return false
	case !cut:
		s.CutOff, s.Since, s.Stuck = false, time.Time{}, ""
		return false
	case !s.CutOff:
		s.CutOff, s.Since = true, now
	}
	return now.Sub(s.Since) >= t.o.Hold
}

// recordReach writes down which inbounds the node's known devices got through to, for the
// detector's "reached before".
func (t *Tuner) recordReach(ctx context.Context, w *world, inbounds []db.Inbound, act nodeapi.Activity) {
	ids := make(map[string]int64, len(inbounds))
	for _, in := range inbounds {
		ids[in.Name] = in.ID
	}
	// What is new enough to write down, each (slot, inbound) once with its latest time.
	type key struct {
		slot string
		id   int64
	}
	due := map[key]int64{}
	for _, c := range act.Clients {
		if _, known := w.users[c.Slot]; !known {
			continue
		}
		for name, at := range c.Seen {
			id, ok := ids[name]
			if !ok || at-w.reach[c.Slot][id] < int64(reachStep/time.Second) {
				continue
			}
			k := key{c.Slot, id}
			due[k] = max(due[k], at)
		}
	}
	if len(due) == 0 {
		return
	}
	p := db.UpsertInboundReachesParams{}
	for k, at := range due {
		p.Slots, p.InboundIds, p.Ats = append(p.Slots, k.slot), append(p.InboundIds, k.id), append(p.Ats, at)
	}
	// One blind upsert for the whole node: READ COMMITTED.
	err := t.st.TxRC(ctx, func(q *db.Queries) error { return q.UpsertInboundReaches(ctx, p) })
	if err != nil {
		t.log.Error("autotune: record reach", "err", err)
		return
	}
	// The cache only after the commit: a retry must still write every reach.
	for k, at := range due {
		if w.reach[k.slot] == nil {
			w.reach[k.slot] = map[int64]int64{}
		}
		w.reach[k.slot][k.id] = at
	}
}

// history of an inbound's automatic changes in the round's event window.
type history struct {
	lastPort, lastSNI time.Time
	recent            int // changes within ChangesWindow
}

func (t *Tuner) history(w *world, id int64) history {
	var h history
	for _, e := range w.events {
		if e.InboundID != id {
			continue
		}
		at := time.Unix(e.CreatedAt, 0)
		switch e.Kind {
		case "port":
			h.lastPort = at
		case "sni":
			h.lastSNI = at
		}
		// A move off a port another program held gives clients the same time to catch up,
		// but it is no sign of a blocked protocol: it does not count against MaxChanges.
		if w.now.Sub(at) < t.o.ChangesWindow && e.Reason != ReasonBusy {
			h.recent++
		}
	}
	return h
}
