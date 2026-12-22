package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3host"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/support"
)

const v3InstallPath = addonInstallsPath + "/" + v3IID

// v3Permission and v3Selector are what a grant holds of a scope.
type (
	v3Permission = addonauth.Permission
	v3Selector   = addonauth.Selector
)

// installManifest is the manifest of the addon of the tests below, v3Ref of the registry at version,
// with what more changes of it.
func installManifest(version string, more map[string]any) map[string]any {
	m := map[string]any{
		"manifest": 3, "ref": v3Ref, "version": version, "name": map[string]string{"ru": "Подписки", "en": "Subs"},
		"description": map[string]string{"en": "Keeps\u202e the subscriptions"}, "homepage": "https://acme.example",
		"publisher": map[string]string{"ns": "acme", "key": "ed25519:MCowBQYDK2VwAyEAPUAXw+hDiVqStwqnTRt+vJyYLM8uxJaMwM1V8Sr0Zgw="},
		"engines":   map[string]string{"addon-api": ">=3.0 <4"},
		"runtime":   map[string]string{"type": "container", "image": "ghcr.io/acme/subs", "digest": "sha256:" + strings.Repeat("ab", 32)},
		"contacts":  map[string]any{"window_days": 60},
		"permissions": []map[string]any{
			{"scope": "users:read", "objects": "all", "why": map[string]string{"en": "Count them"}},
			{"scope": "catalog:read", "optional": true},
			{"scope": "users:moderate", "objects": "contacts", "optional": true, "limits": map[string]int{"actions_per_day": 20}, "why": map[string]string{"en": "Stop the abusers"}},
			{"scope": "users:create", "optional": true, "limits": map[string]int{"users_per_day": 5}, "why": map[string]string{"en": "Sell subscriptions"}},
			{"scope": "bot:holder", "optional": true, "why": map[string]string{"en": "Hold the bot"}},
		},
	}
	for key, v := range more {
		m[key] = v
	}
	return m
}

// newInstallsWorld is newOwnerWorld whose addon has installManifest and the grant of users:read over
// every subscription and of ten actions of users:moderate a day.
func newInstallsWorld(t *testing.T) *v3World {
	t.Helper()
	w := newOwnerWorld(t)
	w.useManifest(installManifest("1.4.0", nil))
	w.exec(`UPDATE addon_grants_v3 SET permissions = '{"users:read": {"objects": ["all"], "fields": []},
		"users:moderate": {"objects": ["contacts"], "fields": [], "limits": {"actions_per_day": 10}}}',
		denied_optional = '{bot:holder,catalog:read,users:create}'`)
	return w
}

// useManifest makes m the manifest of the installation and of the grant of its build.
func (w *v3World) useManifest(m map[string]any) {
	w.t.Helper()
	sum := w.addManifest(m)
	w.exec(`UPDATE addon_installs SET manifest_sha256 = $1`, sum)
	w.exec(`UPDATE addon_grants_v3 SET manifest_sha256 = $1`, sum)
}

// addManifest stores m as v3Publisher signed it and gives its hex sha256.
func (w *v3World) addManifest(m map[string]any) string {
	w.t.Helper()
	body, err := json.Marshal(m)
	if err != nil {
		w.t.Fatal(err)
	}
	w.exec(`DELETE FROM addon_manifests a WHERE a.version = $1 AND a.ref = $2 AND NOT EXISTS (SELECT 1 FROM addon_grants_v3 g WHERE g.manifest_sha256 = a.sha256)
		AND NOT EXISTS (SELECT 1 FROM addon_installs i WHERE i.manifest_sha256 = a.sha256)`, m["version"], m["ref"])
	w.exec(`UPDATE addon_manifests SET version = version || '-was' WHERE version = $1 AND ref = $2`, m["version"], m["ref"])
	var sum string
	if err := w.st.DB.QueryRowContext(context.Background(), `INSERT INTO addon_manifests (sha256, body, sig, ref, version, publisher_fp, created_at)
		VALUES (encode(sha256($1), 'hex'), $1, decode(repeat('00', 64), 'hex'), $2, $3, $4, 1) RETURNING sha256`, body, m["ref"], m["version"], v3PublisherFP).Scan(&sum); err != nil {
		w.t.Fatal(err)
	}
	return sum
}

// approveNext approves the update to version of m, an image of its own or v3Digest, with permissions.
func (w *v3World) approveNext(m map[string]any, digest string, grant v3auth.GrantRecord) error {
	grant.Digest, grant.ManifestSHA256, grant.ConsentSHA256 = digest, w.addManifest(m), strings.Repeat("d", 64)
	return w.st.Tx(context.Background(), func(q *db.Queries) error {
		_, err := w.grants.Approve(context.Background(), q, v3auth.Approval{IID: v3IID, Slot: v3auth.SlotNext, By: 1, Grant: grant})
		return err
	})
}

// card is the card of the installation as the admin gets it.
func (w *v3World) card() AddonInstallView {
	w.t.Helper()
	got := w.admin(http.MethodGet, v3InstallPath, "")
	expect(w.t, "the card", got, http.StatusOK, "")
	return decoded[AddonInstallView](w.t, got)
}

// do is an action of the admin on the installation.
func (w *v3World) do(action, body string) addonAnswer {
	return w.admin(http.MethodPost, v3InstallPath+"/"+action, body)
}

// done is an action that must go through, with what became of the installation.
func (w *v3World) done(action, body string) AddonActionResult {
	w.t.Helper()
	got := w.do(action, body)
	expect(w.t, action, got, http.StatusOK, "")
	return decoded[AddonActionResult](w.t, got)
}

// installState is the state of the installation as the database holds it.
func (w *v3World) installState() string {
	w.t.Helper()
	var state string
	if err := w.st.DB.QueryRowContext(context.Background(), `SELECT state || '(' || state_reason || ')' FROM addon_installs WHERE iid = $1`, v3IID).Scan(&state); err != nil {
		w.t.Fatal(err)
	}
	return state
}

// handshakeCode is what a handshake of the build of epoch is refused with, and its reason.
func (w *v3World) handshakeCode(epoch int) string {
	got := call(w.via(v3Peer, true), http.MethodPost, sessionPath, sessionBody, "Authorization", v3auth.BootstrapScheme+v3Bootstrap(epoch))
	return strings.TrimSuffix(got.detail+" "+got.value, " ")
}

