package mihomo

import (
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
