package scan

import (
	"slices"
	"testing"
)

// A node abroad does not show a Russian or a Belarusian site; a Russian node, a Belarusian
// one for .by, and a node whose country nobody said show anything.
func TestForeignZone(t *testing.T) {
	for _, c := range []struct {
		name, country string
		foreign       bool
	}{
		{"shop.example.ru", "NL", true},
		{"SHOP.EXAMPLE.RU.", "nl", true},
		{"xn--80ak6aa92e.xn--p1ai", "DE", true},
		{"пример.рф", "DE", true},
		{"old.example.su", "FI", true},
		{"news.example.by", "NL", true},
		{"news.example.by", "BY", false},
		{"shop.example.ru", "BY", true},
		{"shop.example.ru", "RU", false},
		{"news.example.by", "RU", false},
		{"shop.example.ru", "", false},
		{"shop.example.com", "NL", false},
		{"ru.example.com", "NL", false},
		{"example-ru", "NL", false},
		{"", "NL", false},
	} {
		if got := ForeignZone(c.name, c.country); got != c.foreign {
			t.Errorf("%q on a node in %q: %v, want %v", c.name, c.country, got, c.foreign)
		}
	}
}

func TestLocalSites(t *testing.T) {
	results := []Result{{SNI: "a.example.com"}, {SNI: "b.example.ru"}, {SNI: "c.example.nl"}, {SNI: "d.example.by"}}
	names := func(rs []Result) []string {
		var out []string
		for _, r := range rs {
			out = append(out, r.SNI)
		}
		return out
	}
	if got := names(LocalSites(results, "NL")); !slices.Equal(got, []string{"a.example.com", "c.example.nl"}) {
		t.Fatalf("NL: %v", got)
	}
	if got := names(LocalSites(results, "")); len(got) != 4 {
		t.Fatalf("unknown country: %v", got)
	}
}
