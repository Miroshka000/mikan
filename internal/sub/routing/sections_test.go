package routing

import (
	"slices"
	"testing"

	"mikan/internal/sub/model"
)

// A section of servers (#347) is a select group of its own after the countries, of its
// servers in their order, and the main group picks it in place of them: the main group is
// the automatic choice, the countries, the servers of no section, then the sections. The
// automatic choice, the countries, the routes and PROXY are as they were. A section the
// client has no servers of has no group, nor has one of no valid name, whose servers stay in
// the main group.
func TestSectionGroups(t *testing.T) {
	ps := []model.Proxy{
		{Name: "🇳🇱 VLESS", Node: 1}, {Name: "🇺🇸 VLESS", Node: 2},
		{Name: "🇳🇱 TUIC", Node: 1, Section: 5}, {Name: "🇺🇸 TUIC", Node: 2, Section: 5},
		{Name: "🇳🇱 Hysteria2", Node: 1, Section: 3}, {Name: "🇺🇸 Hysteria2", Node: 2, Section: 4},
	}
	nodes := []model.Node{{ID: 1, Name: "🇳🇱 Нидерланды"}, {ID: 2, Name: "🇺🇸 США"}}
	sections := []model.Section{{ID: 5, Name: "Быстрые", Prefix: "⚡ "}, {ID: 3, Name: "Резерв"}, {ID: 4, Name: "Без, имени"}, {ID: 9, Name: "Пустой"}}
	g := model.GroupNames{Main: "VPN", Auto: "Авто"}
	in := NewIntent(RUDirect, nil, Routes{Services: map[string]string{"ai": nodeTarget(2)}})
	gs := BuildGroups(ps, nodes, sections, g, Servers{}, Balance{Type: model.URLTest}, in.Routes, nil, "en")
	byName := map[string]model.Group{}
	var names []string
	for _, x := range gs.List {
		byName[x.Name] = x
		names = append(names, x.Name)
	}
	if !slices.Equal(names, []string{"VPN", "Авто", "🇳🇱 Нидерланды", "🇺🇸 США", "Быстрые", "Резерв", "🤖 ChatGPT · Claude · Gemini", "PROXY"}) {
		t.Fatalf("groups: %q", names)
	}
	for name, members := range map[string][]string{
		"VPN":                         {"Авто", "🇳🇱 Нидерланды", "🇺🇸 США", "🇳🇱 VLESS", "🇺🇸 VLESS", "🇺🇸 Hysteria2", "Быстрые", "Резерв"},
		"Авто":                        {"🇳🇱 VLESS", "🇺🇸 VLESS", "🇳🇱 TUIC", "🇺🇸 TUIC", "🇳🇱 Hysteria2", "🇺🇸 Hysteria2"},
		"🇺🇸 США":                      {"🇺🇸 VLESS", "🇺🇸 TUIC", "🇺🇸 Hysteria2"},
		"Быстрые":                     {"🇳🇱 TUIC", "🇺🇸 TUIC"},
		"Резерв":                      {"🇳🇱 Hysteria2"},
		"🤖 ChatGPT · Claude · Gemini": {"🇺🇸 VLESS", "🇺🇸 TUIC", "🇺🇸 Hysteria2", "VPN"},
	} {
		if !slices.Equal(byName[name].Members, members) {
			t.Errorf("%s: %q, want %q", name, byName[name].Members, members)
		}
	}
	if x := byName["Быстрые"]; x.Type != model.Select || x.Hidden {
		t.Errorf("a section's group: %+v", x)
	}
	want := []SectionGroup{{Section: sections[0], Group: "Быстрые"}, {Section: sections[1], Group: "Резерв"}}
	if !slices.Equal(gs.Sections, want) {
		t.Fatalf("sections: %+v", gs.Sections)
	}
	if notes := gs.SectionNotes("mihomo"); len(notes) != 0 {
		t.Fatalf("notes of sections named as they are: %+v", notes)
	}

	// Without sections, or with servers of none, the groups are what they were.
	plain := BuildGroups(ps[:2], nodes, nil, g, Servers{}, Balance{Type: model.URLTest}, in.Routes, nil, "en")
	if !slices.Equal(plain.List[0].Members, []string{"Авто", "🇳🇱 Нидерланды", "🇺🇸 США", "🇳🇱 VLESS", "🇺🇸 VLESS"}) || len(plain.List) != 6 || plain.Sections != nil {
		t.Fatalf("no sections: %+v", plain.List)
	}
}

