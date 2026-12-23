package api

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"mikan/internal/panel/support"
)

// menu is what as has in the menu of the admin panel.
func (w *v3World) menu(as caller) []AddonMenuPage {
	w.t.Helper()
	got := as(http.MethodGet, addonMenuPath, "")
	expect(w.t, "the menu", got, http.StatusOK, "")
	return decoded[[]AddonMenuPage](w.t, got)
}

// The menu has the pages a manifest puts there with nav, in its order, with words fit to be shown
// among the panel's own; an addon whose files the panel has not got yet is there too.
func TestMenuHasThePagesOfNav(t *testing.T) {
	w := newPagesWorld(t)
	want := []AddonMenuPage{{IID: v3IID, Page: "settings", Name: AddonWords{En: "Tool"}, Title: AddonWords{Ru: "Настройки", En: "Settings"}}}
	if got := w.menu(w.asAdmin); !slices.Equal(got, want) {
		t.Errorf("the menu: %+v, want %+v", got, want)
	}
	pages := []map[string]any{
		{"id": "z", "title": map[string]string{"en": "Z"}, "nav": true}, {"id": "a", "title": map[string]string{"en": "A"}, "nav": true}, {"id": "b", "title": map[string]string{"en": "B"}, "nav": false},
	}
	two := newV3World(t)
	two.localManifest(pagesManifest(map[string]any{"ui": map[string]any{"bundle": bundleSum(pagesArchive(t)), "pages": pages}}))
	two.manifestBundle(bundleSum(pagesArchive(t)))
	if got := two.menu(two.asAdmin); len(got) != 2 || got[0].Page != "z" || got[1].Page != "a" {
		t.Errorf("two pages: %+v", got)
	}
}

// What cannot open a page is not in the menu: an addon that is suspended, stopped, removed, past its
// developer mode, or of a manifest this panel does not take, and one without pages. An empty menu is
// a list all the same.
func TestMenuHasNoPageThatCannotOpen(t *testing.T) {
	for name, stop := range map[string]func(w *v3World){
		"suspended": func(w *v3World) {
			w.exec(`UPDATE addon_grants_v3 SET state = 'suspended', suspend_reason = 'admin', suspended_at = 1`)
		},
		"stopped":             func(w *v3World) { w.exec(`UPDATE addon_installs SET state = 'stopped'`) },
		"crashed":             func(w *v3World) { w.exec(`UPDATE addon_installs SET state = 'crashloop'`) },
		"removed":             func(w *v3World) { w.exec(`UPDATE addon_installs SET state = 'removed', removed_at = 1`) },
		"past the mode":       func(w *v3World) { w.exec(`UPDATE addon_grants_v3 SET dev_until = $1`, w.clock.Load()) },
		"an update not taken": func(w *v3World) { w.exec(`UPDATE addon_grants_v3 SET slot = 'next'`) },
		"no pages granted":    func(w *v3World) { w.exec(`UPDATE addon_grants_v3 SET ui_bundle = ''`) },
		"no page in the menu": func(w *v3World) {
			w.localManifest(pagesManifest(map[string]any{"ui": map[string]any{"bundle": bundleSum(pagesArchive(w.t)), "pages": []map[string]any{{"id": "a", "title": map[string]string{"en": "A"}}}}}))
			w.manifestBundle(bundleSum(pagesArchive(w.t)))
		},
		"a manifest refused": func(w *v3World) {
			w.localManifest(map[string]any{"manifest": 3, "ref": "local/tool", "version": "1.4.0"})
			w.manifestBundle(bundleSum(pagesArchive(w.t)))
		},
	} {
		w := newPagesWorld(t)
		stop(w)
		got := w.asAdmin(http.MethodGet, addonMenuPath, "")
		expect(t, name, got, http.StatusOK, "")
		if menu := decoded[json.RawMessage](t, got); string(menu) != "[]" {
			t.Errorf("%s: %s", name, menu)
		}
	}
	w := newPagesWorld(t)
	w.exec(`UPDATE addon_grants_v3 SET dev_until = $1`, w.clock.Load()+3600)
	if got := w.menu(w.asAdmin); len(got) != 1 {
		t.Errorf("in the developer mode: %+v", got)
	}
}

// An operator has in his menu the pages he may open and no other: the names of the rest tell him what
// the admin runs.
func TestMenuOfAnOperator(t *testing.T) {
	w := newPagesWorld(t)
	reads := w.operator(support.CreateInput{Level: support.LevelView})
	if got := w.menu(reads); len(got) != 1 {
		t.Errorf("a grant that only reads: %+v", got)
	}
	w.exec(`UPDATE addon_grants_v3 SET permissions = '{"users:write": {"objects": ["all"]}}'`)
	if got := w.menu(reads); len(got) != 0 {
		t.Errorf("a grant that changes, for the level view: %+v", got)
	}
	if got := w.menu(w.operator(support.CreateInput{Level: support.LevelChange})); len(got) != 1 {
		t.Errorf("a grant that changes, for the level change: %+v", got)
	}
}

// The menu is the admin panel's own: an addon does not learn from it what else runs here.
func TestMenuIsForTheAdminPanelAlone(t *testing.T) {
	w := newPagesWorld(t)
	expect(t, "the addon", w.addon(http.MethodGet, addonMenuPath, ""), http.StatusForbidden, "scope_never")
	expect(t, "nobody", call(w.via(v3Peer, false), http.MethodGet, addonMenuPath, ""), http.StatusUnauthorized, "unauthorized")
	h := &handlers{d: Deps{Store: w.st, Now: w.now}} // a panel that runs no addons of v3
	if out, err := h.listAddonMenu(context.Background(), nil); err != nil || len(out.Body) != 0 {
		t.Errorf("a panel without addons v3: %+v, %v", out, err)
	}
}
