package tgtext

import (
	"cmp"
	"errors"
	"maps"
	"math"
	"slices"
	"strings"
	"testing"
)

func TestSplice(t *testing.T) {
	bold := func(offset, length int) []Entity { return []Entity{{Type: Bold, Offset: offset, Length: length}} }
	for name, c := range map[string]struct {
		plain    string
		entities []Entity
		at       []Replacement
		want     string
		shown    []string
	}{
		"nothing to replace":    {"abcdef", bold(1, 2), nil, "abcdef", []string{"bold 1 2"}},
		"before it":             {"abcdef", bold(3, 2), []Replacement{{0, 2, "xyz"}}, "xyzcdef", []string{"bold 4 2"}},
		"behind it":             {"abcdef", bold(1, 2), []Replacement{{3, 5, ""}}, "abcf", []string{"bold 1 2"}},
		"inside it":             {"abcdef", bold(1, 4), []Replacement{{2, 3, "xyz"}}, "abxyzdef", []string{"bold 1 6"}},
		"the whole of it":       {"abcdef", bold(1, 2), []Replacement{{1, 3, "xyz"}}, "axyzdef", []string{"bold 1 3"}},
		"the whole of it, gone": {"abcdef", bold(1, 2), []Replacement{{1, 3, ""}}, "adef", nil},
		"more than it":          {"abcdef", bold(2, 1), []Replacement{{1, 4, "xyz"}}, "axyzef", nil},
		"its start and before":  {"abcdef", bold(2, 3), []Replacement{{1, 3, "xyz"}}, "axyzdef", []string{"bold 4 2"}},
		"its end and behind":    {"abcdef", bold(1, 3), []Replacement{{3, 5, "xyz"}}, "abcxyzf", []string{"bold 1 2"}},
		"its first letter":      {"abcdef", bold(1, 3), []Replacement{{1, 2, "xyz"}}, "axyzcdef", []string{"bold 1 5"}},
		"its last letter":       {"abcdef", bold(1, 3), []Replacement{{3, 4, "xyz"}}, "abcxyzef", []string{"bold 1 5"}},
		"put in before it":      {"abcdef", bold(1, 2), []Replacement{{1, 1, "xyz"}}, "axyzbcdef", []string{"bold 4 2"}},
		"put in inside it":      {"abcdef", bold(1, 2), []Replacement{{2, 2, "xyz"}}, "abxyzcdef", []string{"bold 1 5"}},
		"put in behind it":      {"abcdef", bold(1, 2), []Replacement{{3, 3, "xyz"}}, "abcxyzdef", []string{"bold 1 2"}},
		"put in at both ends":   {"abc", bold(0, 3), []Replacement{{0, 0, "x"}, {3, 3, "y"}}, "xabcy", []string{"bold 1 3"}},
		"put in and replaced":   {"abcdef", bold(1, 2), []Replacement{{1, 1, "x"}, {1, 3, "yz"}, {3, 3, "w"}}, "axyzwdef", []string{"bold 2 2"}},
		"two inside, unsorted":  {"abcdef", bold(0, 6), []Replacement{{4, 5, ""}, {1, 2, "xyz"}}, "axyzcdf", []string{"bold 0 7"}},
		"side by side":          {"abcdef", bold(1, 4), []Replacement{{2, 3, "x"}, {3, 4, "yz"}}, "abxyzef", []string{"bold 1 5"}},
		"over each other":       {"abcdef", bold(0, 6), []Replacement{{3, 5, "yy"}, {1, 4, "x"}}, "axf", []string{"bold 0 3"}},
		"one in another":        {"abcdef", bold(0, 6), []Replacement{{1, 5, "x"}, {2, 3, "yy"}, {4, 6, "zz"}}, "ax", []string{"bold 0 2"}},
		"the same twice":        {"abcdef", bold(3, 1), []Replacement{{1, 2, "x"}, {1, 2, "y"}}, "axcdef", []string{"bold 3 1"}},
		"put in inside a piece": {"abcdef", bold(5, 1), []Replacement{{1, 4, "x"}, {2, 2, "y"}}, "axef", []string{"bold 3 1"}},
		"units, not bytes":      {"😀жb", bold(2, 2), []Replacement{{0, 4, "🇷🇺ж"}, {4, 6, "漢字"}}, "🇷🇺ж漢字b", []string{"bold 5 3"}},
		"a link keeps its data": {"ab", []Entity{{Type: TextLink, Length: 1, URL: "https://a.example/"}}, []Replacement{{0, 0, "x"}}, "xab", []string{"text_link 1 1 https://a.example/"}},
		"between two pieces":    {"abcd", []Entity{{Type: Bold, Length: 2}, {Type: Bold, Offset: 2, Length: 2}, {Type: Italic, Offset: 2, Length: 1}}, []Replacement{{2, 2, "x"}}, "abxcd", []string{"bold 0 3", "bold 3 2", "italic 3 1"}},
		"over two pieces":       {"abcd", []Entity{{Type: Bold, Length: 2}, {Type: Bold, Offset: 2, Length: 2}, {Type: Italic, Offset: 2, Length: 2}}, []Replacement{{1, 3, "x"}}, "axd", []string{"bold 0 2", "bold 2 1", "italic 2 1"}},
		"two pieces that meet":  {"abcd", []Entity{{Type: Bold, Length: 1}, {Type: Bold, Offset: 3, Length: 1}}, []Replacement{{1, 3, ""}}, "ad", []string{"bold 0 2"}},
	} {
		before := slices.Clone(c.at)
		got := Text{Plain: c.plain, Entities: c.entities}.Splice(c.at)
		if got.Plain != c.want || !slices.Equal(shown(got.Entities), c.shown) {
			t.Errorf("%s: %q %q, want %q %q", name, got.Plain, shown(got.Entities), c.want, c.shown)
		}
		if !slices.Equal(before, c.at) {
			t.Errorf("%s: the caller's replacements are now %v", name, c.at)
		}
	}
}

