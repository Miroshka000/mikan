package singbox

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"mikan/internal/sub/model"
	"mikan/internal/sub/routing"
	"mikan/internal/sub/subtest"
	"mikan/internal/sub/subtest/corecheck"
)

// A section of servers (#347) is a selector of its own in the sing-box config, and the main
// selector picks it in place of its servers, after the servers of no section. A section none
// of whose servers sing-box carries is left out with them (XHTTP here), and sing-box takes the
// config.
func TestSectionsInTheConfig(t *testing.T) {
	u := subtest.TwoNodes()
	u.Build.Sections = []model.Section{{ID: 5, Name: "Быстрые"}, {ID: 3, Name: "Резерв"}, {ID: 9, Name: "Только XHTTP"}}
	subtest.InSection(u.Build.Inbounds, map[int64]int64{3: 5, 100: 5, 2: 3, 1: 9})
	raw, err := Render(context.Background(), profileOf(u), model.GroupNames{}, routing.All, model.Template{})
	if err != nil {
		t.Fatal(err)
	}
	var cfg sbConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	byTag := map[string][]string{}
	for _, o := range cfg.Outbounds {
		if o["type"] == "selector" {
			tag, _ := o["tag"].(string)
			for _, x := range o["outbounds"].([]any) {
				byTag[tag] = append(byTag[tag], x.(string))
			}
		}
	}
	for tag, members := range map[string][]string{
		"VPN":     {"Авто", "🇳🇱 Нидерланды", "🇳🇱 VLESS Vision", "Быстрые", "Резерв"},
		"Быстрые": {"🇳🇱 TUIC"},
		"Резерв":  {"🇳🇱 Hysteria2"},
	} {
		if !slices.Equal(byTag[tag], members) {
			t.Errorf("%s: %q, want %q", tag, byTag[tag], members)
		}
	}
	if _, ok := byTag["Только XHTTP"]; ok {
		t.Errorf("a section of nothing sing-box carries: %q", byTag["Только XHTTP"])
	}
	t.Run("sing-box", func(t *testing.T) { corecheck.SingBox(t, raw) })
}

// A group of an own sing-box template asks for the servers of sections by their names or ids,
// with the other asks narrowing them as they do; one left with none sing-box carries refuses.
func TestOwnTemplateAsksForSections(t *testing.T) {
	u := subtest.TwoNodes()
	u.Build.Sections = []model.Section{{ID: 5, Name: "Быстрые"}, {ID: 3, Name: "Резерв"}, {ID: 9, Name: "Только XHTTP"}}
	subtest.InSection(u.Build.Inbounds, map[int64]int64{3: 5, 100: 5, 2: 3, 1: 9})
	src := `{"outbounds": [
  {"type": "selector", "tag": "Мои быстрые", "mikan": {"sections": ["Быстрые"]}},
  {"type": "urltest", "tag": "Резерв и быстрые", "mikan": {"sections": [3, "5"], "types": ["hysteria2", "tuic"]}},
  {"type": "selector", "tag": "Нет", "mikan": {"sections": "Только XHTTP"}},
  {"type": "direct", "tag": "direct"}
], "route": {"final": "Мои быстрые"}}`
	c := renderSingBox(t, profileOf(u), routing.All, own(src))
	for tag, want := range map[string][]any{
		"Мои быстрые":      {"🇳🇱 TUIC"},
		"Резерв и быстрые": {"🇳🇱 TUIC", "🇳🇱 Hysteria2"},
		"Нет":              {rejectTag},
	} {
		if got := anyList(outbound(c, tag)["outbounds"]); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", tag, got, want)
		}
	}
}

// A section named as a server is gets the first free name, a number after its own, and the
// preview of sing-box tells of it as mihomo's does.
func TestSectionNamedAsAServerNotes(t *testing.T) {
	u := subtest.TwoNodes()
	u.Build.Sections = []model.Section{{ID: 3, Name: "🇳🇱 TUIC"}}
	subtest.InSection(u.Build.Inbounds, map[int64]int64{2: 3})
	notes := Notes(profileOf(u), model.GroupNames{}, routing.All, model.Template{})
	if want := (model.Note{Core: "singbox", Subject: "🇳🇱 TUIC", Code: routing.NoteSectionRenamed}); !slices.Contains(notes, want) {
		t.Fatalf("notes: %+v", notes)
	}
}
