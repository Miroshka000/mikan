package app

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/subsrc"
)

// The admin makes a section of servers (#347) and puts servers in it, with the order of the
// servers and with a new address for clients; the client's page then gets its servers in
// blocks, the others first, then the section's, named as in the client's Clash profile and in
// its order. The section deleted, the page lists the locations alone again.
func TestServerSections(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	if err := domain.Seed(ctx, h.st, h.now); err != nil {
		t.Fatal(err)
	}
	set := settings.New(h.st.Q)
	for k, v := range map[string]any{settings.KeyPublicHost: "203.0.113.10", settings.KeyPanelPort: 21355} {
		if err := settings.Set(ctx, set, k, v); err != nil {
			t.Fatal(err)
		}
	}
	tariffs, err := h.st.Q.ListTariffs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	clock := func() time.Time { return h.now }
	u, err := domain.NewUsers(h.st, domain.NewPool(h.st, clock), noChanges{}, clock).Create(ctx, domain.CreateInput{Name: "a", TariffID: tariffs[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	if resp, _ := h.login(password, ""); resp.StatusCode != http.StatusOK {
		t.Fatal("login")
	}
	csrf := map[string]string{"X-CSRF-Token": h.csrf}
	api := "/" + adminPath + "/api/v1"

	resp, body := h.do(http.MethodPost, api+"/sections", map[string]any{"name": "Быстрые", "prefix": "⚡ "}, csrf)
	var fast struct {
		ID int64 `json:"id"`
	}
	if resp.StatusCode != http.StatusCreated || json.Unmarshal(body, &fast) != nil || fast.ID == 0 {
		t.Fatalf("section: %d %s", resp.StatusCode, body)
	}
	type item struct {
		HostID    int64 `json:"host_id"`
		InboundID int64 `json:"inbound_id"`
		SectionID int64 `json:"section_id"`
	}
	list := func() []item {
		t.Helper()
		resp, body := h.do(http.MethodGet, api+"/inbounds/order", nil, nil)
		var out []item
		if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &out) != nil {
			t.Fatalf("order: %d %s", resp.StatusCode, body)
		}
		return out
	}
	// proxies are the names of the client's Clash profile's proxies, in their order, by host.
	proxies := func() ([]string, map[string]bool) {
		t.Helper()
		// The panel keeps the server list for a few seconds; here the clock moves on.
		h.advance(time.Minute)
		resp, body := h.do(http.MethodGet, "/"+subPath+"/"+u.SubToken, nil, map[string]string{"User-Agent": "mihomo/1.19.32"})
		var cfg struct {
			Proxies []struct {
				Name string `yaml:"name"`
			} `yaml:"proxies"`
		}
		if resp.StatusCode != http.StatusOK || yaml.Unmarshal(body, &cfg) != nil {
			t.Fatalf("clash profile: %d %s", resp.StatusCode, body)
		}
		names, seen := make([]string, len(cfg.Proxies)), map[string]bool{}
		for i, p := range cfg.Proxies {
			names[i], seen[p.Name] = p.Name, true
		}
		return names, seen
	}
	info := func() subsrc.Info {
		t.Helper()
		h.advance(time.Minute)
		resp, body := h.do(http.MethodGet, "/"+subPath+"/"+u.SubToken+"/info", nil, nil)
		var out subsrc.Info
		if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &out) != nil {
			t.Fatalf("info: %d %s", resp.StatusCode, body)
		}
		return out
	}
	if got := info(); got.Sections != nil {
		t.Fatalf("a section without servers: %+v", got.Sections)
	}

	// The last server goes to the section with the order of the servers.
	servers := list()
	if len(servers) < 3 {
		t.Fatalf("servers: %+v", servers)
	}
	ids, sections := make([]int64, len(servers)), make([]int64, len(servers))
	for i, s := range servers {
		ids[i] = s.HostID
	}
	sections[len(sections)-1] = fast.ID
	if resp, body := h.do(http.MethodPut, api+"/inbounds/order", map[string]any{"host_ids": ids, "section_ids": sections}, csrf); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("order with sections: %d %s", resp.StatusCode, body)
	}
	// And a new address of the first server's protocol goes there with its own section_id.
	first := servers[0]
	resp, body = h.do(http.MethodPost, api+"/inbounds/"+strconv.FormatInt(first.InboundID, 10)+"/hosts",
		map[string]any{"address": "cdn.example.com", "port": 0, "sni": "", "host": "", "fingerprint": "", "name": "Через CDN", "section_id": fast.ID}, csrf)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("add host: %d %s", resp.StatusCode, body)
	}

	names, seen := proxies()
	got := info()
	if len(got.Sections) != 2 || got.Sections[0].Name != "" || got.Sections[1].Name != "Быстрые" {
		t.Fatalf("blocks: %+v", got.Sections)
	}
	none, inFast := got.Sections[0].Servers, got.Sections[1].Servers
	if len(inFast) != 2 || !slices.Contains(inFast, "Через CDN") || len(none) != len(names)-2 {
		t.Fatalf("the section's servers: %q, the others %q", inFast, none)
	}
	for _, name := range append(append([]string{}, none...), inFast...) {
		if !seen[name] {
			t.Fatalf("%q is no proxy of the profile %q", name, names)
		}
	}
	// Each block in the profile's order.
	at := map[string]int{}
	for i, n := range names {
		at[n] = i
	}
	for _, block := range got.Sections {
		for i := 1; i < len(block.Servers); i++ {
			if at[block.Servers[i-1]] > at[block.Servers[i]] {
				t.Fatalf("block %q out of the profile's order: %q in %q", block.Name, block.Servers, names)
			}
		}
	}
	locations := got.Locations

	if resp, body := h.do(http.MethodDelete, api+"/sections/"+strconv.FormatInt(fast.ID, 10), nil, csrf); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete: %d %s", resp.StatusCode, body)
	}
	after := info()
	if after.Sections != nil || !reflect.DeepEqual(after.Locations, locations) {
		t.Fatalf("after the section is gone: %+v, locations %q (were %q)", after.Sections, after.Locations, locations)
	}
	for _, s := range list() {
		if s.SectionID != 0 {
			t.Fatalf("a server of the deleted section: %+v", s)
		}
	}
}
