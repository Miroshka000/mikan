package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/subsrc"
)

// sectionsPanel is the seeded panel of the sections' tests: its admin signed in, and a client
// on the Standard plan.
type sectionsPanel struct {
	*harness
	user db.User
	csrf map[string]string
	api  string
}

// orderItem is a server of the order of the servers (GET /api/v1/inbounds/order).
type orderItem struct {
	HostID    int64  `json:"host_id"`
	InboundID int64  `json:"inbound_id"`
	SectionID int64  `json:"section_id"`
	Name      string `json:"name"`
}

func newSectionsPanel(t *testing.T) sectionsPanel {
	t.Helper()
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
	return sectionsPanel{harness: h, user: u, csrf: map[string]string{"X-CSRF-Token": h.csrf}, api: "/" + adminPath + "/api/v1"}
}

// section makes a section of servers over the API and is its id.
func (p sectionsPanel) section(name, prefix string) int64 {
	p.t.Helper()
	resp, body := p.do(http.MethodPost, p.api+"/sections", map[string]any{"name": name, "prefix": prefix}, p.csrf)
	var s struct {
		ID int64 `json:"id"`
	}
	if resp.StatusCode != http.StatusCreated || json.Unmarshal(body, &s) != nil || s.ID == 0 {
		p.t.Fatalf("section: %d %s", resp.StatusCode, body)
	}
	return s.ID
}

// servers are the servers of the subscriptions in the clients' order.
func (p sectionsPanel) servers() []orderItem {
	p.t.Helper()
	resp, body := p.do(http.MethodGet, p.api+"/inbounds/order", nil, nil)
	var out []orderItem
	if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &out) != nil {
		p.t.Fatalf("order: %d %s", resp.StatusCode, body)
	}
	return out
}

// order saves the order of the servers ids with the section of each side by side.
func (p sectionsPanel) order(ids, sections []int64) {
	p.t.Helper()
	if resp, body := p.do(http.MethodPut, p.api+"/inbounds/order", map[string]any{"host_ids": ids, "section_ids": sections}, p.csrf); resp.StatusCode != http.StatusNoContent {
		p.t.Fatalf("order with sections: %d %s", resp.StatusCode, body)
	}
}

// fetch is the client's subscription at query, asked with hdr. The panel keeps the server list
// for a few seconds; here the clock moves on.
func (p sectionsPanel) fetch(query string, hdr map[string]string) (*http.Response, []byte) {
	p.t.Helper()
	p.advance(time.Minute)
	resp, body := p.do(http.MethodGet, "/"+subPath+"/"+p.user.SubToken+query, nil, hdr)
	if resp.StatusCode != http.StatusOK {
		p.t.Fatalf("subscription %q: %d %s", query, resp.StatusCode, body)
	}
	return resp, body
}

// info is what the client's page shows.
func (p sectionsPanel) info() subsrc.Info {
	p.t.Helper()
	_, body := p.fetch("/info", nil)
	var out subsrc.Info
	if err := json.Unmarshal(body, &out); err != nil {
		p.t.Fatalf("info: %v %s", err, body)
	}
	return out
}

// clashProfile is the proxies and the groups of a Clash profile.
type clashProfile struct {
	Proxies []struct {
		Name string `yaml:"name"`
	} `yaml:"proxies"`
	Groups []struct {
		Name    string   `yaml:"name"`
		Proxies []string `yaml:"proxies"`
	} `yaml:"proxy-groups"`
}