func scopesByName(g *AddonGrantView) map[string]AddonScopeView {
	out := map[string]AddonScopeView{}
	for _, s := range g.Scopes {
		out[s.Scope] = s
	}
	return out
}

// The installations are changed by the admin's own session alone (§4.8, §4.9): neither by a key nor by
// a support operator, the extended mode included. The gates refuse them (TestAccessDecisionsSnapshot);
// this is the refusal of the handlers, so that a lost mark lets none of them through. An addon reaches
// none of the operations, the reads included.
func TestInstallsAreTheOwnersAlone(t *testing.T) {
	h := &handlers{} // the refusal comes before anything is looked up
	calls := map[string]func(ctx context.Context) error{
		"grant": func(ctx context.Context) error { _, err := h.updateAddonGrant(ctx, &addonGrantEditInput{}); return err },
		"suspend": func(ctx context.Context) error {
			_, err := h.suspendAddonInstall(ctx, &addonSuspendInput{})
			return err
		},
		"resume": func(ctx context.Context) error { _, err := h.resumeAddonInstall(ctx, &addonResumeInput{}); return err },
		"stop":   func(ctx context.Context) error { _, err := h.stopAddonInstall(ctx, &addonInstallInput{}); return err },
		"start":  func(ctx context.Context) error { _, err := h.startAddonInstall(ctx, &addonInstallInput{}); return err },
		"remove": func(ctx context.Context) error { _, err := h.removeAddonInstall(ctx, &addonInstallInput{}); return err },
	}
	w := newV3World(t)
	for name, handler := range calls {
		for code, ctx := range map[string]context.Context{
			"session_only":   context.WithValue(context.Background(), keyAPIKey, db.ApiKey{Scope: "full"}),
			"support_denied": withSupportGrant(context.Background(), db.SupportGrant{Level: support.LevelChange, Extended: true}),
		} {
			var refused huma.StatusError
			if err := handler(ctx); !errors.As(err, &refused) || refused.GetStatus() != http.StatusForbidden || refused.Error() != code {
				t.Errorf("%s: %v, want 403 %s", name, err, code)
			}
		}
		method := http.MethodPost
		if name == "grant" {
			method = http.MethodPatch
		}
		expect(t, name+" by the addon", w.addon(method, v3InstallPath+"/"+name, "{}"), http.StatusForbidden, "scope_never")
	}
	for _, path := range []string{addonInstallsPath, v3InstallPath} {
		expect(t, path+" by the addon", w.addon(http.MethodGet, path, ""), http.StatusForbidden, "scope_never")
	}
	if got := w.installState(); got != "running()" {
		t.Errorf("the refused requests left %s", got)
	}
}

// The card tells what the installation is, what its grant holds of all the manifest asks in the words
// of the window of consent, and how it does (§4.8, §11.4, §12.4).
func TestAddonInstallCard(t *testing.T) {
	w := newInstallsWorld(t)
	w.outside.healths = map[string]inbox.Health{v3IID: {Runtime: v3auth.Runtime{IID: v3IID, State: v3auth.InstallRunning,
		Session: v3auth.RuntimeSession{At: v3Start, SDK: "go/1.0.0", Features: []string{"inbox.batch"}},
		Report:  v3auth.AddonReport{Status: v3auth.ReportDegraded, Code: "partner_down", Message: map[string]string{"ru": "Партнёр молчит"}, At: v3Start},
		Refusal: v3auth.HandshakeRefusal{Code: "grant_digest", At: v3Start}, Check: v3auth.CheckOutcome{Status: v3auth.CheckFail, At: v3Start,
			Problems: []v3auth.AddonProblem{{Field: "days", Code: "too_big", Message: map[string]string{"en": "Too many"}}}},
		Migration: v3auth.Migration{From: "1.3.0", To: "1.4.0", Failures: 3, Code: "addon_timeout"}},
		Lanes: []inbox.LaneHealth{{Lane: "control", Works: true}}, Degraded: []inbox.DegradedReason{inbox.DegradedReported}}}
	w.outside.last = map[string]v3host.Last{v3IID: {State: v3host.OutcomeFailed, Code: v3host.CodeNoHandshake, Error: "no\nword", ManifestSHA256: strings.Repeat("0", 64)}}
	got := w.card()
	if got.IID != v3IID || got.Ref != v3Ref || got.Name != (AddonWords{Ru: "Подписки", En: "Subs"}) || got.Version != "1.4.0" || got.Tier != "community" ||
		got.SourceKind != "registry" || got.PublisherFP != v3PublisherFP || got.State != "degraded" || !slices.Equal(got.Degraded, []string{"reported"}) ||
		got.Danger != "crit" || got.Holder || got.Payment || got.Update != nil || got.Description.En != "Keeps the subscriptions" || got.Homepage != "https://acme.example" {
		t.Errorf("card %+v", got)
	}
	g := got.Grant
	if g == nil || g.Rev != 1 || g.State != "active" || !g.RequiresReauth || g.Contacts != (AddonContactsView{WindowDays: 30, MaxDays: 60}) || g.Refused != "" || got.NextGrant != nil || got.Diff != nil {
		t.Fatalf("grant %+v, next %+v, diff %+v", g, got.NextGrant, got.Diff)
	}
	scopes := scopesByName(g)
	moderate, read, holder := scopes["users:moderate"], scopes["users:read"], scopes["bot:holder"]
	if len(scopes) != 5 || !moderate.Given || !moderate.Optional || moderate.Danger != "crit" || len(moderate.Limits) != 1 || moderate.Limits[0].Value != 10 ||
		*moderate.Limits[0].Max != 20 || moderate.Limits[0].Window != "1d" || !strings.Contains(moderate.Text.En, "10 actions") || moderate.Why.En != "Stop the abusers" || moderate.Title.Ru == "" {
		t.Errorf("users:moderate %+v", moderate)
	}
	if !read.Given || read.Optional || read.Objects != "all" || !slices.Contains(read.Selectors, "segment") || read.Segment != nil {
		t.Errorf("users:read %+v", read)
	}
	if holder.Given || holder.Refused != "scope_exclusive" || holder.Text.Ru == "" {
		t.Errorf("bot:holder %+v", holder)
	}
	if create := scopes["users:create"]; create.Given || len(create.Lists) != 1 || create.Lists[0].Name != "tariffs" || len(create.Lists[0].Chosen) != 0 {
		t.Errorf("users:create %+v", create)
	}
	health := got.Health
	if health == nil || health.SDK != "go/1.0.0" || health.SessionAt == nil || len(health.Lanes) != 1 || !health.Lanes[0].Works || health.Report.Message.Ru != "Партнёр молчит" ||
		health.Refusal.Text.Ru == "" || health.Check.Problems[0].Message.En != "Too many" || !health.Migration.Failed {
		t.Errorf("health %+v", health)
	}
	if o := got.Outcome; o == nil || o.State != "failed" || o.Text.Ru == "" || o.Error != "no word" || o.Version != "" {
		t.Errorf("outcome %+v", o)
	}
	for _, iid := range []string{"nobody", "0"} {
		expect(t, iid, w.admin(http.MethodGet, addonInstallsPath+"/"+iid, ""), http.StatusNotFound, "not_found")
	}
}

