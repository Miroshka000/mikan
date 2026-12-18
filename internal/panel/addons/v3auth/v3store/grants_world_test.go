package v3store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/lib/pq"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3authtest"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// grantWorld is the installation subs from the registry with the grant of its build, which the
// host runs: the token service and the grants over the database, as app.addonsV3 wires them,
// and the inbox and the host as a recorder. Admin 1 is the panel's owner.
type grantWorld struct {
	t      *testing.T
	st     *store.Store
	host   *HostTable
	hooks  *hookRecorder
	grants *Grants
	tokens *v3auth.Tokens
	mu     sync.Mutex
	now    time.Time
}

const (
	worldIID   = "subs"
	worldBuild = "sha256:build"
	worldRef   = "acme/subs"
)

var worldStart = time.Unix(1_800_000_000, 0)

func newGrantWorld(t *testing.T) *grantWorld {
	t.Helper()
	w := &grantWorld{t: t, st: openStore(t), host: NewHostTable(), hooks: &hookRecorder{}, now: worldStart}
	w.grants = NewGrants(v3auth.Hooks{Inbox: w.hooks, Host: w.hooks}, w.clock)
	w.tokens = v3auth.NewTokens(NewInstalls(w.st.Q, w.host), w.grants, NewTokens(w.st), NewInteractions(w.st.Q), &v3authtest.Limiter{}, w.clock)
	exec(t, w.st, `INSERT INTO admins (id, username, password_hash, created_at) VALUES (1, 'owner', 'x', 1)`)
	addInstall(t, w.st, worldIID, 3)
	w.approve(v3auth.SlotCurrent, worldBuild, addManifest(t, w.st, worldRef, "1.4.0"), readAll())
	w.run(1, worldBuild)
	return w
}

func (w *grantWorld) clock() time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.now
}

func (w *grantWorld) wait(d time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.now = w.now.Add(d)
}

// readAll is users:read over every subscription.
func readAll() addonauth.Grant {
	return addonauth.Grant{"users:read": {Objects: []addonauth.Selector{addonauth.SelectorAll}}}
}

// tx runs fn in one transaction of the store, as the admin's handlers do.
func (w *grantWorld) tx(fn func(q *db.Queries) error) error {
	return w.st.Tx(context.Background(), fn)
}

// approve approves the build of digest with permissions in slot, by admin 0.
func (w *grantWorld) approve(slot v3auth.GrantSlot, digest, manifest string, permissions addonauth.Grant) int64 {
	w.t.Helper()
	var rev int64
	err := w.tx(func(q *db.Queries) error {
		var err error
		rev, err = w.grants.Approve(context.Background(), q, v3auth.Approval{IID: worldIID, Slot: slot, Grant: v3auth.GrantRecord{
			Digest: digest, ManifestSHA256: manifest, ConsentSHA256: strings.Repeat("c", 64), Permissions: permissions}})
		return err
	})
	if err != nil {
		w.t.Fatalf("approve %s: %v", slot, err)
	}
	return rev
}

// run is the host starting the container of digest anew in epoch.
func (w *grantWorld) run(epoch int, digest string) {
	w.host.Run(worldIID, HostRuntime{Epoch: int64(epoch), RunningDigest: digest, Addr: bridgeAddr}, hashOf(worldBootstrap(epoch)), "")
}

// worldBootstrap is the host's bootstrap of an epoch.
func worldBootstrap(epoch int) string {
	return v3auth.BootstrapPrefix + strings.Repeat(string(rune('A'+epoch)), v3auth.TokenChars-1) + "A"
}

// handshake is the session of the build of epoch.
func (w *grantWorld) handshake(epoch int) (v3auth.Session, error) {
	return w.tokens.Exchange(context.Background(), worldBootstrap(epoch), bridgeAddr)
}

func (w *grantWorld) session(epoch int) v3auth.Session {
	w.t.Helper()
	s, err := w.handshake(epoch)
	if err != nil {
		w.t.Fatalf("handshake of epoch %d: %v", epoch, err)
	}
	return s
}

func (w *grantWorld) authenticate(token string) (v3auth.Principal, error) {
	return w.tokens.Authenticate(context.Background(), token, bridgeAddr)
}

