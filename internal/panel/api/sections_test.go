package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/storetest"
)

// The sections of servers over the API (#347): made, renamed, ordered and deleted by whoever may
// order the servers (a full key too, a read key only reads them), a refusal named by its field;
// a server goes to a section with the order of the servers or with its address for clients,
// and the order lists the servers as the clients get them, the sections' after the others.
func TestSectionsAPI(t *testing.T) {
	f := newHostFixture(t, false, func(d *Deps) {
		d.Inbounds, d.Nodes = domain.NewInbounds(d.Store, nil, d.Now), nil
	})
	keyed := func(method, path, body, key string) (int, string) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+key)
		rec := httptest.NewRecorder()
		f.handler.ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}
	const fullKey, readKey = "mk_FullKeyFullKeyFullKeyFullKey0123456789", "mk_ReadKeyReadKeyReadKeyReadKey0123456789"
	section := func(code int, body string) SectionView {
		t.Helper()
		var s SectionView
		if code != http.StatusCreated && code != http.StatusOK || json.Unmarshal([]byte(body), &s) != nil || s.ID == 0 {
			t.Fatalf("section: %d %s", code, body)
		}
		return s
	}
	refuses := func(what string, code int, body, location, want string) {
		t.Helper()
		if code != http.StatusUnprocessableEntity || !strings.Contains(body, `"location":"`+location+`"`) || !strings.Contains(body, `"message":"`+want+`"`) {
			t.Fatalf("%s: %d %s, want %s at %s", what, code, body, want, location)
		}
	}

	fast := section(f.send(http.MethodPost, "/api/v1/sections", `{"name": "Быстрые", "prefix": "⚡ "}`))
	if fast.Name != "Быстрые" || fast.Prefix != "⚡ " {
		t.Fatalf("created: %+v", fast)
	}
	games := section(keyed(http.MethodPost, "/api/v1/sections", `{"name": "Игры"}`, fullKey))
	if code, body := keyed(http.MethodPost, "/api/v1/sections", `{"name": "Резерв"}`, readKey); code != http.StatusForbidden || !strings.Contains(body, "read_only_key") {
		t.Fatalf("a read key made a section: %d %s", code, body)
	}
	code, body := f.send(http.MethodPost, "/api/v1/sections", `{"name": "  "}`)
	refuses("a blank name", code, body, "body.name", "name_blank")
	code, body = f.send(http.MethodPost, "/api/v1/sections", `{"name": "vpn"}`)
	refuses("the main group's name", code, body, "body.name", "name_is_group")
	code, body = f.send(http.MethodPost, "/api/v1/sections", `{"name": "БЫСТРЫЕ"}`)
	refuses("another section's name", code, body, "body.name", "section_name_taken")
	code, body = f.send(http.MethodPost, "/api/v1/sections", `{"name": "Резерв", "prefix": "a,b"}`)
	refuses("a comma in the prefix", code, body, "body.prefix", "name_bad_char")

	list := func(as string) []SectionView {
		t.Helper()
		code, body := f.do(http.MethodGet, "/api/v1/sections", as)
		var out []SectionView
		if code != http.StatusOK || json.Unmarshal([]byte(body), &out) != nil {
			t.Fatalf("list as %q: %d %s", as, code, body)
		}
		return out
	}
	if got := list("read"); len(got) != 2 || got[0] != fast || got[1] != games {
		t.Fatalf("the sections in their order: %+v", got)
	}

	sectionPath := func(id int64) string { return "/api/v1/sections/" + strconv.FormatInt(id, 10) }
	if got := section(f.send(http.MethodPatch, sectionPath(games.ID), `{"prefix": "🎮 "}`)); got.Name != "Игры" || got.Prefix != "🎮 " {
		t.Fatalf("the prefix changed: %+v", got)
	}
	code, body = f.send(http.MethodPatch, sectionPath(games.ID), `{"name": "быстрые"}`)
	refuses("a rename to another's name", code, body, "body.name", "section_name_taken")
	if code, body := f.send(http.MethodPatch, sectionPath(1<<40), `{"name": "Новый"}`); code != http.StatusNotFound {
		t.Fatalf("an unknown section: %d %s", code, body)
	}

	order := func(ids ...int64) (int, string) {
		raw, _ := json.Marshal(map[string]any{"ids": ids})
		return f.send(http.MethodPut, "/api/v1/sections/order", string(raw))
	}
	for _, bad := range [][]int64{{games.ID}, {games.ID, games.ID}, {games.ID, fast.ID, 1 << 40}} {
		code, body := order(bad...)
		refuses(fmt.Sprint("order ", bad), code, body, "body.ids", "section_order_mismatch")
	}
	if code, body := order(games.ID, fast.ID); code != http.StatusNoContent {
		t.Fatalf("order: %d %s", code, body)
	}
	if got := list(""); len(got) != 2 || got[0].ID != games.ID || got[1].ID != fast.ID {
		t.Fatalf("the sections in the new order: %+v", got)
	}

	// A server goes to a section with its address for clients, and stays there when a change
	// leaves its section out.
	code, body = f.send(http.MethodPost, "/api/v1/inbounds", `{"preset": "vless_tls_ws"}`)
	if code != http.StatusCreated {
		t.Fatalf("inbound: %d %s", code, body)
	}
	var in InboundView
	if err := json.Unmarshal([]byte(body), &in); err != nil {
		t.Fatal(err)
	}
	hostsPath := "/api/v1/inbounds/" + strconv.FormatInt(in.ID, 10) + "/hosts"
	host := func(code int, body string) HostView {
		t.Helper()
		var h HostView
		if code != http.StatusCreated && code != http.StatusOK || json.Unmarshal([]byte(body), &h) != nil {
			t.Fatalf("host: %d %s", code, body)
		}
		return h
	}
	added := host(f.send(http.MethodPost, hostsPath, `{"address": "a.example.com", "port": 0, "sni": "", "host": "", "fingerprint": "", "section_id": `+strconv.FormatInt(fast.ID, 10)+`}`))
	if added.SectionID != fast.ID {
		t.Fatalf("added into a section: %+v", added)
	}
	addedPath := hostsPath + "/" + strconv.FormatInt(added.ID, 10)
	if got := host(f.send(http.MethodPut, addedPath, `{"address": "a2.example.com", "port": 0, "sni": "", "host": "", "fingerprint": ""}`)); got.SectionID != fast.ID {
		t.Fatalf("a change without section_id moved the server: %+v", got)
	}
	code, body = f.send(http.MethodPut, addedPath, `{"address": "a2.example.com", "port": 0, "sni": "", "host": "", "fingerprint": "", "section_id": 1099511627776}`)
	refuses("a section that is not there", code, body, "body.section_id", "section_not_found")
	if got := host(f.send(http.MethodPut, addedPath, `{"address": "a2.example.com", "port": 0, "sni": "", "host": "", "fingerprint": "", "section_id": 0}`)); got.SectionID != 0 {
		t.Fatalf("out of its section: %+v", got)
	}

	// The order of the servers lists them as the clients get them: the ones in no section, then
	// games', then fast's; the sections come with it side by side with the hosts.
	servers := func() []SubOrderItem {
		t.Helper()
		code, body := f.do(http.MethodGet, "/api/v1/inbounds/order", "read")
		var out []SubOrderItem
		if code != http.StatusOK || json.Unmarshal([]byte(body), &out) != nil {
			t.Fatalf("servers: %d %s", code, body)
		}
		return out
	}
	putOrder := func(as string, body map[string]any) (int, string) {
		raw, _ := json.Marshal(body)
		if as == "" {
			return f.send(http.MethodPut, "/api/v1/inbounds/order", string(raw))
		}
		return keyed(http.MethodPut, "/api/v1/inbounds/order", string(raw), as)
	}
	before := servers()
	if len(before) < 3 {
		t.Fatalf("servers: %+v", before)
	}
	ids := make([]int64, len(before))
	sections := make([]int64, len(before))
	for i, s := range before {
		ids[i] = s.HostID
		if s.SectionID != 0 {
			t.Fatalf("a server in a section before any was put there: %+v", s)
		}
	}
	// The first server to fast, the last one to games: games' goes before fast's.
	sections[0], sections[len(sections)-1] = fast.ID, games.ID
	if code, body := putOrder(fullKey, map[string]any{"host_ids": ids, "section_ids": sections}); code != http.StatusNoContent {
		t.Fatalf("order with sections: %d %s", code, body)
	}
	after := servers()
	wantIDs := append(append(slices.Clone(ids[1:len(ids)-1]), ids[len(ids)-1]), ids[0])
	got := make([]int64, len(after))
	for i, s := range after {
		got[i] = s.HostID
	}
	if !slices.Equal(got, wantIDs) {
		t.Fatalf("the servers as the clients get them: %v, want %v", got, wantIDs)
	}
	if after[len(after)-1].SectionID != fast.ID || after[len(after)-2].SectionID != games.ID || after[0].SectionID != 0 {
		t.Fatalf("the sections of the servers: %+v", after)
	}

	// An order without sections keeps them; one with a list of another length or an unknown
	// section is refused, and changes nothing.
	if code, body := putOrder("", map[string]any{"host_ids": got}); code != http.StatusNoContent {
		t.Fatalf("order without sections: %d %s", code, body)
	}
	if kept := servers(); kept[len(kept)-1].SectionID != fast.ID || kept[len(kept)-2].SectionID != games.ID {
		t.Fatalf("an order without sections moved them: %+v", kept)
	}
	code, body = putOrder("", map[string]any{"host_ids": got, "section_ids": []int64{0}})
	refuses("sections of another length", code, body, "body.section_ids", "host_order_mismatch")
	unknown := make([]int64, len(got))
	unknown[0] = 1 << 40
	code, body = putOrder("", map[string]any{"host_ids": got, "section_ids": unknown})
	refuses("an unknown section", code, body, "body.section_ids", "section_not_found")
	if kept := servers(); kept[len(kept)-1].SectionID != fast.ID {
		t.Fatalf("a refused order moved the sections: %+v", kept)
	}

	// A deleted section lets its servers go back to none.
	if code, body := f.send(http.MethodDelete, sectionPath(fast.ID), ""); code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", code, body)
	}
	for _, s := range servers() {
		if s.SectionID == fast.ID {
			t.Fatalf("a deleted section's server: %+v", s)
		}
	}
	if code, body := f.send(http.MethodDelete, sectionPath(fast.ID), ""); code != http.StatusNotFound {
		t.Fatalf("deleted twice: %d %s", code, body)
	}
	if got := list(""); len(got) != 1 || got[0].ID != games.ID {
		t.Fatalf("after the delete: %+v", got)
	}
	for action, want := range map[string]int{"section.create": 2, "section.update": 1, "section.order": 1, "section.delete": 1} {
		if n := f.audited(action); n != want {
			t.Errorf("%s audited %d times, want %d", action, n, want)
		}
	}
}

