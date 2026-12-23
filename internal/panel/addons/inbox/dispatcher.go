package inbox

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
)

// Clock is the time the dispatcher runs on: the system's in the panel, one the test moves.
type Clock interface {
	Now() time.Time
	// AfterFunc calls f once d has passed, unless the timer is stopped first.
	AfterFunc(d time.Duration, f func()) Timer
}

// Timer is a call AfterFunc set.
type Timer interface {
	// Stop cancels the call; false: it has run or is running.
	Stop() bool
}

// SystemClock is the panel's clock.
type SystemClock struct{}

func (SystemClock) Now() time.Time { return time.Now() }

func (SystemClock) AfterFunc(d time.Duration, f func()) Timer { return time.AfterFunc(d, f) }

// What a caller's wait ends in, other than an answer.
var (
	// ErrUnavailable: the addon takes no work of the lane. No poll served it within liveWindow,
	// its queue is full, no poll handed the item out by its deadline, the process that had it was
	// replaced, the installation's access was revoked or the panel stops; the admin's call answers
	// 503 addon_unavailable.
	ErrUnavailable = errors.New("inbox: the addon takes no work of the lane")
	// ErrTimeout: a poll handed the item out and the addon did not answer it by its deadline;
	// the admin's call answers 504 addon_timeout.
	ErrTimeout = errors.New("inbox: the addon did not answer before the deadline")

	errReplaced  = fmt.Errorf("%w: another process of it took over", ErrUnavailable)
	errRevoked   = fmt.Errorf("%w: the installation's access was revoked", ErrUnavailable)
	errClosed    = fmt.Errorf("%w: the panel stops", ErrUnavailable)
	errQueueFull = fmt.Errorf("%w: its queue is full", ErrUnavailable)
)

// Dispatcher is the inbox of the panel's addons: the lanes in memory with their callers,
// leases and polls, and the polls of the lanes its sources keep. One lock guards it all: an
// installation holds a few polls and tens of items, and nothing under the lock waits.
type Dispatcher struct {
	clock    Clock
	grantees Grantees
	sources  map[string]LaneSource // by lane; fixed by New, so read without the lock

	mu       sync.Mutex
	installs map[string]*install
	leases   map[string]*call // the items in flight by lease
	// revoked is when the access of an installation was last revoked, for revokedFor: a poll
	// whose credential was read before then reads it again (fresh).
	revoked map[string]time.Time
	closed  bool
}

// install is one installation's part of the dispatcher.
type install struct {
	lanes   map[string]*laneState
	waiters []*waiter // its polls in progress, in the order they came
	// epoch is of the process that polls, and readAt is when the read of a credential that told of
	// it began; zero before the first poll (meet).
	epoch  int64
	readAt time.Time
}

// New is the inbox on clock. It reads the credential of a poll again through grantees and
// takes the lanes the panel keeps in its database from sources, by lane. A source of a lane in
// memory, or of one inbox.yaml lacks, is a mistake of the wiring.
func New(clock Clock, grantees Grantees, sources map[string]LaneSource) *Dispatcher {
	for lane := range sources {
		if _, known := spec.Lanes[lane]; !known || inMemory(lane) {
			panic(fmt.Sprintf("inbox: a source of the %q lane: it is unknown or kept in memory", lane))
		}
	}
	return &Dispatcher{clock: clock, grantees: grantees, sources: maps.Clone(sources),
		installs: map[string]*install{}, leases: map[string]*call{}, revoked: map[string]time.Time{}}
}

// Now is the time by the clock of the inbox: PollRequest.ReadAt is of it.
func (d *Dispatcher) Now() time.Time { return d.clock.Now() }

// install is the installation iid, made on first use.
func (d *Dispatcher) install(iid string) *install {
	inst := d.installs[iid]
	if inst == nil {
		inst = &install{lanes: map[string]*laneState{}}
		d.installs[iid] = inst
	}
	return inst
}

// lane is the state of lane, made on first use.
func (inst *install) lane(lane string) *laneState {
	l := inst.lanes[lane]
	if l == nil {
		l = newLaneState(lane)
		inst.lanes[lane] = l
	}
	return l
}