// An approved update that has not taken over stands on the card with what it changes (§4.8, §11.5), and
// in the list by its version.
func TestAddonInstallCardOfAnUpdate(t *testing.T) {
	w := newInstallsWorld(t)
	w.outside.last = map[string]v3host.Last{}
	next := installManifest("1.5.0", nil)
	if err := w.approveNext(next, "sha256:next", v3auth.GrantRecord{ContactsWindowDays: 60, Permissions: map[string]v3Permission{
		"users:read": {Objects: []v3Selector{"all"}}, "catalog:read": {}}}); err != nil {
		t.Fatal(err)
	}
	got := w.card()
	if got.Version != "1.4.0" || got.Update == nil || *got.Update != (AddonUpdateBrief{Version: "1.5.0", State: "active"}) || got.NextGrant == nil || got.NextGrant.Rev != 2 ||
		got.NextGrant.Version != "1.5.0" || got.Diff == nil {
		t.Fatalf("card %+v", got)
	}
	added, removed, widened := got.Diff.Added, got.Diff.Removed, got.Diff.Widened
	if len(added) != 1 || added[0].Scope != "catalog:read" || len(removed) != 1 || removed[0].Scope != "users:moderate" || len(widened) != 1 ||
		widened[0] != (AddonGrantChange{Axis: "contacts", Old: "30", New: "60"}) || len(got.Diff.Narrowed) != 0 {
		t.Errorf("diff %+v", got.Diff)
	}
	w.outside.last[v3IID] = v3host.Last{State: v3host.OutcomeRefused, Code: "addon_revoked", ManifestSHA256: w.sum(next)}
	if o := w.card().Outcome; o == nil || o.State != "refused" || o.Version != "1.5.0" || o.Text.En == "" {
		t.Errorf("outcome %+v", o)
	}
}

// sum is the hex sha256 of the manifest m.
func (w *v3World) sum(m map[string]any) string {
	w.t.Helper()
	var sum string
	if err := w.st.DB.QueryRowContext(context.Background(), `SELECT sha256 FROM addon_manifests WHERE version = $1`, m["version"]).Scan(&sum); err != nil {
		w.t.Fatal(err)
	}
	return sum
}

// The list has every installation in brief and asks their health once, whatever their number (§11.4,
// §12.4). A removed one is not in it.
func TestListAddonInstalls(t *testing.T) {
	w := newInstallsWorld(t)
	for _, iid := range []string{"more", "gone"} {
		w.exec(`INSERT INTO addon_installs (iid, ref, publisher_fp, tier, protocol, version, digest, manifest_sha256, source_kind, state, state_reason, created_at, updated_at)
			SELECT $1, 'acme/' || $1, publisher_fp, tier, 3, version, digest, manifest_sha256, source_kind, 'stopped', 'admin', 1, 1 FROM addon_installs WHERE iid = $2`, iid, v3IID)
		w.exec(`INSERT INTO addon_grants_v3 (iid, slot, rev, state, digest, manifest_sha256, consent_sha256, approved_at, permissions)
			SELECT $1, slot, rev, state, digest, manifest_sha256, consent_sha256, 1, '{"bot:holder": {"objects": [], "fields": []}}' FROM addon_grants_v3 WHERE iid = $2`, iid, v3IID)
	}
	expect(t, "remove one", w.admin(http.MethodPost, addonInstallsPath+"/gone/remove", ""), http.StatusOK, "")
	w.outside.healths = map[string]inbox.Health{v3IID: {Degraded: []inbox.DegradedReason{inbox.DegradedSession}}, "more": {Degraded: []inbox.DegradedReason{inbox.DegradedSession}}}
	w.outside.asked()
	got := w.admin(http.MethodGet, addonInstallsPath, "")
	expect(t, "the list", got, http.StatusOK, "")
	list := decoded[struct{ Installs []AddonInstallBrief }](t, got).Installs
	if len(list) != 2 || list[0].IID != v3IID || list[0].State != "degraded" || list[0].Name.En != "Subs" || list[0].Holder || list[1].IID != "more" ||
		list[1].State != "stopped" || list[1].StateReason != "admin" || !list[1].Holder {
		t.Errorf("list %+v", list)
	}
	if calls := w.outside.asked(); !slices.Equal(calls, []string{"health.List"}) {
		t.Errorf("asked %q", calls)
	}
}

// A support operator reads the installations by his level (Р35), and what he reads names no person:
// the mask over the answers to one the admin shows no subscribers leaves it whole.
func TestMaskLeavesInstallsWhole(t *testing.T) {
	w := newInstallsWorld(t)
	for _, path := range []string{addonInstallsPath, v3InstallPath} {
		got := w.admin(http.MethodGet, path, "")
		expect(t, path, got, http.StatusOK, "")
		var whole, masked any
		if err := json.Unmarshal([]byte(got.body), &whole); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(maskPeople([]byte(got.body)), &masked); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(whole, masked) {
			t.Errorf("%s: masked %v", path, masked)
		}
	}
}

