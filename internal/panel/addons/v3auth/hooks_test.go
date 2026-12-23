package v3auth_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	"mikan/internal/panel/addons/v3auth"
)

// recorder is what a change of a grant tells outside the database, all in one: what each was asked,
// in order, and the context the host was asked in.
type recorder struct {
	mu       sync.Mutex
	calls    []string
	dropErr  error
	askedErr error
	hostErr  error
	deadline bool
	live     bool
}

func (r *recorder) record(call string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, call)
}

func (r *recorder) Drop(iid string) error {
	r.record("egress.Drop " + iid)
	return r.dropErr
}

func (r *recorder) Revoke(iid string) { r.record("inbox.Revoke " + iid) }

func (r *recorder) Cancel(iid string) { r.record("fetches.Cancel " + iid) }

// botRecorder is the recorder as the bot's holder, whose Revoke is not the inbox's.
type botRecorder struct{ r *recorder }

func (b botRecorder) Revoke(iid string) { b.r.record("bot.Revoke " + iid) }

func (r *recorder) Apply(_ context.Context, a v3auth.HostApply) error {
	r.record("host.Apply " + a.IID)
	return r.hostErr
}

func (r *recorder) Retract(_ context.Context, iid string) error {
	r.record("host.Retract " + iid)
	return r.hostErr
}

func (r *recorder) GrantsChanged() { r.record("host.GrantsChanged") }

func (r *recorder) Stop(ctx context.Context, iid string) error {
	r.record("host.Stop " + iid)
	_, r.deadline = ctx.Deadline()
	r.live = ctx.Err() == nil
	return r.hostErr
}

func (r *recorder) asked(_ context.Context, iid string) error {
	r.record("asked " + iid)
	return r.askedErr
}

// hooks are the hooks with r in every place.
func (r *recorder) hooks() v3auth.Hooks {
	return v3auth.Hooks{Egress: r, Inbox: r, Fetches: r, Bot: botRecorder{r}, Asked: r.asked, Host: r}
}

// revokedCalls are what a revocation tells, in its order.
var revokedCalls = []string{"egress.Drop subs", "inbox.Revoke subs", "fetches.Cancel subs", "bot.Revoke subs", "asked subs", "host.Stop subs"}

// After a transaction that took the tokens away the ways out close first: the egress proxy, what the
// inbox holds and the requests in flight. The host, which may take seconds, stops the container last,
// within a bounded wait.
func TestHooksRevokedCloseTheWaysOutBeforeTheHost(t *testing.T) {
	r := &recorder{}
	if err := r.hooks().Revoked(context.Background(), "subs"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.calls, revokedCalls) || !r.deadline {
		t.Fatalf("calls %q, deadline %t", r.calls, r.deadline)
	}
}

// The stop outlives the caller's context: an admin's request whose connection closed right
// after a suspension committed still asks the host, within the bounded wait.
func TestHooksRevokedOutliveTheRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := &recorder{}
	if err := r.hooks().Revoked(ctx, "subs"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.calls, revokedCalls) || !r.live || !r.deadline {
		t.Fatalf("calls %q, a live context %t with a deadline %t", r.calls, r.live, r.deadline)
	}
}

// What one of them could not do keeps none of the others from it, and comes back to the caller, who
// tells the admin: the change of the grant stands.
func TestHooksRevokedReturnWhatFailed(t *testing.T) {
	noRoom, asked, refused := errors.New("no room for the policy"), errors.New("no database"), errors.New("no answer of the host")
	r := &recorder{dropErr: noRoom, askedErr: asked, hostErr: refused}
	err := r.hooks().Revoked(context.Background(), "subs")
	if !errors.Is(err, noRoom) || !errors.Is(err, asked) || !errors.Is(err, refused) || !slices.Equal(r.calls, revokedCalls) {
		t.Fatalf("err %v, calls %q", err, r.calls)
	}
}

// A change of what the build in force holds ends nothing of it: the host alone is told.
func TestHooksChangedTellTheHostAlone(t *testing.T) {
	r := &recorder{}
	r.hooks().Changed()
	v3auth.Hooks{}.Changed() // no host to tell
	if !slices.Equal(r.calls, []string{"host.GrantsChanged"}) {
		t.Fatalf("calls %q", r.calls)
	}
}

// An update given up is the host's business alone: the build in force runs on, so it keeps its way
// out, its polls and its requests, and no stop is asked for.
func TestHooksRetractedTellTheHostAlone(t *testing.T) {
	r := &recorder{}
	if err := r.hooks().Retracted(context.Background(), "subs"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.calls, []string{"host.Retract subs"}) {
		t.Fatalf("calls %q", r.calls)
	}
	r.hostErr = errors.New("the disk is full")
	if err := r.hooks().Retracted(context.Background(), "subs"); !errors.Is(err, r.hostErr) {
		t.Fatalf("err %v", err)
	}
}

// A stop the host made by itself ends what the installation has under way in the panel, as a revocation
// does. The host is asked for no stop: it hears what the states say of the installation now.
func TestHooksHaltedAskForNoStop(t *testing.T) {
	r := &recorder{}
	if err := r.hooks().Halted(context.Background(), "subs"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"egress.Drop subs", "inbox.Revoke subs", "fetches.Cancel subs", "bot.Revoke subs", "host.Retract subs"}; !slices.Equal(r.calls, want) {
		t.Fatalf("calls %q, want %q", r.calls, want)
	}
	r = &recorder{dropErr: errors.New("no room for the policy"), hostErr: errors.New("the disk is full")}
	err := r.hooks().Halted(context.Background(), "subs")
	if !errors.Is(err, r.dropErr) || !errors.Is(err, r.hostErr) || len(r.calls) != 5 {
		t.Fatalf("err %v, calls %q", err, r.calls)
	}
}

// Without addons v3 there is nothing outside the database to tell, and each part comes on its own.
func TestHooksWithoutTheirParts(t *testing.T) {
	ctx := context.Background()
	if err := errors.Join(v3auth.Hooks{}.Revoked(ctx, "subs"), v3auth.Hooks{}.Retracted(ctx, "subs"), v3auth.Hooks{}.Halted(ctx, "subs")); err != nil {
		t.Fatal(err)
	}
	r := &recorder{}
	if err := (v3auth.Hooks{Inbox: r}).Revoked(ctx, "subs"); err != nil || !slices.Equal(r.calls, []string{"inbox.Revoke subs"}) {
		t.Fatalf("err %v, calls %q", err, r.calls)
	}
}