// A save of the order that gives the servers sections takes the sections before it writes the
// rows of the hosts, as a host's own write does: a section's deletion takes its row and then
// those of its hosts, and the two must not wait on each other (a deadlock PostgreSQL breaks
// only after deadlock_timeout).
func TestServerOrderLocksTheSectionsFirst(t *testing.T) {
	var mu sync.Mutex
	var queries []string
	f := newHostFixture(t, false, func(d *Deps) {
		d.Inbounds, d.Nodes = domain.NewInbounds(d.Store, nil, d.Now), nil
		traced, err := storetest.WithFault(context.Background(), d.Store, func(q string) error {
			if name, ok := strings.CutPrefix(q, "-- name: "); ok {
				mu.Lock()
				queries = append(queries, strings.Fields(name)[0])
				mu.Unlock()
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { traced.Close() })
		d.Store = traced
	})
	code, body := f.send(http.MethodPost, "/api/v1/sections", `{"name": "Быстрые"}`)
	var fast SectionView
	if code != http.StatusCreated || json.Unmarshal([]byte(body), &fast) != nil {
		t.Fatalf("section: %d %s", code, body)
	}
	code, body = f.do(http.MethodGet, "/api/v1/inbounds/order", "")
	var servers []SubOrderItem
	if code != http.StatusOK || json.Unmarshal([]byte(body), &servers) != nil || len(servers) == 0 {
		t.Fatalf("servers: %d %s", code, body)
	}
	ids, sections := make([]int64, len(servers)), make([]int64, len(servers))
	for i, s := range servers {
		ids[i], sections[i] = s.HostID, fast.ID
	}
	raw, _ := json.Marshal(map[string]any{"host_ids": ids, "section_ids": sections})
	mu.Lock()
	queries = nil
	mu.Unlock()
	if code, body := f.send(http.MethodPut, "/api/v1/inbounds/order", string(raw)); code != http.StatusNoContent {
		t.Fatalf("order: %d %s", code, body)
	}
	mu.Lock()
	defer mu.Unlock()
	locked, written := slices.Index(queries, "LockServerSections"), slices.Index(queries, "SetHostSort")
	if locked < 0 || written < 0 || locked > written {
		t.Fatalf("the sections are taken after the hosts' rows: %q", queries)
	}
}