// Less than the grant holds takes no password and holds from the addon's next request (§4.9, Р10); the
// addon is told of its new grant, and the journal of what changed.
func TestNarrowedGrantHoldsFromTheNextRequest(t *testing.T) {
	w := newInstallsWorld(t)
	expect(t, "before", w.addon(http.MethodGet, "/api/v1/users", ""), http.StatusOK, "")
	w.outside.asked()
	got := w.admin(http.MethodPatch, v3InstallPath+"/grant", `{"rev": 1, "take": ["users:read"], "scopes": {"users:moderate": {"limits": {"actions_per_day": 1}}}}`)
	expect(t, "narrow", got, http.StatusOK, "")
	view := decoded[AddonInstallView](t, got)
	if view.Grant.Rev != 2 || scopesByName(view.Grant)["users:read"].Given || scopesByName(view.Grant)["users:moderate"].Limits[0].Value != 1 {
		t.Errorf("answer %+v", view.Grant)
	}
	expect(t, "after", w.addon(http.MethodGet, "/api/v1/users", ""), http.StatusForbidden, "scope_denied")
	if calls := w.outside.asked(); !slices.Contains(calls, "addon.Wake") || slices.ContainsFunc(calls, func(c string) bool { return strings.HasPrefix(c, "host.") }) {
		t.Errorf("asked %q", calls)
	}
	if n := w.count(`SELECT count(*) FROM audit_log WHERE action = 'addon.grant_narrowed' AND admin_id IS NOT NULL
		AND details::jsonb->'changes' ? 'limit users:moderate actions_per_day 10 -> 1'`); n != 1 {
		t.Error("the journal does not tell what changed")
	}
	same := w.admin(http.MethodPatch, v3InstallPath+"/grant", `{"rev": 2}`)
	expect(t, "nothing", same, http.StatusOK, "")
	if w.count(`SELECT rev FROM addon_grants_v3`) != 2 || len(slices.DeleteFunc(w.outside.asked(), func(c string) bool { return c == "health.List" })) != 0 {
		t.Error("an edit of nothing was written")
	}
}

// More than the grant holds is held to the manifest and takes the level of what is given (§4.8, Р10): a
// crit one the password and the code.
func TestRaisedGrantTakesThePassword(t *testing.T) {
	w := newInstallsWorld(t)
	grant := func(body string) addonAnswer { return w.admin(http.MethodPatch, v3InstallPath+"/grant", body) }
	expect(t, "a low scope", grant(`{"rev": 1, "scopes": {"catalog:read": {}}}`), http.StatusOK, "")
	expect(t, "it works", w.addon(http.MethodGet, "/api/v1/tariffs", ""), http.StatusOK, "")
	raise := `"scopes": {"users:moderate": {"limits": {"actions_per_day": 20}}}`
	for name, body := range map[string]string{
		"no password":      `{"rev": 2, ` + raise + `}`,
		"a wrong password": `{"rev": 2, "password": "wrong", ` + raise + `}`,
		"no code":          fmt.Sprintf(`{"rev": 2, "password": %q, %s}`, ownerPassword, raise),
	} {
		got := grant(body)
		expect(t, name, got, http.StatusUnprocessableEntity, "validation")
	}
	if w.count(`SELECT rev FROM addon_grants_v3`) != 2 {
		t.Fatal("raised without the credentials")
	}
	expect(t, "with them", grant(w.credentials(`, "rev": 2, `+raise)), http.StatusOK, "")
	if n := w.count(`SELECT (permissions->'users:moderate'->'limits'->>'actions_per_day')::int FROM addon_grants_v3 WHERE rev = 3`); n != 20 {
		t.Errorf("actions_per_day %d", n)
	}
	// A list takes the tariffs of the panel alone.
	tariff := w.count(`SELECT id FROM tariffs ORDER BY id LIMIT 1`)
	create := func(id int64) string {
		return w.credentials(fmt.Sprintf(`, "rev": 3, "scopes": {"users:create": {"lists": {"tariffs": [%d]}}}`, id))
	}
	wantField(t, grant(create(9999)), "body.scopes.users:create", "choice_not_offered")
	expect(t, "a tariff of the panel", grant(create(tariff)), http.StatusOK, "")
	w.exec(`UPDATE tariffs SET archived = 1 WHERE id <> $1`, tariff)
	other := w.count(`SELECT id FROM tariffs WHERE archived = 1 LIMIT 1`)
	archived := w.credentials(fmt.Sprintf(`, "rev": 4, "scopes": {"users:create": {"lists": {"tariffs": [%d, %d]}}}`, tariff, other))
	wantField(t, grant(archived), "body.scopes.users:create", "choice_not_offered")
}

// wantField fails t unless got is 422 of code at the field.
func wantField(t *testing.T, got addonAnswer, field, code string) {
	t.Helper()
	if got.status != http.StatusUnprocessableEntity || !strings.Contains(got.body, field) || !strings.Contains(got.body, code) {
		t.Errorf("%d %s, want %s at %s", got.status, got.body, code, field)
	}
}

// What the admin may not change by the edit he sent, each with its code: a grant that is another by
// now, more than the manifest asks, a segment over everybody, the bot's holder, and an installation
// that is not there.
func TestGrantEditRefused(t *testing.T) {
	w := newInstallsWorld(t)
	grant := func(body string) addonAnswer { return w.admin(http.MethodPatch, v3InstallPath+"/grant", body) }
	expect(t, "another rev", grant(`{"rev": 2, "take": ["users:read"]}`), http.StatusConflict, "permissions_changed")
	expect(t, "no rev", grant(`{"take": ["users:read"]}`), http.StatusUnprocessableEntity, "validation failed")
	wantField(t, grant(`{"rev": 1, "scopes": {"users:moderate": {"limits": {"actions_per_day": 21}}}}`), "body.scopes.users:moderate", "choice_not_offered")
	wantField(t, grant(`{"rev": 1, "scopes": {"users:read": {"objects": "segment"}}}`), "body.scopes.users:read.segment", "segment_required")
	wantField(t, grant(`{"rev": 1, "scopes": {"users:read": {"objects": "segment", "segment": {"tariffs": []}}}}`), "body.scopes.users:read.segment", "segment_required")
	wantField(t, grant(`{"rev": 1, "take": ["users:delete"]}`), "body.take", "choice_not_offered")
	wantField(t, grant(`{"rev": 1, "contacts_window_days": 61}`), "body.contacts_window_days", "choice_not_offered")
	expect(t, "the bot's holder", grant(w.credentials(`, "rev": 1, "scopes": {"bot:holder": {}}`)), http.StatusConflict, "scope_exclusive")
	expect(t, "nobody", w.admin(http.MethodPatch, addonInstallsPath+"/nobody/grant", `{"rev": 1}`), http.StatusNotFound, "not_found")
	if w.count(`SELECT rev FROM addon_grants_v3`) != 1 {
		t.Error("a refused edit was written")
	}
}

