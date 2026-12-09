package serve

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"mikan/internal/sub/apps"
	"mikan/internal/sub/model"
	"mikan/internal/sub/routing"
	"mikan/internal/sub/subtest"
)

func text(s string) *string { return &s }

// sectionsJSON is the JSON of an X-Mikan-Sections value; "" for none.
func sectionsJSON(t *testing.T, v string) string {
	t.Helper()
	if v == "" {
		return ""
	}
	raw, ok := strings.CutPrefix(v, "base64:")
	if !ok {
		t.Fatalf("no base64: prefix: %q", v)
	}
	b, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The JSON the app reads, field by field: a renamed field breaks every app out there. A
// format without groups has no main group and no group of a section, null both.
func TestAppSectionsHeader(t *testing.T) {
	if v := (AppSections{V: 1, Main: text("VPN")}).header(); v != "" {
		t.Fatalf("no sections, yet a header: %q", v)
	}
	s := AppSections{V: 1, Main: text("VPN"), Sections: []AppSection{{ID: 3, Name: "Быстрые", Group: text("Быстрые"), Proxies: []string{"🇳🇱 Vision", "🇳🇱 XHTTP"}}}}
	if got, want := sectionsJSON(t, s.header()), `{"v":1,"main":"VPN","sections":[{"id":3,"name":"Быстрые","group":"Быстрые","proxies":["🇳🇱 Vision","🇳🇱 XHTTP"]}]}`; got != want {
		t.Fatalf("JSON:\n got %s\nwant %s", got, want)
	}
	s = AppSections{V: 1, Sections: []AppSection{{ID: 3, Name: "Быстрые", Proxies: []string{"⚡ 🇳🇱 Vision"}}}}
	if got, want := sectionsJSON(t, s.header()), `{"v":1,"main":null,"sections":[{"id":3,"name":"Быстрые","group":null,"proxies":["⚡ 🇳🇱 Vision"]}]}`; got != want {
		t.Fatalf("JSON of no groups:\n got %s\nwant %s", got, want)
	}
}

// The sections of a profile are those it has servers of, in the admin's order, each with its
// servers in the profile's order and its group there; a section of no group in it has null.
func TestAppSectionsOf(t *testing.T) {
	sections := []model.Section{{ID: 5, Name: "Быстрые"}, {ID: 3, Name: "Резерв"}, {ID: 7, Name: "Пустой"}, {ID: 4, Name: "Без группы"}}
	ps := []model.Proxy{{Name: "A"}, {Name: "B", Section: 3}, {Name: "C", Section: 5}, {Name: "D", Section: 3}, {Name: "E", Section: 4}, {Name: "F", Section: 99}}
	gs := routing.Groups{Main: "VPN", Sections: []routing.SectionGroup{{Section: sections[0], Group: "Быстрые"}, {Section: sections[1], Group: "Резерв 2"}}}
	got := appSections(sections, ps, gs)
	want := AppSections{V: 1, Main: text("VPN"), Sections: []AppSection{
		{ID: 5, Name: "Быстрые", Group: text("Быстрые"), Proxies: []string{"C"}},
		{ID: 3, Name: "Резерв", Group: text("Резерв 2"), Proxies: []string{"B", "D"}},
		{ID: 4, Name: "Без группы", Proxies: []string{"E"}},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("sections:\n got %+v\nwant %+v", got, want)
	}
	if got := appSections(sections, ps[:1], gs); got.header() != "" {
		t.Fatalf("no server in a section: %+v", got)
	}
}

// A great many servers in the sections still make a header that fits behind a reverse proxy:
// the server names go first, null all of them, then the last sections; with no section left
// there is no header.
func TestAppSectionsHeaderFits(t *testing.T) {
	s := AppSections{V: 1, Main: text("VPN")}
	for i := range 8 {
		var names []string
		for j := range 15 {
			names = append(names, "🇺🇸 Сервер "+strconv.Itoa(i)+"-"+strconv.Itoa(j)+" VLESS Reality")
		}
		s.Sections = append(s.Sections, AppSection{ID: int64(i + 1), Name: "Раздел " + strconv.Itoa(i), Group: text("Раздел " + strconv.Itoa(i)), Proxies: names})
	}
	v := s.header()
	if len(v) > appSectionsMax {
		t.Fatalf("header of %d bytes, the most is %d", len(v), appSectionsMax)
	}
	var back AppSections
	if err := json.Unmarshal([]byte(sectionsJSON(t, v)), &back); err != nil {
		t.Fatal(err)
	}
	if len(back.Sections) != 8 || *back.Main != "VPN" {
		t.Fatalf("the sections without names fit: %+v", back)
	}
	for _, x := range back.Sections {
		if x.Proxies != nil || x.Group == nil {
			t.Fatalf("names must be null, the group kept: %+v", x)
		}
	}
	if len(s.Sections[0].Proxies) != 15 {
		t.Fatal("header() changed the sections it was given")
	}
	long := strings.Repeat("Раздел с очень длинным названием ", 2)
	s.Sections = nil
	for i := range 40 {
		s.Sections = append(s.Sections, AppSection{ID: int64(i + 1), Name: long, Group: text(long)})
	}
	if v := sectionsJSON(t, s.header()); v == "" || len(s.header()) > appSectionsMax || !strings.Contains(v, `"id":1,`) || strings.Contains(v, `"id":40,`) {
		t.Fatalf("the last sections go: %s", v)
	}
	s.Main = text(strings.Repeat("V", appSectionsMax))
	if v := s.header(); v != "" {
		t.Fatalf("nothing fits, yet a header of %d", len(v))
	}
}

// sectionedSub is a subscription of the default user with the VLESS servers in «Быстрые»,
// whose prefix the formats without groups put in front of their names.
func sectionedSub(t *testing.T) *fakeSub {
	sub := newSub(t, apps.Policy{NoBuiltin: true})
	sub.cfg.Sections = []model.Section{{ID: 5, Name: "Быстрые", Prefix: "⚡ "}, {ID: 7, Name: "Пустой"}}
	sub.inbounds = subtest.Defaults("").Build.Inbounds
	subtest.InSection(sub.inbounds, map[int64]int64{4: 5})
	sub.hosts = []model.Host{{ID: 10, Section: 5}} // the first inbound's, VLESS XHTTP
	return sub
}

// The app that lists "sections" in X-Mikan-Features gets X-Mikan-Sections with its profile in
// every format: the sections of the servers the answer holds, of the groups in Clash and
// sing-box, by the prefixed names in the links and the Xray JSON. Every other request is
// answered header for header as before.
func TestSectionsHeader(t *testing.T) {
	const ua = "mihomo/1.19.32 Mikan/1.5.0"
	for format, want := range map[string]string{
		FormatClash:   `{"v":1,"main":"VPN","sections":[{"id":5,"name":"Быстрые","group":"Быстрые","proxies":["VLESS XHTTP","VLESS Vision"]}]}`,
		FormatSingBox: `{"v":1,"main":"VPN","sections":[{"id":5,"name":"Быстрые","group":"Быстрые","proxies":["VLESS Vision"]}]}`,
		FormatXray:    `{"v":1,"main":null,"sections":[{"id":5,"name":"Быстрые","group":null,"proxies":["⚡ VLESS XHTTP","⚡ VLESS Vision"]}]}`,
		FormatURI:     `{"v":1,"main":null,"sections":[{"id":5,"name":"Быстрые","group":null,"proxies":["⚡ VLESS XHTTP","⚡ VLESS Vision"]}]}`,
	} {
		sub := sectionedSub(t)
		target := "/" + testToken + "?format=" + format
		w := fetchAs(t, sub, http.MethodGet, target, ua, apps.FeaturesHeader, "groups, conn, sections")
		if got := sectionsJSON(t, w.Header().Get(SectionsHeader)); w.Code != 200 || got != want {
			t.Errorf("%s: %d\n got %s\nwant %s", format, w.Code, got, want)
		}
		plain := fetchAs(t, sub, http.MethodGet, target, ua, apps.FeaturesHeader, "groups, conn")
		hd := w.Header().Clone()
		hd.Del(SectionsHeader)
		if !reflect.DeepEqual(plain.Header(), hd) || plain.Body.String() != w.Body.String() {
			t.Errorf("%s: the app that does not ask got another answer:\n%v\n%v", format, plain.Header(), hd)
		}
	}
}

// The servers of a section come after the others in every format, and the formats without
// groups name them with its prefix.
func TestSectionsOrderAndPrefix(t *testing.T) {
	const ua = "mihomo/1.19.32 Mikan/1.5.0"
	for format, want := range map[string][]string{
		FormatClash: {"Hysteria2", "TUIC", "VLESS XHTTP", "VLESS Vision"},
		FormatXray:  {"Hysteria2", "⚡ VLESS XHTTP", "⚡ VLESS Vision"},
		FormatURI:   {"Hysteria2", "TUIC", "⚡ VLESS XHTTP", "⚡ VLESS Vision"},
	} {
		p := previewOf(sectionedSub(t), "/"+testToken+"?format="+format, ua)
		var names []string
		for _, x := range p.Served {
			names = append(names, x.Name)
		}
		if !slices.Equal(names, want) {
			t.Errorf("%s: %q, want %q", format, names, want)
		}
	}
}

// An own template has no group of the sections the panel knows of: its main group and the
// sections' groups are null, the servers are those it holds. A stub, a HEAD and the panel's
// own failure hold no sections, and neither does a profile with no server in one.
func TestSectionsHeaderOnlyWithTheProfile(t *testing.T) {
	const ua = "mihomo/1.19.32 Mikan/1.5.0"
	ask := func(sub *fakeSub, method string) string {
		t.Helper()
		w := fetchAs(t, sub, method, "/"+testToken, ua, apps.FeaturesHeader, "sections")
		return sectionsJSON(t, w.Header().Get(SectionsHeader))
	}
	sub := sectionedSub(t)
	sub.cfg.Templates = []model.Template{{ID: 5, Core: model.CoreMihomo, Default: true, Body: "proxy-groups:\n  - {name: Все, type: select, include-all-proxies: true}\nrules:\n  - MATCH,Все\n"}}
	if got, want := ask(sub, http.MethodGet), `{"v":1,"main":null,"sections":[{"id":5,"name":"Быстрые","group":null,"proxies":["VLESS XHTTP","VLESS Vision"]}]}`; got != want {
		t.Errorf("an own template:\n got %s\nwant %s", got, want)
	}
	if got := ask(sectionedSub(t), http.MethodHead); got != "" {
		t.Errorf("HEAD: %s", got)
	}
	stub := sectionedSub(t)
	stub.keysErr = ErrDeviceLimit
	if got := ask(stub, http.MethodGet); got != "" {
		t.Errorf("a stub: %s", got)
	}
	failing := sectionedSub(t)
	failing.keysErr = errors.New("the database is down")
	if got := ask(failing, http.MethodGet); got != "" {
		t.Errorf("a failure: %s", got)
	}
	none := sectionedSub(t)
	none.inbounds, none.hosts = nil, nil
	if got := ask(none, http.MethodGet); got != "" {
		t.Errorf("no server in a section: %s", got)
	}
}

// A section named as a route's group leaves the route its group and takes a free name, and
// X-Mikan-Sections names the section's group as the profile does, in Clash and in sing-box.
func TestSectionsHeaderNamesTheProfilesGroup(t *testing.T) {
	const ua, route = "mihomo/1.19.32 Mikan/1.5.0", "🤖 ChatGPT · Claude · Gemini"
	for format, section := range map[string][]string{FormatClash: {"VLESS XHTTP", "VLESS Vision"}, FormatSingBox: {"VLESS Vision"}} {
		sub := sectionedSub(t)
		sub.cfg.Sections[0].Name = route
		sub.cfg.Routes = routing.Routes{Services: map[string]string{"ai": "node:1"}}
		w := fetchAs(t, sub, http.MethodGet, "/"+testToken+"?format="+format, ua, apps.FeaturesHeader, "sections")
		var got AppSections
		if err := json.Unmarshal([]byte(sectionsJSON(t, w.Header().Get(SectionsHeader))), &got); err != nil || len(got.Sections) != 1 || got.Sections[0].Group == nil {
			t.Fatalf("%s: %v %+v", format, err, got)
		}
		groups := profileGroups(t, format, w.Body.Bytes())
		group := *got.Sections[0].Group
		if group != route+" 2" || !slices.Equal(groups[group], section) {
			t.Errorf("%s: the section's group %q of %q", format, group, groups[group])
		}
		if members := groups[route]; len(members) < 2 || members[len(members)-1] != "VPN" {
			t.Errorf("%s: the route's group %q", format, members)
		}
	}
}

// profileGroups are the members of the groups of a Clash profile or of a sing-box config by
// the groups' names.
func profileGroups(t *testing.T, format string, body []byte) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	if format == FormatSingBox {
		var cfg struct {
			Outbounds []struct {
				Tag       string   `json:"tag"`
				Outbounds []string `json:"outbounds"`
			} `json:"outbounds"`
		}
		if err := json.Unmarshal(body, &cfg); err != nil {
			t.Fatal(err)
		}
		for _, o := range cfg.Outbounds {
			out[o.Tag] = o.Outbounds
		}
		return out
	}
	var cfg struct {
		Groups []struct {
			Name    string   `yaml:"name"`
			Proxies []string `yaml:"proxies"`
		} `yaml:"proxy-groups"`
	}
	if err := yaml.Unmarshal(body, &cfg); err != nil {
		t.Fatal(err)
	}
	for _, g := range cfg.Groups {
		out[g.Name] = g.Proxies
	}
	return out
}

// The preview of a profile of groups tells of a section whose group takes another name, a
// server having its own.
func TestPreviewTellsOfARenamedSection(t *testing.T) {
	sub := newSub(t, apps.Policy{NoBuiltin: true})
	sub.cfg.Sections = []model.Section{{ID: 5, Name: "TUIC"}}
	sub.hosts = []model.Host{{ID: 10, Section: 5}}
	for format, core := range map[string]string{FormatClash: "mihomo", FormatSingBox: "singbox"} {
		p := previewOf(sub, "/"+testToken+"?format="+format, "mihomo/1.19.32")
		if want := (model.Note{Core: core, Subject: "TUIC", Code: routing.NoteSectionRenamed}); !slices.Contains(p.Notes, want) {
			t.Errorf("%s: %+v", format, p.Notes)
		}
	}
}

// A server's section is out of the servers' fingerprint (X-Mikan-Conn): the same servers in the
// same order are the same connections in a section or in none. The order is the profile's, and
// a server that moves to another section moves in it.
func TestConnFingerprintLeavesTheSectionOut(t *testing.T) {
	ps := subtest.Defaults("").Proxies()
	in := slices.Clone(ps)
	for i := range in {
		in[i].Section = int64(i + 1)
	}
	if ConnFingerprint(ps) != ConnFingerprint(in) || ConnFingerprint(ps) == ConnFingerprint(ps[1:]) {
		t.Fatalf("sections: %s, none: %s", ConnFingerprint(in), ConnFingerprint(ps))
	}
}
