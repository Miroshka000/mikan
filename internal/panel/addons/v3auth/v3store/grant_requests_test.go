package v3store

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

// askedScope is an optional scope the admin did not give the installation of newAskWorld.
const askedScope = "billing.payments:read"

// newAskWorld is newGrantWorld whose grant lacks askedScope, which the admin did not give.
func newAskWorld(t *testing.T) *grantWorld {
	t.Helper()
	w := newGrantWorld(t)
	exec(t, w.st, `UPDATE addon_grants_v3 SET denied_optional = $2 WHERE iid = $1`, worldIID, "{"+askedScope+"}")
	return w
}

// ask is a request of the installation for scope in a transaction of its own.
func (w *grantWorld) ask(scope string, why manifest.Text) (v3auth.RequestState, error) {
	var state v3auth.RequestState
	err := w.tx(func(q *db.Queries) error {
		var err error
		state, err = w.grants.RequestScope(context.Background(), q, worldIID, scope, why)
		return err
	})
	return state, err
}

// refuse is the owner's answer, denied or never.
func (w *grantWorld) refuse(scope string, answer v3auth.RequestState) error {
	return w.tx(func(q *db.Queries) error {
		return w.grants.RefuseRequest(context.Background(), q, worldIID, scope, answer, 1)
	})
}

// give is the owner's answer granted: the grant of base with askedScope added.
func (w *grantWorld) give(base int64) (int64, error) {
	permissions := readAll()
	permissions[askedScope] = addonauth.Permission{Objects: []addonauth.Selector{addonauth.SelectorContacts}}
	var rev int64
	err := w.tx(func(q *db.Queries) error {
		var err error
		rev, err = w.grants.GrantRequest(context.Background(), q, worldIID, askedScope, v3auth.Change{BaseRev: base, Permissions: permissions, By: 1})
		return err
	})
	return rev, err
}

// request is the one request the installation has, by the store.
func (w *grantWorld) request() v3auth.GrantRequest {
	w.t.Helper()
	asked, err := w.grants.Requests(context.Background(), w.st.Q, worldIID)
	if err != nil || len(asked.Requests) != 1 {
		w.t.Fatalf("requests %+v, %v", asked.Requests, err)
	}
	return asked.Requests[0]
}

// An installation asks for an optional scope the admin did not give, at most once in 7 days
// (§4.8): a second request waits for the rest of them, whatever its words, and then takes the
// place of the first. The line of the journal is the addon's.
func TestRequestScopeOnceInSevenDays(t *testing.T) {
	w := newAskWorld(t)
	if state, err := w.ask(askedScope, manifest.Text{"en": "Show the payments"}); err != nil || state != v3auth.RequestPending {
		t.Fatalf("the first request: %s, %v", state, err)
	}
	if r := w.request(); r.Scope != askedScope || r.State != v3auth.RequestPending || r.Why["en"] != "Show the payments" ||
		!r.RequestedAt.Equal(worldStart) || !r.AnsweredAt.IsZero() {
		t.Fatalf("request %+v", r)
	}
	if action, details := w.lastAudit(); action != "addon.grant_requested" || details["scope"] != askedScope || details["actor"] != "addon:"+worldIID ||
		details["addon_ref"] != worldRef || details["addon_version"] != "1.4.0" {
		t.Fatalf("audit %s %v", action, details)
	}
	lines := w.lines()
	w.wait(v3auth.GrantRequestEvery - time.Minute)
	var soon *v3auth.AskedTooSoonError
	if _, err := w.ask(askedScope, nil); !errors.As(err, &soon) || soon.Wait != time.Minute {
		t.Fatalf("a second request: %v", err)
	}
	if w.lines() != lines || w.request().Why["en"] == "" {
		t.Fatal("the refused request wrote")
	}
	w.wait(time.Minute)
	if state, err := w.ask(askedScope, manifest.Text{"ru": "Платежи"}); err != nil || state != v3auth.RequestPending {
		t.Fatalf("a request after 7 days: %s, %v", state, err)
	}
	if r := w.request(); len(r.Why) != 1 || r.Why["ru"] != "Платежи" || !r.RequestedAt.Equal(worldStart.Add(v3auth.GrantRequestEvery)) {
		t.Fatalf("request %+v", r)
	}
}

// A scope the admin was never asked for, or one unknown, is refused (403 scope_denied), and one
// the grant holds is granted: neither leaves a row behind for the admin.
func TestRequestScopeOfNoOffer(t *testing.T) {
	w := newAskWorld(t)
	for _, scope := range []string{"users:delete", "no:such", ""} {
		if _, err := w.ask(scope, nil); !errors.Is(err, v3auth.ErrNotOffered) {
			t.Errorf("%q: %v", scope, err)
		}
	}
	if state, err := w.ask("users:read", nil); err != nil || state != v3auth.RequestGranted {
		t.Errorf("a scope the grant holds: %s, %v", state, err)
	}
	if n := countRows(t, w.st, `SELECT count(*) FROM addon_grant_requests`); n != 0 {
		t.Errorf("%d rows", n)
	}
}