// suspend suspends the grant for reason by admin 0 in a transaction of its own.
func (w *grantWorld) suspend(reason v3auth.SuspendReason) int64 {
	w.t.Helper()
	var tokens int64
	if err := w.tx(func(q *db.Queries) error {
		var err error
		tokens, err = w.grants.Suspend(context.Background(), q, worldIID, reason, 0)
		return err
	}); err != nil {
		w.t.Fatalf("suspend for %s: %v", reason, err)
	}
	return tokens
}

// state is the installation's state and why.
func (w *grantWorld) state() (v3auth.InstallState, string) {
	w.t.Helper()
	var state, reason string
	if err := w.st.DB.QueryRowContext(context.Background(), `SELECT state, state_reason FROM addon_installs WHERE iid = $1`,
		worldIID).Scan(&state, &reason); err != nil {
		w.t.Fatal(err)
	}
	return v3auth.InstallState(state), reason
}

// slots are the slots of the grant as the database holds them, by slot.
func (w *grantWorld) slots() map[v3auth.GrantSlot]db.AddonGrantsV3 {
	w.t.Helper()
	rows, err := w.st.DB.QueryContext(context.Background(), `SELECT slot, rev, state, suspend_reason, suspended_at, digest,
		permissions::text, segments::text, denied_optional FROM addon_grants_v3 WHERE iid = $1`, worldIID)
	if err != nil {
		w.t.Fatal(err)
	}
	defer rows.Close()
	out := map[v3auth.GrantSlot]db.AddonGrantsV3{}
	for rows.Next() {
		var g db.AddonGrantsV3
		var perms, segs string
		if err := rows.Scan(&g.Slot, &g.Rev, &g.State, &g.SuspendReason, &g.SuspendedAt, &g.Digest, &perms, &segs,
			pq.Array(&g.DeniedOptional)); err != nil {
			w.t.Fatal(err)
		}
		g.Permissions, g.Segments = json.RawMessage(perms), json.RawMessage(segs)
		out[v3auth.GrantSlot(g.Slot)] = g
	}
	if err := rows.Err(); err != nil {
		w.t.Fatal(err)
	}
	return out
}

// lastAudit is the newest line of the journal: its action and details.
func (w *grantWorld) lastAudit() (string, map[string]any) {
	w.t.Helper()
	var action string
	var details sql.NullString
	if err := w.st.DB.QueryRowContext(context.Background(), `SELECT action, details FROM audit_log ORDER BY id DESC LIMIT 1`).
		Scan(&action, &details); err != nil {
		w.t.Fatal(err)
	}
	got := map[string]any{}
	if details.Valid {
		if err := json.Unmarshal([]byte(details.String), &got); err != nil {
			w.t.Fatal(err)
		}
	}
	return action, got
}

// hookRecorder is the inbox and the host of a test, by what they were asked.
type hookRecorder struct {
	mu    sync.Mutex
	calls []string
}

func (r *hookRecorder) Revoke(iid string) { r.record("inbox.Revoke " + iid) }

func (r *hookRecorder) Apply(_ context.Context, a v3auth.HostApply) error {
	r.record("host.Apply " + a.IID)
	return nil
}

func (r *hookRecorder) Stop(_ context.Context, iid string) error {
	r.record("host.Stop " + iid)
	return nil
}

func (r *hookRecorder) record(call string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, call)
}

func (r *hookRecorder) got() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.calls...)
}

// wantRefusal fails unless err is the refusal code with its status.
func wantRefusal(t *testing.T, err error, status int, code addonauth.Code) {
	t.Helper()
	var p *v3auth.Problem
	if !errors.As(err, &p) || p.Status != status || p.Detail != string(code) {
		t.Fatalf("got %v, want %d %s", err, status, code)
	}
}

// wantSuspended fails unless err is 403 grant_suspended with reason in errors[0].value.
func wantSuspended(t *testing.T, err error, reason v3auth.SuspendReason) {
	t.Helper()
	wantRefusal(t, err, http.StatusForbidden, addonauth.CodeGrantSuspended)
	var p *v3auth.Problem
	errors.As(err, &p)
	if len(p.Errors) != 1 || p.Errors[0].Value != string(reason) {
		t.Fatalf("errors %+v, want the reason %s", p.Errors, reason)
	}
}
