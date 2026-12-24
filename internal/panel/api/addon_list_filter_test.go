package api

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
)

// openWorld is a panel with a subscription for every way a grant opens one or does not.
type openWorld struct {
	*v3World
	ids                 map[string]int64
	folder, closed      int64 // folders: of tagged and own, of plain alone
	group, tariffGroup  int64 // groups: of tagged, of the tariff of other
	otherTariff, tariff int64
}

func newOpenWorld(t *testing.T) *openWorld {
	t.Helper()
	w := &openWorld{v3World: newV3World(t), ids: map[string]int64{}}
	for _, name := range []string{"plain", "own", "contact", "stale", "foreign", "tagged", "disabled", "expired", "limited", "granted", "expiring", "other"} {
		w.ids[name] = w.addUser(name)
	}
	now, day := w.now().Unix(), int64(24*3600)
	set := func(name, assign string, args ...any) {
		w.exec(`UPDATE users SET `+assign+` WHERE id = $1`, append([]any{w.ids[name]}, args...)...)
	}
	w.folder = w.insertID(`INSERT INTO user_folders (name, created_at) VALUES ('Open', 1) RETURNING id`)
	w.closed = w.insertID(`INSERT INTO user_folders (name, created_at) VALUES ('Resellers', 1) RETURNING id`)
	w.group = w.insertID(`INSERT INTO user_groups (name, created_at) VALUES ('VIP', 1) RETURNING id`)
	w.tariffGroup = w.insertID(`INSERT INTO user_groups (name, created_at) VALUES ('Basic', 1) RETURNING id`)
	w.tariff = w.firstTariff()
	w.otherTariff = w.count(`SELECT id FROM tariffs WHERE id <> $1 ORDER BY id LIMIT 1`, w.tariff)
	w.exec(`UPDATE users SET expires_at = NULL, traffic_limit = NULL`)
	set("tagged", `tags = '["vip"]', folder_id = $2, hidden = 1`, w.folder)
	set("own", `folder_id = $2`, w.folder)
	set("plain", `folder_id = $2`, w.closed)
	set("disabled", `status = 'disabled'`)
	set("expired", `expires_at = $2`, now-day)
	set("limited", `traffic_limit = 100, used_down = 100`)
	set("granted", `traffic_limit = 100, used_down = 100, source = 'bot'`)
	set("expiring", `expires_at = $2`, now+day)
	set("other", `tariff_id = $2`, w.otherTariff)
	w.exec(`INSERT INTO traffic_grants (user_id, bytes, remaining, lifetime, source, created_at) VALUES ($1, 5, 5, 'used', 'admin', 1)`, w.ids["granted"])
	w.exec(`INSERT INTO user_group_members (user_id, group_id) VALUES ($1, $2)`, w.ids["tagged"], w.group)
	w.exec(`INSERT INTO user_group_tariffs (tariff_id, group_id) VALUES ($1, $2)`, w.otherTariff, w.tariffGroup)
	w.own(v3auth.ResourceUser, w.ids["own"])
	w.own(v3auth.ResourceTariff, w.ids["plain"]) // an object of another kind with the id of plain

	w.exec(`INSERT INTO addon_installs (iid, ref, publisher_fp, tier, protocol, version, digest, manifest_sha256, source_kind, state, created_at, updated_at)
		SELECT 'inst2', 'acme/inst2', publisher_fp, tier, protocol, version, digest, manifest_sha256, source_kind, 'stopped', 1, 1 FROM addon_installs WHERE iid = $1`, v3IID)
	w.exec(`INSERT INTO addon_annotations (iid, user_id, key, value, updated_at)
		VALUES ($1, $2, 'vip', '1', 1), ($1, $2, 'tier', 'gold', 1), ($1, $3, 'vip', '2', 1), ('inst2', $4, 'vip', '1', 1)`, v3IID, w.ids["plain"], w.ids["own"], w.ids["other"])
	w.exec(`UPDATE addon_installs SET tier = 'verified' WHERE iid = $1`, v3IID) // traffic.detail:read is not a community addon's
	for tg, name := range map[int64]string{42: "contact", 43: "stale", 44: "foreign"} {
		w.exec(`INSERT INTO tg_links (user_id, tg_id, created_at) VALUES ($1, $2, 1)`, w.ids[name], tg)
	}
	w.exec(`INSERT INTO addon_contacts (iid, tg_id, first_at, last_at) VALUES ($1, 42, 1, $2), ($1, 43, 1, 1), ('inst2', 44, 1, $2)`, v3IID, now)
	w.exec(`INSERT INTO addon_object_access (iid, kind, object_id, source) VALUES ('inst2', 'user', $1, 'own')`, strconv.FormatInt(w.ids["foreign"], 10))
	return w
}

