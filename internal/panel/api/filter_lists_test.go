package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"mikan/internal/panel/filters"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/support"
)

func newListsFixture(t *testing.T) *hostFixture {
	t.Helper()
	return newHostFixture(t, false, func(d *Deps) {
		d.IngressLists = filters.NewLists(filters.ListsDeps{Store: d.Store, Log: d.Log, Now: d.Now, Version: "test"})
	})
}

// The ingress lists are the session's alone: an API key can neither read nor change them.
// A refused address says which field and why, each list address once, at most MaxLists lists.
func TestIngressListsAPI(t *testing.T) {
	f := newListsFixture(t)
	const lists = "/api/v1/filters/lists"
	for _, as := range []string{"full", "read"} {
		if code, body := f.do(http.MethodGet, lists, as); code != http.StatusForbidden || !strings.Contains(body, "session_only") {
			t.Fatalf("a %s key read the lists: %d %s", as, code, body)
		}
	}
	for body, code := range map[string]string{
		`{"name": "x", "url": "http://lists.example/scan.txt"}`:          "ingress_list_url_https",
		`{"name": "x", "url": "https://192.168.1.10/scan.txt"}`:          "ingress_list_url_local",
		`{"name": "x", "url": "https://localhost/scan.txt"}`:             "ingress_list_url_local",
		`{"name": "x", "url": "https://user:secret@lists.example/scan"}`: "ingress_list_url",
		`{"name": "  ", "url": "https://lists.example/scan.txt"}`:        "name_blank",
	} {
		if status, out := f.send(http.MethodPost, lists, body); status != http.StatusUnprocessableEntity || !strings.Contains(out, `"`+code+`"`) {
			t.Errorf("%s: %d %s, want %s", body, status, out, code)
		}
	}
	status, out := f.send(http.MethodPost, lists, `{"name": "Scanners", "url": "https://lists.example/scan.txt?key=secret"}`)
	var made IngressListView
	if status != http.StatusCreated || json.Unmarshal([]byte(out), &made) != nil || !made.Enabled || made.Count != 0 || made.FetchedAt != nil || made.Error != "" {
		t.Fatalf("create: %d %s", status, out)
	}
	if status, out := f.send(http.MethodPost, lists, `{"name": "Again", "url": "https://lists.example/scan.txt?key=secret"}`); status != http.StatusUnprocessableEntity ||
		!strings.Contains(out, "ingress_list_url_taken") {
		t.Fatalf("an address twice: %d %s", status, out)
	}
	entries, err := f.st.ListAudit(context.Background(), db.ListAuditParams{BeforeID: 1 << 62, Lim: 10})
	if err != nil || len(entries) == 0 || entries[0].Action != "filters.list.create" || strings.Contains(entries[0].Details.String, "secret") ||
		!strings.Contains(entries[0].Details.String, "lists.example") {
		t.Fatalf("the journal: %+v %v", entries, err)
	}

	view := func() IngressListsView {
		t.Helper()
		status, out := f.do(http.MethodGet, lists, "")
		var v IngressListsView
		if status != http.StatusOK || json.Unmarshal([]byte(out), &v) != nil {
			t.Fatalf("list: %d %s", status, out)
		}
		return v
	}
	if v := view(); len(v.Items) != 1 || v.State != filters.ListsIngressOff || v.Limit != filters.MaxLists || v.MaxNetworks != filters.MaxListNetworks ||
		v.MaxTotal != filters.MaxListsNetworks || v.RefreshHours != 6 {
		t.Fatalf("the lists: %+v", v)
	}
	for body, state := range map[string]string{
		`{"ingress": {"enabled": true, "allow": false, "networks": []}}`:                filters.ListsApplied,
		`{"ingress": {"enabled": true, "allow": true, "networks": ["203.0.113.0/24"]}}`: filters.ListsAllowList,
	} {
		if status, out := f.send(http.MethodPatch, "/api/v1/filters", body); status != http.StatusOK {
			t.Fatalf("filters: %d %s", status, out)
		}
		if v := view(); v.State != state {
			t.Errorf("%s: state %s, want %s", body, v.State, state)
		}
	}

	one := lists + "/" + strconv.FormatInt(made.ID, 10)
	if status, out := f.send(http.MethodPatch, one, `{"enabled": false, "name": "Off"}`); status != http.StatusOK || !strings.Contains(out, `"enabled":false`) {
		t.Fatalf("turn off: %d %s", status, out)
	}
	for _, c := range []struct{ method, path, body string }{
		{http.MethodPatch, lists + "/999", `{"enabled": true}`},
		{http.MethodPost, lists + "/999/refresh", ""},
		{http.MethodDelete, lists + "/999", ""},
	} {
		if status, out := f.send(c.method, c.path, c.body); status != http.StatusNotFound {
			t.Errorf("%s %s: %d %s", c.method, c.path, status, out)
		}
	}
	if status, out := f.send(http.MethodDelete, one, ""); status != http.StatusNoContent {
		t.Fatalf("delete: %d %s", status, out)
	}
	for i := range filters.MaxLists {
		if status, out := f.send(http.MethodPost, lists, `{"name": "l", "url": "https://lists.example/`+strconv.Itoa(i)+`"}`); status != http.StatusCreated {
			t.Fatalf("list %d: %d %s", i, status, out)
		}
	}
	if status, out := f.send(http.MethodPost, lists, `{"name": "l", "url": "https://lists.example/more"}`); status != http.StatusUnprocessableEntity || !strings.Contains(out, "ingress_list_limit") {
		t.Fatalf("past the limit: %d %s", status, out)
	}
}