// The admin makes a section of servers (#347) and puts servers in it, with the order of the
// servers and with a new address for clients; the client's page then gets its servers in
// blocks, the others first, then the section's, named as in the client's Clash profile and in
// its order. The section deleted, the page lists the locations alone again.
func TestServerSections(t *testing.T) {
	p := newSectionsPanel(t)
	fast := p.section("Быстрые", "⚡ ")
	// proxies are the names of the client's Clash profile's proxies, in their order.
	proxies := func() ([]string, map[string]bool) {
		t.Helper()
		_, body := p.fetch("", map[string]string{"User-Agent": "mihomo/1.19.32"})
		var cfg clashProfile
		if err := yaml.Unmarshal(body, &cfg); err != nil {
			t.Fatalf("clash profile: %v %s", err, body)
		}
		names, seen := make([]string, len(cfg.Proxies)), map[string]bool{}
		for i, x := range cfg.Proxies {
			names[i], seen[x.Name] = x.Name, true
		}
		return names, seen
	}
	if got := p.info(); got.Sections != nil {
		t.Fatalf("a section without servers: %+v", got.Sections)
	}

	// The last server goes to the section with the order of the servers.
	servers := p.servers()
	if len(servers) < 3 {
		t.Fatalf("servers: %+v", servers)
	}
	ids, sections := make([]int64, len(servers)), make([]int64, len(servers))
	for i, s := range servers {
		ids[i] = s.HostID
	}
	sections[len(sections)-1] = fast
	p.order(ids, sections)
	// And a new address of the first server's protocol goes there with its own section_id.
	first := servers[0]
	resp, body := p.do(http.MethodPost, p.api+"/inbounds/"+strconv.FormatInt(first.InboundID, 10)+"/hosts",
		map[string]any{"address": "cdn.example.com", "port": 0, "sni": "", "host": "", "fingerprint": "", "name": "Через CDN", "section_id": fast}, p.csrf)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("add host: %d %s", resp.StatusCode, body)
	}

	names, seen := proxies()
	got := p.info()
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

	if resp, body := p.do(http.MethodDelete, p.api+"/sections/"+strconv.FormatInt(fast, 10), nil, p.csrf); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete: %d %s", resp.StatusCode, body)
	}
	after := p.info()
	if after.Sections != nil || !reflect.DeepEqual(after.Locations, locations) {
		t.Fatalf("after the section is gone: %+v, locations %q (were %q)", after.Sections, after.Locations, locations)
	}
	for _, s := range p.servers() {
		if s.SectionID != 0 {
			t.Fatalf("a server of the deleted section: %+v", s)
		}
	}
}