// Asked not to be asked again, the panel answers never and keeps the request as it was, after the 7
// days as well (§4.8). The admin may change his mind: refused, the scope is asked for again in
// its time.
func TestNeverStopsTheRequests(t *testing.T) {
	w := newAskWorld(t)
	if _, err := w.ask(askedScope, nil); err != nil {
		t.Fatal(err)
	}
	w.wait(time.Hour)
	if err := w.refuse(askedScope, v3auth.RequestNever); err != nil {
		t.Fatal(err)
	}
	if action, details := w.lastAudit(); action != "addon.grant_request_answered" || details["scope"] != askedScope || details["answer"] != "never" {
		t.Fatalf("audit %s %v", action, details)
	}
	lines := w.lines()
	for range 2 {
		if state, err := w.ask(askedScope, nil); err != nil || state != v3auth.RequestNever {
			t.Fatalf("a request after never: %s, %v", state, err)
		}
		w.wait(v3auth.GrantRequestEvery)
	}
	if r := w.request(); r.State != v3auth.RequestNever || !r.RequestedAt.Equal(worldStart) || !r.AnsweredAt.Equal(worldStart.Add(time.Hour)) || w.lines() != lines {
		t.Fatalf("request %+v, %d new lines", r, w.lines()-lines)
	}
	if err := w.refuse(askedScope, v3auth.RequestDenied); err != nil {
		t.Fatal(err)
	}
	if state, err := w.ask(askedScope, nil); err != nil || state != v3auth.RequestPending {
		t.Fatalf("a request once never is lifted: %s, %v", state, err)
	}
	if r := w.request(); r.State != v3auth.RequestPending || !r.AnsweredAt.IsZero() {
		t.Fatalf("request %+v", r)
	}
}

// Refused, the scope is asked for again only 7 days after the request, not after the answer.
func TestDeniedRequestKeepsItsTerm(t *testing.T) {
	w := newAskWorld(t)
	if _, err := w.ask(askedScope, nil); err != nil {
		t.Fatal(err)
	}
	w.wait(6 * 24 * time.Hour)
	if err := w.refuse(askedScope, v3auth.RequestDenied); err != nil {
		t.Fatal(err)
	}
	var soon *v3auth.AskedTooSoonError
	if _, err := w.ask(askedScope, nil); !errors.As(err, &soon) || soon.Wait != 24*time.Hour {
		t.Fatalf("a request right after the refusal: %v", err)
	}
	w.wait(24 * time.Hour)
	if state, err := w.ask(askedScope, nil); err != nil || state != v3auth.RequestPending {
		t.Fatalf("7 days after the first: %s, %v", state, err)
	}
}

