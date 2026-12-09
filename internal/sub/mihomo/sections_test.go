package mihomo

import (
	"fmt"
	"maps"
	"slices"
	"testing"

	"mikan/internal/sub/model"
	"mikan/internal/sub/routing"
	"mikan/internal/sub/subtest"
)

// A section of servers (#347) is a select group of its own in the Clash profile, after the
// countries, and the main group picks it in place of its servers: first the servers of no
// section, then the sections. The automatic choice and the countries keep every server, a
// section the client has no servers of has no group, and mihomo loads the profile.
func TestSectionsInTheProfile(t *testing.T) {
	prof := profileOf(subtest.Sectioned())
	raw, err := Render(prof, model.GroupNames{}, routing.All)
	if err != nil {
		t.Fatal(err)
	}
	v := readProfile(t, raw)
	byName := map[string][]string{}
	var names []string
	for _, g := range v.Groups {
		byName[g.Name] = g.Proxies
		names = append(names, g.Name)
	}
	if !slices.Equal(names, []string{"VPN", "Авто", "🇳🇱 Нидерланды", "🇺🇸 США", "Быстрые", "Резерв", "PROXY"}) {
		t.Fatalf("groups: %q", names)
	}
	for name, members := range map[string][]string{
		"VPN": {"Авто", "🇳🇱 Нидерланды", "🇺🇸 США", "🇳🇱 VLESS XHTTP", "🇳🇱 TUIC", "🇳🇱 Trojan", "🇳🇱 AnyTLS", "🇳🇱 VLESS gRPC",
			"🇺🇸 Hysteria2", "🇺🇸 VLESS Vision", "Быстрые", "Резерв"},
		"Быстрые": {"🇳🇱 VLESS Vision", "Особый"},
		"Резерв":  {"🇳🇱 Hysteria2", "🇺🇸 TUIC"},
		"🇺🇸 США":  {"🇺🇸 Hysteria2", "🇺🇸 VLESS Vision", "Особый", "🇺🇸 TUIC"},
	} {
		if !slices.Equal(byName[name], members) {
			t.Errorf("%s: %q, want %q", name, byName[name], members)
		}
	}
	if n := len(byName["Авто"]); n != len(prof.Proxies) || n != 11 {
		t.Errorf("the automatic choice: %q", byName["Авто"])
	}
	if notes := Notes(prof, model.GroupNames{}, routing.All, model.Template{}); len(notes) != 0 {
		t.Errorf("notes: %+v", notes)
	}
}

// A group of an own Clash template asks for the servers of sections by their names or ids,
// with the other asks narrowing them as they do; a section the user has no servers of leaves
// the group closed.
func TestTemplateAsksForSections(t *testing.T) {
	prof := profileOf(subtest.Sectioned())
	src := `proxy-groups:
  - {name: Мои быстрые, type: select, mikan: {sections: [Быстрые]}}
  - {name: Резерв США, type: url-test, url: "https://www.gstatic.com/generate_204", interval: 300, mikan: {sections: [3], nodes: [2]}}
  - {name: Оба, type: select, mikan: {sections: [Резерв, "5"], filter: "^🇳🇱"}}
  - {name: Пусто, type: select, mikan: {sections: [Пустой]}}
rules:
  - MATCH,Мои быстрые
`
	raw, _, err := Template(prof, src)
	if err != nil {
		t.Fatal(err)
	}
	v := readProfile(t, raw)
	for _, want := range []groupView{
		{"Мои быстрые", []string{"🇳🇱 VLESS Vision", "Особый"}},
		{"Резерв США", []string{"🇺🇸 TUIC"}},
		{"Оба", []string{"🇳🇱 VLESS Vision", "🇳🇱 Hysteria2"}},
		{"Пусто", []string{"REJECT"}},
	} {
		i := slices.IndexFunc(v.Groups, func(g groupView) bool { return g.Name == want.Name })
		if i < 0 || !slices.Equal(v.Groups[i].Proxies, want.Proxies) {
			t.Errorf("%s: %+v", want.Name, v.Groups)
		}
	}
}

// The starter of a profile with sections gives a group per section that asks for the section,
// by its name, or by its id when the name reads as another section's id, and the main group
// asks for the servers of no section (0) after the sections' groups; rendered for the same user
// it is that profile, the main group's members in another order.
func TestStarterOfSections(t *testing.T) {
	u := subtest.Sectioned()
	u.Build.Sections = append(u.Build.Sections, model.Section{ID: 8, Name: "5"})
	subtest.InSection(u.Build.Inbounds, map[int64]int64{5: 8})
	prof := profileOf(u)
	starter, err := Starter(prof, model.GroupNames{}, routing.All)
	if err != nil {
		t.Fatal(err)
	}
	var tpl struct {
		Groups []struct {
			Name    string         `json:"name"`
			Proxies []string       `json:"proxies"`
			Mikan   map[string]any `json:"mikan"`
		} `json:"proxy-groups"`
	}
	if err := unmarshalProfile(starter, &tpl); err != nil {
		t.Fatal(err)
	}
	asks := map[string]string{}
	for _, g := range tpl.Groups {
		if g.Mikan["sections"] != nil {
			asks[g.Name] = fmt.Sprint(g.Mikan["sections"], g.Proxies)
		}
	}
	if want := map[string]string{"Быстрые": "[Быстрые] []", "Резерв": "[Резерв] []", "5": "[8] []",
		"VPN": "[0] [Авто 🇳🇱 Нидерланды 🇺🇸 США Быстрые Резерв 5]"}; !maps.Equal(asks, want) {
		t.Fatalf("the sections' groups and the main one: %v\n%s", asks, starter)
	}
	want, err := Render(prof, model.GroupNames{}, routing.All)
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := Template(prof, string(starter))
	if err != nil {
		t.Fatal(err)
	}
	sorted := func(raw []byte) map[string]string {
		out := map[string]string{}
		for _, g := range readProfile(t, raw).Groups {
			p := slices.Clone(g.Proxies)
			slices.Sort(p)
			out[g.Name] = fmt.Sprint(p)
		}
		return out
	}
	if w, g := sorted(want), sorted(got); !maps.Equal(w, g) {
		t.Fatalf("the starter's profile:\n%v\nwant\n%v", g, w)
	}
}

// A section named as a server is gets the first free name, a number after its own, and the
// preview tells of it.
func TestSectionNamedAsAServer(t *testing.T) {
	u := subtest.TwoNodes()
	u.Build.Sections = []model.Section{{ID: 3, Name: "🇳🇱 TUIC"}}
	subtest.InSection(u.Build.Inbounds, map[int64]int64{2: 3})
	prof := profileOf(u)
	raw, err := Render(prof, model.GroupNames{}, routing.All)
	if err != nil {
		t.Fatal(err)
	}
	v := readProfile(t, raw)
	i := slices.IndexFunc(v.Groups, func(g groupView) bool { return g.Name == "🇳🇱 TUIC 2" })
	if i < 0 || !slices.Equal(v.Groups[i].Proxies, []string{"🇳🇱 Hysteria2"}) || !slices.Contains(v.Groups[0].Proxies, "🇳🇱 TUIC 2") {
		t.Fatalf("groups: %+v", v.Groups)
	}
	notes := Notes(prof, model.GroupNames{}, routing.All, model.Template{})
	if want := (model.Note{Core: "mihomo", Subject: "🇳🇱 TUIC", Code: routing.NoteSectionRenamed}); !slices.Equal(notes, []model.Note{want}) {
		t.Fatalf("notes: %+v", notes)
	}
}