// The sections reach the apps whole: made, ordered and given servers over the API, they are a
// select group each in the Clash profile, after the others, and the main group picks the servers
// of none and then the sections; an app that asks for them with X-Mikan-Features gets
// X-Mikan-Sections of the profile, one that does not gets none; the links name a section's
// servers with its prefix; and the page shows the blocks named as in the Clash profile.
func TestServerSectionsReachTheApps(t *testing.T) {
	p := newSectionsPanel(t)
	fast, games := p.section("Быстрые", "⚡ "), p.section("Игры", "")
	if resp, body := p.do(http.MethodPut, p.api+"/sections/order", map[string]any{"ids": []int64{games, fast}}, p.csrf); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("the sections' order: %d %s", resp.StatusCode, body)
	}
	// VLESS Vision goes to «Быстрые», VLESS XHTTP to «Игры»: the links carry both.
	servers := p.servers()
	ids, sections := make([]int64, len(servers)), make([]int64, len(servers))
	for i, s := range servers {
		ids[i] = s.HostID
		switch s.Name {
		case "VLESS Vision":
			sections[i] = fast
		case "VLESS XHTTP":
			sections[i] = games
		}
	}
	if !slices.Contains(sections, fast) || !slices.Contains(sections, games) || len(servers) < 3 {
		t.Fatalf("servers: %+v", servers)
	}
	p.order(ids, sections)

	const ua = "mihomo/1.19.32"
	asks := map[string]string{"User-Agent": ua, "X-Mikan-Features": "groups, sections"}
	resp, body := p.fetch("", asks)
	var clash clashProfile
	if err := yaml.Unmarshal(body, &clash); err != nil {
		t.Fatalf("clash profile: %v %s", err, body)
	}
	names := make([]string, len(clash.Proxies))
	for i, x := range clash.Proxies {
		names[i] = x.Name
	}
	n := len(names)
	none := names[:n-2]
	if n < 3 || names[n-2] != "VLESS XHTTP" || names[n-1] != "VLESS Vision" {
		t.Fatalf("the servers of none, then «Игры», then «Быстрые»: %q", names)
	}
	groups := map[string][]string{}
	var order []string
	for _, g := range clash.Groups {
		groups[g.Name], order = g.Proxies, append(order, g.Name)
	}
	main, auto := order[0], groups[order[0]][0]
	if !slices.Equal(order[2:4], []string{"Игры", "Быстрые"}) || !slices.Equal(groups["Игры"], []string{"VLESS XHTTP"}) || !slices.Equal(groups["Быстрые"], []string{"VLESS Vision"}) {
		t.Fatalf("the sections' groups: %q %q", order, groups)
	}
	if want := append(append([]string{auto}, none...), "Игры", "Быстрые"); !slices.Equal(groups[main], want) {
		t.Fatalf("the main group %q: %q, want %q", main, groups[main], want)
	}
	if len(groups[auto]) != n {
		t.Fatalf("the automatic choice keeps every server: %q", groups[auto])
	}
	want := `{"v":1,"main":"` + main + `","sections":[{"id":` + strconv.FormatInt(games, 10) + `,"name":"Игры","group":"Игры","proxies":["VLESS XHTTP"]},` +
		`{"id":` + strconv.FormatInt(fast, 10) + `,"name":"Быстрые","group":"Быстрые","proxies":["VLESS Vision"]}]}`
	if got := appSections(t, resp); got != want {
		t.Fatalf("X-Mikan-Sections of the Clash profile:\n got %s\nwant %s", got, want)
	}
	if plain, _ := p.fetch("", map[string]string{"User-Agent": ua, "X-Mikan-Features": "groups"}); plain.Header.Get("X-Mikan-Sections") != "" {
		t.Fatal("an app that does not ask got the sections")
	}

	resp, body = p.fetch("?format=uri", asks)
	links := linkNames(t, body)
	if !slices.Contains(links, "⚡ VLESS Vision") || !slices.Contains(links, "VLESS XHTTP") || slices.Contains(links, "VLESS Vision") {
		t.Fatalf("the links' names: %q", links)
	}
	want = `{"v":1,"main":null,"sections":[{"id":` + strconv.FormatInt(games, 10) + `,"name":"Игры","group":null,"proxies":["VLESS XHTTP"]},` +
		`{"id":` + strconv.FormatInt(fast, 10) + `,"name":"Быстрые","group":null,"proxies":["⚡ VLESS Vision"]}]}`
	if got := appSections(t, resp); got != want {
		t.Fatalf("X-Mikan-Sections of the links:\n got %s\nwant %s", got, want)
	}

	blocks := []subsrc.SectionInfo{{Name: "", Servers: none}, {Name: "Игры", Servers: []string{"VLESS XHTTP"}}, {Name: "Быстрые", Servers: []string{"VLESS Vision"}}}
	if got := p.info().Sections; !reflect.DeepEqual(got, blocks) {
		t.Fatalf("the page's blocks:\n got %+v\nwant %+v", got, blocks)
	}
}

// appSections is the JSON of the X-Mikan-Sections of resp; "" without it.
func appSections(t *testing.T, resp *http.Response) string {
	t.Helper()
	v := resp.Header.Get("X-Mikan-Sections")
	if v == "" {
		return ""
	}
	raw, ok := strings.CutPrefix(v, "base64:")
	b, err := base64.StdEncoding.DecodeString(raw)
	if !ok || err != nil {
		t.Fatalf("X-Mikan-Sections: %q %v", v, err)
	}
	return string(b)
}

// linkNames are the names of the share links of a base64 subscription.
func linkNames(t *testing.T, body []byte) []string {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(string(body))
	if err != nil {
		t.Fatalf("links: %v %s", err, body)
	}
	var out []string
	for _, line := range strings.Fields(string(raw)) {
		_, frag, _ := strings.Cut(line, "#")
		name, err := url.PathUnescape(frag)
		if err != nil {
			t.Fatalf("link %q: %v", line, err)
		}
		out = append(out, name)
	}
	return out
}