// give is the grant of scope over what the selectors open, seg the segment: the table takes no empty
// one, so the grant is without it then.
func (w *openWorld) give(scope string, seg v3auth.Segment, fields []addonauth.FieldClass, selectors ...addonauth.Selector) {
	w.t.Helper()
	segments := map[string]v3auth.Segment{}
	if !seg.Empty() {
		segments[scope] = seg
	}
	w.grant(map[string]v3store.StoredPermission{scope: {Objects: selectors, Fields: fields}}, segments)
}

// listed is an answer of a list of users, by its pages.
type listed struct {
	Items []struct {
		ID     int64 `json:"id"`
		UserID int64 `json:"user_id"`
	} `json:"items"`
	Total  int     `json:"total"`
	Online int     `json:"online"`
	Next   *string `json:"next_cursor"`
}

func readList(t *testing.T, name string, got addonAnswer) (listed, []int64) {
	t.Helper()
	var l listed
	if got.status != http.StatusOK {
		t.Fatalf("%s: %d %s", name, got.status, got.body)
	}
	if err := json.Unmarshal([]byte(got.body), &l); err != nil {
		t.Fatalf("%s: %v (%s)", name, err, got.body)
	}
	ids := []int64{}
	for _, item := range l.Items {
		ids = append(ids, item.ID+item.UserID) // one of them is there
	}
	return l, ids
}

// pages walks a list of the addon to its end and gives its ids and its total, which every page tells
// alike.
func (w *openWorld) pages(t *testing.T, name, path string) ([]int64, int) {
	t.Helper()
	all, total, cursor := []int64{}, 0, ""
	for page := 0; ; page++ {
		l, ids := readList(t, name, w.addon(http.MethodGet, path+cursor, ""))
		if page > 0 && l.Total != total {
			t.Errorf("%s: page %d has total %d, the first %d", name, page, l.Total, total)
		}
		all, total = append(all, ids...), l.Total
		if l.Next == nil {
			return all, total
		}
		if page > len(w.ids) {
			t.Fatalf("%s: the pages do not end", name)
		}
		cursor = "&cursor=" + *l.Next
	}
}

// newest is ids from the newest down.
func newest(ids []int64) []int64 {
	out := slices.Sorted(slices.Values(ids))
	slices.Reverse(out)
	return out
}

func (w *openWorld) named(names ...string) []int64 {
	ids := make([]int64, len(names))
	for i, n := range names {
		ids[i] = w.ids[n]
	}
	return newest(ids)
}

