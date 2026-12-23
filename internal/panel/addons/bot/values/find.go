package values

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"mikan/internal/panel/addons/bot/echo"
	"mikan/internal/tgtext"
)

// atom is a placeholder in a text, in bytes of its Plain. alone: it is the whole of a code.
type atom struct {
	Placeholder
	tgtext.Range
	alone bool
}

// Find tells the placeholders of a text in order, each as often as it is there. allowed are the
// names the field takes (rules.Param.Placeholders). A placeholder that is not in its right place
// is refused: with something against it, or in a link, its value would go to somebody else's
// address.
func Find(t tgtext.Text, allowed []string) ([]Placeholder, error) {
	atoms, err := find(t, allowed)
	if err != nil {
		return nil, err
	}
	out := make([]Placeholder, len(atoms))
	for i, a := range atoms {
		out[i] = a.Placeholder
	}
	return out, nil
}

func find(t tgtext.Text, allowed []string) ([]atom, error) {
	if err := noneInAddresses(t.Entities); err != nil {
		return nil, err
	}
	var out []atom
	for at := 0; ; {
		i := strings.Index(t.Plain[at:], opening)
		if i < 0 {
			break
		}
		from := at + i
		body, n, closed := cut(t.Plain[from:])
		at = from + n
		written := t.Plain[from:at]
		p, known := parse(body)
		switch {
		case !closed || !known:
			return nil, denied(written, whyUnknown)
		case !slices.Contains(allowed, p.Name):
			return nil, denied(written, whyField)
		}
		out = append(out, atom{Placeholder: p, Range: tgtext.Range{Start: from, End: at}})
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, inPlace(t, out)
}

// inPlace refuses an atom that is in a link of the author's or not a word apart, and tells of
// each whether it is alone in a code. Behind such a code nothing may go on with the value's address
// (echo.EndsValue), nor may another value: glued to a letter the value would come back to the addon
// unknown, with the message Telegram repeats.
func inPlace(t tgtext.Text, atoms []atom) error {
	ranges := t.Ranges()
	codes := map[tgtext.Range]bool{}
	var links []tgtext.Range
	for i, e := range t.Entities {
		switch e.Type {
		case tgtext.Code, tgtext.Pre:
			codes[ranges[i]] = true
		case tgtext.TextLink, tgtext.TextMention:
			links = append(links, ranges[i])
		}
	}
	for i := range atoms {
		a := &atoms[i]
		if slices.ContainsFunc(links, func(l tgtext.Range) bool { return l.Start < a.End && a.Start < l.End }) {
			return denied(a.String(), whyAddress)
		}
		if a.alone = codes[a.Range]; !a.alone && !apart(t.Plain, a.Range) {
			return denied(a.String(), whyApart)
		}
		if a.alone && !ends(t.Plain[a.End:]) {
			return denied(a.String(), whyGlued)
		}
	}
	return nil
}

// ends: rest, what is behind a code with a value alone in it, begins with nothing of an address and
// with no other value.
func ends(rest string) bool {
	return echo.EndsValue(rest) && !strings.HasPrefix(strings.TrimLeft(rest, echo.SentenceEnd), opening)
}

// apart: a space, a line break or the edge of the text is on both sides of r.
func apart(plain string, r tgtext.Range) bool {
	before, n := utf8.DecodeLastRuneInString(plain[:r.Start])
	after, m := utf8.DecodeRuneInString(plain[r.End:])
	return (n == 0 || parts(before)) && (m == 0 || parts(after))
}

// parts: Telegram ends an address at r, a space or a line break. It does not at U+0085, a space to
// unicode.IsSpace: an address before one would take the value in.
func parts(r rune) bool { return r == '\n' || unicode.Is(unicode.Z, r) }
