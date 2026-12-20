package inbox

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
)

const (
	testIID    = "referrals"
	otherIID   = "other"
	testToken  = "mat_test"
	laneEvents = "events"
	laneJobs   = "jobs"
)

var testPeer = netip.MustParseAddr("172.31.0.5")

// allLanes are the lanes a grant of every point gives in phase 1.
var allLanes = []string{laneControl, laneInteractive, lanePayments, laneEvents}

// grantee is the installation iid with a grant of lanes.
func grantee(iid string, lanes ...string) Grantee {
	return Grantee{Principal: v3auth.Principal{IID: iid}, Lanes: lanes}
}

// fakeGrantees reads the test's token as the grantee the test sets, or its refusal.
type fakeGrantees struct {
	mu     sync.Mutex
	g      Grantee
	err    error
	reads  int
	onRead func() // runs as a read starts
	hangs  bool   // a read waits until its context ends
}

func (f *fakeGrantees) Grantee(ctx context.Context, c Credential) (Grantee, error) {
	// A read with an ended context fails at once, as one of the database does.
	if err := ctx.Err(); err != nil {
		return Grantee{}, err
	}
	f.mu.Lock()
	hook, hangs := f.onRead, f.hangs
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	if hangs {
		<-ctx.Done()
		return Grantee{}, ctx.Err()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	if c.Token != testToken || c.Peer != testPeer {
		return Grantee{}, refuse(addonauth.CodeUnauthorized, "")
	}
	return f.g, f.err
}

// set makes the token read as g, or be refused with err.
func (f *fakeGrantees) set(g Grantee, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.g, f.err = g, err
}

func (f *fakeGrantees) hook(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.onRead = fn
}

// hang makes every read from now on wait until its context ends, as one of a database that does
// not answer.
func (f *fakeGrantees) hang() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hangs = true
}

func (f *fakeGrantees) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads
}

// fakeSource is a LaneSource that hands out what the test gives it.
type fakeSource struct {
	mu       sync.Mutex
	items    []Item
	err      error
	takes    int
	lastRoom int
	leases   map[string]time.Duration // what Extend leaves of a lease it knows
	onTake   func()                   // runs as Take starts
	hangs    bool                     // Take waits until its context ends
}

func (s *fakeSource) Take(ctx context.Context, _ Grantee, room int) ([]Item, error) {
	s.mu.Lock()
	hook, hangs := s.onTake, s.hangs
	s.mu.Unlock()
	if hook != nil {
		hook()
	}
	if hangs {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.takes++
	s.lastRoom = room
	if s.err != nil {
		return nil, s.err
	}
	n := min(room, len(s.items))
	out := s.items[:n]
	s.items = s.items[n:]
	return out, nil
}

func (s *fakeSource) Extend(_ context.Context, _ Grantee, lease string, _ time.Duration) (time.Duration, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	left, ok := s.leases[lease]
	if !ok {
		return 0, leaseUnknown()
	}
	return left, nil
}

func (s *fakeSource) give(items ...Item) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items = append(s.items, items...)
}

func (s *fakeSource) fail(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = err
}

func (s *fakeSource) hook(f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onTake = f
}

// hang makes every Take from now on wait until its context ends, as a database that does not
// answer.
func (s *fakeSource) hang() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hangs = true
}

func (s *fakeSource) stats() (takes, lastRoom int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.takes, s.lastRoom
}

// harness is a dispatcher on a fake clock with an events source, for one test in a bubble of
// testing/synctest: its goroutines are waited on with synctest.Wait, never slept on.
type harness struct {
	clock    *fakeClock
	grantees *fakeGrantees
	events   *fakeSource
	d        *Dispatcher
	g        Grantee // the test's installation as its middleware read it
}

func newHarness(t *testing.T) *harness {
	g := grantee(testIID, allLanes...)
	h := &harness{clock: newFakeClock(), grantees: &fakeGrantees{g: g}, events: &fakeSource{}, g: g}
	h.d = New(h.clock, h.grantees, map[string]LaneSource{laneEvents: h.events})
	t.Cleanup(h.d.Close)
	return h
}

// polled is what a poll ended in.
type polled struct {
	items []Item
	err   error
}

// testCredential is what the test's polls come with.
var testCredential = Credential{Token: testToken, Peer: testPeer}

// poll runs a poll of g in its own goroutine, as its middleware read g just now.
func (h *harness) poll(ctx context.Context, g Grantee, lanes []string, room int, wait time.Duration) <-chan polled {
	return h.pollWith(ctx, PollRequest{Grantee: g, ReadAt: h.clock.Now(), Credential: testCredential,
		Lanes: lanes, Max: room, Wait: wait})
}

// pollWith runs the poll req in its own goroutine.
func (h *harness) pollWith(ctx context.Context, req PollRequest) <-chan polled {
	out := make(chan polled, 1)
	go func() {
		items, err := h.d.Poll(ctx, req)
		out <- polled{items, err}
	}()
	return out
}

// pollRecovering runs the poll req in its own goroutine as net/http runs a handler: a panic ends
// the request, and the server goes on. The channel holds what the poll panicked with, nil when
// it ended without a panic.
func (h *harness) pollRecovering(ctx context.Context, req PollRequest) <-chan any {
	out := make(chan any, 1)
	go func() {
		defer func() { out <- recover() }()
		_, _ = h.d.Poll(ctx, req)
	}()
	return out
}

