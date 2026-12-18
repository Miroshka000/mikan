package inbox

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
)

// Credential is what a poll came with: the token, and the socket's address it is bound to.
type Credential struct {
	Token string
	Peer  netip.Addr
}

// Grantee is the installation a request acts for, as its credential reads now.
type Grantee struct {
	Principal v3auth.Principal
	// Lanes are the lanes its grant gives, those of inbox.lanes in the handshake.
	Lanes []string
}

// Grantees read a credential anew: the token service's check of the token, its address and
// the grant, and the lanes the grant gives.
type Grantees interface {
	Grantee(ctx context.Context, c Credential) (Grantee, error)
}

// LaneSource is a lane the panel keeps in its database rather than in memory: events, and jobs
// in phase 2. Its items carry leases of the inbox's form (l_ and 128 random bits in hex), which
// it keeps itself, and it calls Dispatcher.Wake when the lane has something new.
type LaneSource interface {
	// Take leases up to room items of the lane to g and returns them without waiting; none is
	// no error.
	Take(ctx context.Context, g Grantee, room int) ([]Item, error)
	// Extend moves the end of a lease of the lane g holds to by from now, within the lane's
	// bounds, and returns what is left of it; a lease that is not a live one of g's is
	// lease_unknown.
	Extend(ctx context.Context, g Grantee, lease string, by time.Duration) (time.Duration, error)
}

// PollRequest is one long poll, POST /api/v1/addon/inbox/poll.
type PollRequest struct {
	// Grantee is who the poll acts for, as the request's middleware read its credential.
	Grantee Grantee
	// Credential is what the request came with: after a wait the poll reads it again.
	Credential Credential
	Lanes      []string // asked for, in any order
	// Max is how many items the answer may hold, 1 to 100; Wait is how long the poll may
	// wait for one, up to 25 seconds.
	Max  int
	Wait time.Duration
}

// bounded is r within the limits of inbox.yaml.
func (r PollRequest) bounded() PollRequest {
	r.Max = min(max(r.Max, 1), spec.InboxPollMaxItems)
	r.Wait = min(max(r.Wait, 0), millis(spec.InboxPollWaitMaxMS))
	return r
}

// pendingPollsLimit names the limit of polls in progress in the refusal of one more
// (rate_limited's value): it is inbox.yaml's poll.pending_max, no budget of budgets.yaml.
const pendingPollsLimit = "pending_polls"

// errPollOver ends a poll that Revoke or Close took out: it hands out nothing.
var errPollOver = errors.New("inbox: the poll was revoked or the panel stops")

// Poll answers one long poll: the items of the lanes it serves, in the order of the answer,
// up to its Max, waiting up to its Wait for the first. A lane the panel does not know or the
// grant does not give is skipped, so a poll of no such lane waits out Wait and answers no
// items. Items there already go to the poll at once; after a wait it reads its credential
// again, and a refusal then (401, 403 grant_suspended) is its answer, with no items. One poll
// more than the 8 an installation may hold is 429 rate_limited.
func (d *Dispatcher) Poll(ctx context.Context, req PollRequest) ([]Item, error) {
	if req.Grantee.Principal.IID == "" {
		return nil, errors.New("inbox: a poll of no installation")
	}
	req = req.bounded()
	w, err := d.startPoll(req)
	if errors.Is(err, errPollOver) {
		return []Item{}, nil
	}
	if err != nil {
		return nil, err
	}
	items, err := d.runPoll(ctx, w, req)
	if errors.Is(err, errPollOver) {
		items, err = nil, nil
	}
	d.endPoll(w, err == nil)
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []Item{}
	}
	return items, nil
}

// startPoll counts a poll in for its installation and the lanes it serves.
func (d *Dispatcher) startPoll(req PollRequest) (*waiter, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil, errPollOver
	}
	iid := req.Grantee.Principal.IID
	inst := d.install(iid)
	if len(inst.waiters) >= spec.InboxPendingPollsMax {
		// One waiting poll ends within 25 seconds; a second is the SDK's to retry in.
		return nil, huma.ErrorWithHeaders(refuse(addonauth.CodeRateLimited, pendingPollsLimit), http.Header{"Retry-After": {"1"}})
	}
	w := newWaiter(iid, d.servedLanes(req.Lanes, req.Grantee.Lanes))
	inst.waiters = append(inst.waiters, w)
	inst.attach(w)
	return w, nil
}

// endPoll counts a poll out. A poll that answered leaves its lanes live for liveWindow, and
// what its lanes still hold goes to another poll: the one woken for it may have had no room.
func (d *Dispatcher) endPoll(w *waiter, answered bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	inst := d.installs[w.iid]
	inst.waiters = slices.DeleteFunc(inst.waiters, func(o *waiter) bool { return o == w })
	if !w.revoked {
		var end time.Time
		if answered {
			end = d.clock.Now()
		}
		inst.detach(w, end)
		for _, lane := range w.lanes {
			if inMemory(lane) {
				inst.wakeOne(lane)
			}
		}
	}
	d.forgetIdle(w.iid, inst)
}

