package tgtext

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"
)

// wrong tells what is wrong with a text as this package gives it: the rules of the Bot API for
// entities ("Message entities can be nested…"), pair by pair and with nothing of settle.go.
// "" is for nothing.
func wrong(t Text) string {
	if !utf8.ValidString(t.Plain) {
		return fmt.Sprintf("%q is not UTF-8", t.Plain)
	}
	if clean := Clean(t.Plain); clean != t.Plain {
		return fmt.Sprintf("%q cleans to %q", t.Plain, clean)
	}
	text := utf16.Encode([]rune(t.Plain))
	apart := 0
	for i, e := range t.Entities {
		if e.Offset < 0 || e.Length <= 0 || e.Offset+e.Length > len(text) {
			return fmt.Sprintf("%v is out of the text", e)
		}
		if half(text, e.Offset) || half(text, e.Offset+e.Length) {
			return fmt.Sprintf("%v cuts a character in two", e)
		}
		goesOn := false // a piece of a style that another piece of it ends at
		for _, o := range t.Entities[:i] {
			if fault := pairFault(o, e); fault != "" {
				return fmt.Sprintf("%v and %v: %s", o, e, fault)
			}
			goesOn = goesOn || o.Type == e.Type && isStyle(e.Type) && o.Offset+o.Length == e.Offset
		}
		if !goesOn {
			apart++
		}
	}
	if apart > 100 {
		return fmt.Sprintf("%d entities, and Telegram keeps 100", apart)
	}
	return ""
}

// half: offset is between the two units of a surrogate pair.
func half(text []uint16, offset int) bool {
	return offset < len(text) && text[offset] >= 0xDC00 && text[offset] <= 0xDFFF
}

func isStyle(t Type) bool {
	return t == Bold || t == Italic || t == Underline || t == Strikethrough || t == Spoiler
}

func isQuote(t Type) bool { return t == Blockquote || t == ExpandableBlockquote }

func isCode(t Type) bool { return t == Code || t == Pre }

// pairFault: outer comes before inner in a text.
func pairFault(outer, inner Entity) string {
	if outer.Offset > inner.Offset || outer.Offset == inner.Offset && outer.Length < inner.Length {
		return "out of order"
	}
	end, innerEnd := outer.Offset+outer.Length, inner.Offset+inner.Length
	switch {
	case end <= inner.Offset:
		return ""
	case end < innerEnd:
		return "cross"
	case outer.Type == inner.Type:
		return "one in another of its type"
	case isCode(outer.Type):
		return "code holds an entity"
	case isQuote(inner.Type):
		return "a quotation in an entity"
	case isQuote(outer.Type):
		return ""
	case isCode(inner.Type):
		return "code in an entity"
	case !isStyle(outer.Type) && !isStyle(inner.Type):
		return "neither is a style"
	}
	return ""
}