// A list shows exactly the subscriptions the same grant opens one by one (§4.7), whatever its
// selectors and segment, and batch-get gives the same ones of all the ids there are.
func TestAddonListIsWhatMatchOpens(t *testing.T) {
	w := newOpenWorld(t)
	const own, contacts, segment = addonauth.SelectorOwn, addonauth.SelectorContacts, addonauth.SelectorSegment
	vip := v3auth.Segment{Tags: []string{"vip"}}
	for _, c := range []struct {
		name      string
		selectors []addonauth.Selector
		segment   v3auth.Segment
		want      []string
	}{
		{"all", []addonauth.Selector{addonauth.SelectorAll}, v3auth.Segment{}, slices.Collect(maps.Keys(w.ids))},
		{"own", []addonauth.Selector{own}, v3auth.Segment{}, []string{"own"}},
		{"contacts", []addonauth.Selector{contacts}, v3auth.Segment{}, []string{"contact"}},
		{"segment", []addonauth.Selector{segment}, vip, []string{"tagged"}},
		{"own and contacts", []addonauth.Selector{own, contacts}, v3auth.Segment{}, []string{"own", "contact"}},
		{"own and segment", []addonauth.Selector{own, segment}, vip, []string{"own", "tagged"}},
		{"contacts and segment", []addonauth.Selector{contacts, segment}, vip, []string{"contact", "tagged"}},
		{"one by two selectors", []addonauth.Selector{own, segment}, v3auth.Segment{Folders: []int64{w.folder}}, []string{"own", "tagged"}},
		{"subject beside own", []addonauth.Selector{addonauth.SelectorSubject, own}, v3auth.Segment{}, []string{"own"}},
		{"a segment the admin did not choose", []addonauth.Selector{segment}, v3auth.Segment{}, nil},
		{"a tariff", []addonauth.Selector{segment}, v3auth.Segment{Tariffs: []int64{w.otherTariff}}, []string{"other"}},
		{"a group of its own and of a tariff", []addonauth.Selector{segment}, v3auth.Segment{Groups: []int64{w.group, w.tariffGroup}}, []string{"tagged", "other"}},
		{"disabled and expired", []addonauth.Selector{segment}, v3auth.Segment{States: []string{"disabled", "expired"}}, []string{"disabled", "expired"}},
		{"limited, not with a grant left", []addonauth.Selector{segment}, v3auth.Segment{States: []string{"limited"}}, []string{"limited"}},
		{"expiring", []addonauth.Selector{segment}, v3auth.Segment{States: []string{"expiring"}}, []string{"expiring"}},
		{"an annotation of its own, not the one of another addon of the publisher", []addonauth.Selector{segment}, v3auth.Segment{Annotations: map[string]string{"x.acme.vip": "1"}}, []string{"plain"}},
		{"every annotation and list holds", []addonauth.Selector{segment}, v3auth.Segment{Annotations: map[string]string{"x.acme.vip": "1", "x.acme.tier": "gold"},
			Folders: []int64{w.closed}}, []string{"plain"}},
		{"another publisher's annotation", []addonauth.Selector{segment}, v3auth.Segment{Annotations: map[string]string{"x.other.vip": "1"}}, nil},
		{"every list of a segment holds", []addonauth.Selector{segment}, v3auth.Segment{Tags: []string{"vip"}, Tariffs: []int64{w.otherTariff}}, nil},
	} {
		w.give("users:read", c.segment, nil, c.selectors...)
		want := w.named(c.want...)
		if got, total := w.pages(t, c.name, "/api/v1/users?limit=5"); !slices.Equal(got, want) || total != len(want) {
			t.Errorf("%s: the list is %v (total %d), want %v", c.name, got, total, want)
		}
		matched, every := []int64{}, slices.Collect(maps.Values(w.ids))
		for _, id := range every {
			if w.addon(http.MethodGet, fmt.Sprintf("/api/v1/users/%d", id), "").status == http.StatusOK {
				matched = append(matched, id)
			}
		}
		if !slices.Equal(newest(matched), want) {
			t.Errorf("%s: one by one the grant opens %v, the list %v", c.name, newest(matched), want)
		}
		if _, batch := readList(t, c.name, w.batchGet(every)); !slices.Equal(newest(batch), want) || !slices.IsSorted(batch) {
			t.Errorf("%s: batch-get gives %v, want %v by the id", c.name, batch, want)
		}
	}
}

func (w *openWorld) batchGet(ids []int64) addonAnswer {
	body, err := json.Marshal(map[string][]int64{"ids": ids})
	if err != nil {
		w.t.Fatal(err)
	}
	// It reads, so it takes no Idempotency-Key.
	return call(w.via(v3Peer, true), http.MethodPost, "/api/v1/users/batch-get", string(body), "Authorization", bearerAccess+w.token)
}

