package api

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/uiserve"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/auth"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/support"
	addonspec "mikan/spec/addons"
)

const (
	v3PagesPath = "/api/v1/addon-installs/" + v3IID + "/pages"
	v3CallPath  = v3PagesPath + "/settings/rpc"
	v3LeftPath  = v3PagesPath + "/settings/left"
)

// pageOrigins are the domains of the pages as a test sets them.
type pageOrigins struct{ addons, panel string }

func (o *pageOrigins) AddonsDomain() string { return o.addons }
func (o *pageOrigins) PanelDomain() string  { return o.panel }

var _ uiserve.Origins = (*pageOrigins)(nil)

// addonPages are the pages as app.addonsV3 wires them, at the domains the test sets.
func (w *v3World) addonPages(secrets uiserve.Secrets, log *slog.Logger) *AddonPages {
	w.origins = &pageOrigins{}
	installs, bundles := v3store.NewInstalls(w.st.Q, w.host), v3store.NewUIBundles(w.st, w.uiDir, w.now)
	return &AddonPages{Installs: installs, Handles: v3store.NewHandles(w.st.Q),
		Frames: uiserve.New(uiserve.Deps{Installs: installs, Bundles: bundles, Secrets: secrets, Origins: w.origins, Log: log, Now: w.now})}
}

// newPagesWorld is newV3World whose addon, the admin's own process local/tool, has the pages
// settings, in the menu, and help, and links to acme.dev. The bundle of the pages is not uploaded
// yet: uploadPages does.
func newPagesWorld(t *testing.T) *v3World {
	t.Helper()
	w := newV3World(t)
	w.localManifest(pagesManifest(nil))
	w.manifestBundle(bundleSum(pagesArchive(t)))
	return w
}

// pagesArchive is the bundle of the addon of newPagesWorld.
func pagesArchive(t *testing.T) []byte { return uiTar(t, uiPage) }

// pagesManifest is the manifest of the addon of newPagesWorld with the members of contributes changed:
// nil takes a member away.
func pagesManifest(contributes map[string]any) map[string]any {
	with := map[string]any{
		"ui": map[string]any{"bundle": "sha256:" + strings.Repeat("a", 64), "pages": []map[string]any{
			{"id": "settings", "title": map[string]string{"ru": "Настройки", "en": "Settings\u202e"}, "nav": true},
			{"id": "help", "title": map[string]string{"en": "Help"}}}},
		"bot": map[string]any{"links": []string{"acme.dev"}},
	}
	maps.Copy(with, contributes)
	maps.DeleteFunc(with, func(_ string, v any) bool { return v == nil })
	return map[string]any{
		"manifest": 3, "ref": "local/tool", "version": "1.4.0", "name": map[string]string{"en": "Tool"}, "description": map[string]string{"en": "Tool"},
		"engines": map[string]string{"addon-api": ">=3.0 <4"}, "runtime": map[string]string{"type": "external"},
		"permissions": []map[string]any{{"scope": "users:read"}}, "contributes": with,
	}
}

// uploadPages puts the bundle of the pages, as the addon does at its handshake.
func (w *v3World) uploadPages() {
	w.t.Helper()
	expect(w.t, "the upload", w.upload(bytes.NewReader(pagesArchive(w.t))), http.StatusNoContent, "")
}

// pages is what the admin reads of the addon's pages with the admin panel open at host.
func (w *v3World) pages(host string) AddonPagesView {
	w.t.Helper()
	at := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		r.Host = host
		w.via(v3Peer, false).ServeHTTP(rw, r)
	})
	got := call(at, http.MethodGet, v3PagesPath, "", "Cookie", auth.CookieName+"="+w.cookie)
	expect(w.t, "the pages", got, http.StatusOK, "")
	return decoded[AddonPagesView](w.t, got)
}

// caller calls the panel as someone: the admin, or a support operator.
type caller func(method, path, body string) addonAnswer

// asAdmin is the admin's own session.
func (w *v3World) asAdmin(method, path, body string) addonAnswer { return w.admin(method, path, body) }