// runPoll takes what the poll's lanes hold, waiting for it when they hold nothing.
func (d *Dispatcher) runPoll(ctx context.Context, w *waiter, req PollRequest) ([]Item, error) {
	items, err := d.collect(ctx, w, req.Grantee, req.Max)
	if err != nil || len(items) > 0 || req.Wait == 0 {
		return items, err
	}
	expired := make(chan struct{})
	timer := d.clock.AfterFunc(req.Wait, func() { close(expired) })
	defer timer.Stop()
	for {
		switch d.wait(ctx, w, expired) {
		case timedOut, closing:
			return nil, nil
		case cancelled:
			return nil, ctx.Err()
		}
		g, err := d.recheck(ctx, w, req)
		if err != nil {
			return nil, err
		}
		// A wake for an item another poll took, or for a source with nothing of g's, goes
		// back to waiting.
		if items, err := d.collect(ctx, w, g, req.Max); err != nil || len(items) > 0 {
			return items, err
		}
	}
}

// recheck reads the poll's credential again after a wait and serves the lanes it gives now.
func (d *Dispatcher) recheck(ctx context.Context, w *waiter, req PollRequest) (Grantee, error) {
	g, err := d.grantees.Grantee(ctx, req.Credential)
	if err != nil {
		return Grantee{}, err
	}
	if g.Principal.IID != w.iid {
		return Grantee{}, fmt.Errorf("inbox: the credential of a poll of %s reads %s now", w.iid, g.Principal.IID)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if w.revoked || d.closed {
		return Grantee{}, errPollOver
	}
	inst := d.installs[w.iid]
	inst.detach(w, time.Time{})
	w.lanes = d.servedLanes(req.Lanes, g.Lanes)
	inst.attach(w)
	return g, nil
}

// collect leases what the poll's lanes hold now, in the order of the answer, up to room: the
// lanes in memory under the lock, the sources with the room left. A failed source or an ended
// request puts the items taken from memory back, so nothing leaves on a failed poll.
func (d *Dispatcher) collect(ctx context.Context, w *waiter, g Grantee, room int) ([]Item, error) {
	w.drain()
	var items []Item
	var taken []*call
	for _, lane := range w.lanes {
		left := room - len(items)
		if left == 0 {
			break
		}
		if inMemory(lane) {
			got, calls := d.take(w, lane, left)
			items, taken = append(items, got...), append(taken, calls...)
			continue
		}
		got, err := d.sources[lane].Take(ctx, g, left)
		if err != nil {
			d.restore(taken)
			return nil, fmt.Errorf("inbox: take from the %s lane: %w", lane, err)
		}
		items = append(items, got[:min(len(got), left)]...)
	}
	return d.handOut(ctx, w, items, taken)
}

// take leases up to room items of a lane in memory to the poll w. An item past its deadline
// whose timer has not run yet ends here rather than reach the addon with no time left.
func (d *Dispatcher) take(w *waiter, lane string, room int) ([]Item, []*call) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if w.revoked || d.closed {
		return nil, nil
	}
	l := d.installs[w.iid].lane(lane)
	now := d.clock.Now()
	var items []Item
	var calls []*call
	for len(calls) < room && l.takeable() {
		c := l.queue[0]
		if !now.Before(c.deadline) {
			d.finish(c, outcome{err: ErrUnavailable})
			continue
		}
		l.queue = slices.Delete(l.queue, 0, 1) // clears the freed slot: the array keeps no item it gave out
		d.lease(c, l, now)
		items, calls = append(items, c.item(now)), append(calls, c)
	}
	return items, calls
}

// handOut gives the items to the poll unless it ended meanwhile: a revoked one hands out
// nothing, as Revoke or Close failed the callers, and an ended request puts the items from
// memory back for the next poll.
func (d *Dispatcher) handOut(ctx context.Context, w *waiter, items []Item, taken []*call) ([]Item, error) {
	d.mu.Lock()
	over := w.revoked || d.closed
	d.mu.Unlock()
	switch {
	case over:
		return nil, errPollOver
	case ctx.Err() != nil:
		d.restore(taken)
		return nil, ctx.Err()
	}
	return items, nil
}

// restore puts items a poll leased and did not hand out back at the head of their queues, in
// their order, with no lease, and wakes a poll for them.
func (d *Dispatcher) restore(taken []*call) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, c := range slices.Backward(taken) {
		if c.state != leased {
			continue // its deadline or its caller ended it meanwhile
		}
		inst := d.installs[c.iid]
		l := inst.lane(c.req.Lane)
		delete(d.leases, c.lease)
		c.lease, c.state = "", queued
		l.inFlight--
		l.queue = slices.Insert(l.queue, 0, c)
		inst.wakeOne(c.req.Lane)
	}
}
