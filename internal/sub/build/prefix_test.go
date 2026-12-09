package build

import (
	"slices"
	"strings"
	"testing"

	"mikan/internal/sub/model"
)

func namesOf(ps []model.Proxy) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = p.Name
	}
	return out
}

// The formats without groups (share links, Xray JSON) name a section's servers with its
// prefix in front (#347): one line of at most NameMax letters, without the spaces around it,
// and unique among the servers: a server of no prefix keeps its name, and a prefixed one that
// would take it gets a number. A server of no section, of a section without a prefix or of a
// section the profile does not know keeps its name.
func TestPrefixed(t *testing.T) {
	sections := []model.Section{{ID: 1, Name: "Быстрые", Prefix: "⚡ "}, {ID: 2, Name: "Резерв"}, {ID: 3, Name: "Длинные", Prefix: strings.Repeat("Д", 16)},
		{ID: 4, Name: "Пробелы", Prefix: "  R "}}
	ps := []model.Proxy{
		{Name: "🇳🇱 VLESS", Section: 1},
		{Name: "⚡ 🇳🇱 VLESS"},
		{Name: "🇺🇸 VLESS", Section: 2},
		{Name: strings.Repeat("я", 60), Section: 3},
		{Name: "Hysteria2", Section: 4},
		{Name: "TUIC", Section: 9},
	}
	got := namesOf(Prefixed(ps, sections))
	want := []string{"⚡ 🇳🇱 VLESS 2", "⚡ 🇳🇱 VLESS", "🇺🇸 VLESS", strings.Repeat("Д", 16) + strings.Repeat("я", 48), "R Hysteria2", "TUIC"}
	if !slices.Equal(got, want) {
		t.Fatalf("names:\n%q\nwant\n%q", got, want)
	}
	if ps[0].Name != "🇳🇱 VLESS" {
		t.Fatal("the proxies given are changed")
	}
	// No prefix at all: the proxies as they are.
	if got := Prefixed(ps, sections[1:2]); !slices.Equal(namesOf(got), namesOf(ps)) || &got[0] != &ps[0] {
		t.Fatalf("no prefixes: %q", namesOf(got))
	}
}
