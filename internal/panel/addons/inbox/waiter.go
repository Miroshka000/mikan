package inbox

import (
	"context"
	"slices"
	"time"
)

// waiter is a poll in progress: the lanes it serves and how it is woken.
type waiter struct {
	iid string
	// lanes are the lanes it serves, in the order of its answer. Only its own goroutine
	// changes them, under d.mu; it reads them without the lock.
	lanes []string
	// wake holds one signal: one that comes while the poll is not waiting yet still ends its
	// next wait, so no wakeup is lost between a look at the lanes and the wait.
	wake    chan struct{}
	waiting bool // blocked in wait
	// revoked: Revoke took the poll out. It no longer counts for the liveness of its lanes and
	// hands out nothing.
	revoked bool
}

func newWaiter(iid string, lanes []string) *waiter {
	return &waiter{iid: iid, lanes: lanes, wake: make(chan struct{}, 1)}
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

// wakeOne wakes the poll that came first of those waiting on lane, when the lane has an item to
// take. One is enough: the woken poll takes what it has room for, and a poll that ends wakes the
// next for what is left. Under d.mu.
func (inst *install) wakeOne(lane string) {
	if !inst.lane(lane).takeable() {
		return
	}
	for _, w := range inst.waiters {
		if w.waiting && !w.revoked && w.serves(lane) {
			w.signal()
			return
		}
	}
}

// Wake wakes every poll of lane, of every installation, to take from the lane's source again:
// the source calls it when the lane has something new. A poll reads its credential again
// before it takes anything, so a wake for nothing costs that read and the source's look.
func (d *Dispatcher) Wake(lane string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, inst := range d.installs {
		for _, w := range inst.waiters {
			if !w.revoked && w.serves(lane) {
				w.signal()
			}
		}
	}
}

// waitEnd is what ended a wait.
type waitEnd int

const (
	woken     waitEnd = iota // a lane may have something, or the poll was revoked
	timedOut                 // wait_ms is over
	cancelled                // the request ended
	closing                  // the panel stops
)

// wait blocks the poll until one of its lanes may have an item, until expired is closed, ctx
// ends or the dispatcher closes. A Revoke or Close that came while the poll was not waiting
// ends the wait at once all the same: the signal Revoke leaves stays in wake, d.done stays
// closed.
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
	case <-d.done:
		return closing
	}
}

// park marks w waiting, unless an item one of its lanes in memory may take came while it was
// not waiting: Call wakes waiting polls alone.
func (d *Dispatcher) park(w *waiter) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	inst := d.installs[w.iid]
	for _, lane := range w.lanes {
		if inMemory(lane) && inst.lane(lane).takeable() {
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
