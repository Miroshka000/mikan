package tgtext

import (
	"slices"
	"strings"
	"testing"
)

func countOf(text Text, kinds ...Type) int {
	n := 0
	for _, e := range text.Entities {
		if slices.Contains(kinds, e.Type) {
			n++
		}
	}
	return n
}

// Telegram keeps a hundred entities. A text has no more, so none that hides an address from it
// is ever dropped there; styles give way to the others.
func TestAHundredEntities(t *testing.T) {
	code := strings.Repeat("<code>a.example</code> ", 150)
	text, err := Parse(HTML, code)
	if err != nil || len(text.Entities) != 100 || countOf(text, Code) != 100 || text.Entities[99].Offset != 99*10 {
		t.Errorf("150 pieces of code: %d entities (%v)", len(text.Entities), err)
	}
	for name, c := range map[string]struct {
		source      string
		all, styles int // of the entities that are left
	}{
		"a style over links":     {"<b>" + strings.Repeat(`<a href="https://a.example/">a</a>`, 100) + "</b>", 100, 0},
		"a style over few links": {"<b>" + strings.Repeat(`<a href="https://a.example/">a</a>`, 50) + "</b>", 100, 50},
		"one link too many":      {"<b>" + strings.Repeat(`<a href="https://a.example/">a</a>`, 51) + "</b>", 51, 0},
		"the last styles go":     {strings.Repeat("<b>a</b><i>b</i>", 20) + strings.Repeat("<code>c</code> ", 70), 100, 30},
		"a style in the end":     {strings.Repeat("<code>c</code> ", 100) + "<b>a</b>", 100, 0},
		"one style in pieces":    {strings.Repeat("<b>a</b>", 500), 1, 1},
	} {
		text, err := Parse(HTML, c.source)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if styles := countOf(text, Bold, Italic); len(text.Entities) != c.all || styles != c.styles {
			t.Errorf("%s: %d entities, %d of them styles, want %d and %d", name, len(text.Entities), styles, c.all, c.styles)
		}
		if fault := wrong(text); fault != "" {
			t.Errorf("%s: %s", name, fault)
		}
		comesBack(t, text)
	}
}

// What is put into a text at the limit takes nothing from it that hides an address: a piece put
// in where styles are cut makes more pieces of them.
func TestSpliceKeepsWhatIsNoStyle(t *testing.T) {
	text, err := Parse(HTML, "<b>"+strings.Repeat(`<a href="https://a.example/">a</a><i>b</i>`, 24)+"</b><code>a.example</code>")
	if err != nil || countOf(text, TextLink) != 24 || countOf(text, Code) != 1 || len(text.Entities) != 24*4+1 {
		t.Fatalf("%d entities (%v)", len(text.Entities), err)
	}
	var at []Replacement
	for i := range 48 {
		at = append(at, Replacement{Start: i, End: i, With: "\u2060"})
	}
	got := text.Splice(at)
	if fault := wrong(got); fault != "" {
		t.Error(fault)
	}
	if countOf(got, TextLink) != 24 || countOf(got, Code) != 1 || len(got.Entities) > 100 {
		t.Errorf("%d links and %d pieces of code of %d entities are left", countOf(got, TextLink), countOf(got, Code), len(got.Entities))
	}
}

// The text of a link with no address is read for one, but links one in another do not have it
// read without end: eight are always read.
func TestLinksToTheirOwnText(t *testing.T) {
	for depth, want := range map[int]string{1: "a.example", 8: "a.example" + strings.Repeat("/", 7)} {
		source := strings.Repeat("<a>", depth) + "a.example</a>" + strings.Repeat("/</a>", depth-1)
		text, err := Parse(HTML, source)
		if err != nil || len(text.Entities) != 1 || text.Entities[0].Length != len(want) {
			t.Errorf("%d links: %q (%v), want one over %q", depth, shown(text.Entities), err, want)
		}
	}
	deep := strings.Repeat("[", 2000) + `a\.example` + strings.Repeat("]", 2000)
	if text, err := Parse(MarkdownV2, deep); err != nil || !slices.Equal(shown(text.Entities), []string{"text_link 0 9 http://a.example/"}) {
		t.Errorf("2000 links: %q (%v)", shown(text.Entities), err)
	}
	// Side by side there may be as many as there is room for.
	many := strings.Repeat("[a.example] ", 90)
	if text, err := Parse(Markdown, many); err != nil || countOf(text, TextLink) != 90 {
		t.Errorf("90 links side by side: %d (%v)", countOf(text, TextLink), err)
	}
	if text, err := Parse(HTML, strings.Repeat("<a>a.example</a> ", 90)); err != nil || countOf(text, TextLink) != 90 {
		t.Errorf("90 links side by side: %d (%v)", countOf(text, TextLink), err)
	}
}