// Granted, the request raises the grant in the same transaction (§4.8): the next request of the
// addon has the scope, and the rev tells it of the change. A grant that changed since the admin
// read it is refused and leaves the request to wait.
func TestGrantRequestRaisesTheGrant(t *testing.T) {
	w := newAskWorld(t)
	s := w.session(1)
	if _, err := w.ask(askedScope, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := w.give(9); !errors.Is(err, v3auth.ErrStale) || w.request().State != v3auth.RequestPending {
		t.Fatalf("an answer to another grant: %v, %+v", err, w.request())
	}
	rev, err := w.give(1)
	if err != nil || rev != 2 {
		t.Fatalf("rev %d, %v", rev, err)
	}
	p, err := w.authenticate(s.Token)
	if _, held := p.Grant[askedScope]; err != nil || !held || p.GrantRev != 2 {
		t.Fatalf("principal %+v, %v", p, err)
	}
	if r := w.request(); r.State != v3auth.RequestGranted || !r.AnsweredAt.Equal(worldStart) {
		t.Fatalf("request %+v", r)
	}
	if g := w.slots()[v3auth.SlotCurrent]; len(g.DeniedOptional) != 0 {
		t.Fatalf("denied %q", g.DeniedOptional)
	}
	var actions []string
	rows, err := w.st.DB.QueryContext(context.Background(), `SELECT action FROM audit_log WHERE admin_id = 1 ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var action string
		if err := rows.Scan(&action); err != nil {
			t.Fatal(err)
		}
		actions = append(actions, action)
	}
	if err := rows.Err(); err != nil || !slices.Equal(actions, []string{"addon.grant_request_answered", "addon.grant_raised"}) {
		t.Fatalf("lines %q, %v", actions, err)
	}
	if state, err := w.ask(askedScope, nil); err != nil || state != v3auth.RequestGranted {
		t.Fatalf("asked for the scope it holds: %s, %v", state, err)
	}
}

// An update approved since the admin read the request takes over with permissions of its own, so a
// yes to the build in force is refused under the lock and the request waits on (§11.5).
func TestGrantRequestBesideAnUpdate(t *testing.T) {
	w := newAskWorld(t)
	if _, err := w.ask(askedScope, nil); err != nil {
		t.Fatal(err)
	}
	w.approve(v3auth.SlotNext, "sha256:next", addManifest(t, w.st, worldRef, "1.5.0"), readAll())
	if _, err := w.give(1); !errors.Is(err, v3auth.ErrUpdateWaits) || w.request().State != v3auth.RequestPending {
		t.Fatalf("given beside an update: %v, %+v", err, w.request())
	}
}

// A scope given and taken away again by a narrowing is one the admin does not give now: the
// request does not say granted of it, and the addon may ask again in its time.
func TestRequestOfAScopeTakenAway(t *testing.T) {
	w := newAskWorld(t)
	if _, err := w.ask(askedScope, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := w.give(1); err != nil {
		t.Fatal(err)
	}
	if _, err := w.change(false, 2, readAll()); err != nil {
		t.Fatal(err)
	}
	if r := w.request(); r.State != v3auth.RequestDenied {
		t.Fatalf("request %+v", r)
	}
	var soon *v3auth.AskedTooSoonError
	if _, err := w.ask(askedScope, nil); !errors.As(err, &soon) {
		t.Fatalf("asked again at once: %v", err)
	}
	w.wait(v3auth.GrantRequestEvery)
	if state, err := w.ask(askedScope, nil); err != nil || state != v3auth.RequestPending {
		t.Fatalf("asked again in time: %s, %v", state, err)
	}
}

// The admin answers what was asked: no request, no answer (404). A scope given meanwhile in
// another way has nothing to refuse, and an answer is one of the two refusals or a raise.
func TestAnswersWantARequest(t *testing.T) {
	w := newAskWorld(t)
	if err := w.refuse(askedScope, v3auth.RequestDenied); !errors.Is(err, v3auth.ErrNotFound) {
		t.Fatalf("a refusal of no request: %v", err)
	}
	if _, err := w.give(1); !errors.Is(err, v3auth.ErrNotFound) {
		t.Fatalf("a grant of no request: %v", err)
	}
	if g := w.slots()[v3auth.SlotCurrent]; g.Rev != 1 || strings.Contains(string(g.Permissions), askedScope) {
		t.Fatalf("the refused answer raised the grant: %+v", g)
	}
	if _, err := w.ask(askedScope, nil); err != nil {
		t.Fatal(err)
	}
	for _, answer := range []v3auth.RequestState{v3auth.RequestPending, v3auth.RequestGranted, "maybe", ""} {
		if err := w.refuse(askedScope, answer); err == nil {
			t.Errorf("refused by %q", answer)
		}
	}
	permissions := readAll()
	permissions[askedScope] = addonauth.Permission{}
	if _, err := w.change(true, 1, permissions); err != nil {
		t.Fatal(err)
	}
	if r := w.request(); r.State != v3auth.RequestGranted {
		t.Fatalf("a scope given in another way: %+v", r)
	}
	if err := w.refuse(askedScope, v3auth.RequestDenied); !errors.Is(err, v3auth.ErrNotOffered) {
		t.Fatalf("a refusal of a scope the grant holds: %v", err)
	}
	if err := w.tx(func(q *db.Queries) error {
		_, err := w.grants.Remove(context.Background(), q, worldIID, 1)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := w.refuse(askedScope, v3auth.RequestDenied); !errors.Is(err, v3auth.ErrNotFound) {
		t.Fatalf("an answer to a removed one: %v", err)
	}
	if _, err := w.grants.Requests(context.Background(), w.st.Q, worldIID); !errors.Is(err, v3auth.ErrNotFound) {
		t.Fatalf("the requests of a removed one: %v", err)
	}
}

// What the admin reads his answer by: the grant in force with its rev, the manifest of its build
// and the requests, the latest first. A request for a scope the grant neither holds nor lacks,
// as one an update dropped, is not among them.
func TestRequestsForTheAdmin(t *testing.T) {
	w := newAskWorld(t)
	exec(t, w.st, `UPDATE addon_grants_v3 SET denied_optional = '{billing.payments:read, users:moderate}' WHERE iid = $1`, worldIID)
	for _, scope := range []string{askedScope, "users:moderate"} {
		if _, err := w.ask(scope, nil); err != nil {
			t.Fatal(err)
		}
		w.wait(time.Minute)
	}
	exec(t, w.st, `INSERT INTO addon_grant_requests (iid, scope, requested_at) VALUES ($1, 'users:delete', 1)`, worldIID)
	asked, err := w.grants.Requests(context.Background(), w.st.Q, worldIID)
	if err != nil {
		t.Fatal(err)
	}
	var scopes []string
	for _, r := range asked.Requests {
		scopes = append(scopes, r.Scope)
	}
	if !slices.Equal(scopes, []string{"users:moderate", askedScope}) {
		t.Errorf("requests %q", scopes)
	}
	if asked.Install.IID != worldIID || asked.Install.Grant == nil || asked.Install.Grant.Rev != 1 || asked.Install.Grant.Slot != v3auth.SlotCurrent {
		t.Errorf("installation %+v", asked.Install)
	}
	var m struct{ Ref string }
	if err := json.Unmarshal(asked.Manifest, &m); err != nil || m.Ref != worldRef {
		t.Errorf("manifest %q, %v", asked.Manifest, err)
	}
	if _, err := w.grants.Requests(context.Background(), w.st.Q, "nobody"); !errors.Is(err, v3auth.ErrNotFound) {
		t.Errorf("the requests of nobody: %v", err)
	}
}