// pollRequest is a poll of lanes by the test's installation, whose credential its middleware
// read just now, that may wait the longest.
func (h *harness) pollRequest(lanes ...string) PollRequest {
	return PollRequest{Grantee: h.g, ReadAt: h.clock.Now(), Credential: testCredential, Lanes: lanes,
		Max: spec.InboxPollMaxItems, Wait: millis(spec.InboxPollWaitMaxMS)}
}

// withJobs gives h a dispatcher with a source of the jobs lane beside the one of events, and
// returns that source.
func (h *harness) withJobs(t *testing.T) *fakeSource {
	jobs := &fakeSource{}
	h.d = New(h.clock, h.grantees, map[string]LaneSource{laneEvents: h.events, laneJobs: jobs})
	t.Cleanup(h.d.Close)
	return jobs
}

// pollNow is a poll of the test's installation that does not wait: it takes what lanes hold,
// and leaves them live for liveWindow.
func (h *harness) pollNow(t *testing.T, lanes ...string) []Item {
	t.Helper()
	return h.pollNowAs(t, h.g, lanes...)
}

// pollNowAs is pollNow of the installation g, as its middleware read g just now.
func (h *harness) pollNowAs(t *testing.T, g Grantee, lanes ...string) []Item {
	t.Helper()
	items, err := h.d.Poll(t.Context(), PollRequest{Grantee: g, ReadAt: h.clock.Now(), Credential: testCredential,
		Lanes: lanes, Max: spec.InboxPollMaxItems})
	if err != nil {
		t.Fatalf("poll of %v by %s: %v", lanes, g.Principal.IID, err)
	}
	return items
}

// called is what a call ended in.
type called struct {
	answer Answer
	err    error
}

// call runs a call of the test's installation in its own goroutine.
func (h *harness) call(ctx context.Context, r Request) <-chan called {
	return h.callAs(ctx, testIID, r)
}

// callAs runs a call of the installation iid in its own goroutine.
func (h *harness) callAs(ctx context.Context, iid string, r Request) <-chan called {
	out := make(chan called, 1)
	go func() {
		a, err := h.d.Call(ctx, iid, r)
		out <- called{a, err}
	}()
	return out
}

// queue calls r and waits until its item is in its lane.
func (h *harness) queue(t *testing.T, r Request) <-chan called {
	t.Helper()
	c := h.call(t.Context(), r)
	pending(t, c)
	return c
}

// answer answers the item under lease as the test's installation.
func (h *harness) answer(t *testing.T, lease string, result string) {
	t.Helper()
	if err := h.d.Answer(testIID, lease, Answer{OK: true, Result: json.RawMessage(result)}); err != nil {
		t.Fatalf("answer %s: %v", lease, err)
	}
}

// request is an item of kind with deadline; zero takes the kind's default.
func request(id, kind string, deadline time.Duration) Request {
	return Request{ID: id, Lane: spec.InboxKinds[kind].Lane, Kind: kind, Deadline: deadline, Body: json.RawMessage(`{"n":1}`)}
}

// ended is what ch holds once every other goroutine of the bubble has blocked; the test fails
// while it still waits.
func ended[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	synctest.Wait()
	select {
	case v := <-ch:
		return v
	default:
		t.Fatal("still waiting")
		var zero T
		return zero
	}
}

// pending fails the test when ch holds a result once every other goroutine of the bubble has
// blocked.
func pending[T any](t *testing.T, ch <-chan T) {
	t.Helper()
	synctest.Wait()
	select {
	case v := <-ch:
		t.Fatalf("ended early with %+v", v)
	default:
	}
}

// wantProblem fails unless err is the refusal of code with its status and, when value is not
// empty, that errors[0].value.
func wantProblem(t *testing.T, err error, code addonauth.Code, value string) {
	t.Helper()
	var p *v3auth.Problem
	if !errors.As(err, &p) {
		t.Fatalf("got %v, want the refusal %s", err, code)
	}
	if status := spec.Errors[string(code)].Status; p.Detail != string(code) || p.Status != status {
		t.Fatalf("got %d %s, want %d %s", p.Status, p.Detail, status, code)
	}
	if value != "" && (len(p.Errors) == 0 || p.Errors[0].Value != value) {
		t.Fatalf("%s: errors %+v, want the value %q", code, p.Errors, value)
	}
}

// retryAfter is the Retry-After a refusal carries.
func retryAfter(err error) string {
	var he huma.HeadersError
	if !errors.As(err, &he) {
		return ""
	}
	return he.GetHeaders().Get("Retry-After")
}

// remembers: the dispatcher holds the state of the installation iid.
func (h *harness) remembers(iid string) bool {
	h.d.mu.Lock()
	defer h.d.mu.Unlock()
	return h.d.installs[iid] != nil
}

// leaseOf is the lease of the only item, failing the test when there is not exactly one.
func leaseOf(t *testing.T, items []Item) string {
	t.Helper()
	if len(items) != 1 {
		t.Fatalf("got %d items, want 1: %+v", len(items), items)
	}
	return items[0].Lease
}
