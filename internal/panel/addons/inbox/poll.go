package inbox

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"time"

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
// the grant, and the lanes the grant gives. A poll reads with a context of its own, which Revoke
// and Close end as the end of its request does.
type Grantees interface {
	Grantee(ctx context.Context, c Credential) (Grantee, error)
}

// LaneSource is a lane the panel keeps in its database rather than in memory: events, and jobs
// in phase 2. Its items carry leases of the inbox's form (l_ and 128 random bits in hex), which
// it keeps itself, and it calls Dispatcher.Wake when the lane has something new.
//
// Take is asked only for a poll that is neither revoked nor over, with the poll's context, which
// Revoke and Close end as the end of the request does. What it gave and the poll did not hand
// out after all, as one of them came while Take ran, is not given back: it comes again once its
// lease ends, as delivery is at least once.
type LaneSource interface {
	// Take leases up to room items of the lane to g and returns them without waiting; none is
	// no error. What goes together, an event and the notice of it, may be one more than room.
	// ErrLookAgain is none of them in the part of the lane it looked through, with more
	// of it to look through.
	Take(ctx context.Context, g Grantee, room int) ([]Item, error)
	// Extend moves the end of a lease of the lane g holds to by from now, within the lane's
	// bounds, and returns what is left of it; a lease that is not a live one of g's is
	// lease_unknown.
	Extend(ctx context.Context, g Grantee, lease string, by time.Duration) (time.Duration, error)
}

// ErrLookAgain is a source's answer to Take when it has nothing for the poll so far but did not get
// to the end of its lane: the poll looks again at once rather than wait, its credential read
// anew, and one that is over leaves it to the next.
var ErrLookAgain = errors.New("inbox: there is more of the lane to look through")

// PollRequest is one long poll, POST /api/v1/addon/inbox/poll.
type PollRequest struct {
	// Grantee is who the poll acts for, as the request's middleware read its credential.
	Grantee Grantee
	// ReadAt is when the middleware began to read Grantee. The addon may send the body after its
	// headers as slowly as the server lets it, so a Grantee older than FreshFor, or older than the
	// last revocation of the installation's access, is read again before the poll serves any lane;
	// zero counts as old. Of two processes the later read tells which one runs (meet).
	ReadAt time.Time
	// Credential is what the request came with: the poll reads it again after a wait, and at
	// its start when Grantee is old.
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

// FreshFor is how old the read of a request's credential may be for the request to act on it: between
// the middleware's read and the action lies only the body of the request, which an SDK sends at once.
const FreshFor = time.Second

// revokedFor is how long after a revocation every new poll of the installation reads its
// credential again: longer than the 30 seconds the panel's server gives a request to arrive
// whole, so a poll whose credential was read before the revocation never acts on it.
const revokedFor = time.Minute

// pendingPollsLimit names the limit of polls in progress in the refusal of one more
// (rate_limited's value): it is inbox.yaml's poll.pending_max, no budget of budgets.yaml.
const pendingPollsLimit = "pending_polls"

// errPollOver ends a poll that Revoke, Close or a process that took over (meet) took out: it hands
// out nothing. They end the poll's context with it as the cause.
var errPollOver = errors.New("inbox: the poll was revoked, its process replaced or the panel stops")

// Poll answers one long poll: the items of the lanes it serves, in the order of the answer,
// up to its Max, waiting up to its Wait for the first. A lane the panel does not know or the
// grant does not give is skipped, so a poll of no such lane waits out Wait and answers no
// items. Items there already go to the poll at once when its Grantee is fresh; an old one, and
// any after a wait, is read again first, and a refusal then (401, 403 grant_suspended) is the
// poll's answer, with no items. One poll more than the 8 an installation may hold is 429
// rate_limited. Close ends a poll at once with no items, whatever it is doing, and so do Revoke
// and the first poll of another process of the installation one that is not waiting; the end of
// ctx ends it with ctx's error. A panic of Grantees or of a source, which the server recovers,
// ends the poll as an error does.
func (d *Dispatcher) Poll(ctx context.Context, req PollRequest) ([]Item, error) {
	if req.Grantee.Principal.IID == "" {
		return nil, errors.New("inbox: a poll of no installation")
	}
	req = req.bounded()
	// The poll's own context, which Revoke and Close end: a read of its credential or a look at
	// a source may wait on the database, where no wake reaches it.
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	w, stale, err := d.startPoll(req, stop)
	if errors.Is(err, errPollOver) {
		return []Item{}, nil
	}
	if err != nil {
		return nil, err
	}
	// Deferred, as a poll that panicked would otherwise hold its place among the installation's
	// polls and keep its lanes live for good; the closure reads answered as the poll ends.
	answered := false
	defer func() { d.endPoll(w, answered) }()
	items, err := d.runPoll(ctx, w, req, stale)
	// A read or a look that Revoke or Close cut short fails as its own code has it: the poll is
	// over all the same.
	if errors.Is(err, errPollOver) || errors.Is(context.Cause(ctx), errPollOver) {
		items, err = nil, nil
	}
	answered = err == nil
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []Item{}
	}
	return items, nil
}

