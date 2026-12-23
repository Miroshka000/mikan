package api

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/activity"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
)

type storedGrant = map[string]v3store.StoredPermission

// over is a permission over what selector opens, with limits by name.
func over(selector addonauth.Selector, limits map[string]int64, fields ...addonauth.FieldClass) v3store.StoredPermission {
	return v3store.StoredPermission{Objects: []addonauth.Selector{selector}, Limits: limits, Fields: fields}
}

var (
	fiveChanges = map[string]int64{"changes_per_day": 5}
	fiveActions = map[string]int64{"actions_per_day": 5}
)

// newFieldsWorld is openWorld with a field of the users of each class, one of the nodes, and the
// values own and plain have.
func newFieldsWorld(t *testing.T) *openWorld {
	t.Helper()
	w := newOpenWorld(t)
	w.exec(`INSERT INTO custom_fields (scope, key, label, kind, class, created_at) VALUES ('user', 'city', 'City', 'text', 'public', 1),
		('user', 'phone', 'Phone', 'text', 'pii', 1), ('user', 'debt', 'Debt', 'text', 'admin', 1), ('node', 'hoster', 'Hoster', 'text', 'public', 1)`)
	w.exec(`INSERT INTO user_field_values (user_id, field_id, value) SELECT u.id, f.id, f.key || ' of ' || u.name
		FROM users u CROSS JOIN custom_fields f WHERE u.name IN ('own', 'plain') AND f.scope = 'user'`)
	return w
}

func (w *openWorld) value(name, key string) string {
	w.t.Helper()
	var v string
	err := w.st.DB.QueryRow(`SELECT COALESCE((SELECT v.value FROM user_field_values v JOIN custom_fields f ON f.id = v.field_id WHERE v.user_id = $1 AND f.key = $2), '')`,
		w.ids[name], key).Scan(&v)
	if err != nil {
		w.t.Fatal(err)
	}
	return v
}

func (w *openWorld) spent() int64 {
	return w.count(`SELECT COALESCE(sum(used), 0) FROM addon_budget_use`)
}