// Under all the list has the users and the counts of the admin's for the same filter. subject and
// event open no list.
func TestAddonListOfAllIsTheAdmins(t *testing.T) {
	w := newOpenWorld(t)
	w.give("users:read", v3auth.Segment{}, []addonauth.FieldClass{addonauth.ClassPII}, addonauth.SelectorAll)
	for _, filter := range []string{"", "state=active", "state=expiring", "state=limited", "state=attention", "state=disabled", "source=bot", "hidden=only", "hidden=hide",
		"folder=none", fmt.Sprintf("folder=%d", w.folder), "group=none", fmt.Sprintf("group=%d", w.tariffGroup), "q=VIP", "q=own", "q=own&state=disabled"} {
		type counts struct {
			States  map[string]int `json:"counts"`
			Folders map[string]int `json:"folder_counts"`
			Groups  map[string]int `json:"group_counts"`
			Sources map[string]int `json:"source_counts"`
			Users   int            `json:"users_total"`
			Hidden  int            `json:"hidden_total"`
		}
		var addons, admins counts
		path := "/api/v1/users?limit=500&" + filter
		asAddon, asAdmin := w.addon(http.MethodGet, path, ""), w.adminGet(path)
		got, ids := readList(t, filter, asAddon)
		want, wantIDs := readList(t, filter, asAdmin)
		if !slices.Equal(ids, newest(wantIDs)) || got.Total != want.Total {
			t.Errorf("%s: %v (total %d), the admin has %v (total %d)", filter, ids, got.Total, wantIDs, want.Total)
		}
		if err := json.Unmarshal([]byte(asAddon.body), &addons); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(asAdmin.body), &admins); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(addons, admins) || addons.Users == 0 {
			t.Errorf("%s: the counts are %+v, the admin's %+v", filter, addons, admins)
		}
	}
	for _, sel := range []addonauth.Selector{addonauth.SelectorSubject, addonauth.SelectorEvent} {
		w.give("users:read", v3auth.Segment{}, nil, sel)
		expect(t, string(sel), w.addon(http.MethodGet, "/api/v1/users", ""), http.StatusForbidden, "object_denied")
	}
}

// What the grant does not open is told of nowhere in the answer: not in the facets, not by the name
// of a folder or a group, nor how many it holds; a search by a name without pii says what one of
// a name nobody has does.
func TestAddonListTellsNothingOfTheRest(t *testing.T) {
	w := newOpenWorld(t)
	w.give("users:read", v3auth.Segment{Tags: []string{"vip"}}, nil, addonauth.SelectorSegment, addonauth.SelectorOwn)
	list := w.addon(http.MethodGet, "/api/v1/users", "")
	for _, zero := range []string{`"users_total":0`, `"hidden_total":0`, `"folder_counts":{}`, `"group_counts":{}`, `"source_counts":{}`, `"all":0`} {
		if !strings.Contains(list.body, zero) {
			t.Errorf("the list has no %s: %s", zero, list.body)
		}
	}
	type place struct {
		ID, Users int64
		Own       int64 `json:"own_users"`
	}
	for path, want := range map[string]place{"/api/v1/folders": {ID: w.folder, Users: 2}, "/api/v1/groups": {ID: w.group, Users: 1, Own: 1}} {
		got := w.addon(http.MethodGet, path, "")
		var places []place
		if err := json.Unmarshal([]byte(got.body), &places); err != nil || got.status != http.StatusOK {
			t.Fatalf("%s: %d %s", path, got.status, got.body)
		}
		if !slices.Equal(places, []place{want}) || strings.Contains(got.body, "Resellers") || strings.Contains(got.body, "Basic") {
			t.Errorf("%s: %s, want the one place %+v", path, got.body, want)
		}
	}
	byName, byNobody := w.addon(http.MethodGet, "/api/v1/users?q=tagged", ""), w.addon(http.MethodGet, "/api/v1/users?q=nobody", "")
	if byName.status != http.StatusOK || byName.body != byNobody.body {
		t.Errorf("a name without pii: %d %s, of nobody: %s", byName.status, byName.body, byNobody.body)
	}
}

