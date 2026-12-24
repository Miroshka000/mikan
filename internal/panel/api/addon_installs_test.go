package api

import (
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3host"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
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

// addManifest stores m as v3Publisher signed it, unsigned one of the admin's own (local/), and gives its
// hex sha256.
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
		SELECT encode(sha256($1), 'hex'), $1, CASE WHEN signed THEN decode(repeat('00', 64), 'hex') END, $2, $3, CASE WHEN signed THEN $4 ELSE '' END, 1
		FROM (SELECT $2::text NOT LIKE 'local/%' AS signed) RETURNING sha256`, body, m["ref"], m["version"], v3PublisherFP).Scan(&sum); err != nil {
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
		"consent": func(ctx context.Context) error {
			_, err := h.previewAddonConsent(ctx, &addonConsentPreviewInput{})
			return err
		},
		"install": func(ctx context.Context) error {
			_, err := h.installAddonVersion(ctx, &addonApproveInput{})
			return err
		},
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
		path := v3InstallPath + "/" + name
		if name == "consent" || name == "install" {
			path = marketPath(v3trusttest.Notes, name)
		}
		expect(t, name+" by the addon", w.addon(method, path, "{}"), http.StatusForbidden, "scope_never")
	}
	for _, path := range []string{addonInstallsPath, v3InstallPath, "/api/v1/addon-catalog", marketPath(v3trusttest.Notes, "consent")} {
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

// The host forgets how a start went with the next want.json, so the card tells of a failure by what
// the panel wrote down, while it explains why the addon is stopped or is not updated (§11.5).
func TestAddonInstallCardOfAFailureTheHostForgot(t *testing.T) {
	w := newInstallsWorld(t)
	w.outside.last = map[string]v3host.Last{}
	var approved int64
	if err := w.st.DB.QueryRowContext(context.Background(), `SELECT approved_at FROM addon_grants_v3`).Scan(&approved); err != nil {
		t.Fatal(err)
	}
	after, before := time.Unix(approved+1, 0), time.Unix(approved-1, 0)
	for name, c := range map[string]struct {
		state, reason, version string
		at                     time.Time
		want                   string
	}{
		"the build in force did not start":        {"stopped", "start_failed", "1.4.0", before, "failed"},
		"the host refused the build in force":     {"stopped", "host_refused", "1.4.0", before, "refused"},
		"an update it went back from":             {"running", "", "1.5.0", after, "failed"},
		"an update before the one that runs":      {"running", "", "1.3.0", before, ""},
		"the build that runs, started since":      {"running", "", "1.4.0", after, ""},
		"a stop of the admin's after the failure": {"stopped", "admin", "1.4.0", after, ""},
	} {
		w.exec(`UPDATE addon_installs SET state = $1, state_reason = $2`, c.state, c.reason)
		w.outside.healths = map[string]inbox.Health{v3IID: {Runtime: v3auth.Runtime{IID: v3IID,
			Failure: v3auth.StartFailure{Version: c.version, Code: v3host.CodeNoHandshake, Error: "no\nword", At: c.at}}}}
		switch o := w.card().Outcome; {
		case c.want == "" && o != nil:
			t.Errorf("%s: outcome %+v", name, o)
		case c.want != "" && (o == nil || o.State != c.want || o.Version != c.version || o.Text.En == "" || o.Error != "no word"):
			t.Errorf("%s: outcome %+v, want %s", name, o, c.want)
		}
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

// What makes an installation degraded is told by inbox's codes: huma reads them from the tag, which
// takes no constant, and the admin has words for those of the tag. The last is no word of inbox's: an addon
// that did not go over to v3 is no installation yet.
func TestDegradedReasonsAreToldToTheAdmin(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "../addons/inbox/health.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var codes []string
	ast.Inspect(file, func(n ast.Node) bool {
		if v, ok := n.(*ast.ValueSpec); ok {
			if typ, ok := v.Type.(*ast.Ident); ok && typ.Name == "DegradedReason" {
				code, err := strconv.Unquote(v.Values[0].(*ast.BasicLit).Value)
				if err != nil {
					t.Fatal(err)
				}
				codes = append(codes, code)
			}
		}
		return true
	})
	told, _ := reflect.TypeFor[AddonInstallBrief]().FieldByName("Degraded")
	if len(codes) == 0 || !slices.Equal(strings.Split(told.Tag.Get("enum"), ","), append(codes, degradedAdoption)) {
		t.Errorf("degraded is %s, inbox has %v and the move %s", told.Tag.Get("enum"), codes, degradedAdoption)
	}
}
