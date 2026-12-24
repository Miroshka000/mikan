package transport

import (
	"context"
	"slices"
	"sync"
	"time"
)

// Limits are the requests an installation may make in a second: RPS in all, Mutations of those
// changing something (§6.5). Zero is no limit.
type Limits struct {
	RPS       int `json:"rps"`
	Mutations int `json:"mutations"`
}

// rateWindow is the panel's: it counts by whole seconds of its clock, and a sliding second here
// never passes the count of any of them, however the clocks differ.
const rateWindow = time.Second

// protocolInARow is how many calls of the protocol go in a row while one of the author's waits.
const protocolInARow = 4

// limiter holds a request back until the rate has room for it, so that the panel has nothing to
// refuse. The calls of the protocol go before those of the author: a poll that waits behind a
// hundred reads leaves the addon silent, and the panel shows it as unavailable. After protocolInARow of
// them one of the author's goes: a flood of items, each with its poll and its answer, stops no handler
// halfway.
type limiter struct {
	mu        sync.Mutex
	limits    Limits
	all       []time.Time // when the requests of the last second went, oldest first
	mutations []time.Time
	protocol  []*waiter
	ordinary  []*waiter
	inARow    int // calls of the protocol since the last of the author's
	timer     *time.Timer
}

type waiter struct {
	mutates bool
	ready   chan struct{}
}

// wait returns once the request may go.
func (l *limiter) wait(ctx context.Context, limits Limits, protocol, mutates bool) error {
	if err := ctx.Err(); err != nil {
		return err // or a call that goes nowhere would take the room of another
	}
	w := &waiter{mutates: mutates, ready: make(chan struct{})}
	l.mu.Lock()
	l.limits = limits
	if protocol {
		l.protocol = append(l.protocol, w)
	} else {
		l.ordinary = append(l.ordinary, w)
	}
	l.admit()
	l.mu.Unlock()
	select {
	case <-w.ready:
		return nil
	case <-ctx.Done():
		l.leave(w)
		return ctx.Err()
	}
}

func (l *limiter) leave(w *waiter) {
	l.mu.Lock()
	defer l.mu.Unlock()
	is := func(other *waiter) bool { return other == w }
	l.protocol = slices.DeleteFunc(l.protocol, is)
	l.ordinary = slices.DeleteFunc(l.ordinary, is)
}

// admit lets go everyone the rate has room for and looks again when the oldest request leaves
// the window. The caller holds mu.
func (l *limiter) admit() {
	now := time.Now()
	l.all, l.mutations = within(l.all, now), within(l.mutations, now)
	for {
		w, again := l.pick()
		if w == nil {
			l.lookAt(again, now)
			return
		}
		l.all = append(l.all, now)
		if w.mutates {
			l.mutations = append(l.mutations, now)
		}
		close(w.ready)
	}
}

// pick takes the next waiter there is room for off its queue; without one it gives when to look
// again, the zero time when nobody waits.
func (l *limiter) pick() (*waiter, time.Time) {
	if len(l.protocol)+len(l.ordinary) == 0 {
		return nil, time.Time{}
	}
	if l.limits.RPS > 0 && len(l.all) >= l.limits.RPS {
		return nil, l.all[len(l.all)-l.limits.RPS].Add(rateWindow)
	}
	full := l.limits.Mutations > 0 && len(l.mutations) >= l.limits.Mutations
	queues := []*[]*waiter{&l.protocol, &l.ordinary}
	if l.inARow >= protocolInARow {
		slices.Reverse(queues)
	}
	for _, queue := range queues {
		i := slices.IndexFunc(*queue, func(w *waiter) bool { return !w.mutates || !full })
		if i < 0 {
			continue
		}
		l.inARow++
		if queue == &l.ordinary {
			l.inARow = 0
		}
		w := (*queue)[i]
		*queue = slices.Delete(*queue, i, i+1)
		return w, time.Time{}
	}
	return nil, l.mutations[len(l.mutations)-l.limits.Mutations].Add(rateWindow)
}

func (l *limiter) lookAt(at, now time.Time) {
	if l.timer != nil {
		l.timer.Stop()
		l.timer = nil
	}
	if at.IsZero() {
		return
	}
	l.timer = time.AfterFunc(at.Sub(now), func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.admit()
	})
}

// within drops the times that left the window.
func within(times []time.Time, now time.Time) []time.Time {
	gone := 0
	for gone < len(times) && now.Sub(times[gone]) >= rateWindow {
		gone++
	}
	return slices.Delete(times, 0, gone)
}