// The pages of a list neither repeat nor lose a subscription when others come and go between them,
// the one the cursor stands at among them; a cursor of another list or made up is refused.
func TestAddonListCursor(t *testing.T) {
	w := newOpenWorld(t)
	w.grant(map[string]v3store.StoredPermission{
		"users:read":          {Objects: []addonauth.Selector{addonauth.SelectorAll}},
		"traffic.detail:read": {Objects: []addonauth.Selector{addonauth.SelectorAll}, Fields: []addonauth.FieldClass{addonauth.ClassPII}},
	}, nil)
	every := newest(slices.Collect(maps.Values(w.ids)))
	first, ids := readList(t, "first", w.addon(http.MethodGet, "/api/v1/users?limit=3", ""))
	if !slices.Equal(ids, every[:3]) || first.Next == nil {
		t.Fatalf("the first page is %v, next %v", ids, first.Next)
	}
	w.addUser("later")
	w.exec(`DELETE FROM users WHERE id = ANY(ARRAY[$1, $2]::BIGINT[])`, every[2], every[4])
	rest, ids := readList(t, "the rest", w.addon(http.MethodGet, "/api/v1/users?limit=500&cursor="+*first.Next, ""))
	if want := slices.Concat(every[3:4], every[5:]); !slices.Equal(ids, want) || rest.Next != nil {
		t.Errorf("after the first page come %v (next %v), want %v", ids, rest.Next, want)
	}

	foreign := func(list, iid string) string {
		_, next := listPage{list: list, iid: iid, limit: 1}.cut([]int64{9, 8})
		return *next
	}
	for name, query := range map[string]string{"made up": "cursor=abc", "no base64": "cursor=%2A", "of another list": "cursor=" + foreign("node-clients", v3IID),
		"of another installation": "cursor=" + foreign("list-users", "inst2"), "an offset": "offset=1", "a limit past 500": "limit=501"} {
		if got := w.addon(http.MethodGet, "/api/v1/users?"+query, ""); got.status != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s", name, got.status, got.body)
		}
		if got := w.addon(http.MethodGet, fmt.Sprintf("/api/v1/nodes/%d/clients?%s", v3Node, strings.Replace(query, foreign("node-clients", v3IID), *first.Next, 1)), ""); got.status != http.StatusUnprocessableEntity {
			t.Errorf("node-clients, %s: %d %s", name, got.status, got.body)
		}
	}
	// Pages go by the id, so no other order is taken in silence.
	for _, query := range []string{"sort=traffic", "sort=name", "order=asc"} {
		if got := w.addon(http.MethodGet, "/api/v1/users?"+query, ""); got.status != http.StatusUnprocessableEntity || !strings.Contains(got.body, "sort_not_for_addons") {
			t.Errorf("%s: %d %s", query, got.status, got.body)
		}
	}
	if got := w.adminGet("/api/v1/users?cursor=" + *first.Next); got.status != http.StatusUnprocessableEntity {
		t.Errorf("a cursor from the admin: %d %s", got.status, got.body)
	}
}

func TestListPage(t *testing.T) {
	page := listPage{list: "list-users", iid: "a", limit: 2}
	if ids, next := page.cut([]int64{5, 4}); len(ids) != 2 || next != nil {
		t.Errorf("a page that is the last: %v, next %v", ids, next)
	}
	ids, next := page.cut([]int64{5, 4, 3})
	if !slices.Equal(ids, []int64{5, 4}) || next == nil {
		t.Fatalf("a page before another: %v, next %v", ids, next)
	}
	if before, ok := page.after(*next); !ok || before != 4 {
		t.Errorf("the cursor stands at %d, %t", before, ok)
	}
}

// batch-get takes up to 100 ids and tells a closed one from a missing one by nothing.
func TestAddonBatchGetUsers(t *testing.T) {
	w := newOpenWorld(t)
	w.give("users:read", v3auth.Segment{}, nil, addonauth.SelectorOwn)
	ids := make([]int64, 101)
	for i := range ids {
		ids[i] = int64(i + 1)
	}
	expect(t, "101 ids", w.batchGet(ids), http.StatusUnprocessableEntity, "validation failed")
	closed, missing := w.batchGet([]int64{w.ids["plain"]}), w.batchGet([]int64{matrixMissing})
	if closed.status != http.StatusOK || closed.body != missing.body || !strings.Contains(closed.body, `"items":[]`) {
		t.Errorf("a closed id: %d %s, a missing one: %s", closed.status, closed.body, missing.body)
	}
	if _, got := readList(t, "twice", w.batchGet([]int64{w.ids["own"], w.ids["own"], w.ids["plain"]})); !slices.Equal(got, w.named("own")) {
		t.Errorf("an id given twice: %v", got)
	}
	expect(t, "the admin", w.admin(http.MethodPost, "/api/v1/users/batch-get", `{"ids":[1]}`), http.StatusUnauthorized, "wrong_listener")
}