// Every field of the body takes the permission of its own scope, over this very subscription; one that
// is missing leaves the whole call undone and unpaid (§4.3).
func TestAddonBodyFieldsTakeTheirScopes(t *testing.T) {
	w := newFieldsWorld(t)
	all, own := addonauth.SelectorAll, addonauth.SelectorOwn
	const write, moderate, fields, org = "users:write", "users:moderate", scopeFieldsWrite, "org:write"
	group := v3store.StoredPermission{Limits: fiveChanges}
	for _, c := range []struct {
		name, user, body string
		grant            storedGrant
		status           int
		detail, value    string
	}{
		{"disabled without users:moderate", "own", `{"name":"x","disabled":true}`, storedGrant{write: over(all, fiveChanges)}, 403, "scope_denied", moderate},
		{"disabled in another case", "own", `{"name":"x","Disabled":true}`, storedGrant{write: over(all, fiveChanges)}, 403, "scope_denied", moderate},
		{"group_id without org:write", "own", `{"name":"x","group_id":0}`, storedGrant{write: over(all, fiveChanges)}, 403, "scope_denied", org},
		{"custom_fields without users.fields:write", "own", `{"name":"x","custom_fields":{"city":"Riga"}}`, storedGrant{write: over(all, fiveChanges)}, 403, "scope_denied", fields},
		{"name without users:write", "own", `{"name":"x","custom_fields":{"city":"Riga"}}`, storedGrant{fields: over(all, fiveChanges)}, 403, "scope_denied", write},
		{"an empty body without users:write", "own", `{}`, storedGrant{fields: over(all, fiveChanges)}, 403, "scope_denied", write},
		{"disabled out of its selector", "plain", `{"name":"x","disabled":true}`, storedGrant{write: over(all, fiveChanges), moderate: over(own, fiveActions)}, 404, "object_denied", ""},
		{"custom_fields out of its selector", "plain", `{"custom_fields":{"city":"Riga"}}`, storedGrant{fields: over(own, fiveChanges)}, 404, "object_denied", ""},
		{"disabled with no budget given", "own", `{"name":"x","disabled":true}`, storedGrant{write: over(all, fiveChanges), moderate: over(own, nil)}, 403, "budget_exhausted", "actions_per_day"},
		{"a field no scope opens", "own", `{"name":"x","disabled":true,"note":"n"}`, storedGrant{write: over(all, fiveChanges), moderate: over(all, fiveActions)}, 403, "scope_never", ""},
	} {
		w.grant(c.grant, nil)
		got := w.addon(http.MethodPatch, fmt.Sprintf("/api/v1/users/%d", w.ids[c.user]), c.body)
		expect(t, c.name, got, c.status, c.detail)
		if c.value != "" && got.value != c.value {
			t.Errorf("%s: names %q, want %q", c.name, got.value, c.value)
		}
	}
	if n := w.count(`SELECT count(*) FROM users WHERE name = 'x' OR (id = $1 AND status = 'disabled')`, w.ids["own"]); n != 0 || w.value("own", "city") != "city of own" {
		t.Errorf("a refused call changed %d subscriptions, the city is %q", n, w.value("own", "city"))
	}
	if n := w.spent(); n != 0 {
		t.Errorf("the refused calls spent %d", n)
	}

	path := fmt.Sprintf("/api/v1/users/%d", w.ids["own"])
	w.grant(storedGrant{fields: over(own, fiveChanges)}, nil)
	expect(t, "the own fields alone", w.addon(http.MethodPatch, path, `{"custom_fields":{"city":"Riga"}}`), http.StatusOK, "")
	if got := w.value("own", "city"); got != "Riga" {
		t.Errorf("the city is %q", got)
	}

	// Each scope of the call spends a unit of its own budget, once.
	w.grant(storedGrant{write: over(own, fiveChanges), moderate: over(own, fiveActions), fields: over(own, fiveChanges), org: group}, nil)
	expect(t, "every field", w.addon(http.MethodPatch, path, fmt.Sprintf(`{"name":"y","disabled":true,"group_id":%d,"custom_fields":{"city":"Oslo"}}`, w.group)), http.StatusOK, "")
	if n := w.count(`SELECT count(*) FROM users u JOIN user_group_members m ON m.user_id = u.id WHERE u.id = $1 AND u.name = 'y' AND u.status = 'disabled' AND m.group_id = $2`, w.ids["own"], w.group); n != 1 || w.value("own", "city") != "Oslo" {
		t.Error("a field of the body is not written")
	}
	for _, scope := range []string{write, moderate, org} {
		if n := w.count(`SELECT COALESCE(sum(used), 0) FROM addon_budget_use WHERE scope = $1`, scope); n != 1 {
			t.Errorf("%s spent %d, want 1", scope, n)
		}
	}

	// org:write has no selectors: it moves any subscription, and shows none.
	w.grant(storedGrant{org: group}, nil)
	for range 2 { // the second is the answer kept for the key
		got := w.addon(http.MethodPatch, fmt.Sprintf("/api/v1/users/%d", w.ids["plain"]), `{"group_id":0}`, idempotencyHeader, "move")
		expect(t, "the group alone", got, http.StatusNoContent, "")
		if got.body != "" {
			t.Errorf("the group alone shows %s", got.body)
		}
	}
}

// A subscription is made with values of the own fields when users.fields:write reaches what the addon
// makes, which is its own.
func TestAddonCreatesWithOwnFields(t *testing.T) {
	w := newFieldsWorld(t)
	body := fmt.Sprintf(`{"name":"made","tariff_id":%d,"custom_fields":{"city":"Riga"}}`, w.tariff)
	create := func(name string, fields *v3store.StoredPermission, status int, detail string) {
		grant := createUsers(w.tariff)
		segments := map[string]v3auth.Segment{}
		if fields != nil {
			grant[scopeFieldsWrite] = *fields
			segments[scopeFieldsWrite] = v3auth.Segment{Tariffs: []int64{w.tariff}}
		}
		w.grant(grant, segments)
		expect(t, name, w.addon(http.MethodPost, "/api/v1/users", body), status, detail)
	}
	segment, own := over(addonauth.SelectorSegment, fiveChanges), over(addonauth.SelectorOwn, fiveChanges)
	create("without the scope", nil, http.StatusForbidden, "scope_denied")
	create("not over its own", &segment, http.StatusNotFound, "object_denied")
	if n := w.count(`SELECT count(*) FROM users WHERE name = 'made'`); n != 0 || w.spent() != 0 {
		t.Errorf("the refused calls made %d subscriptions and spent %d", n, w.spent())
	}
	create("over its own", &own, http.StatusCreated, "")
	w.ids["made"] = w.count(`SELECT id FROM users WHERE name = 'made'`)
	if got := w.value("made", "city"); got != "Riga" {
		t.Errorf("the city of the made one is %q", got)
	}
}

