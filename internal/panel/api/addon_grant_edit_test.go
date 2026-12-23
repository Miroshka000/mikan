package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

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

// An approved update the trust scanner revoked takes over no more: only a new approval, which writes its
// slot whole, brings the next one (§2.7). It holds nothing back of the build that runs, while one the
// admin suspended himself he may resume.
func TestGrantEditBesideAnUpdateThatIsOver(t *testing.T) {
	w := newInstallsWorld(t)
	grant := func(body string) addonAnswer { return w.admin(http.MethodPatch, v3InstallPath+"/grant", body) }
	next := installManifest("1.5.0", nil)
	if err := w.approveNext(next, "sha256:next", v3auth.GrantRecord{Permissions: map[string]v3Permission{
		"users:moderate": {Objects: []v3Selector{"contacts"}, Limits: map[string]int64{"actions_per_day": 20}}}}); err != nil {
		t.Fatal(err)
	}
	more, less := `{"rev": 1, "scopes": {"catalog:read": {}}}`, `{"rev": %d, "scopes": {"users:moderate": {"limits": {"actions_per_day": 1}}}}`
	w.exec(`UPDATE addon_grants_v3 SET state = 'suspended', suspend_reason = 'admin', suspended_at = 1 WHERE slot = 'next'`)
	expect(t, "more beside a suspended one", grant(more), http.StatusConflict, "update_waiting")
	expect(t, "less beside a suspended one", grant(fmt.Sprintf(less, 1)), http.StatusConflict, "update_waiting")

	if err := w.st.Tx(context.Background(), func(q *db.Queries) error {
		_, err := w.grants.SuspendBuilds(context.Background(), q, v3IID, v3auth.Verdict{Reason: v3auth.SuspendRevoked, Manifests: []string{w.sum(next)}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	expect(t, "more", grant(more), http.StatusOK, "")
	got := grant(fmt.Sprintf(less, w.count(`SELECT rev FROM addon_grants_v3 WHERE slot = 'current'`)))
	expect(t, "less of what it holds otherwise", got, http.StatusOK, "")
	if n := w.count(`SELECT (permissions->'users:moderate'->'limits'->>'actions_per_day')::int FROM addon_grants_v3 WHERE slot = 'current'`); n != 1 {
		t.Errorf("actions_per_day %d", n)
	}
	if w.installState() != "running()" {
		t.Errorf("the installation is %s", w.installState())
	}
}

// The host runs a build with the bot's token or without it, so it hears at once that the admin took
// bot:holder away (host.yaml, want_v3): no other edit is its business. The grant is narrowed whatever
// becomes of that word.
func TestHostHearsThatTheHolderIsNone(t *testing.T) {
	w := newInstallsWorld(t)
	w.exec(`UPDATE addon_grants_v3 SET permissions = '{"bot:holder": {"objects": [], "fields": []}, "users:read": {"objects": ["all"], "fields": []}}'`)
	w.outside.retractErr = errors.New("the disk is full")
	for rev, c := range []struct {
		take string
		told bool
	}{{"users:read", false}, {"bot:holder", true}} {
		w.outside.asked()
		expect(t, c.take, w.admin(http.MethodPatch, v3InstallPath+"/grant", fmt.Sprintf(`{"rev": %d, "take": [%q]}`, rev+1, c.take)), http.StatusOK, "")
		if calls := w.outside.asked(); slices.Contains(calls, "host.Retract "+v3IID) != c.told {
			t.Errorf("%s: asked %q", c.take, calls)
		}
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