// The clients of a node and the torrents caught are those of the open subscriptions: the others are
// neither listed nor counted, online now among them.
func TestAddonListsOfTrafficDetail(t *testing.T) {
	w := newOpenWorld(t)
	online := map[string]nodeapi.Online{}
	for _, name := range []string{"tagged", "plain", "other"} {
		w.exec(`INSERT INTO user_node_traffic (user_id, node_id, up, down, last_seen) VALUES ($1, $2, 1, 2, $1)`, w.ids[name], v3Node)
		w.exec(`INSERT INTO torrent_hits (user_id, node_id, ip, inbound, network, kind, dest, hits, at) VALUES ($1, $2, '198.51.100.7', 'VLESS', 'tcp', 'tracker', '192.0.2.9:6969', 1, 1)`,
			w.ids[name], v3Node)
		var slot string
		if err := w.st.DB.QueryRow(`SELECT s.name FROM users u JOIN slots s ON s.id = u.slot_id WHERE u.id = $1`, w.ids[name]).Scan(&slot); err != nil {
			t.Fatal(err)
		}
		online[slot] = nodeapi.Online{IPs: []string{"198.51.100.7"}, Conns: 1}
	}
	w.online.Store(&online)
	clients := fmt.Sprintf("/api/v1/nodes/%d/clients?limit=1", v3Node)
	hits := func(name, query string) []int64 {
		got := w.addon(http.MethodGet, "/api/v1/torrent/hits"+query, "")
		var rows []struct {
			UserID int64 `json:"user_id"`
		}
		if err := json.Unmarshal([]byte(got.body), &rows); err != nil || got.status != http.StatusOK {
			t.Fatalf("%s: %d %s", name, got.status, got.body)
		}
		ids := []int64{}
		for _, r := range rows {
			ids = append(ids, r.UserID)
		}
		return ids
	}
	pii := []addonauth.FieldClass{addonauth.ClassPII}
	for _, c := range []struct {
		name     string
		selector addonauth.Selector
		segment  v3auth.Segment
		want     []int64
	}{
		{"all", addonauth.SelectorAll, v3auth.Segment{}, w.named("tagged", "plain", "other")},
		{"a segment", addonauth.SelectorSegment, v3auth.Segment{Groups: []int64{w.group, w.tariffGroup}}, w.named("tagged", "other")},
	} {
		w.give("traffic.detail:read", c.segment, pii, c.selector)
		if got, total := w.pages(t, c.name, clients); !slices.Equal(got, c.want) || total != len(c.want) {
			t.Errorf("%s: the clients are %v (total %d), want %v", c.name, got, total, c.want)
		}
		if l, _ := readList(t, c.name, w.addon(http.MethodGet, clients, "")); l.Online != len(c.want) {
			t.Errorf("%s: %d online, want %d", c.name, l.Online, len(c.want))
		}
		if got := hits(c.name, ""); !slices.Equal(newest(got), c.want) {
			t.Errorf("%s: the hits are of %v, want %v", c.name, got, c.want)
		}
	}
	if got := hits("a closed user", fmt.Sprintf("?user_id=%d", w.ids["plain"])); len(got) != 0 {
		t.Errorf("the hits of a closed user: %v", got)
	}
}