// The admin reads the pages of the manifest, their words fit to be shown, and the address of their
// frame once the panel has the files (§8.6): on the panel's own address until the addons have a
// domain, which the answer recommends then, and on their domain for an admin panel open at the
// panel's domain.
func TestAdminReadsTheAddonsPages(t *testing.T) {
	w := newPagesWorld(t)
	want := AddonPagesView{Name: AddonWords{En: "Tool"}, RecommendDomain: true, Links: []string{"acme.dev"}, Role: "owner",
		Pages: []AddonPageEntry{{ID: "settings", Title: AddonWords{Ru: "Настройки", En: "Settings"}, Nav: true}, {ID: "help", Title: AddonWords{En: "Help"}}}}
	same := func(what string, got AddonPagesView) {
		t.Helper()
		got.FrameURL, got.Ready = "", false
		if !slices.Equal(got.Pages, want.Pages) || !slices.Equal(got.Links, want.Links) || got.Name != want.Name || got.Role != want.Role ||
			got.RecommendDomain != want.RecommendDomain {
			t.Errorf("%s: %+v, want %+v", what, got, want)
		}
	}
	const host = "panel.example.com:2053"
	before := w.pages(host)
	same("before the upload", before)
	if before.Ready || before.FrameURL != "" {
		t.Errorf("before the upload: %+v", before)
	}
	w.uploadPages()
	file := "/" + v3IID + "/" + strings.TrimPrefix(bundleSum(pagesArchive(t)), "sha256:") + "/index.html"
	fallback := func(what string, got AddonPagesView) {
		t.Helper()
		if !got.Ready || !strings.HasPrefix(got.FrameURL, "/_a/") || !strings.HasSuffix(got.FrameURL, file) {
			t.Errorf("%s: %+v", what, got)
		}
	}
	after := w.pages(host)
	same("after the upload", after)
	fallback("without a domain", after)

	w.origins.addons, w.origins.panel = "addons.example.com", "panel.example.com"
	want.RecommendDomain = false
	named := w.pages(host)
	same("with a domain", named)
	if !named.Ready || named.FrameURL != "https://addons.example.com:2053/ui"+file {
		t.Errorf("with a domain: %+v", named)
	}
	fallback("at the address of the panel", w.pages("203.0.113.7:2053"))
}

// The manifest of the pages is parsed once for a build, as a page may call without end: what is in the
// database under the same sha256 is not looked at again, and another build's is.
func TestManifestOfThePagesIsParsedOnce(t *testing.T) {
	w := newPagesWorld(t)
	const host = "panel.example.com"
	w.pages(host)
	w.exec(`ALTER TABLE addon_manifests DROP CONSTRAINT addon_manifests_sha256`)
	w.exec(`UPDATE addon_manifests SET body = '{}'`)
	w.pages(host)
	w.localManifest(pagesManifest(map[string]any{"bot": map[string]any{"links": []string{"shop.dev"}}}))
	if got := w.pages(host).Links; !slices.Equal(got, []string{"shop.dev"}) {
		t.Errorf("another build links to %q", got)
	}
}