// live: a poll of inst serves lane now or did less than liveWindow ago.
func (inst *install) live(lane string, now time.Time) bool {
	l := inst.lanes[lane]
	return l != nil && l.live(now)
}

// admits refuses r, which comes at now, unless its lane takes it. A hook needs a poll waiting on
// the lane now and a place in flight for it; any other kind waits for the next poll while the
// lane is live and its queue is not full.
func (inst *install) admits(r Request, now time.Time) error {
	l := inst.lanes[r.Lane]
	hook := r.Kind == hookKind
	switch {
	case l == nil:
		return ErrUnavailable
	case hook && (len(l.queue)+l.inFlight >= l.limit || inst.firstWaiting(r.Lane) == nil):
		return ErrUnavailable
	case !hook && !l.live(now):
		return ErrUnavailable
	case l.full():
		return errQueueFull
	}
	return nil
}

// forgetIdle drops an installation with nothing left to remember: no poll, no item and no
// live lane, as after its access was revoked or once its polls stopped (Wake). Under d.mu.
func (d *Dispatcher) forgetIdle(iid string, inst *install) {
	if len(inst.waiters) > 0 {
		return
	}
	now := d.clock.Now()
	for _, l := range inst.lanes {
		if !l.idle(now) {
			return
		}
	}
	delete(d.installs, iid)
}

// call is an item a caller waits on, from Call to its end.
type call struct {
	iid      string
	req      Request
	state    callState
	lease    string    // while leased
	deadline time.Time // when the caller stops waiting; Extend moves it
	// deliveredAt is when a poll handed the item out, zero before: a deadline that passes
	// before it is no fault of the addon's, and extensions count from it.
	deliveredAt time.Time
	uses        int   // how many times UseItem let it be used
	timer       Timer // ends the call at its deadline
	result      chan outcome
}

type callState int

const (
	queued callState = iota // waits for a poll to take it
	leased                  // in flight: taken by a poll, not answered
	done                    // answered, failed or withdrawn
)

// outcome ends a call; result holds one, so finish never blocks.
type outcome struct {
	answer Answer
	err    error
}

// item is c as a poll hands it out at now.
func (c *call) item(now time.Time) Item {
	return Item{ID: TextID(c.req.ID), Lease: c.lease, Lane: c.req.Lane, Kind: c.req.Kind,
		DeadlineMS: c.deadline.Sub(now).Milliseconds(), Ctx: c.req.Ctx, Body: c.req.Body}
}

// Call puts r into its lane for the installation iid and waits for the addon's answer: one with
// ok false is an answer too, the caller reads its code. It fails with ErrUnavailable when no
// poll served the lane within the last 5 seconds (for a hook: when none waits on it now), when
// the lane's queue is full, when no poll handed the item out by its deadline or when the process
// that had it was replaced, with ErrTimeout when the addon had it and did not answer in time, and
// with ctx's error, the item then leaving the lane. A malformed r is the caller's mistake.
func (d *Dispatcher) Call(ctx context.Context, iid string, r Request) (Answer, error) {
	r, err := r.prepared()
	if err != nil {
		return Answer{}, err
	}
	if err := ctx.Err(); err != nil {
		return Answer{}, err
	}
	c, err := d.enqueue(iid, r)
	if err != nil {
		return Answer{}, err
	}
	select {
	case o := <-c.result:
		return o.answer, o.err
	case <-ctx.Done():
		d.withdraw(c, ctx.Err())
		return Answer{}, ctx.Err()
	}
}

// enqueue puts r at the end of its lane if the lane admits it, and wakes a poll that may take it.
func (d *Dispatcher) enqueue(iid string, r Request) (*call, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil, errClosed
	}
	now := d.clock.Now()
	inst := d.installs[iid]
	if inst == nil {
		return nil, ErrUnavailable
	}
	if err := d.admit(inst, r, now); err != nil {
		return nil, err
	}
	c := &call{iid: iid, req: r, state: queued, deadline: now.Add(r.Deadline), result: make(chan outcome, 1)}
	l := inst.lane(r.Lane)
	l.queue = append(l.queue, c)
	c.timer = d.clock.AfterFunc(r.Deadline, func() { d.expire(c) })
	inst.wakeOne(r.Lane)
	return c, nil
}

