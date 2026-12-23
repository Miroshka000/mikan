package v3store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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
// and what a change of a grant tells outside it as a recorder. Admin 1 is the panel's owner.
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
	w.grants = NewGrants(v3auth.Hooks{Egress: w.hooks, Inbox: w.hooks, Fetches: w.hooks, Host: w.hooks}, w.host, w.clock)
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

// holderGrant is readAll with bot:holder, which the holder's bot token works with.
func holderGrant() addonauth.Grant {
	g := readAll()
	g["bot:holder"] = addonauth.Permission{}
	return g
}

// tx runs fn in one transaction of the store, as the admin's handlers do.
func (w *grantWorld) tx(fn func(q *db.Queries) error) error {
	return w.st.Tx(context.Background(), fn)
}

// approve approves the build of digest with permissions in slot, by admin 0.
func (w *grantWorld) approve(slot v3auth.GrantSlot, digest, manifest string, permissions addonauth.Grant) v3auth.Approved {
	w.t.Helper()
	var approved v3auth.Approved
	err := w.tx(func(q *db.Queries) error {
		var err error
		approved, err = w.grants.Approve(context.Background(), q, v3auth.Approval{IID: worldIID, Slot: slot, Grant: v3auth.GrantRecord{
			Digest: digest, ManifestSHA256: manifest, ConsentSHA256: strings.Repeat("c", 64), Permissions: permissions}})
		return err
	})
	if err != nil {
		w.t.Fatalf("approve %s: %v", slot, err)
	}
	return approved
}

// tryApprove approves the build of digest with readAll in slot, by admin 0, the keys of chain
// verified (v3auth.Approval.ChainFPs), and gives the refusal.
func (w *grantWorld) tryApprove(slot v3auth.GrantSlot, digest, manifest string, chain ...string) error {
	return w.tx(func(q *db.Queries) error {
		_, err := w.grants.Approve(context.Background(), q, v3auth.Approval{IID: worldIID, Slot: slot, ChainFPs: chain,
			Grant: v3auth.GrantRecord{Digest: digest, ManifestSHA256: manifest, ConsentSHA256: strings.Repeat("c", 64), Permissions: readAll()}})
		return err
	})
}

// wantSuspendedError fails t unless err refuses a transition for a suspension for reason.
func wantSuspendedError(t *testing.T, err error, reason v3auth.SuspendReason) {
	t.Helper()
	var refused *v3auth.SuspendedError
	if !errors.As(err, &refused) || refused.Reason != reason {
		t.Fatalf("got %v, want the refusal of a suspension for %s", err, reason)
	}
}

// change narrows (raise false) or raises the grant in force to permissions, decided from the
// grant of base, by admin 1, and gives the new rev.
func (w *grantWorld) change(raise bool, base int64, permissions addonauth.Grant) (int64, error) {
	var rev int64
	err := w.tx(func(q *db.Queries) error {
		c := v3auth.Change{BaseRev: base, Permissions: permissions, By: 1}
		var err error
		if raise {
			rev, err = w.grants.Raise(context.Background(), q, worldIID, c)
		} else {
			rev, err = w.grants.Narrow(context.Background(), q, worldIID, c)
		}
		return err
	})
	return rev, err
}

// stop and start are the admin's (§11.4, В14), each in a transaction of its own.
func (w *grantWorld) stop() {
	w.t.Helper()
	if err := w.tx(func(q *db.Queries) error {
		_, err := w.grants.Stop(context.Background(), q, worldIID, 1)
		return err
	}); err != nil {
		w.t.Fatalf("stop: %v", err)
	}
}

func (w *grantWorld) start() (v3auth.HostApply, error) {
	var apply v3auth.HostApply
	err := w.tx(func(q *db.Queries) error {
		var err error
		apply, err = w.grants.Start(context.Background(), q, worldIID, 1)
		return err
	})
	return apply, err
}

// resume lifts the admin's own suspension in a transaction of its own.
func (w *grantWorld) resume() *v3auth.HostApply {
	w.t.Helper()
	var apply *v3auth.HostApply
	if err := w.tx(func(q *db.Queries) error {
		var err error
		apply, err = w.grants.Resume(context.Background(), q, worldIID, 1)
		return err
	}); err != nil {
		w.t.Fatalf("resume: %v", err)
	}
	return apply
}

// buildOf is the request for the host to run the build of digest of the world's ref at version.
func buildOf(version, digest string) v3auth.HostApply {
	return v3auth.HostApply{IID: worldIID, Ref: worldRef, Version: version, Digest: digest,
		ManifestSHA256: sha256Hex(manifestBody(worldRef, version))}
}

// run is the host starting the container of digest anew in epoch, with the bootstrap and the bot
// token of the epoch.
func (w *grantWorld) run(epoch int, digest string) {
	w.host.Run(worldIID, HostRuntime{Epoch: int64(epoch), RunningDigest: digest, Addr: bridgeAddr}, hashOf(worldBootstrap(epoch)),
		hashOf(worldBotToken(epoch)))
}