// A section's group takes the first free name, a number after the section's, when a proxy,
// the main group, the automatic choice, PROXY, a country, a route's or an own rule's group or a
// section before it has its name, in any case: a route and a target of the own rules keep their
// groups, and the apps the servers picked in them. The groups of the sections stay after the
// countries. The preview tells of each section whose group is named otherwise.
func TestSectionGroupNamesTaken(t *testing.T) {
	ps := []model.Proxy{
		{Name: "Fast", Node: 1, Section: 1}, {Name: "🇳🇱 VLESS", Node: 1, Section: 2}, {Name: "🇺🇸 VLESS", Node: 2, Section: 3},
		{Name: "🇺🇸 TUIC", Node: 2, Section: 4}, {Name: "🇺🇸 Hysteria2", Node: 2, Section: 5}, {Name: "🇺🇸 Trojan", Node: 2, Section: 6},
		{Name: "🇳🇱 TUIC", Node: 1, Section: 7}, {Name: "🇳🇱 Trojan", Node: 1, Section: 8},
	}
	nodes := []model.Node{{ID: 1, Name: "🇳🇱 Нидерланды"}, {ID: 2, Name: "🇺🇸 США"}}
	sections := []model.Section{{ID: 1, Name: "fast"}, {ID: 2, Name: "vpn"}, {ID: 3, Name: "🇺🇸 США"}, {ID: 4, Name: "PROXY"},
		{ID: 5, Name: "fast 2"}, {ID: 6, Name: "🤖 ChatGPT · Claude · Gemini"}, {ID: 7, Name: "АВТО"}, {ID: 8, Name: "📌 🇳🇱 Нидерланды"}}
	g := model.GroupNames{Main: "VPN", Auto: "Авто"}
	own, err := ParseRules("DOMAIN,a.com,node:1", g)
	if err != nil {
		t.Fatal(err)
	}
	in := NewIntent(RUDirect, own, Routes{Services: map[string]string{"ai": nodeTarget(2)}})
	gs := BuildGroups(ps, nodes, sections, g, Servers{}, Balance{Type: model.URLTest}, in.Routes, in.Own, "en")
	var got []string
	for _, x := range gs.Sections {
		got = append(got, x.Group)
	}
	if !slices.Equal(got, []string{"fast 2", "vpn 2", "🇺🇸 США 2", "PROXY 2", "fast 2 2", "🤖 ChatGPT · Claude · Gemini 2", "АВТО 2", "📌 🇳🇱 Нидерланды 2"}) {
		t.Fatalf("groups of the sections: %q", got)
	}
	if to := gs.Of(in.Routes[0].To, 0); to != "🤖 ChatGPT · Claude · Gemini" {
		t.Fatalf("the route: %q", to)
	}
	if to := gs.Of(in.Own[0].To, -1); to != "📌 🇳🇱 Нидерланды" {
		t.Fatalf("the own rule: %q", to)
	}
	var names []string
	for _, x := range gs.List {
		names = append(names, x.Name)
	}
	if want := append(append([]string{"VPN", "Авто", "🇳🇱 Нидерланды", "🇺🇸 США"}, got...), "🤖 ChatGPT · Claude · Gemini", "📌 🇳🇱 Нидерланды", "PROXY"); !slices.Equal(names, want) {
		t.Fatalf("groups: %q\nwant %q", names, want)
	}
	if main := gs.List[0].Members; !slices.Equal(main, append([]string{"Авто", "🇳🇱 Нидерланды", "🇺🇸 США"}, got...)) {
		t.Fatalf("the main group: %q", main)
	}
	var subjects []string
	for _, n := range gs.SectionNotes("singbox") {
		if n.Core != "singbox" || n.Code != NoteSectionRenamed {
			t.Fatalf("note: %+v", n)
		}
		subjects = append(subjects, n.Subject)
	}
	if !slices.Equal(subjects, []string{"fast", "vpn", "🇺🇸 США", "PROXY", "fast 2", "🤖 ChatGPT · Claude · Gemini", "АВТО", "📌 🇳🇱 Нидерланды"}) {
		t.Fatalf("notes: %q", subjects)
	}
}