// admit refuses r, which comes at now, unless its lane takes it (admits). A full queue takes it in
// the place of an item that yields, whose caller gets ErrUnavailable. Under d.mu.
func (d *Dispatcher) admit(inst *install, r Request, now time.Time) error {
	err := inst.admits(r, now)
	if r.Yields || !errors.Is(err, errQueueFull) {
		return err
	}
	queue := inst.lanes[r.Lane].queue
	i := slices.IndexFunc(queue, func(c *call) bool { return c.req.Yields })
	if i < 0 {
		return err
	}
	d.finish(queue[i], outcome{err: errQueueFull})
	return nil
}

// expire ends c at its deadline: unavailable when no poll handed it out, a timeout when the
// addon had it. A timer of a deadline that Extend has moved finds the deadline ahead and leaves
// c alone.
func (d *Dispatcher) expire(c *call) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if c.state == done || d.clock.Now().Before(c.deadline) {
		return
	}
	err := ErrUnavailable
	if !c.deliveredAt.IsZero() {
		err = ErrTimeout
	}
	d.finish(c, outcome{err: err})
}

// withdraw takes c out of its lane for a caller that stopped waiting: a queued item is never
// handed out, a leased one's answer is lease_unknown.
func (d *Dispatcher) withdraw(c *call, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.finish(c, outcome{err: err})
}

// finish ends c with o: it leaves its queue or its lease, and the place it held in flight goes
// to the next item. Under d.mu.
func (d *Dispatcher) finish(c *call, o outcome) {
	inst := d.installs[c.iid]
	switch c.state {
	case done:
		return
	case queued:
		l := inst.lanes[c.req.Lane]
		l.queue = slices.DeleteFunc(l.queue, func(q *call) bool { return q == c })
	case leased:
		delete(d.leases, c.lease)
		inst.lanes[c.req.Lane].inFlight--
		inst.wakeOne(c.req.Lane)
	}
	c.state = done
	c.timer.Stop()
	c.result <- o
}

// failCalls ends with err those items of the installation, queued or in flight, that which picks.
// Under d.mu.
func (d *Dispatcher) failCalls(iid string, inst *install, err error, which func(*call) bool) {
	for _, c := range d.leases {
		if c.iid == iid && which(c) {
			d.finish(c, outcome{err: err})
		}
	}
	for _, l := range inst.lanes {
		for _, c := range slices.Clone(l.queue) {
			if which(c) {
				d.finish(c, outcome{err: err})
			}
		}
	}
}

// anyCall picks every item.
func anyCall(*call) bool { return true }

// ofProcess picks what goes with a process that is gone: what it has in hand, and what the panel
// derived for it and derives anew for the next one (Request.Yields).
func ofProcess(c *call) bool { return c.state == leased || c.req.Yields }

// meet takes note of the process a poll is of by the epoch of its credential, which a read that
// began at readAt found to hold; false: it is a process before the one that runs. The host runs one
// process of an installation at a time and numbers each, and the credential of one that is gone
// holds no more. So a later read of another epoch tells of a process that took the place of the one
// before. Nobody is left to answer what that one has in hand, and the deadline of a move of the data
// may be 10 minutes off by an extension: it ends now, and the polls of that one with it. A container
// Docker started again is of the epoch it was, and what it fell over ends at its deadline, as an
// item the addon failed. Under d.mu.
func (d *Dispatcher) meet(iid string, inst *install, epoch int64, readAt time.Time) bool {
	switch {
	case epoch == inst.epoch:
		return true
	case readAt.Before(inst.readAt):
		return false
	}
	inst.epoch, inst.readAt = epoch, readAt
	for _, w := range inst.waiters {
		if w.epoch != epoch {
			inst.revoke(w)
		}
	}
	d.failCalls(iid, inst, errReplaced, ofProcess)
	return true
}