// An address that leads to this server is refused when it is dialled, not only when it is
// typed: a name may resolve to a local address later. The refresh answers with why.
func TestIngressListRefreshRefusesLocalAddresses(t *testing.T) {
	f := newListsFixture(t)
	var hit atomic.Bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hit.Store(true)
		_, _ = w.Write([]byte("203.0.113.0/24\n"))
	}))
	defer srv.Close()
	status, out := f.send(http.MethodPost, "/api/v1/filters/lists", `{"name": "Scanners", "url": "https://lists.example/scan.txt", "enabled": false}`)
	var made IngressListView
	if status != http.StatusCreated || json.Unmarshal([]byte(out), &made) != nil {
		t.Fatalf("create: %d %s", status, out)
	}
	// What a name that resolves to the server's own address comes to.
	if _, err := f.deps.Store.DB.Exec("UPDATE ingress_lists SET url = $1 WHERE id = $2", srv.URL+"/scan.txt", made.ID); err != nil {
		t.Fatal(err)
	}
	status, out = f.send(http.MethodPost, "/api/v1/filters/lists/"+strconv.FormatInt(made.ID, 10)+"/refresh", "")
	var got IngressListView
	if status != http.StatusOK || json.Unmarshal([]byte(out), &got) != nil || got.Error != filters.FailBlocked || got.Count != 0 || got.CheckedAt == nil || hit.Load() {
		t.Fatalf("refresh of a local address: %d %s, reached %v", status, out, hit.Load())
	}
	if f.audited("filters.list.refresh") != 1 {
		t.Fatal("the refresh is not in the journal")
	}
}

// A support operator without the extended mode neither reads nor changes the scanner lists: an
// address may carry a token, a download is a request the panel makes, and a list decides who
// reaches every node. The extended mode lets them through, a view grant there reading only.
func TestIngressListsAreTheExtendedModes(t *testing.T) {
	ops := registeredOps(t)
	plain := db.SupportGrant{Level: support.LevelChange, ShowPeople: true}
	extended := db.SupportGrant{Level: support.LevelChange, Extended: true}
	for _, id := range []string{"list-ingress-lists", "create-ingress-list", "update-ingress-list", "delete-ingress-list", "refresh-ingress-list"} {
		op := ops[id]
		if op == nil {
			t.Errorf("%s is not registered", id)
			continue
		}
		mutating := op.Method != http.MethodGet
		if status, code := supportGate(op, mutating, plain); status != http.StatusForbidden || code != "support_extended" {
			t.Errorf("%s without the extended mode: %d %s", id, status, code)
		}
		if status, code := supportGate(op, mutating, extended); status != 0 {
			t.Errorf("%s in the extended mode: %d %s", id, status, code)
		}
	}
}