// The check itself finds what it is there for.
func TestWrong(t *testing.T) {
	entity := func(kind Type, offset, length int) Entity { return Entity{Type: kind, Offset: offset, Length: length} }
	for name, c := range map[string]struct {
		plain    string
		entities []Entity
		want     string
	}{
		"fine":               {"a😀b\n", []Entity{entity(Blockquote, 0, 4), entity(TextLink, 0, 3), entity(Bold, 0, 3), entity(Italic, 0, 1), entity(Code, 3, 1)}, ""},
		"not clean":          {"a\rb", nil, "cleans"},
		"out of the text":    {"abc", []Entity{entity(Bold, 2, 2)}, "out of the text"},
		"empty":              {"abc", []Entity{entity(Bold, 2, 0)}, "out of the text"},
		"half at the start":  {"😀b", []Entity{entity(Bold, 1, 2)}, "in two"},
		"half at the end":    {"😀b", []Entity{entity(Bold, 0, 1)}, "in two"},
		"out of order":       {"abc", []Entity{entity(Bold, 1, 1), entity(Bold, 0, 1)}, "out of order"},
		"inner first":        {"abc", []Entity{entity(Bold, 0, 1), entity(Italic, 0, 2)}, "out of order"},
		"cross":              {"abc", []Entity{entity(Bold, 0, 2), entity(Italic, 1, 2)}, "cross"},
		"twice":              {"abc", []Entity{entity(Bold, 0, 2), entity(Bold, 1, 1)}, "of its type"},
		"in code":            {"abc", []Entity{entity(Pre, 0, 2), entity(Bold, 1, 1)}, "code holds"},
		"code in a style":    {"abc", []Entity{entity(Bold, 0, 2), entity(Code, 1, 1)}, "code in an entity"},
		"quote in a style":   {"abc", []Entity{entity(Bold, 0, 2), entity(Blockquote, 1, 1)}, "a quotation in"},
		"quote in a quote":   {"abc", []Entity{entity(ExpandableBlockquote, 0, 2), entity(Blockquote, 1, 1)}, "a quotation in"},
		"emoji in a link":    {"abc", []Entity{entity(TextLink, 0, 2), entity(CustomEmoji, 1, 1)}, "neither"},
		"too many":           {strings.Repeat("ab", 101), manyCode(101), "100"},
		"many of one bold":   {strings.Repeat("a", 200), pieces(200), ""},
		"code after a style": {"abc", []Entity{entity(Bold, 0, 1), entity(Code, 1, 1)}, ""},
	} {
		if got := wrong(Text{Plain: c.plain, Entities: c.entities}); c.want == "" && got != "" || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func manyCode(n int) []Entity {
	var out []Entity
	for i := range n {
		out = append(out, Entity{Type: Code, Offset: 2 * i, Length: 1})
	}
	return out
}

func pieces(n int) []Entity {
	var out []Entity
	for i := range n {
		out = append(out, Entity{Type: Bold, Offset: i, Length: 1})
	}
	return out
}

// writable: MarkdownV2 has a way to say this text (Text.MarkdownV2 tells what it has not).
func writable(t Text) bool {
	noWord := func(e Entity) bool { return e.Type == Pre && strings.ContainsAny(e.Language, " \t\n\v`") }
	return !slices.ContainsFunc(t.Entities, noWord) && quotesWritable(t)
}

// quotesWritable: every quotation is made of whole lines.
func quotesWritable(t Text) bool {
	ranges := t.Ranges()
	for i, e := range t.Entities {
		if !isQuote(e.Type) {
			continue
		}
		q := ranges[i]
		if q.Start > 0 && t.Plain[q.Start-1] != '\n' {
			return false
		}
		breaks := t.Plain[q.End-1] == '\n'
		for j, o := range t.Entities {
			if j == i || ranges[j].End != q.End || ranges[j].Start < q.Start {
				continue
			}
			if isCode(o.Type) {
				breaks = false // the break is the code's
			} else if breaks && ranges[j] != q {
				return false
			}
		}
		if !breaks && q.End != len(t.Plain) {
			return false
		}
	}
	return true
}

// comesBack writes the text in both markups and reads it again. A text that got longer than
// Parse takes, for its escapes, is left alone.
func comesBack(t *testing.T, text Text) {
	t.Helper()
	markups := map[Mode]string{HTML: text.HTML()}
	if writable(text) {
		markups[MarkdownV2] = text.MarkdownV2()
	}
	for mode, markup := range markups {
		if len(markup) > MaxSource {
			continue
		}
		got, err := Parse(mode, markup)
		if err != nil {
			t.Fatalf("%q with %q\nis in %s %q: %v", text.Plain, shown(text.Entities), mode, markup, err)
		}
		if got.Plain != text.Plain || !slices.Equal(got.Entities, text.Entities) {
			t.Fatalf("%q with %q\nis in %s %q\nand comes back %q with %q", text.Plain, shown(text.Entities), mode, markup, got.Plain, shown(got.Entities))
		}
	}
}

// Every sample comes out right, and comes back from both markups the same.
func TestSamplesComeBack(t *testing.T) {
	for _, s := range allSamples(t) {
		text, err := s.read()
		if err != nil {
			continue
		}
		if fault := wrong(text); fault != "" {
			t.Errorf("%q: %s", s.Text, fault)
		}
		if Mode(s.Mode) == MarkdownV2 && !writable(text) {
			t.Errorf("%q: came from MarkdownV2 and cannot be written in it", s.Text)
		}
		comesBack(t, text)
	}
}
