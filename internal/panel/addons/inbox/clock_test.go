package inbox

import (
	"slices"
	"sync"
	"time"
)

// fakeClock is a Clock the test moves. AfterFunc runs its function inside Advance, in the
// order of time, so a test needs no sleep; synctest.Wait then lets the goroutines it woke run.
type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimer
	// lateStops makes Stop come too late, as with the system's clock when the timer has fired
	// and its function waits for the dispatcher's lock: the function still runs.
	lateStops bool
}

type fakeTimer struct {
	clock *fakeClock
	at    time.Time
	f     func()
	over  bool // ran or stopped
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) AfterFunc(d time.Duration, f func()) Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &fakeTimer{clock: c, at: c.now.Add(d), f: f}
	c.timers = append(c.timers, t)
	return t
}

func (t *fakeTimer) Stop() bool {
	t.clock.mu.Lock()
	defer t.clock.mu.Unlock()
	if t.clock.lateStops {
		return false
	}
	stopped := !t.over
	t.over = true
	return stopped
}

// stopLate makes every Stop from now on come too late.
func (c *fakeClock) stopLate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lateStops = true
}

// Advance moves the clock by d, running every timer due on the way at its own time.
func (c *fakeClock) Advance(d time.Duration) {
	end := c.Now().Add(d)
	for {
		t := c.nextDue(end)
		if t == nil {
			break
		}
		t.f()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = end
}

// Jump moves the clock by d and runs no timer: the system's clock, whose timer has not run yet.
func (c *fakeClock) Jump(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// nextDue is the earliest timer due by end, marked as run, with the clock at its time.
func (c *fakeClock) nextDue(end time.Time) *fakeTimer {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.timers = slices.DeleteFunc(c.timers, func(t *fakeTimer) bool { return t.over })
	var next *fakeTimer
	for _, t := range c.timers {
		if !t.at.After(end) && (next == nil || t.at.Before(next.at)) {
			next = t
		}
	}
	if next == nil {
		return nil
	}
	next.over = true
	if next.at.After(c.now) {
		c.now = next.at
	}
	return next
}