// An approved update takes over with the permissions it was approved with (§11.5): more given to the
// build in force would be gone within the minute, so it is refused, by the look of the transaction as
// well. Less goes for both, unless the update holds the scope otherwise.
func TestGrantEditBesideAnUpdate(t *testing.T) {
	w := newInstallsWorld(t)
	grant := func(body string) addonAnswer { return w.admin(http.MethodPatch, v3InstallPath+"/grant", body) }
	h := &handlers{d: Deps{Store: w.st, AddonGrants: w.grants, Now: w.now, AddonsV3: true}}
	card, err := w.grants.Card(context.Background(), w.st.Q, v3IID)
	if err != nil {
		t.Fatal(err)
	}
	terms, err := currentTerms(card, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	edited, err := terms.Edit(v3auth.GrantEdit{Scopes: map[string]v3auth.ScopeEdit{"catalog:read": {}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.approveNext(installManifest("1.5.0", nil), "sha256:next", v3auth.GrantRecord{Permissions: map[string]v3Permission{
		"users:read": {Objects: []v3Selector{"all"}}, "users:moderate": {Objects: []v3Selector{"contacts"}, Limits: map[string]int64{"actions_per_day": 20}}}}); err != nil {
		t.Fatal(err)
	}
	if err := h.writeEdit(context.Background(), v3IID, edited); !errors.Is(err, errUpdateWaits) {
		t.Errorf("an update approved since the admin's look: %v", err)
	}
	expect(t, "more", grant(`{"rev": 1, "scopes": {"catalog:read": {}}}`), http.StatusConflict, "update_waiting")
	expect(t, "less of what the update holds otherwise", grant(`{"rev": 1, "scopes": {"users:moderate": {"limits": {"actions_per_day": 1}}}}`), http.StatusConflict, "update_waiting")
	expect(t, "less", grant(`{"rev": 1, "take": ["users:read"]}`), http.StatusOK, "")
	if n := w.count(`SELECT count(*) FROM addon_grants_v3 WHERE NOT permissions ? 'users:read'`); n != 2 {
		t.Errorf("%d slots without the scope", n)
	}
}

// A grant whose developer mode ended gets nothing more until a new approval (§2.8); less it may get.
func TestGrantEditOnceTheDevModeEnded(t *testing.T) {
	w := newInstallsWorld(t)
	w.exec(`UPDATE addon_grants_v3 SET dev_until = 1`)
	expect(t, "more", w.admin(http.MethodPatch, v3InstallPath+"/grant", `{"rev": 1, "scopes": {"catalog:read": {}}}`), http.StatusConflict, "dev_mode_off")
	w.devModeOn()
	expect(t, "more, in a mode anew", w.admin(http.MethodPatch, v3InstallPath+"/grant", `{"rev": 1, "scopes": {"catalog:read": {}}}`), http.StatusConflict, "grant_suspended")
	expect(t, "less", w.admin(http.MethodPatch, v3InstallPath+"/grant", `{"rev": 1, "take": ["users:moderate"]}`), http.StatusOK, "")
}

// Of an installation whose manifest this panel no longer takes the admin sees what it holds and may take
// it away; it has no more to give (§4.8).
func TestInstallOfAManifestThePanelRefuses(t *testing.T) {
	w := newV3World(t) // its manifest is no manifest of the contract
	w.exec(`UPDATE addon_grants_v3 SET permissions = '{"users:read": {"objects": ["all"], "fields": []}}'`)
	got := w.card()
	if got.Grant.Refused != "manifest_invalid" || got.Name != (AddonWords{}) || got.Danger != "crit" || !got.Grant.Scopes[0].Given || got.Grant.Scopes[0].Text.Ru == "" {
		t.Errorf("card %+v, grant %+v", got.AddonInstallBrief, got.Grant)
	}
	expect(t, "more", w.admin(http.MethodPatch, v3InstallPath+"/grant", `{"rev": 1, "scopes": {"catalog:read": {}}}`), http.StatusUnprocessableEntity, "manifest_invalid")
	expect(t, "less", w.admin(http.MethodPatch, v3InstallPath+"/grant", `{"rev": 1, "take": ["users:read"]}`), http.StatusOK, "")
}

// A suspension holds from the next request, well within a second (§4.9, И11): the token of the addon is
// unknown, its handshake is refused with the reason, and the host is asked to stop it. The admin is told
// what went silent with it.
func TestSuspendedAddonIsOutAtOnce(t *testing.T) {
	for body, reason := range map[string]string{`{}`: "admin", `{"reason": "emergency_stop"}`: "emergency_stop"} {
		w := newInstallsWorld(t)
		expect(t, "before", w.addon(http.MethodGet, "/api/v1/users", ""), http.StatusOK, "")
		w.outside.asked()
		started := time.Now()
		got := w.done("suspend", body)
		expect(t, "after", w.addon(http.MethodGet, "/api/v1/users", ""), http.StatusUnauthorized, "unauthorized")
		if took := time.Since(started); took > time.Second {
			t.Errorf("%s: it took %v", reason, took)
		}
		if got.State != "suspended" || got.StateReason != reason || len(got.Warnings) != 0 {
			t.Errorf("answer %+v", got)
		}
		if code := w.handshakeCode(1); code != "grant_suspended "+reason {
			t.Errorf("handshake %s", code)
		}
		if calls := w.outside.asked(); !slices.Equal(calls, []string{"inbox.Revoke " + v3IID, "host.Stop " + v3IID}) {
			t.Errorf("%s: asked %q", reason, calls)
		}
		// Again it changes nothing. The emergency stop asks the host once more: the admin presses it
		// because the addon still runs.
		w.done("suspend", body)
		if calls := w.outside.asked(); (reason == "emergency_stop") != slices.Contains(calls, "host.Stop "+v3IID) {
			t.Errorf("%s again: asked %q", reason, calls)
		}
		if n := w.count(`SELECT count(*) FROM audit_log WHERE action = 'addon.suspended'`); n != 1 {
			t.Errorf("%d lines", n)
		}
	}
	w := newInstallsWorld(t)
	expect(t, "for a reason of the scanner's", w.do("suspend", `{"reason": "revoked"}`), http.StatusUnprocessableEntity, "validation failed")
	expect(t, "nobody", w.admin(http.MethodPost, addonInstallsPath+"/nobody/suspend", "{}"), http.StatusNotFound, "not_found")
}

// The host that does not tell it stopped the container is a warning, not a refusal (step 6, section 7):
// the grant and the tokens are gone. So are the warnings that the bot is silent and a payment method away
// (§4.9).
func TestStoppedAddonWarns(t *testing.T) {
	w := newInstallsWorld(t)
	w.useManifest(installManifest("1.4.0", map[string]any{"ref": "getmikan/pay", "publisher": map[string]string{"ns": "getmikan", "key": "ed25519:MCowBQYDK2VwAyEAPUAXw+hDiVqStwqnTRt+vJyYLM8uxJaMwM1V8Sr0Zgw="},
		"runtime":     map[string]string{"type": "container", "image": "ghcr.io/getmikan/pay", "digest": "sha256:" + strings.Repeat("ab", 32)},
		"contributes": map[string]any{"payment": map[string]any{"currencies": []string{"RUB"}, "api_hosts": []string{"api.pay.dev"}, "checkout_hosts": []string{"pay.dev"}}}}))
	w.exec(`UPDATE addon_installs SET ref = 'getmikan/pay', tier = 'official', source_kind = 'catalog'`)
	w.exec(`UPDATE addon_grants_v3 SET permissions = '{"bot:holder": {"objects": [], "fields": []}}'`)
	if card := w.card(); !card.Holder || !card.Payment {
		t.Fatalf("card %+v", card.AddonInstallBrief)
	}
	w.outside.stopErr = errors.New("the host is away")
	got := w.done("suspend", `{"reason": "emergency_stop"}`)
	if got.State != "suspended" || !slices.Equal(got.Warnings, []string{"host_not_stopped", "bot_holder", "payment_adapter"}) {
		t.Errorf("answer %+v", got)
	}
	expect(t, "the addon", w.addon(http.MethodGet, "/api/v1/addon/kv", ""), http.StatusUnauthorized, "unauthorized")
}

// The admin resumes what he suspended (§4.9), with his password when the grant is crit (Р10), and the
// host is asked to run it. The addon is let in after its handshake.
func TestResumeAddon(t *testing.T) {
	w := newInstallsWorld(t)
	w.done("suspend", `{}`)
	expect(t, "no password", w.do("resume", `{}`), http.StatusUnprocessableEntity, "validation")
	if got := w.installState(); got != "suspended(admin)" {
		t.Fatalf("resumed without the password: %s", got)
	}
	w.outside.asked()
	if got := w.done("resume", w.credentials("")); got.State != "installing" || len(got.Warnings) != 0 {
		t.Errorf("answer %+v", got)
	}
	if calls := w.outside.asked(); !slices.Equal(calls, []string{"host.Apply " + v3IID + " 1.4.0"}) {
		t.Errorf("asked %q", calls)
	}
	w.run(2)
	w.token = w.session(v3Peer, v3Bootstrap(2))
	expect(t, "after the handshake", w.addon(http.MethodGet, "/api/v1/users", ""), http.StatusOK, "")
	expect(t, "what is not suspended", w.do("resume", w.credentials("")), http.StatusConflict, "addon_state")

	// Of a grant that is not crit no password is asked.
	w.exec(`UPDATE addon_grants_v3 SET permissions = '{"catalog:read": {"objects": [], "fields": []}}'`)
	w.done("suspend", `{}`)
	w.done("resume", `{}`)
	// One the admin stopped before stays stopped, and nobody is asked to run it.
	w.done("stop", "")
	w.done("suspend", `{}`)
	w.outside.asked()
	if got := w.done("resume", `{}`); got.State != "stopped" || got.StateReason != "admin" {
		t.Errorf("answer %+v", got)
	}
	if calls := w.outside.asked(); len(calls) != 0 {
		t.Errorf("asked %q", calls)
	}
}

// What only an update, a removal or a new approval brings back the admin does not resume, and is told
// which (§2.7, Р34), before his password is asked.
func TestResumeRefusedByTheVerdict(t *testing.T) {
	for reason, code := range map[string]string{"revoked": "addon_revoked", "outdated": "version_unsafe", "key_revoked": "publisher_revoked", "dev_mode": "grant_suspended"} {
		w := newInstallsWorld(t)
		w.exec(`UPDATE addon_grants_v3 SET state = 'suspended', suspend_reason = $1, suspended_at = 1`, reason)
		w.exec(`UPDATE addon_installs SET state = 'suspended', state_reason = $1`, reason)
		got := w.do("resume", `{}`)
		expect(t, reason, got, http.StatusConflict, code)
		if (got.value == "dev_mode") != (reason == "dev_mode") {
			t.Errorf("%s: value %q", reason, got.value)
		}
		if state := w.installState(); state != "suspended("+reason+")" {
			t.Errorf("%s: %s", reason, state)
		}
	}
}

// The password confirms the grants the admin saw: an update approved while he typed it is another one
// (§4.8).
func TestResumeOfAGrantThatChanged(t *testing.T) {
	a := v3auth.Install{Grant: &v3auth.GrantRecord{Rev: 1, ManifestSHA256: "a"}}
	b := v3auth.Install{Grant: &v3auth.GrantRecord{Rev: 1, ManifestSHA256: "a"}, Next: &v3auth.GrantRecord{Rev: 2, ManifestSHA256: "b"}}
	c := v3auth.Install{Grant: &v3auth.GrantRecord{Rev: 2, ManifestSHA256: "a"}}
	if !sameGrants(a, a) || !sameGrants(b, b) || sameGrants(a, b) || sameGrants(b, a) || sameGrants(a, c) || !sameGrants(v3auth.Install{}, v3auth.Install{}) {
		t.Error("the grants are compared by something else")
	}
}

// A start the host did not take is undone, and the admin is told why (§11.5): a host without addons v3,
// or a request that was not written. One whose build made its handshake meanwhile stands.
func TestStartTheHostDidNotTake(t *testing.T) {
	outdated := fmt.Errorf("the host: %w", v3auth.ErrHostOutdated)
	for name, c := range map[string]struct {
		stop, start, state string
		err                error
		status             int
		code               string
	}{
		"start, an old host":     {"stop", "start", "stopped(admin)", outdated, http.StatusConflict, "host_outdated"},
		"start, no request":      {"stop", "start", "stopped(admin)", errors.New("disk full"), http.StatusInternalServerError, "host_failed"},
		"resume, an old host":    {"suspend", "resume", "suspended(admin)", outdated, http.StatusConflict, "host_outdated"},
		"resume, no request yet": {"suspend", "resume", "suspended(admin)", context.DeadlineExceeded, http.StatusInternalServerError, "host_failed"},
	} {
		w := newInstallsWorld(t)
		w.exec(`UPDATE addon_grants_v3 SET permissions = '{"catalog:read": {"objects": [], "fields": []}}'`)
		w.done(c.stop, "{}")
		w.outside.applyErr = c.err
		w.outside.asked()
		got := w.do(c.start, "{}")
		expect(t, name, got, c.status, c.code)
		if c.code == "host_outdated" && got.value != "addons-v3" {
			t.Errorf("%s: value %q", name, got.value)
		}
		if state := w.installState(); state != c.state {
			t.Errorf("%s: %s", name, state)
		}
		if calls := w.outside.asked(); !slices.Equal(calls, []string{"host.Apply " + v3IID + " 1.4.0", "host.Retract " + v3IID}) {
			t.Errorf("%s: asked %q", name, calls)
		}
		if n := w.count(`SELECT count(*) FROM audit_log WHERE action IN ('addon.start_undone', 'addon.resume_undone')`); n != 1 {
			t.Errorf("%s: %d lines of the undoing", name, n)
		}
		// The host that takes it later runs it.
		w.outside.applyErr = nil
		if again := w.done(c.start, "{}"); again.State != "installing" {
			t.Errorf("%s again: %+v", name, again)
		}
		w.outside.applyErr, w.outside.onApply = c.err, func() {
			w.run(3)
			w.token = w.session(v3Peer, v3Bootstrap(3))
		}
		w.done(c.stop, "{}")
		if through := w.done(c.start, "{}"); through.State != "running" {
			t.Errorf("%s, with a handshake meanwhile: %+v", name, through)
		}
		expect(t, name+", its token", w.addon(http.MethodGet, "/api/v1/tariffs", ""), http.StatusOK, "")
	}
}

// Stopped, an addon is out from its next request and its grant stays: a start takes no new consent
// (§11.4, В14). It is given its time to finish before that.
func TestStopAndStartAddon(t *testing.T) {
	w := newInstallsWorld(t)
	w.outside.controlErr = inbox.ErrUnavailable
	w.outside.asked()
	if got := w.done("stop", ""); got.State != "stopped" || got.StateReason != "admin" {
		t.Errorf("answer %+v", got)
	}
	if calls := w.outside.asked(); !slices.Equal(calls, []string{"addon.Stop " + v3IID + " admin", "inbox.Revoke " + v3IID, "host.Stop " + v3IID}) {
		t.Errorf("asked %q", calls)
	}
	expect(t, "after the stop", w.addon(http.MethodGet, "/api/v1/users", ""), http.StatusUnauthorized, "unauthorized")
	if code := w.handshakeCode(1); code != "bootstrap_invalid" {
		t.Errorf("handshake %s", code)
	}
	twice := w.do("stop", "")
	expect(t, "stopped twice", twice, http.StatusConflict, "addon_state")
	if twice.value != "stopped" {
		t.Errorf("value %q", twice.value)
	}
	if got := w.done("start", ""); got.State != "installing" {
		t.Errorf("answer %+v", got)
	}
	w.run(2)
	w.token = w.session(v3Peer, v3Bootstrap(2))
	expect(t, "after the start", w.addon(http.MethodGet, "/api/v1/users", ""), http.StatusOK, "")
	expect(t, "started twice", w.do("start", ""), http.StatusConflict, "addon_state")
	w.exec(`UPDATE addon_installs SET state = 'crashloop', state_reason = 'restarts'`)
	if got := w.done("start", ""); got.State != "installing" {
		t.Errorf("from crashloop %+v", got)
	}
	w.exec(`UPDATE addon_installs SET state = 'stopped', state_reason = 'admin'`)
	w.exec(`UPDATE addon_grants_v3 SET state = 'suspended', suspend_reason = 'revoked', suspended_at = 1`)
	expect(t, "a revoked one", w.do("start", ""), http.StatusConflict, "addon_revoked")
}

// A stop the admin asked for goes on when his connection is gone (§4.9): the addon was told to exit, and
// an emergency stop is not to be lost with a page he closed.
func TestStopOutlivesTheRequest(t *testing.T) {
	w := newInstallsWorld(t)
	h := &handlers{d: Deps{Store: w.st, AddonGrants: w.grants, AddonInstalls: w.outside.installs(), Now: w.now, Log: slog.New(slog.DiscardHandler)}}
	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), keySession, db.Session{AdminID: w.count(`SELECT id FROM admins`)}))
	defer cancel()
	w.outside.onStop = cancel
	if got, err := h.stopAddonInstall(ctx, &addonInstallInput{IID: v3IID}); err != nil || got.Body.State != "stopped" || w.installState() != "stopped(admin)" {
		t.Errorf("a stop: %+v, %v", got, err)
	}
	suspend := &addonSuspendInput{IID: v3IID}
	suspend.Body.Reason = "emergency_stop"
	if got, err := h.suspendAddonInstall(ctx, suspend); err != nil || w.count(`SELECT count(*) FROM addon_grants_v3 WHERE suspend_reason = 'emergency_stop'`) != 1 {
		t.Errorf("an emergency stop: %+v, %v", got, err)
	}
}

// Removed, an installation is gone from the admin's API with all it could do; its row waits 30 days for
// the same pair (§9.4).
func TestRemoveAddon(t *testing.T) {
	w := newInstallsWorld(t)
	w.outside.asked()
	if got := w.done("remove", ""); got.State != "removed" || got.StateReason != "" || len(got.Warnings) != 0 {
		t.Errorf("answer %+v", got)
	}
	if calls := w.outside.asked(); !slices.Equal(calls, []string{"addon.Stop " + v3IID + " remove", "inbox.Revoke " + v3IID, "host.Stop " + v3IID}) {
		t.Errorf("asked %q", calls)
	}
	expect(t, "its token", w.addon(http.MethodGet, "/api/v1/users", ""), http.StatusUnauthorized, "unauthorized")
	expect(t, "its card", w.admin(http.MethodGet, v3InstallPath, ""), http.StatusNotFound, "not_found")
	for _, action := range []string{"suspend", "resume", "stop", "start", "remove"} {
		expect(t, action, w.do(action, "{}"), http.StatusNotFound, "not_found")
	}
	if n := w.count(`SELECT count(*) FROM addon_installs WHERE state = 'removed'`); n != 1 || w.count(`SELECT count(*) FROM addon_grants_v3`) != 0 {
		t.Errorf("%d removed rows", n)
	}
}

// A panel that runs no addons of v3, or has no host to run them by, starts none; what is there it may
// stop and remove (Р24).
func TestInstallsWithoutAddonsV3(t *testing.T) {
	w := newInstallsWorld(t)
	asAdmin := context.WithValue(context.Background(), keySession, db.Session{AdminID: w.count(`SELECT id FROM admins`)})
	h := &handlers{d: Deps{Store: w.st, AddonGrants: w.grants, Now: w.now, Log: slog.New(slog.DiscardHandler)}}
	for want, enabled := range map[string]bool{"addons_v3_off": false, "host_outdated": true} {
		h.d.AddonsV3 = enabled
		for name, start := range map[string]func() error{
			"start":  func() error { _, err := h.startAddonInstall(asAdmin, &addonInstallInput{IID: v3IID}); return err },
			"resume": func() error { _, err := h.resumeAddonInstall(asAdmin, &addonResumeInput{IID: v3IID}); return err },
		} {
			var refused huma.StatusError
			if err := start(); !errors.As(err, &refused) || refused.GetStatus() != http.StatusConflict || refused.Error() != want {
				t.Errorf("%s: %v, want %s", name, err, want)
			}
		}
	}
	h.d.AddonsV3 = false
	raise := &addonGrantEditInput{IID: v3IID}
	raise.Body.Rev, raise.Body.Scopes = 1, map[string]AddonScopeEdit{"catalog:read": {}}
	var refused huma.StatusError
	if _, err := h.updateAddonGrant(asAdmin, raise); !errors.As(err, &refused) || refused.Error() != "addons_v3_off" {
		t.Errorf("a raise: %v", err)
	}
	if got, err := h.getAddonInstall(asAdmin, &addonInstallInput{IID: v3IID}); err != nil || got.Body.Health != nil || got.Body.Outcome != nil || got.Body.State != "running" {
		t.Errorf("the card: %+v, %v", got, err)
	}
	if got, err := h.stopAddonInstall(asAdmin, &addonInstallInput{IID: v3IID}); err != nil || got.Body.State != "stopped" {
		t.Errorf("a stop: %+v, %v", got, err)
	}
	if got, err := h.removeAddonInstall(asAdmin, &addonInstallInput{IID: v3IID}); err != nil || got.Body.State != "removed" {
		t.Errorf("a removal: %+v, %v", got, err)
	}
}

// An update of the very image that runs is approved in the epoch the host reports (§11.5): until it has,
// the approval is 409 host_unknown, to be tried again in a few seconds, and then it goes through. Every
// handler of an approval answers so.
func TestApprovalBeforeTheHostReports(t *testing.T) {
	w := newInstallsWorld(t)
	w.host.Stop(v3IID) // the panel has just started
	grant := v3auth.GrantRecord{Permissions: map[string]v3Permission{"users:read": {Objects: []v3Selector{"all"}}}}
	err := answerRefusal(w.approveNext(installManifest("1.5.0", nil), v3Digest, grant))
	var refused huma.StatusError
	var headers huma.HeadersError
	if !errors.As(err, &refused) || refused.GetStatus() != http.StatusConflict || refused.Error() != "host_unknown" || !errors.As(err, &headers) ||
		headers.GetHeaders().Get("Retry-After") != "3" {
		t.Fatalf("%v, want 409 host_unknown with Retry-After", err)
	}
	if w.count(`SELECT count(*) FROM addon_grants_v3`) != 1 {
		t.Fatal("the refused approval was written")
	}
	w.run(1)
	if err := answerRefusal(w.approveNext(installManifest("1.5.0", nil), v3Digest, grant)); err != nil {
		t.Fatalf("once the host reported: %v", err)
	}
	if card := w.card(); card.Update == nil || card.Update.Version != "1.5.0" {
		t.Errorf("update %+v", card.Update)
	}
}

// The refusals of an approval the trust scanner's verdict holds back have the codes of an install
// (Р34, §2.7).
func TestApprovalRefusedByTheVerdict(t *testing.T) {
	for reason, code := range map[v3auth.SuspendReason]string{v3auth.SuspendRevoked: "addon_revoked", v3auth.SuspendOutdated: "version_unsafe",
		v3auth.SuspendKeyRevoked: "publisher_revoked", v3auth.SuspendAdmin: "grant_suspended", v3auth.SuspendEmergencyStop: "grant_suspended", v3auth.SuspendDevMode: "grant_suspended"} {
		var refused huma.StatusError
		if err := answerRefusal(&v3auth.SuspendedError{Reason: reason}); !errors.As(err, &refused) || refused.GetStatus() != http.StatusConflict || refused.Error() != code {
			t.Errorf("%s: %v, want 409 %s", reason, err, code)
		}
	}
	if err := errors.New("not a refusal"); answerRefusal(err) != err || answerRefusal(nil) != nil {
		t.Error("an error that is no refusal changed")
	}
}