// An entity Telegram sent may hold anything: the numbers are only moved.
func TestEditRangeTakesAnyNumbers(t *testing.T) {
	edit := NewEdit("abcdef", []Replacement{{1, 3, "x"}})
	for _, c := range []struct {
		offset, length, wantOffset, wantLength int
		ok                                     bool
	}{
		{-5, 2, -5, 2, true}, {4, 100, 3, 100, true}, {100, 1, 99, 1, true}, {3, 0, 2, 0, false}, {4, -3, 3, -2, false},
		{math.MinInt, 1, math.MinInt, 1, true},
	} {
		offset, length, ok := edit.Range(c.offset, c.length)
		if offset != c.wantOffset || length != c.wantLength || ok != c.ok {
			t.Errorf("Range(%d, %d) = %d, %d, %v, want %d, %d, %v", c.offset, c.length, offset, length, ok, c.wantOffset, c.wantLength, c.ok)
		}
	}
}

// styledLetter is a character of a text with what is over it: the styles by their types, the other
// entities by their places in the list.
type styledLetter struct {
	text   string
	styles map[Type]bool
	others map[int]bool
}

// letters takes a text apart into its characters.
func letters(t Text) []styledLetter {
	ranges := t.Ranges()
	var out []styledLetter
	for at, r := range t.Plain {
		l := styledLetter{text: string(r), styles: map[Type]bool{}, others: map[int]bool{}}
		for i, e := range t.Entities {
			switch {
			case at < ranges[i].Start || at >= ranges[i].End:
			case isStyle(e.Type):
				l.styles[e.Type] = true
			default:
				l.others[i] = true
			}
		}
		out = append(out, l)
	}
	return out
}

// over is what is over all of the letters.
func over(all []styledLetter) styledLetter {
	out := styledLetter{styles: maps.Clone(all[0].styles), others: maps.Clone(all[0].others)}
	for _, l := range all[1:] {
		maps.DeleteFunc(out.styles, func(t Type, _ bool) bool { return !l.styles[t] })
		maps.DeleteFunc(out.others, func(i int, _ bool) bool { return !l.others[i] })
	}
	return out
}

// slowSplice is Splice done the long way, letter by letter: what replaces a piece has over it
// what was over all of the piece, and what is put in between two letters what was over both.
// The replacements are in order and apart.
func slowSplice(t Text, at []Replacement) []styledLetter {
	all := letters(t)
	index := map[int]int{len(t.Plain): len(all)} // of the letter at a byte
	bytes := 0
	for i, l := range all {
		index[bytes] = i
		bytes += len(l.text)
	}
	var out []styledLetter
	done := 0
	for _, r := range at {
		start, end := index[r.Start], index[r.End]
		out = append(out, all[done:start]...)
		done = end
		var held styledLetter
		switch {
		case start < end:
			held = over(all[start:end])
		case start > 0 && end < len(all):
			held = over(all[start-1 : end+1])
		}
		for _, c := range r.With {
			out = append(out, styledLetter{text: string(c), styles: held.styles, others: held.others})
		}
	}
	return append(out, all[done:]...)
}

// spliced fails when Splice does not do what slowSplice does.
func spliced(t *testing.T, text Text, at []Replacement) {
	t.Helper()
	got, want := text.Splice(at), slowSplice(text, at)
	if fault := wrong(got); fault != "" {
		t.Fatalf("%q with %q, %+v\nis %q with %q: %s", text.Plain, shown(text.Entities), at, got.Plain, shown(got.Entities), fault)
	}
	plain := ""
	others := map[int]*Entity{} // the entities that are no styles, by their places before
	for _, l := range want {
		for i := range l.others {
			if others[i] == nil {
				e := text.Entities[i]
				e.Offset, e.Length = Len(plain), 0
				others[i] = &e
			}
			others[i].Length += Len(l.text)
		}
		plain += l.text
	}
	var wantOthers []Entity
	for i := range text.Entities {
		if e := others[i]; e != nil {
			wantOthers = append(wantOthers, *e)
		}
	}
	slices.SortStableFunc(wantOthers, func(a, b Entity) int {
		return cmp.Or(cmp.Compare(a.Offset, b.Offset), cmp.Compare(b.Length, a.Length))
	})
	gotOthers := slices.DeleteFunc(slices.Clone(got.Entities), func(e Entity) bool { return isStyle(e.Type) })
	if got.Plain != plain || !slices.Equal(gotOthers, wantOthers) {
		t.Fatalf("%q with %q, %+v\nis %q with %q,\nwant %q with %q", text.Plain, shown(text.Entities), at, got.Plain, shown(gotOthers), plain, shown(wantOthers))
	}
	for i, l := range letters(got) {
		if !maps.Equal(l.styles, want[i].styles) {
			t.Fatalf("%q with %q, %+v\nis %q with %q:\n%q number %d is %v, want %v",
				text.Plain, shown(text.Entities), at, got.Plain, shown(got.Entities), l.text, i, l.styles, want[i].styles)
		}
	}
}