// startPoll counts a poll in for its installation and, unless its Grantee is stale, for the
// lanes it serves; stop ends the poll's context. A stale poll counts among the installation's
// polls and serves no lane until runPoll has read its credential again: it keeps no lane live
// and takes nothing before.
func (d *Dispatcher) startPoll(req PollRequest, stop context.CancelCauseFunc) (w *waiter, stale bool, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil, false, errPollOver
	}
	p := req.Grantee.Principal
	inst := d.install(p.IID)
	// Before the count: the polls of a process that is gone end now, though this one is refused.
	runs := d.meet(p.IID, inst, p.Epoch, req.ReadAt)
	if len(inst.waiters) >= spec.InboxPendingPollsMax {
		// One waiting poll ends within 25 seconds; a second is the SDK's to retry in.
		return nil, false, v3auth.RateLimited(pendingPollsLimit, time.Second)
	}
	stale = !runs || !d.fresh(p.IID, req.ReadAt, d.clock.Now())
	var lanes []string
	if !stale {
		lanes = d.servedLanes(req.Lanes, req.Grantee.Lanes)
	}
	w = newWaiter(p, lanes, stop)
	inst.waiters = append(inst.waiters, w)
	inst.attach(w)
	return w, stale, nil
}

// fresh: at now, a poll may act on the Grantee its middleware read at readAt. The read is less
// than FreshFor old, and no revocation of the installation's access came within revokedFor:
// the read may have come before it. Under d.mu.
func (d *Dispatcher) fresh(iid string, readAt, now time.Time) bool {
	if readAt.IsZero() || now.Sub(readAt) >= FreshFor {
		return false
	}
	at, revoked := d.revoked[iid]
	return !revoked || now.Sub(at) >= revokedFor
}

// endPoll counts a poll out. A poll that answered leaves its lanes live for liveWindow, and
// what its lanes still hold, items or news of a source, goes to another poll: the one woken for
// it may have had no room, or ended before it looked.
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
			inst.wakeOne(lane)
		}
	}
	d.forgetIdle(w.iid, inst)
}

// runPoll takes what the poll's lanes hold, waiting for it when they hold nothing. A stale
// poll reads its credential first.
func (d *Dispatcher) runPoll(ctx context.Context, w *waiter, req PollRequest, stale bool) ([]Item, error) {
	g := req.Grantee
	if stale {
		var err error
		if g, err = d.recheck(ctx, w, req); err != nil {
			return nil, err
		}
	}
	items, err := d.collect(ctx, w, g, req.Max)
	if err != nil || len(items) > 0 || req.Wait == 0 {
		return items, err
	}
	return d.await(ctx, w, req)
}

