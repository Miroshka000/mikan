package v3auth_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3auth"
)

// recorder is the inbox and the host of a test: what they were asked, in order.
type recorder struct {
	mu       sync.Mutex
	calls    []string
	stopErr  error
	deadline bool
	live     bool
}

func (r *recorder) Revoke(iid string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, "inbox.Revoke "+iid)
}

func (r *recorder) Apply(_ context.Context, a v3auth.HostApply) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, "host.Apply "+a.IID)
	return nil
}

func (r *recorder) Stop(ctx context.Context, iid string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, r.deadline = ctx.Deadline()
	r.live = ctx.Err() == nil
	r.calls = append(r.calls, "host.Stop "+iid)
	return r.stopErr
}

// After a transaction that took the tokens away the inbox lets go first, then the host stops
// the container within a bounded wait.
func TestHooksRevokedTellTheInboxThenTheHost(t *testing.T) {
	r := &recorder{}
	if err := (v3auth.Hooks{Inbox: r, Host: r}).Revoked(context.Background(), "subs"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.calls, []string{"inbox.Revoke subs", "host.Stop subs"}) || !r.deadline {
		t.Fatalf("calls %q, deadline %t", r.calls, r.deadline)
	}
}

// The stop outlives the caller's context: an admin's request whose connection closed right
// after a suspension committed still asks the host, within the bounded wait.
func TestHooksRevokedOutliveTheRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := &recorder{}
	if err := (v3auth.Hooks{Inbox: r, Host: r}).Revoked(ctx, "subs"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.calls, []string{"inbox.Revoke subs", "host.Stop subs"}) || !r.live || !r.deadline {
		t.Fatalf("calls %q, a live context %t with a deadline %t", r.calls, r.live, r.deadline)
	}
}

// The host's refusal comes back to the caller, who tells the admin: the change of the grant
// stands, and the inbox let go all the same.
func TestHooksRevokedReturnTheHostsRefusal(t *testing.T) {
	refused := errors.New("queue full")
	r := &recorder{stopErr: refused}
	err := (v3auth.Hooks{Inbox: r, Host: r}).Revoked(context.Background(), "subs")
	if !errors.Is(err, refused) || !slices.Contains(r.calls, "inbox.Revoke subs") {
		t.Fatalf("err %v, calls %q", err, r.calls)
	}
}

// Until the inbox and the host of addons v3 come, there is nothing outside the database to tell.
func TestHooksWithoutInboxOrHost(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := (v3auth.Hooks{}).Revoked(ctx, "subs"); err != nil {
		t.Fatal(err)
	}
	r := &recorder{}
	if err := (v3auth.Hooks{Inbox: r}).Revoked(ctx, "subs"); err != nil || !slices.Equal(r.calls, []string{"inbox.Revoke subs"}) {
		t.Fatalf("err %v, calls %q", err, r.calls)
	}
}