// Revoke ends what the installation iid has in the inbox once its grant is suspended, stopped
// or removed: its callers fail with ErrUnavailable, its leases are gone, its lanes are not
// live, and its polls hand out nothing. A waiting poll wakes to answer the refusal its
// credential gets now; any other ends at once with no items, even in a read of its credential
// or a look at a source. A poll that comes within revokedFor reads its credential before it
// serves any lane, as its middleware may have read it before the revocation.
func (d *Dispatcher) Revoke(iid string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.noteRevocation(iid)
	inst := d.installs[iid]
	if inst == nil {
		return
	}
	for _, w := range inst.waiters {
		inst.revoke(w)
	}
	d.failCalls(iid, inst, errRevoked, anyCall)
	for _, l := range inst.lanes {
		l.lastPoll = time.Time{}
	}
	d.forgetIdle(iid, inst)
}

// revoke takes the poll w out of its lanes and wakes it, as the installation's access was revoked
// or another process of it took over. A waiting poll then reads its credential and answers the
// refusal it gets now. Any other may be reading its credential or looking at a source since before
// that, which voids what it finds, and the read or the look may wait on the database: its context
// ends, so it answers no items at once. Under d.mu.
func (inst *install) revoke(w *waiter) {
	if !w.waiting {
		w.stop(errPollOver)
	}
	if !w.revoked {
		inst.detach(w, time.Time{})
		w.revoked = true
	}
	w.signal()
}

// noteRevocation remembers that the access of iid was revoked now, and forgets the revocations
// older than revokedFor, which no poll's credential predates any longer. Under d.mu.
func (d *Dispatcher) noteRevocation(iid string) {
	now := d.clock.Now()
	maps.DeleteFunc(d.revoked, func(_ string, at time.Time) bool { return now.Sub(at) >= revokedFor })
	d.revoked[iid] = now
}

// Close ends the inbox when the panel stops: every poll answers no items at once, even in a
// read of its credential or a look at a source, and every caller fails with ErrUnavailable, as
// do the polls and calls that come later. It may be called more than once.
func (d *Dispatcher) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return
	}
	d.closed = true
	for iid, inst := range d.installs {
		for _, w := range inst.waiters {
			w.stop(errPollOver)
		}
		d.failCalls(iid, inst, errClosed, anyCall)
	}
}

// Live: a poll of the installation iid serves lane now, or the last one ended less than 5
// seconds ago (§12.4). Billing asks it of payments before it shows a payment method.
func (d *Dispatcher) Live(iid, lane string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	inst := d.installs[iid]
	return inst != nil && inst.live(lane, d.clock.Now())
}

// LiveOn are the installations whose lane is live now, in no order: what the panel has for them
// in it reaches them.
func (d *Dispatcher) LiveOn(lane string) []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.clock.Now()
	var live []string
	for iid, inst := range d.installs {
		if inst.live(lane, now) {
			live = append(live, iid)
		}
	}
	return live
}

// Works: the installation iid takes work of lane or has some in hand: the lane is live, or an
// item of it is in flight. The installation's health asks it: an addon that takes a lane one
// item at a time polls no more of it until it has answered, for minutes when it moves its data
// (lifecycle.migrate), and is well all the same. epoch is of the process that made the last
// handshake: what one before it has in hand is no work, though the new one has yet to poll.
func (d *Dispatcher) Works(iid string, epoch int64, lane string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	inst := d.installs[iid]
	if inst == nil {
		return false
	}
	l := inst.lanes[lane]
	return l != nil && (l.inFlight > 0 && inst.epoch == epoch || l.live(d.clock.Now()))
}

// refuse is the refusal of code; value, when given, is its errors[0].value. The dispatcher does
// not know the request's language: the handler switches the hint with Problem.SetLang.
func refuse(code addonauth.Code, value string) *v3auth.Problem {
	p := v3auth.NewProblem(code, spec.LangEn)
	if value != "" {
		p.Errors = []*huma.ErrorDetail{{Message: string(code), Value: value}}
	}
	return p
}