// await waits up to the poll's Wait for its lanes to hold something, and after every wake reads
// its credential again before it takes anything.
func (d *Dispatcher) await(ctx context.Context, w *waiter, req PollRequest) ([]Item, error) {
	expired := make(chan struct{})
	timer := d.clock.AfterFunc(req.Wait, func() { close(expired) })
	defer timer.Stop()
	for {
		switch d.wait(ctx, w, expired) {
		case timedOut:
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
		// A source that has more to look through keeps its lane from waiting: the poll still ends
		// with its Wait, and the next one goes on.
		select {
		case <-expired:
			return nil, nil
		default:
		}
	}
}

// recheck reads the poll's credential again and serves the lanes it gives now. A Revoke while
// it reads ends the poll, and the read with it: the read may have come before the revocation.
func (d *Dispatcher) recheck(ctx context.Context, w *waiter, req PollRequest) (Grantee, error) {
	readAt := d.clock.Now()
	g, err := d.grantees.Grantee(ctx, req.Credential)
	if err != nil {
		return Grantee{}, err
	}
	if g.Principal.IID != w.iid {
		return Grantee{}, fmt.Errorf("inbox: the credential of a poll of %s reads %s now", w.iid, g.Principal.IID)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	inst := d.installs[w.iid]
	if w.revoked || d.closed || !d.meet(w.iid, inst, w.epoch, readAt) {
		return Grantee{}, errPollOver
	}
	inst.detach(w, time.Time{})
	w.lanes = d.servedLanes(req.Lanes, g.Lanes)
	inst.attach(w)
	return g, nil
}

// collect leases what the poll's lanes hold now, in the order of the answer, up to room, and
// hands it out: the lanes in memory under the lock, then the sources with the room left. A
// source that fails or panics, or an ended request, puts the items taken from memory back, so
// nothing leaves on a failed poll.
func (d *Dispatcher) collect(ctx context.Context, w *waiter, g Grantee, room int) ([]Item, error) {
	w.drain()
	var calls []*call // the lanes in memory come first in the order of the answer
	var sourced []Item
	// Deferred, so a panic of a source puts them back too: else they would stay leased to a
	// poll that is gone until their deadline, and no other poll would get them.
	handing := false
	defer func() {
		if !handing {
			d.restore(calls)
		}
	}()
	for _, lane := range w.lanes {
		left := room - len(calls) - len(sourced)
		if left <= 0 {
			break
		}
		if inMemory(lane) {
			calls = append(calls, d.take(w, lane, left)...)
			continue
		}
		items, err := d.takeFrom(ctx, w, g, lane, left)
		if err != nil {
			return nil, err
		}
		sourced = append(sourced, items...)
	}
	handing = true // handOut hands them out or puts them back itself
	return d.handOut(ctx, w, calls, sourced)
}

// take leases up to room items of a lane in memory to the poll w, which handOut makes items. An
// item past its deadline whose timer has not run yet ends here rather than reach the addon with
// no time left.
func (d *Dispatcher) take(w *waiter, lane string, room int) []*call {
	d.mu.Lock()
	defer d.mu.Unlock()
	if w.revoked || d.closed {
		return nil
	}
	l := d.installs[w.iid].lane(lane)
	now := d.clock.Now()
	var calls []*call
	for len(calls) < room && l.takeable() {
		c := l.queue[0]
		if !now.Before(c.deadline) {
			d.finish(c, outcome{err: ErrUnavailable})
			continue
		}
		l.queue = slices.Delete(l.queue, 0, 1) // clears the freed slot: the array keeps no item it gave out
		d.lease(c, l)
		calls = append(calls, c)
	}
	return calls
}

// takeFrom takes up to room items from the source of lane for the poll w, and the look spends
// the lane's news. A source is not asked for a poll revoked, a panel that stops or a request
// that ended: what it gave would stay leased, never handed out, until its lease ends.
func (d *Dispatcher) takeFrom(ctx context.Context, w *waiter, g Grantee, lane string, room int) ([]Item, error) {
	if err := d.lookAt(ctx, w, lane); err != nil {
		return nil, err
	}
	items, err := d.sources[lane].Take(ctx, g, room)
	if errors.Is(err, ErrLookAgain) {
		d.keepNews(w, lane)
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("inbox: take from the %s lane: %w", lane, err)
	}
	return items, nil
}

// keepNews leaves the lane its news after a look of w that did not get to its end: w looks again
// rather than wait, and when it ends first, another poll does.
func (d *Dispatcher) keepNews(w *waiter, lane string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if w.revoked || d.closed {
		return
	}
	d.installs[w.iid].lane(lane).news = true
}

// lookAt readies the poll w to look at the source of lane: it spends the lane's news, unless w
// was revoked, the panel stops or the request ended.
func (d *Dispatcher) lookAt(ctx context.Context, w *waiter, lane string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if w.revoked || d.closed {
		return errPollOver
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	d.installs[w.iid].lane(lane).news = false
	return nil
}

// handOut gives the poll what it took unless it ended meanwhile: a revoked one hands out
// nothing, as Revoke or Close failed the callers, and an ended request puts the items from
// memory back for the next poll. An item from memory goes out with what is left of its deadline
// now.
func (d *Dispatcher) handOut(ctx context.Context, w *waiter, calls []*call, sourced []Item) ([]Item, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if w.revoked || d.closed {
		return nil, errPollOver
	}
	if err := ctx.Err(); err != nil {
		d.putBack(calls)
		return nil, err
	}
	return append(d.deliver(calls, d.clock.Now()), sourced...), nil
}

// deliver hands out at now the calls a poll took: their items, with what is left of their
// deadlines. One that ended while the poll looked at the sources is left out, as is one past its
// deadline whose timer has not run yet: it ends unavailable, as the addon never had it. Under
// d.mu.
func (d *Dispatcher) deliver(calls []*call, now time.Time) []Item {
	items := make([]Item, 0, len(calls))
	for _, c := range calls {
		if c.state != leased {
			continue
		}
		if !now.Before(c.deadline) {
			d.finish(c, outcome{err: ErrUnavailable})
			continue
		}
		c.deliveredAt = now
		if c.req.Delivered != nil {
			c.req.Delivered()
		}
		items = append(items, c.item(now))
	}
	return items
}

// restore puts back the items a poll took from memory and did not hand out.
func (d *Dispatcher) restore(taken []*call) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.putBack(taken)
}

// putBack puts items a poll leased and did not hand out back at the head of their queues, in
// their order, with no lease, and wakes a poll for them. Under d.mu.
func (d *Dispatcher) putBack(taken []*call) {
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
