package inbox

import (
	"fmt"
	"slices"
	"time"

	"mikan/internal/panel/addons/spec"
)

// The lanes the dispatcher keeps in memory: §12.3 keeps the queue of interactive in the
// panel's memory and the leases of events and jobs in its database, and payments and the
// synchronous items of control are calls a caller waits on, as interactive is.
const (
	laneControl     = "control"
	laneInteractive = "interactive"
	lanePayments    = "payments"
)

// memoryLanes are the lanes Call puts items into.
var memoryLanes = []string{laneControl, laneInteractive, lanePayments}

// liveWindow is how long a lane stays live after its last poll ended: within it an item waits
// for the next poll until its deadline, past it the addon takes no work (§12.3, §12.4).
const liveWindow = 5 * time.Second

// migrateKind is the one kind of the control lane whose lease extends: the admin or the panel
// waits on configure, check and stop, so their deadline does not grow (inbox.yaml, control).
const migrateKind = "lifecycle.migrate"

// hookKind is the one kind that never waits for the next poll: without a poll waiting now the
// panel applies the hook's failure policy at once (inbox.yaml, interactive; §12.1).
const hookKind = "hook"

func inMemory(lane string) bool { return slices.Contains(memoryLanes, lane) }

// extends: the lease of an item of kind in lane may be extended.
func extends(lane, kind string) bool {
	if !spec.Lanes[lane].Extend {
		return false
	}
	return lane != laneControl || kind == migrateKind
}

// extendLimit is how long a lease of lane may live with its extensions, from its delivery.
func extendLimit(lane string) time.Duration { return millis(spec.Lanes[lane].ExtendMaxMS) }

// boundedDeadline is d within the deadline bounds of kind, or else of its lane; zero takes
// the kind's default.
func boundedDeadline(lane, kind string, d time.Duration) (time.Duration, error) {
	b := spec.InboxKinds[kind].DeadlineMS
	if b.Max == 0 {
		b = spec.Lanes[lane].DeadlineMS
	}
	if d == 0 {
		d = millis(b.Default)
	}
	if d <= 0 {
		return 0, fmt.Errorf("inbox: an item of %s needs a deadline", kind)
	}
	return min(max(d, millis(b.Min)), millis(b.Max)), nil
}

func millis(n int) time.Duration { return time.Duration(n) * time.Millisecond }

// laneState is a lane of one installation: the items a caller waits on and the polls that
// serve it. Items queue in memory lanes alone, a lane of a source keeps the news of its source
// instead, and every lane keeps its liveness.
type laneState struct {
	queue    []*call // waiting to be taken, oldest first
	inFlight int     // taken and neither answered nor past their deadline
	limit    int     // in_flight of inbox.yaml
	active   int     // polls in progress that serve the lane
	lastPoll time.Time
	// news: the lane's source has had something new since a poll of the installation last
	// looked at it.
	news bool
}

func newLaneState(lane string) *laneState {
	return &laneState{limit: spec.Lanes[lane].InFlight}
}

// takeable: a poll may take the item at the head of the queue now.
func (l *laneState) takeable() bool { return len(l.queue) > 0 && l.inFlight < l.limit }

// hasWork: a poll that looks at the lane now may find something to take.
func (l *laneState) hasWork() bool { return l.news || l.takeable() }

// full: the queue holds as many items as the lane holds in flight. One more would wait for the
// addon to answer that many first and would mostly outwait its deadline; refused at once, the
// callers the panel does not control (a frame's ui.rpc, a provider's webhook) cannot pile up in
// its memory.
func (l *laneState) full() bool { return len(l.queue) >= l.limit }

// live: a poll serves the lane now, or the last one ended less than liveWindow ago.
func (l *laneState) live(now time.Time) bool {
	return l.active > 0 || (!l.lastPoll.IsZero() && now.Sub(l.lastPoll) < liveWindow)
}

// idle: nothing of the lane needs remembering.
func (l *laneState) idle(now time.Time) bool {
	return len(l.queue) == 0 && l.inFlight == 0 && !l.live(now)
}

// servedLanes are the lanes a poll serves, in the order it fills its answer in: those asked
// for that the panel serves and the grant gives. The rest are skipped, not refused (§12.3).
func (d *Dispatcher) servedLanes(asked, granted []string) []string {
	var out []string
	for _, lane := range spec.LaneOrder {
		if slices.Contains(asked, lane) && slices.Contains(granted, lane) && d.serves(lane) {
			out = append(out, lane)
		}
	}
	return out
}

// serves: the panel serves lane, from memory or from a source.
func (d *Dispatcher) serves(lane string) bool {
	return inMemory(lane) || d.sources[lane] != nil
}