// A build that does not act by its grant has pages nobody can open: the frame would meet an unknown
// path (uiserve), so the answer says so and gives no address.
func TestPagesOfAnAddonThatDoesNotRun(t *testing.T) {
	for name, stop := range map[string]func(w *v3World){
		"suspended": func(w *v3World) {
			w.exec(`UPDATE addon_grants_v3 SET state = 'suspended', suspend_reason = 'admin', suspended_at = 1`)
		},
		"stopped by the admin": func(w *v3World) { w.exec(`UPDATE addon_installs SET state = 'stopped'`) },
		"not run by the host":  func(w *v3World) { w.host.Stop(v3IID) },
		"the files are gone":   func(w *v3World) { w.exec(`DELETE FROM addon_ui_bundles`) },
	} {
		w := newPagesWorld(t)
		w.uploadPages()
		stop(w)
		if got := w.pages("panel"); got.Ready || got.FrameURL != "" || len(got.Pages) != 2 {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

// What has no pages answers so to every operation of a page: no such installation, one of protocol
// v2, a removed one, a build whose manifest contributes no pages, and a page the addon has not.
func TestAddonWithoutPages(t *testing.T) {
	refused := func(w *v3World, what string, calls map[string]string) {
		t.Helper()
		for path, body := range calls {
			method := http.MethodPost
			if body == "" {
				method = http.MethodGet
			}
			expect(w.t, what+": "+path, w.admin(method, path, body), http.StatusNotFound, "addon_no_pages")
		}
		if n := w.count(`SELECT count(*) FROM audit_log WHERE action LIKE 'addon.page%'`); n != 0 {
			t.Errorf("%s: %d lines in the journal", what, n)
		}
	}
	of := func(iid string) map[string]string {
		base := "/api/v1/addon-installs/" + iid + "/pages"
		return map[string]string{base: "", base + "/settings/rpc": `{"method": "x", "lang": "ru"}`, base + "/settings/left": "{}"}
	}
	w := newPagesWorld(t)
	refused(w, "no installation", of("nobody"))
	refused(w, "no such page", map[string]string{v3PagesPath + "/other/rpc": `{"method": "x", "lang": "ru"}`, v3PagesPath + "/other/left": "{}"})
	w.exec(`INSERT INTO addon_installs (iid, ref, tier, protocol, version, digest, source_kind, state, created_at, updated_at)
		VALUES ('older', 'acme/older', 'community', 2, '1.0.0', '', 'registry', 'running', 1, 1)`)
	refused(w, "protocol v2", of("older"))
	w.exec(`DELETE FROM addon_grants_v3`)
	w.exec(`UPDATE addon_installs SET state = 'removed', removed_at = 1 WHERE iid = $1`, v3IID)
	refused(w, "removed", of(v3IID))

	bare := newV3World(t)
	bare.localManifest(pagesManifest(map[string]any{"ui": nil}))
	refused(bare, "no contributes.ui", of(v3IID))
	slots := newV3World(t)
	slots.localManifest(pagesManifest(map[string]any{"ui": map[string]any{"bundle": "sha256:" + strings.Repeat("a", 64)}}))
	slots.manifestBundle("sha256:" + strings.Repeat("a", 64))
	refused(slots, "a bundle without pages", of(v3IID))
	idle := newV3World(t)
	idle.localManifest(pagesManifest(nil))
	refused(idle, "pages the grant does not have", of(v3IID))

	h := &handlers{d: Deps{Store: w.st, Now: w.now}} // a panel that runs no addons of v3
	if _, err := h.getAddonPages(context.Background(), &addonPagesInput{IID: v3IID}); err == nil || err.Error() != "addon_no_pages" {
		t.Errorf("a panel without addons v3: %v", err)
	}
}

// The operations of a page are the admin panel's: an addon opens none, its own neither, nor does who
// has no session, and a call without the panel's token is another site's. What a key and an operator
// get at the gate is in the snapshot of TestAccessDecisionsSnapshot.
func TestPagesAreForTheAdminPanelAlone(t *testing.T) {
	w := newPagesWorld(t)
	const body = `{"method": "x", "lang": "ru"}`
	for _, op := range []struct{ method, path, body string }{{http.MethodGet, v3PagesPath, ""}, {http.MethodPost, v3CallPath, body}, {http.MethodPost, v3LeftPath, "{}"}} {
		expect(t, "the addon: "+op.path, w.addon(op.method, op.path, op.body), http.StatusForbidden, "scope_never")
		expect(t, "nobody: "+op.path, call(w.via(v3Peer, false), op.method, op.path, op.body), http.StatusUnauthorized, "unauthorized")
	}
	expect(t, "no CSRF token", w.admin(http.MethodPost, v3CallPath, body, "X-CSRF-Token", ""), http.StatusForbidden, "csrf")
}

// The frame of a page that left it goes into the journal with the page and who had it open.
func TestAPageThatLeftIsInTheJournal(t *testing.T) {
	w := newPagesWorld(t)
	expect(t, "left", w.admin(http.MethodPost, v3LeftPath, "{}"), http.StatusNoContent, "")
	operator := w.operator(support.CreateInput{Level: support.LevelView})
	expect(t, "left an operator's", operator(http.MethodPost, v3LeftPath, "{}"), http.StatusNoContent, "")
	if n := w.count(`SELECT count(*) FROM audit_log WHERE action = 'addon.page_left' AND target_type = 'addon' AND target_id = $1
		AND details::jsonb->>'page' = 'settings' AND (admin_id IS NOT NULL) = (details::jsonb->>'actor' IS NULL)`, v3IID); n != 2 {
		t.Errorf("%d lines, want the admin's and the operator's", n)
	}
}

// operator opens a support access of in and calls the panel by it.
func (w *v3World) operator(in support.CreateInput) caller {
	w.t.Helper()
	if err := w.st.DB.QueryRow(`SELECT id FROM admins`).Scan(&in.AdminID); err != nil {
		w.t.Fatal(err)
	}
	in.Hours = 2
	created, err := w.support.Create(context.Background(), in)
	if err != nil {
		w.t.Fatal(err)
	}
	return func(method, path, body string) addonAnswer {
		return call(w.via(v3Peer, false), method, path, body, "Authorization", "Bearer "+created.Token)
	}
}

// An addon answers its page by its own grant, so an operator opens only what is no wider than his own
// level (§8.6): nothing that changes anything at the level view, and neither people nor credentials
// but in the extended mode with the subscribers shown. What the panel gives him itself in the extended
// mode alone, the page of every subscriber and the routing, waits for it here too, and what the panel
// does not know is closed.
func TestSupportOpensPages(t *testing.T) {
	grant := func(scopes ...string) addonauth.Grant {
		g := addonauth.Grant{}
		for _, s := range scopes {
			name, class, _ := strings.Cut(s, "+")
			p := addonauth.Permission{Objects: []addonauth.Selector{addonauth.SelectorAll}}
			if class != "" {
				p.Fields = []addonauth.FieldClass{addonauth.FieldClass(class)}
			}
			g[name] = p
		}
		return g
	}
	view, change, terminal := db.SupportGrant{Level: support.LevelView}, db.SupportGrant{Level: support.LevelChange}, db.SupportGrant{Level: support.LevelTerminal}
	shown, extended, both := change, change, change
	shown.ShowPeople, extended.Extended, both.ShowPeople, both.Extended = true, true, true, true
	viewShown := view
	viewShown.ShowPeople = true
	h := &handlers{api: registeredAPI(t)}
	for name, c := range map[string]struct {
		grant addonauth.Grant
		open  []db.SupportGrant // to these, closed to the rest
	}{
		"nothing":                       {grant(), []db.SupportGrant{view, viewShown, change, terminal, shown, extended, both}},
		"reads without people":          {grant("users:read", "service:read", "catalog:read", "events.users:read"), []db.SupportGrant{view, viewShown, change, terminal, shown, extended, both}},
		"a change":                      {grant("users:read", "users:write"), []db.SupportGrant{change, terminal, shown, extended, both}},
		"annotations of its own":        {grant("users:annotate"), []db.SupportGrant{change, terminal, shown, extended, both}},
		"an alert":                      {grant("alerts:send"), []db.SupportGrant{change, terminal, shown, extended, both}},
		"the page of every subscriber":  {grant("pages:write"), []db.SupportGrant{extended, both}},
		"the routing":                   {grant("nodes:read", "traffic-control:write"), []db.SupportGrant{extended, both}},
		"people":                        {grant("catalog:read", "users:read+pii"), []db.SupportGrant{both}},
		"people in the events":          {grant("events.payments:read+pii"), []db.SupportGrant{both}},
		"the messages of the bot":       {grant("bot:holder"), []db.SupportGrant{both}},
		"the subscriptions' links":      {grant("users.link:read"), []db.SupportGrant{both}},
		"a scope the contract has not":  {grant("users:peek"), nil},
		"the wide one after a narrow":   {grant("accounts:read", "traffic.detail:read"), []db.SupportGrant{both}},
		"a change and people, together": {grant("users:write", "devices:read+pii"), []db.SupportGrant{both}},
	} {
		for _, g := range []db.SupportGrant{view, viewShown, change, terminal, shown, extended, both} {
			want := slices.ContainsFunc(c.open, func(o db.SupportGrant) bool {
				return o.Level == g.Level && o.Extended == g.Extended && o.ShowPeople == g.ShowPeople
			})
			if got := h.supportOpensPages(g, c.grant); got != want {
				t.Errorf("%s: level %s, extended %t, people %t: open %t, want %t", name, g.Level, g.Extended, g.ShowPeople, got, want)
			}
		}
	}
}

// Which scopes wait for the extended mode the gates of the operations say; the authors read them in
// runtime.mdx and in the description of get-addon-pages, which a new one goes into.
func TestExtendedScopesAreTheOnesTold(t *testing.T) {
	got := slices.Sorted(maps.Keys((&handlers{api: registeredAPI(t)}).extendedScopes()))
	if told := []string{"pages:write", "traffic-control:write"}; !slices.Equal(got, told) {
		t.Errorf("the extended mode alone opens the operations of %v, the authors are told of %v", got, told)
	}
}

// The gate of the pages holds over HTTP in each of their operations, whatever gate of the middleware
// the operation passes: the code is support_denied, and the addon and the journal hear nothing.
func TestOperatorOnThePagesOfAnAddon(t *testing.T) {
	w := newPagesWorld(t)
	w.uploadPages()
	const body = `{"method": "x", "lang": "ru"}`
	check := func(what string, as caller, open bool) {
		t.Helper()
		const lines = `SELECT count(*) FROM audit_log WHERE action LIKE 'addon.%'`
		before := w.count(lines)
		if open {
			got := as(http.MethodGet, v3PagesPath, "")
			expect(t, what, got, http.StatusOK, "")
			if view := decoded[AddonPagesView](t, got); view.Role != "support" || !view.Ready || view.FrameURL == "" {
				t.Errorf("%s: %+v", what, view)
			}
			return
		}
		expect(t, what, as(http.MethodGet, v3PagesPath, ""), http.StatusForbidden, "support_denied")
		expect(t, what+", a call", as(http.MethodPost, v3CallPath, body), http.StatusForbidden, "support_denied")
		expect(t, what+", left", as(http.MethodPost, v3LeftPath, "{}"), http.StatusForbidden, "support_denied")
		if n := w.count(lines); n != before {
			t.Errorf("%s: %d lines of refused calls", what, n-before)
		}
	}
	read := v3store.StoredPermission{Objects: []addonauth.Selector{addonauth.SelectorAll}}
	people := read
	people.Fields = []addonauth.FieldClass{addonauth.ClassPII}
	w.grant(map[string]v3store.StoredPermission{"users:read": read}, nil)
	check("view, reads", w.operator(support.CreateInput{Level: support.LevelView}), true)
	w.grant(map[string]v3store.StoredPermission{"users:read": read, "users:write": read}, nil)
	check("view, a change", w.operator(support.CreateInput{Level: support.LevelView}), false)
	check("change, a change", w.operator(support.CreateInput{Level: support.LevelChange}), true)
	w.grant(map[string]v3store.StoredPermission{"users:read": people}, nil)
	check("change, people", w.operator(support.CreateInput{Level: support.LevelChange, ShowPeople: true}), false)
	check("change, people, not shown to him", w.operator(support.CreateInput{Level: support.LevelChange, Extended: true}), false)
	check("change, people, extended and shown", w.operator(support.CreateInput{Level: support.LevelChange, Extended: true, ShowPeople: true}), true)
}

// A page of an addon that goes to a service with a secret of the admin's does there what he can,
// whatever the grant says: an operator opens it at the level of changes in the extended mode alone.
func TestOperatorOnAnAddonWithTheAdminsSecret(t *testing.T) {
	title := map[string]string{"en": "Key"}
	view, change := support.CreateInput{Level: support.LevelView}, support.CreateInput{Level: support.LevelChange}
	extended := support.CreateInput{Level: support.LevelChange, Extended: true}
	for name, c := range map[string]struct {
		secret map[string]any
		closed bool
	}{
		"sent to a host":     {map[string]any{"title": title, "hosts": []string{"api.hoster.dev"}, "inject": map[string]string{"header": "Authorization"}}, true},
		"given to the addon": {map[string]any{"title": title, "delivery": "value"}, true},
		"kept by the panel":  {map[string]any{"title": title}, false},
	} {
		w := newPagesWorld(t)
		m := pagesManifest(nil)
		m["version"] = "1.4.1"
		m["egress"] = []map[string]string{{"host": "api.hoster.dev"}}
		m["secrets"] = map[string]any{"key": c.secret}
		w.localManifest(m)
		w.grant(map[string]v3store.StoredPermission{}, nil)
		for _, in := range []support.CreateInput{view, change} {
			if got := w.operator(in)(http.MethodGet, v3PagesPath, ""); (got.status == http.StatusForbidden) != c.closed || !c.closed && got.status != http.StatusOK {
				t.Errorf("%s, level %s: %d %s", name, in.Level, got.status, got.body)
			}
			if menu := w.menu(w.operator(in)); (len(menu) == 0) != c.closed {
				t.Errorf("%s, level %s: %+v in the menu", name, in.Level, menu)
			}
		}
		if menu := w.menu(w.operator(extended)); len(menu) != 1 {
			t.Errorf("%s, extended: %+v in the menu", name, menu)
		}
		expect(t, name+", extended", w.operator(extended)(http.MethodGet, v3PagesPath, ""), http.StatusOK, "")
	}
}

// The id of a page in a path is the manifest's slug.
func TestPageIDsAreTheManifests(t *testing.T) {
	c, err := addonspec.Load()
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Defs map[string]struct{ Pattern string } `json:"$defs"`
	}
	if err := json.Unmarshal(c.ManifestSchema, &schema); err != nil {
		t.Fatal(err)
	}
	page, _ := reflect.TypeFor[AddonPageInput]().FieldByName("Page")
	if got := page.Tag.Get("pattern"); got == "" || got != schema.Defs["slug"].Pattern {
		t.Errorf("the pattern of a page is %s, the manifest's slug %s", got, schema.Defs["slug"].Pattern)
	}
}