func TestRanges(t *testing.T) {
	text := Text{Plain: "😀жb", Entities: []Entity{{Type: Bold, Length: 4}, {Type: Italic, Offset: 2, Length: 1}, {Type: Code, Offset: 3, Length: 1}}}
	if got, want := text.Ranges(), []Range{{0, 7}, {4, 6}, {6, 7}}; !slices.Equal(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
	if got := (Text{Plain: "x"}).Ranges(); len(got) != 0 {
		t.Errorf("ranges of no entities: %v", got)
	}
}

func TestLen(t *testing.T) {
	for s, want := range map[string]int{
		"": 0, "abc": 3, "Привет": 6, "漢字": 2, "e\u0301": 2, "\uffff": 1, "😀": 2, "\U00010000": 2, "➡️": 2, "1️⃣": 3, "👍🏽": 4,
		"🇷🇺": 4, "👨‍👩‍👧‍👦": 11, "🏴󠁧󠁢󠁥󠁮󠁧󠁿": 14, "a\r\n\u202e\x00": 5, "a\xffb\xf0\x9f": 5,
	} {
		if got := Len(s); got != want {
			t.Errorf("Len(%q) = %d, want %d", s, got, want)
		}
	}
}

func TestClean(t *testing.T) {
	for in, want := range map[string]string{
		"":                         "",
		"plain\n text":             "plain\n text",
		"a\xffb\xe2\x80":           "a\ufffdb\ufffd\ufffd",
		"a\ufffdb":                 "a\ufffdb",
		"\xe2\x80\u202e\xae":       "\ufffd\ufffd\ufffd",
		"\u202e\u202e":             "",
		"\r\n\r\n":                 "\n\n",
		"\x00\x01\x1f \x7f":        "    \x7f",
		"evil\u202d.\u030aexample": "evil.example",
	} {
		got := Clean(in)
		if got != want {
			t.Errorf("Clean(%q) = %q, want %q", in, got, want)
		}
		if again := Clean(got); again != got {
			t.Errorf("Clean(Clean(%q)) = %q", in, again)
		}
	}
}

func TestModeOf(t *testing.T) {
	for in, want := range map[string]Mode{"": Plain, "none": Plain, "HTML": HTML, "html": HTML, "MarkdownV2": MarkdownV2, "markdownv2": MarkdownV2, "Markdown": Markdown, "MARKDOWN": Markdown} {
		if got, err := ModeOf(in); err != nil || got != want {
			t.Errorf("ModeOf(%q) = %q, %v", in, got, err)
		}
	}
	const refusal = "Bad Request: unsupported parse_mode"
	for _, in := range []string{"Markdown2", "md", " HTML", "text"} {
		if got, err := ModeOf(in); err == nil || err.Error() != refusal {
			t.Errorf("ModeOf(%q) = %q, %v", in, got, err)
		}
	}
	if got, err := Parse("html", "<b>a</b>"); err == nil || err.Error() != refusal {
		t.Errorf("a mode ModeOf did not make: %v, %v", got, err)
	}
}

// What is too long or no text at all is refused before anything of it is read, whichever way
// it comes.
func TestRefusedUnread(t *testing.T) {
	long := strings.Repeat("a", MaxSource)
	if got, err := Parse(Plain, long); err != nil || got.Plain != long {
		t.Errorf("a text of MaxSource: %v", err)
	}
	broken := strings.Repeat("<", MaxSource+1)
	for _, mode := range []Mode{Plain, HTML, MarkdownV2, Markdown} {
		if _, err := Parse(mode, broken); !errors.Is(err, ErrTooLong) {
			t.Errorf("%s, over MaxSource: %v", mode, err)
		}
		if _, err := Parse(mode, "a\xffb"); err == nil || err.Error() != "Bad Request: text must be encoded in UTF-8" {
			t.Errorf("%s, not UTF-8: %v", mode, err)
		}
	}
	if _, err := FromEntities(long+"a", nil); !errors.Is(err, ErrTooLong) {
		t.Errorf("with entities, over MaxSource: %v", err)
	}
	if _, err := FromEntities("a\xffb", nil); err == nil || err.Error() != "Bad Request: text must be encoded in UTF-8" {
		t.Errorf("with entities, not UTF-8: %v", err)
	}
}