// An addon gets the users' own fields without how many have a value, whatever its grant opens, and
// none of the nodes'.
func TestAddonCustomFields(t *testing.T) {
	w := newOpenWorld(t)
	w.exec(`INSERT INTO custom_fields (scope, key, label, kind, class, created_at) VALUES ('user', 'city', 'City', 'text', 'public', 1), ('node', 'hoster', 'Hoster', 'text', 'public', 1)`)
	w.exec(`INSERT INTO user_field_values (user_id, field_id, value) SELECT $1, id, 'Riga' FROM custom_fields WHERE key = 'city'`, w.ids["plain"])
	w.give("users.fields:read", v3auth.Segment{}, nil, addonauth.SelectorOwn)
	got := w.addon(http.MethodGet, "/api/v1/custom-fields", "")
	if got.status != http.StatusOK || !strings.Contains(got.body, `"city"`) || strings.Contains(got.body, "hoster") || strings.Contains(got.body, "values") {
		t.Errorf("the fields for an addon: %d %s", got.status, got.body)
	}
	if admin := w.adminGet("/api/v1/custom-fields"); !strings.Contains(admin.body, `"values":1`) || !strings.Contains(admin.body, "hoster") {
		t.Errorf("the admin's fields: %s", admin.body)
	}
}

// A handler that did not take the filter of the grant answers 500 with nothing of what it read; a
// grant of all closes nothing it could show.
func TestAddonListFilterForgotten(t *testing.T) {
	api := registeredAPI(t)
	h := &handlers{api: api, d: Deps{AddonGate: &AddonGate{}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}}
	op := operationsOf(api)["list-users"]
	p := v3auth.Principal{IID: v3IID, Scope: scopeUsersRead, Grant: addonauth.Grant{scopeUsersRead: {}}}
	for _, c := range []struct {
		name   string
		filter v3auth.ListFilter
		takes  bool
		want   int
	}{
		{"forgotten", v3auth.ListFilter{OwnIID: v3IID}, false, http.StatusInternalServerError},
		{"forgotten, nothing open", v3auth.ListFilter{}, false, http.StatusInternalServerError},
		{"taken", v3auth.ListFilter{OwnIID: v3IID}, true, http.StatusOK},
		{"all", v3auth.ListFilter{All: true}, false, http.StatusOK},
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/users", nil)
		ctx := humago.NewContext(op, req.WithContext(v3auth.WithListFilter(req.Context(), c.filter)), rec)
		h.addonProjected(func(ctx huma.Context) {
			if c.takes {
				v3auth.ListFilterOf(ctx.Context())
			}
			ctx.SetStatus(http.StatusOK)
			_, _ = ctx.BodyWriter().Write([]byte(`{"items":[],"total":41}`))
		}, p)(ctx)
		if rec.Code != c.want || strings.Contains(rec.Body.String(), "41") != (c.want == http.StatusOK) {
			t.Errorf("%s: %d %s, want %d", c.name, rec.Code, rec.Body, c.want)
		}
	}
}

// Only a read is held back until the filter is seen taken (addonProjected): a change of a list would
// be done by then.
func TestAddonListsOfObjectsAreReads(t *testing.T) {
	for _, id := range slices.Sorted(maps.Keys(registeredOps(t))) {
		if mark, _ := addonauth.MarkOf(id); listsObjects(mark.Lists) && (mark.Idempotency || mark.Object != nil) {
			t.Errorf("%s lists %s and changes something or names an object", id, mark.Lists)
		}
	}
}

var openUsersCTE = regexp.MustCompile(`(?s)WITH open_users AS \(\n.*?\n\)`)

// sqlc shares no text between queries, so what an addon's grant opens is written in each of them: it
// is one text in all.
func TestOpenUsersIsOneText(t *testing.T) {
	files, err := filepath.Glob("../store/queries/addons_v3_lists*.sql")
	if err != nil {
		t.Fatal(err)
	}
	first, seen := "", 0
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		text := strings.ReplaceAll(string(raw), "\r\n", "\n")
		found := openUsersCTE.FindAllString(text, -1)
		if n := strings.Count(text, "open_users AS"); n != len(found) {
			t.Errorf("%s: %d queries have open_users, %d in the form of the others", file, n, len(found))
		}
		for _, cte := range found {
			if first == "" {
				first = cte
			}
			if cte != first {
				t.Errorf("%s: open_users differs:\n%s\nwant\n%s", file, cte, first)
			}
			seen++
		}
	}
	if seen < 2 {
		t.Fatalf("%d queries with open_users", seen)
	}
}
