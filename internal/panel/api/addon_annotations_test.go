package api

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
)

func annotationsOf(id int64) string { return fmt.Sprintf("/api/v1/users/%d/annotations", id) }

// readAnnotations is what the addon reads of id.
func (w *v3World) readAnnotations(id int64) map[string]string {
	w.t.Helper()
	got := w.addon(http.MethodGet, annotationsOf(id), "")
	var out struct {
		Annotations map[string]string `json:"annotations"`
	}
	if err := json.Unmarshal([]byte(got.body), &out); err != nil || got.status != http.StatusOK || out.Annotations == nil {
		w.t.Fatalf("the annotations of %d: %d %s", id, got.status, got.body)
	}
	return out.Annotations
}

func (w *v3World) grantAnnotate(selector addonauth.Selector) {
	w.grant(map[string]v3store.StoredPermission{"users:annotate": {Objects: []addonauth.Selector{selector}, Limits: map[string]int64{"changes_per_day": 1000}}}, nil)
}

// An addon reads and replaces its own set alone: another's of the same publisher and the same key it
// neither sees nor changes.
func TestAddonAnnotationsAreItsOwn(t *testing.T) {
	w := newOpenWorld(t)
	w.grantAnnotate(addonauth.SelectorAll)
	id := w.ids["tagged"]
	w.exec(`INSERT INTO addon_annotations (iid, user_id, key, value, updated_at) VALUES ('inst2', $1, 'tier', 'theirs', 1), ('inst2', $1, 'ref', 'x', 1)`, id)
	if got := w.readAnnotations(id); len(got) != 0 {
		t.Errorf("before it put any: %v", got)
	}
	for _, c := range []struct {
		body string
		want map[string]string
	}{
		{`{"annotations": {"tier": "gold", "ref_code": "a7f3"}}`, map[string]string{"tier": "gold", "ref_code": "a7f3"}},
		{`{"annotations": {"tier": "silver"}}`, map[string]string{"tier": "silver"}},
		{`{"annotations": {}}`, map[string]string{}},
	} {
		expect(t, c.body, w.addon(http.MethodPut, annotationsOf(id), c.body), http.StatusNoContent, "")
		if got := w.readAnnotations(id); !maps.Equal(got, c.want) {
			t.Errorf("%s: read back %v", c.body, got)
		}
	}
	if n := w.count(`SELECT count(*) FROM addon_annotations WHERE iid = 'inst2' AND user_id = $1 AND value IN ('theirs', 'x')`, id); n != 2 {
		t.Errorf("%d of the other addon's 2 are left", n)
	}
	if n := w.count(`SELECT count(*) FROM audit_log WHERE addon_iid = $1`, v3IID); n != 3 {
		t.Errorf("%d lines of the journal for 3 changes", n)
	}
	expect(t, "the admin", w.admin(http.MethodPut, annotationsOf(id), `{"annotations": {}}`), http.StatusUnauthorized, "wrong_listener")
}

// A set past the limits is refused whole and leaves what there was.
func TestAddonAnnotationsAreBounded(t *testing.T) {
	w := newV3World(t)
	w.grantAnnotate(addonauth.SelectorAll)
	id := w.addUser("anna")
	expect(t, "a set", w.addon(http.MethodPut, annotationsOf(id), `{"annotations": {"tier": "gold"}}`), http.StatusNoContent, "")
	many := map[string]string{}
	for i := range 21 {
		many[fmt.Sprintf("k%d", i)] = "v"
	}
	for name, set := range map[string]any{
		"21 keys": many, "257 bytes": map[string]string{"k": strings.Repeat("a", 257)}, "another's name": map[string]string{"x.other.tier": "v"},
		"a NUL": map[string]string{"k": "a\x00"}, "a number": map[string]int{"k": 1}, "null": nil,
	} {
		body, err := json.Marshal(map[string]any{"annotations": set})
		if err != nil {
			t.Fatal(err)
		}
		if got := w.addon(http.MethodPut, annotationsOf(id), string(body)); got.status != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s", name, got.status, got.body)
		}
	}
	expect(t, "no set", w.addon(http.MethodPut, annotationsOf(id), `{}`), http.StatusUnprocessableEntity, "validation failed")
	if got := w.readAnnotations(id); !maps.Equal(got, map[string]string{"tier": "gold"}) {
		t.Errorf("after the refusals: %v", got)
	}
}

// A subscription out of the selector and one that is not there answer alike, under all too; the rows of
// a deleted one go with it.
func TestAddonAnnotationsOfOpenSubscriptions(t *testing.T) {
	w := newOpenWorld(t)
	const set = `{"annotations": {"tier": "gold"}}`
	w.grantAnnotate(addonauth.SelectorOwn)
	expect(t, "its own", w.addon(http.MethodPut, annotationsOf(w.ids["own"]), set), http.StatusNoContent, "")
	for _, selector := range []addonauth.Selector{addonauth.SelectorOwn, addonauth.SelectorAll} {
		w.grantAnnotate(selector)
		id := int64(matrixMissing)
		if selector == addonauth.SelectorOwn {
			id = w.ids["tagged"]
		}
		expect(t, string(selector)+": read", w.addon(http.MethodGet, annotationsOf(id), ""), http.StatusNotFound, "object_denied")
		expect(t, string(selector)+": put", w.addon(http.MethodPut, annotationsOf(id), set), http.StatusNotFound, "object_denied")
	}
	w.grant(map[string]v3store.StoredPermission{"users:read": {Objects: []addonauth.Selector{addonauth.SelectorAll}}}, map[string]v3auth.Segment{})
	expect(t, "without the scope", w.addon(http.MethodGet, annotationsOf(w.ids["own"]), ""), http.StatusForbidden, "scope_denied")
	w.exec(`DELETE FROM users WHERE id = $1`, w.ids["own"])
	if n := w.count(`SELECT count(*) FROM addon_annotations WHERE user_id = $1`, w.ids["own"]); n != 0 {
		t.Errorf("%d annotations outlive the subscription", n)
	}
}
