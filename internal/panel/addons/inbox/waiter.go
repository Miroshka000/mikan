package inbox

import (
	"context"
	"slices"
	"time"

	"mikan/internal/panel/addons/v3auth"
)

// waiter is a poll in progress: the lanes it serves and how it is woken.
type waiter struct {
	iid string
	// epoch is of the process it is of: its credential is of one epoch, however often it is read.
	epoch int64
	// lanes are the lanes it serves, in the order of its answer. Only its own goroutine
	// changes them, under d.mu; it reads them without the lock.
	lanes []string
	// wake holds one signal: one that comes while the poll is not waiting yet still ends its
	// next wait, so no wakeup is lost between a look at the lanes and the wait.
	wake    chan struct{}
	waiting bool // blocked in wait
	// revoked: Revoke took the poll out, or a poll of the process that took over (meet). It no
	// longer counts for the liveness of its lanes and hands out nothing.
	revoked bool
	// stop ends the poll's context, with errPollOver: Close calls it, and revoke for a poll
	// that is not waiting.
	stop context.CancelCauseFunc
}

func newWaiter(p v3auth.Principal, lanes []string, stop context.CancelCauseFunc) *waiter {
	return &waiter{iid: p.IID, epoch: p.Epoch, lanes: lanes, wake: make(chan struct{}, 1), stop: stop}
}

// signal wakes w, or makes its next wait end at once, and w stops counting as waiting, so
// wakeOne picks another poll for the next item. Under d.mu.
func (w *waiter) signal() {
	w.waiting = false
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// drain drops a signal w has not used: what it signals is what the poll is about to look at.
func (w *waiter) drain() {
	select {
	case <-w.wake:
	default:
	}
}

func (w *waiter) serves(lane string) bool { return slices.Contains(w.lanes, lane) }

// attach counts w's lanes as served. Under d.mu.
func (inst *install) attach(w *waiter) {
	for _, lane := range w.lanes {
		inst.lane(lane).active++
	}
}

// detach stops counting w's lanes as served; a poll that ended with an answer at end leaves
// them live from then on, a zero end leaves them as they are. Under d.mu.
func (inst *install) detach(w *waiter, end time.Time) {
	for _, lane := range w.lanes {
		l := inst.lane(lane)
		l.active--
		if !end.IsZero() {
			l.lastPoll = end
		}
	}
}

// wakeOne wakes the poll that came first of those waiting on lane, when a look at the lane may
// find something. One is enough: the woken poll takes what it has room for, and a poll that
// ends wakes the next for what is left. Under d.mu.
func (inst *install) wakeOne(lane string) {
	if !inst.lane(lane).hasWork() {
		return
	}
	if w := inst.firstWaiting(lane); w != nil {
		w.signal()
	}
}

// firstWaiting is the poll that came first of those waiting on lane now; nil when none does.
// Under d.mu.
func (inst *install) firstWaiting(lane string) *waiter {
	for _, w := range inst.waiters {
		if w.waiting && !w.revoked && w.serves(lane) {
			return w
		}
	}
	return nil
}

// Wake tells the polls of lane that its source has something new; the source calls it without
// knowing whose the news is. In every installation with a poll of the lane one waiting poll
// looks, and the news waits for the next look when none waits now. A poll reads its credential
// again before it takes anything, and a source holds one batch of an installation at a time,
// so a wake costs an installation one read and one look rather than one per poll. A lane with
// no source, as one in memory, has no news: Wake leaves it alone.
//
// Wake also forgets the installations it passes that have nothing left to remember. The poll
// that ended last leaves its lanes live for liveWindow, so it cannot forget its installation
// itself; without a revocation nothing else looks at the installation again, while every Wake
// would.
func (d *Dispatcher) Wake(lane string) {
	// Only a look at a source spends news: kept on a lane in memory, it would wake the lane's
	// polls for nothing again and again, past their wait_ms. No panic: the source calls Wake from
	// its own goroutine, where nothing recovers one.
	if d.sources[lane] == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for iid, inst := range d.installs {
		l := inst.lanes[lane]
		if l == nil || l.active == 0 {
			// No poll serves the lane: the next one looks first thing. Nothing else of the
			// installation may be left either.
			d.forgetIdle(iid, inst)
			continue
		}
		l.news = true
		inst.wakeOne(lane)
	}
}

// waitEnd is what ended a wait.
type waitEnd int

const (
	woken     waitEnd = iota // a lane may have something, or the poll was revoked
	timedOut                 // wait_ms is over
	cancelled                // the poll's context ended: its request, Revoke or Close ended it
)

// wait blocks the poll until one of its lanes may have an item, until expired is closed or ctx,
// the poll's context, ends. A Revoke or Close that came while the poll was not waiting ends the
// wait at once all the same: the signal Revoke leaves stays in wake, and a context ended stays
// ended.
func (d *Dispatcher) wait(ctx context.Context, w *waiter, expired <-chan struct{}) waitEnd {
	if !d.park(w) {
		return woken
	}
	defer d.unpark(w)
	select {
	case <-w.wake:
		return woken
	case <-expired:
		return timedOut
	case <-ctx.Done():
		return cancelled
	}
}

// park marks w waiting, unless one of its lanes got something while it was not waiting, an item
// it may take or news of its source: Call and Wake wake waiting polls alone.
func (d *Dispatcher) park(w *waiter) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	inst := d.installs[w.iid]
	for _, lane := range w.lanes {
		if inst.lane(lane).hasWork() {
			return false
		}
	}
	w.waiting = true
	return true
}

func (d *Dispatcher) unpark(w *waiter) {
	d.mu.Lock()
	defer d.mu.Unlock()
	w.waiting = false
}
