package subsrc

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"mikan/internal/panel/store/db"
	submodel "mikan/internal/sub/model"

	"go.yaml.in/yaml/v3"
)

// The page's blocks: the servers in no section first, then each section that has some in the
// sections' order, every block in the profile's order; a section the config does not have is
// none, and with no server in a section there are no blocks.
func TestSectionBlocks(t *testing.T) {
	ps := []submodel.Proxy{{Name: "a"}, {Name: "b", Section: 5}, {Name: "c", Section: 7}, {Name: "d", Section: 5}, {Name: "e", Section: 9}, {Name: "f"}}
	sections := []submodel.Section{{ID: 7, Name: "Игры"}, {ID: 5, Name: "Быстрые"}, {ID: 8, Name: "Пустой"}}
	got := sectionBlocks(ps, sections)
	want := []SectionInfo{{Name: "", Servers: []string{"a", "e", "f"}}, {Name: "Игры", Servers: []string{"c"}}, {Name: "Быстрые", Servers: []string{"b", "d"}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("blocks:\n%+v\nwant %+v", got, want)
	}
	if got := sectionBlocks(ps[2:3], sections); !reflect.DeepEqual(got, []SectionInfo{{Name: "Игры", Servers: []string{"c"}}}) {
		t.Errorf("every server in a section, no block without a heading: %+v", got)
	}
	if got := sectionBlocks(ps[4:], sections); got != nil {
		t.Errorf("no server in a section: %+v", got)
	}
	if got := sectionBlocks(nil, sections); got != nil {
		t.Errorf("no servers: %+v", got)
	}
}

// The page's /info puts the subscriber's servers in blocks by their sections (#347), named as
// in the profile its app gets (the subscriber's values in them, a repeated name numbered as
// there) and in its order; a section with none of its servers, or only with ones it is not
// shown, has no block, and without a server in a section there are no blocks: the page lists
// the locations.
func TestInfoSections(t *testing.T) {
	e := reachSetup(t)
	q := e.st.Q
	info := func() (Info, string) {
		t.Helper()
		w := httptest.NewRecorder()
		e.h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/"+e.user.SubToken+"/info", nil))
		var out Info
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatalf("info: %d %s", w.Code, w.Body)
		}
		return out, w.Body.String()
	}
	section := func(name string) db.ServerSection {
		t.Helper()
		s, err := q.CreateServerSection(e.ctx, db.CreateServerSectionParams{Name: name, Prefix: "⚡ ", CreatedAt: 1})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	put := func(host int64, s db.ServerSection) {
		t.Helper()
		if _, err := e.st.DB.ExecContext(e.ctx, "UPDATE inbound_hosts SET section_id = $1 WHERE id = $2", s.ID, host); err != nil {
			t.Fatal(err)
		}
	}

	// A node with a name is a location of the page's.
	if _, err := e.st.DB.ExecContext(e.ctx, "UPDATE nodes SET name = '🇳🇱 Нидерланды' WHERE id = 1"); err != nil {
		t.Fatal(err)
	}
	fast, games, empty := section("Быстрые"), section("Игры"), section("Пустой")
	if got, raw := info(); got.Sections != nil || strings.Contains(raw, `"sections"`) || len(got.Locations) == 0 {
		t.Fatalf("sections without servers: %s", raw)
	}
	served := e.served(e.user)
	if len(served) < 3 {
		t.Fatalf("servers: %+v", served)
	}
	first, last := served[0], served[len(served)-1]
	// The first server and one of those in no section share a name: which of the two is
	// numbered is the profile's order to say, the sections' order once they have one.
	if _, err := e.st.DB.ExecContext(e.ctx, "UPDATE inbound_hosts SET name = 'Игровой · {days}' WHERE id IN ($1, $2)", first.Host, served[1].Host); err != nil {
		t.Fatal(err)
	}
	put(first.Host, games)
	put(last.Host, fast)
	// A server of the empty section the subscriber is not shown.
	if _, err := q.AddInboundHost(e.ctx, db.AddInboundHostParams{InboundID: first.Inbound, Address: "late.example.com", States: []string{"expired"},
		SectionID: sql.NullInt64{Int64: empty.ID, Valid: true}}); err != nil {
		t.Fatal(err)
	}

	served = e.served(e.user)
	sectionOf := map[int64]int64{first.Host: games.ID, last.Host: fast.ID}
	var none, inFast, inGames []string
	for _, p := range served {
		switch sectionOf[p.Host] {
		case fast.ID:
			inFast = append(inFast, p.Name)
		case games.ID:
			inGames = append(inGames, p.Name)
		default:
			none = append(none, p.Name)
		}
	}
	if len(inGames) != 1 || !strings.HasPrefix(inGames[0], "Игровой · 30") {
		t.Fatalf("the profile's name of the server with the subscriber's values: %q", inGames)
	}
	want := []SectionInfo{{Name: "", Servers: none}, {Name: "Быстрые", Servers: inFast}, {Name: "Игры", Servers: inGames}}
	got, raw := info()
	if !reflect.DeepEqual(got.Sections, want) {
		t.Fatalf("blocks:\n%+v\nwant %+v", got.Sections, want)
	}
	if len(got.Locations) == 0 || strings.Contains(raw, "⚡") {
		t.Fatalf("the locations stay and no prefix is shown: %s", raw)
	}
}

// The panel's own views of the servers take their sections as the profiles do: the order of
// the servers names a repeated name as the profile numbers it, the servers of no section
// first, and the start of an own Clash template gives each section a group that asks for its
// servers.
func TestSamplesKeepTheSections(t *testing.T) {
	e := reachSetup(t)
	served := e.served(e.user)
	first, second := served[0], served[1]
	if _, err := e.st.DB.ExecContext(e.ctx, "UPDATE inbound_hosts SET name = 'Общий' WHERE id IN ($1, $2)", first.Host, second.Host); err != nil {
		t.Fatal(err)
	}
	fast, err := e.st.Q.CreateServerSection(e.ctx, db.CreateServerSectionParams{Name: "Быстрые", Prefix: "⚡ ", CreatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	// The first server goes to the section, after the second one, which is in none.
	if _, err := e.st.DB.ExecContext(e.ctx, "UPDATE inbound_hosts SET section_id = $1 WHERE id = $2", fast.ID, first.Host); err != nil {
		t.Fatal(err)
	}

	names, err := e.h.ServerNames(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if names[second.Host] != "Общий" || names[first.Host] != "Общий 2" {
		t.Fatalf("the names of the order: %q and %q, want the one of no section unnumbered", names[second.Host], names[first.Host])
	}

	p, err := e.h.PreviewTemplate(e.ctx, TemplatePreview{Core: submodel.CoreMihomo, Starter: true})
	if err != nil {
		t.Fatal(err)
	}
	var starter struct {
		Groups []struct {
			Name  string         `yaml:"name"`
			Mikan map[string]any `yaml:"mikan"`
		} `yaml:"proxy-groups"`
	}
	if err := yaml.Unmarshal(p.Profile, &starter); err != nil {
		t.Fatal(err)
	}
	asks := map[string]string{}
	for _, g := range starter.Groups {
		asks[g.Name] = fmt.Sprint(g.Mikan["sections"])
	}
	if asks["Быстрые"] != "[Быстрые]" || asks["VPN"] != "[0]" {
		t.Fatalf("the starter's asks of sections: %q\n%s", asks, p.Profile)
	}
}