// worldBootstrap is the host's bootstrap of an epoch.
func worldBootstrap(epoch int) string {
	return v3auth.BootstrapPrefix + strings.Repeat(string(rune('A'+epoch)), v3auth.TokenChars-1) + "A"
}

// worldBotToken is the host's bot token of an epoch, in the form Bot API clients take it in.
func worldBotToken(epoch int) string {
	return "4242" + v3auth.BotTokenMarker + strings.Repeat(string(rune('a'+epoch)), v3auth.TokenChars-1) + "A"
}

// authenticateBot is a request of the holder's bot with the bot token of epoch.
func (w *grantWorld) authenticateBot(epoch int) (v3auth.Principal, error) {
	return w.tokens.AuthenticateBot(context.Background(), worldBotToken(epoch), bridgeAddr)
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

// suspend suspends the grant for a reason of the installation by admin 0 in a transaction of
// its own.
func (w *grantWorld) suspend(reason v3auth.SuspendReason) v3auth.Suspension {
	w.t.Helper()
	var done v3auth.Suspension
	if err := w.tx(func(q *db.Queries) error {
		var err error
		done, err = w.grants.Suspend(context.Background(), q, worldIID, reason, 0)
		return err
	}); err != nil {
		w.t.Fatalf("suspend for %s: %v", reason, err)
	}
	return done
}

// judge suspends what the trust scanner's verdict v holds for in a transaction of its own.
func (w *grantWorld) judge(v v3auth.Verdict) v3auth.Suspension {
	w.t.Helper()
	var done v3auth.Suspension
	if err := w.tx(func(q *db.Queries) error {
		var err error
		done, err = w.grants.SuspendBuilds(context.Background(), q, worldIID, v)
		return err
	}); err != nil {
		w.t.Fatalf("verdict %+v: %v", v, err)
	}
	return done
}

// verdictOn is the trust scanner's verdict for reason on the builds of the world's ref at
// versions, by their manifests.
func verdictOn(reason v3auth.SuspendReason, versions ...string) v3auth.Verdict {
	v := v3auth.Verdict{Reason: reason}
	for _, version := range versions {
		v.Manifests = append(v.Manifests, sha256Hex(manifestBody(worldRef, version)))
	}
	return v
}

// suspendInForce suspends the build in force, 1.4.0, for reason: by the trust scanner's
// verdict for a reason of builds, by the end of the owner's developer mode for dev_mode, by the
// panel's Suspend for one of the installation.
func (w *grantWorld) suspendInForce(reason v3auth.SuspendReason) {
	w.t.Helper()
	switch {
	case reason.OfBuilds():
		w.judge(verdictOn(reason, "1.4.0"))
	case reason == v3auth.SuspendDevMode:
		exec(w.t, w.st, `UPDATE addon_grants_v3 SET dev_until = $2, approved_by = 1 WHERE iid = $1 AND slot = 'current'`,
			worldIID, w.clock().Add(time.Hour).Unix())
		w.turnOff(1)
	default:
		w.suspend(reason)
	}
}

// updatedAt is when the installation's row changed last.
func (w *grantWorld) updatedAt() int64 {
	w.t.Helper()
	var at int64
	if err := w.st.DB.QueryRowContext(context.Background(), `SELECT updated_at FROM addon_installs WHERE iid = $1`, worldIID).
		Scan(&at); err != nil {
		w.t.Fatal(err)
	}
	return at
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
		permissions::text, segments::text, denied_optional, approved_epoch FROM addon_grants_v3 WHERE iid = $1`, worldIID)
	if err != nil {
		w.t.Fatal(err)
	}
	defer rows.Close()
	out := map[v3auth.GrantSlot]db.AddonGrantsV3{}
	for rows.Next() {
		var g db.AddonGrantsV3
		var perms, segs string
		if err := rows.Scan(&g.Slot, &g.Rev, &g.State, &g.SuspendReason, &g.SuspendedAt, &g.Digest, &perms, &segs,
			pq.Array(&g.DeniedOptional), &g.ApprovedEpoch); err != nil {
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

// hookRecorder is what a change of a grant tells outside the database (v3auth.Hooks), by what each
// was asked.
type hookRecorder struct {
	mu    sync.Mutex
	calls []string
}

func (r *hookRecorder) Drop(iid string) error {
	r.record("egress.Drop " + iid)
	return nil
}

func (r *hookRecorder) Revoke(iid string) { r.record("inbox.Revoke " + iid) }

func (r *hookRecorder) Cancel(iid string) { r.record("fetches.Cancel " + iid) }

func (r *hookRecorder) Apply(_ context.Context, a v3auth.HostApply) error {
	r.record("host.Apply " + a.IID)
	return nil
}

func (r *hookRecorder) Retract(_ context.Context, iid string) error {
	r.record("host.Retract " + iid)
	return nil
}

func (r *hookRecorder) GrantsChanged() { r.record("host.GrantsChanged") }

func (r *hookRecorder) Stop(_ context.Context, iid string) error {
	r.record("host.Stop " + iid)
	return nil
}

func (r *hookRecorder) record(call string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, call)
}

// got are the calls since the last time.
func (r *hookRecorder) got() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	calls := r.calls
	r.calls = nil
	return calls
}