// The values an addon reads are those of the fields and of the subscriptions its users.fields:read
// opens, whatever users:read does; no field of class admin is among them or in the list of fields.
func TestAddonReadsOwnFieldsByTheirScope(t *testing.T) {
	w := newFieldsWorld(t)
	reads := over(addonauth.SelectorAll, nil)
	city := func(name string) map[string]string { return map[string]string{"city": "city of " + name} }
	both := func(name string) map[string]string {
		return map[string]string{"city": "city of " + name, "phone": "phone of " + name}
	}
	for _, c := range []struct {
		name       string
		grant      storedGrant
		own, plain map[string]string
	}{
		{"without the scope", storedGrant{scopeUsersRead: over(addonauth.SelectorAll, nil, addonauth.ClassPII)}, nil, nil},
		{"public", storedGrant{scopeUsersRead: reads, scopeFieldsRead: over(addonauth.SelectorAll, nil)}, city("own"), city("plain")},
		{"pii", storedGrant{scopeUsersRead: reads, scopeFieldsRead: over(addonauth.SelectorAll, nil, addonauth.ClassPII)}, both("own"), both("plain")},
		{"its own alone", storedGrant{scopeUsersRead: reads, scopeFieldsRead: over(addonauth.SelectorOwn, nil)}, city("own"), nil},
	} {
		w.grant(c.grant, nil)
		type view struct {
			ID     int64             `json:"id"`
			Fields map[string]string `json:"custom_fields"`
		}
		check := func(where string, v view) {
			want := map[int64]map[string]string{w.ids["own"]: c.own, w.ids["plain"]: c.plain}[v.ID]
			if !maps.Equal(v.Fields, want) {
				t.Errorf("%s, %s: %d has %v, want %v", c.name, where, v.ID, v.Fields, want)
			}
		}
		for _, name := range []string{"own", "plain"} {
			check("the card", decoded[view](t, w.addon(http.MethodGet, fmt.Sprintf("/api/v1/users/%d", w.ids[name]), "")))
		}
		list := decoded[struct{ Items []view }](t, w.addon(http.MethodGet, "/api/v1/users?limit=100", ""))
		if len(list.Items) != len(w.ids) {
			t.Fatalf("%s: the list has %d", c.name, len(list.Items))
		}
		for _, v := range list.Items {
			check("the list", v)
		}
	}
	// The personal ones are counted as read under the scope that opened them (§6.9).
	w.gate.Activity = activity.NewRecorder(w.st.Q, slog.New(slog.DiscardHandler), w.now)
	w.grant(storedGrant{scopeUsersRead: reads, scopeFieldsRead: over(addonauth.SelectorOwn, nil, addonauth.ClassPII)}, nil)
	expect(t, "the list", w.addon(http.MethodGet, "/api/v1/users?limit=100", ""), http.StatusOK, "")
	if got := w.counted(); got != "read users.fields:read own 1 1" {
		t.Errorf("counted: %q", got)
	}
	list := w.addon(http.MethodGet, "/api/v1/custom-fields", "")
	if !strings.Contains(list.body, `"class":"pii"`) || !strings.Contains(list.body, `"city"`) || strings.Contains(list.body, "debt") || strings.Contains(list.body, "hoster") {
		t.Errorf("the fields for an addon: %s", list.body)
	}

	// A change shows no values, though the grant reads them.
	w.grant(storedGrant{"users:write": over(addonauth.SelectorAll, fiveChanges), scopeUsersRead: reads, scopeFieldsRead: over(addonauth.SelectorAll, nil)}, nil)
	if got := w.addon(http.MethodPatch, fmt.Sprintf("/api/v1/users/%d", w.ids["own"]), `{"tags":["a"]}`); !strings.Contains(got.body, `"custom_fields":{}`) {
		t.Errorf("the answer of a change: %d %s", got.status, got.body)
	}
}

// A field of class admin and one of the nodes are to an addon as a key that names none.
func TestAddonWritesOwnFieldsByTheirClass(t *testing.T) {
	w := newFieldsWorld(t)
	path := fmt.Sprintf("/api/v1/users/%d", w.ids["own"])
	write := func(key string) addonAnswer {
		return w.addon(http.MethodPatch, path, fmt.Sprintf(`{"custom_fields":{"city":"Riga",%q:"1"}}`, key))
	}
	w.grant(storedGrant{scopeFieldsWrite: over(addonauth.SelectorAll, fiveChanges)}, nil)
	none := write("nothing")
	expect(t, "no such field", none, http.StatusUnprocessableEntity, "validation")
	for _, key := range []string{"debt", "hoster"} {
		if got := write(key); got.status != none.status || strings.ReplaceAll(got.body, key, "nothing") != none.body {
			t.Errorf("%s: %d %s, no such field: %d %s", key, got.status, got.body, none.status, none.body)
		}
	}
	got := write("phone")
	expect(t, "pii without pii", got, http.StatusForbidden, "scope_denied")
	if got.value != scopeFieldsWrite || w.value("own", "city") != "city of own" {
		t.Errorf("pii without pii: value %q, the city is %q", got.value, w.value("own", "city"))
	}
	w.grant(storedGrant{scopeFieldsWrite: over(addonauth.SelectorAll, fiveChanges, addonauth.ClassPII)}, nil)
	got = write("phone")
	expect(t, "pii", got, http.StatusOK, "")
	if w.value("own", "phone") != "1" || strings.Contains(got.body, `"name"`) {
		t.Errorf("pii: the phone is %q, the answer %s", w.value("own", "phone"), got.body)
	}
}

// The values go with the rest of the change: one that is not written takes the name back.
func TestOwnFieldsGoWithTheChange(t *testing.T) {
	w := newFieldsWorld(t)
	w.exec(`ALTER TABLE user_field_values ADD CONSTRAINT no_riga CHECK (value <> 'Riga') NOT VALID`)
	patch := w.admin(http.MethodPatch, fmt.Sprintf("/api/v1/users/%d", w.ids["own"]), `{"name":"x","custom_fields":{"city":"Riga"}}`)
	create := w.admin(http.MethodPost, "/api/v1/users", fmt.Sprintf(`{"name":"x","tariff_id":%d,"custom_fields":{"city":"Riga"}}`, w.tariff))
	if patch.status != http.StatusInternalServerError || create.status != http.StatusInternalServerError {
		t.Fatalf("answered %d and %d", patch.status, create.status)
	}
	if n := w.count(`SELECT count(*) FROM users WHERE name = 'x'`); n != 0 {
		t.Errorf("%d subscriptions have the name", n)
	}
}

// A field is closed to addons until the admin opens it, from his own session.
func TestClassOfAnOwnField(t *testing.T) {
	w := newBareV3World(t)
	made := decoded[CustomFieldView](t, w.admin(http.MethodPost, "/api/v1/custom-fields", `{"scope":"user","key":"city","label":"City","kind":"text"}`))
	if made.Class != fieldAdmin {
		t.Errorf("a new field is of class %q", made.Class)
	}
	path := fmt.Sprintf("/api/v1/custom-fields/%d", made.ID)
	class := func(body string) string {
		return decoded[CustomFieldView](t, w.admin(http.MethodPatch, path, body)).Class
	}
	if got := class(`{"label":"City","class":"pii"}`); got != fieldPII {
		t.Errorf("opened: %q", got)
	}
	if got := class(`{"label":"Town"}`); got != fieldPII {
		t.Errorf("a new name made it %q", got)
	}
	w.giveOwnerCredentials()
	key := w.apiKey("full")
	expect(t, "a key opens it", key(http.MethodPatch, path, `{"label":"City","class":"public"}`), http.StatusForbidden, "session_only")
	expect(t, "a key makes an open one", key(http.MethodPost, "/api/v1/custom-fields", `{"scope":"user","key":"k","label":"K","kind":"text","class":"public"}`), http.StatusForbidden, "session_only")
	expect(t, "a key closes it", key(http.MethodPatch, path, `{"label":"City","class":"admin"}`), http.StatusOK, "")
}

// segmentFieldOf is the field of a segment (Segment.Fields) a body's field changes.
var segmentFieldOf = map[string]string{"tags": "tags", "folder_id": "folder", "group_id": "group", "disabled": "state"}

// What an addon changes of a subscription by update-user and a segment filters on is what K2 holds its
// scope to write itself, and nothing else is (scopes.yaml).
func TestSelfWritableIsWhatTheBodiesChange(t *testing.T) {
	// Beside update-user: the grants change the tariff, the group with it, and bring a subscription back to
	// life.
	want := map[string][]string{"users:grant": {"group", "state", "tariff"}}
	mark, _ := addonauth.MarkOf("update-user")
	add := func(scope, field string) {
		if segment, ok := segmentFieldOf[field]; ok {
			want[scope] = append(want[scope], segment)
		}
	}
	for _, field := range addonUserWriteFields {
		add(mark.Scope, field)
	}
	for field, scope := range mark.BodyScopes {
		add(scope, field)
	}
	k2 := slices.IndexFunc(spec.Combos, func(c spec.Combo) bool { return c.ID == "K2" })
	got := maps.Clone(spec.Combos[k2].SelfWritable)
	delete(got, "users:annotate") // x.<ns>.* are of no body
	for _, m := range []map[string][]string{got, want} {
		for scope, fields := range m {
			m[scope] = slices.Sorted(slices.Values(fields))
		}
	}
	if g, _ := json.Marshal(got); !maps.EqualFunc(got, want, slices.Equal) {
		t.Errorf("K2 has %s, the bodies change %v", g, want)
	}
}
