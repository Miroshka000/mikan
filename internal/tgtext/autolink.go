package tgtext

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Telegram looks for addresses in a text by rules nobody wrote down (TDLib, match_urls and
// fix_url). What is here is wider than what is known of them, and leans to the safe side twice:
//
//   - A host goes on up to a space, "/", "?" or "#", whatever is in it, so that no other host
//     than the one Telegram takes is ever shown to the policy of links.
//   - What stands behind a host ends at the first character Telegram may end it at, and the rest
//     is looked through anew: a second address there may be a link of its own.

// char is a character of a text as a person sees it, with the invisible ones left out.
type char struct {
	r      rune
	at     int  // its place in the text, in bytes
	zone   int  // the piece of the text between borders of code it is in, odd for code
	hidden bool // something invisible stands right before it
}

func (c char) end() int     { return c.at + utf8.RuneLen(c.r) }
func (c char) inCode() bool { return c.zone%2 == 1 }

// wordJoiner is what Defuse puts behind a dot and "@".
const wordJoiner = '\u2060'

// visible is the text without what is invisible in it: "acme\u200b.dev" looks like an address
// and is one to some. A word joiner right behind a dot or "@" stays, as the mark of Defuse that
// there is no link here.
func visible(t Text) []char {
	borders := codeBorders(t)
	out := make([]char, 0, len(t.Plain))
	zone, hidden, last := 0, false, rune(0)
	for i, r := range t.Plain {
		for zone < len(borders) && borders[zone] <= i {
			zone++
		}
		if invisible(r) && !(r == wordJoiner && defusable(last)) {
			hidden = true
		} else {
			out = append(out, char{r: r, at: i, zone: zone, hidden: hidden})
			hidden = false
		}
		last = r
	}
	return out
}

// codeBorders are the starts and the ends of code in the text, in bytes and in turn. No other
// entity keeps Telegram from making a link of the text in it.
func codeBorders(t Text) []int {
	var out []int
	ranges := t.Ranges()
	for i, e := range t.Entities {
		if e.Type == Code || e.Type == Pre {
			out = append(out, ranges[i].Start, ranges[i].End)
		}
	}
	return out
}

func invisible(r rune) bool {
	return unicode.In(r, unicode.Cf, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector)
}

// addresses are the links in the text itself.
func addresses(t Text) []Link {
	text := visible(t)
	var out []Link
	add := func(kind LinkKind, from, to int) {
		start, end := text[from].at, text[to-1].end()
		out = append(out, Link{Kind: kind, URL: t.Plain[start:end], Start: start, End: end})
	}
	done := 0
	for i := 0; i+len("://") <= len(text); i++ {
		start, ok := schemeBefore(text, done, i)
		if !ok {
			continue
		}
		bare(text, done, start, add)
		done = addressEnd(text, i+len("://"), len(text), text[i+len("://")-1].zone)
		add(LinkScheme, start, done)
		i = done - 1
	}
	bare(text, done, len(text), add)
	return out
}

// schemeBefore tells whether "://" stands at i with a name of a scheme before it, and where the
// name begins, not before from.
func schemeBefore(text []char, from, i int) (start int, ok bool) {
	if text[i].r != ':' || text[i+1].r != '/' || text[i+2].r != '/' {
		return 0, false
	}
	start = i
	for start > from && schemeChar(text[start-1].r) {
		start--
	}
	for start < i && !latin(text[start].r) { // "1.https://…" is an item of a list
		start++
	}
	return start, start < i
}

func latin(r rune) bool      { return 'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' }
func decimal(r rune) bool    { return '0' <= r && r <= '9' }
func schemeChar(r rune) bool { return latin(r) || decimal(r) || strings.ContainsRune("+-.", r) }

// bare finds the links without a scheme between from and to.
func bare(text []char, from, to int, add func(kind LinkKind, from, to int)) {
	for i := from; i < to; {
		if text[i].inCode() || endsHost(text[i].r) {
			i++
			continue
		}
		host := hostEnd(text, i, to, text[i].zone)
		if !hasHost(text[:host], i) {
			mentions(text[:host], i, add)
			i = host
			continue
		}
		for strings.ContainsRune(marksAround, text[i].r) && !hostAt(text[:host], i) {
			i++
		}
		end := addressEnd(text, i, to, text[i].zone)
		kind := LinkURL
		if email(text[i:end]) {
			kind = LinkEmail
		}
		add(kind, i, end)
		i = end
	}
}

// addressEnd is where an address ends whose host begins at from, in the zone given.
func addressEnd(text []char, from, to, zone int) int {
	host := hostEnd(text, from, to, zone)
	if host < to && text[host].zone == zone && !separator(text[host].r) {
		if end := withoutMarks(text, host, pathEnd(text, host, to), marksAfterPath); end > host {
			return end
		}
	}
	return withoutMarks(text, from, host, marksAround+marksBehind)
}

// withoutMarks is the end of what is between from and to when the marks at its end are left out.
func withoutMarks(text []char, from, to int, marks string) int {
	for to > from && strings.ContainsRune(marks, text[to-1].r) {
		to--
	}
	return to
}

const (
	// marksAround are the marks an address is put between and that no host has in it.
	marksAround = ".,:;!?'\"`()[]{}<>«»*|="
	// marksBehind end a sentence like the ones above, and Telegram takes them for a part of the
	// host: "acme.example…" leads nowhere.
	marksBehind = "…“”‘’"
	// marksAfterPath are those Telegram leaves out of the end of an address.
	marksAfterPath = ".:;,('?!`"
)

func hostEnd(text []char, from, to, zone int) int {
	for from < to && text[from].zone == zone && !endsHost(text[from].r) {
		from++
	}
	return from
}

func endsHost(r rune) bool { return separator(r) || r == '/' || r == '?' || r == '#' }

func separator(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Z, r) }

const (
	opening = "([{"
	closing = ")]}"
)

// pathEnd is where the path ends that begins at from: at a space, a quotation mark, an invisible
// character, a mark of General Punctuation or a bracket nobody opened in the path.
func pathEnd(text []char, from, to int) int {
	var open [len(opening)]int
	for i := from; i < to; i++ {
		c := text[i]
		if c.zone != text[from].zone || c.hidden && i > from || endsPath(c.r) {
			return i
		}
		if n := strings.IndexRune(opening, c.r); n >= 0 {
			open[n]++
		}
		if n := strings.IndexRune(closing, c.r); n >= 0 {
			if open[n] == 0 {
				return i
			}
			open[n]--
		}
	}
	return to
}

func endsPath(r rune) bool {
	return separator(r) || strings.ContainsRune("<>\"«»", r) || 0x2000 <= r && r <= 0x206F
}

// hasHost: a host is somewhere in the text from the offset on.
func hasHost(text []char, from int) bool {
	for i := from; i < len(text); i++ {
		if hostAt(text, i) {
			return true
		}
	}
	return false
}

// hostAt: the last dot of what Telegram may take for the name of a host stands at i, or an IPv4
// address begins there. What the name begins with may belong to an address before it already.
func hostAt(text []char, i int) bool {
	if text[i].r != '.' {
		return ipv4(text, i)
	}
	return i > 0 && text[i-1].zone == text[i].zone && inHost(text[i-1].r) && topLevel(text[i+1:])
}

// inHost: Telegram lets into a host the letters, the digits and three marks of ASCII, and any
// character from U+00C0 on. Those in between count here too, but for the quotation marks.
func inHost(r rune) bool {
	return latin(r) || decimal(r) || r == '-' || r == '_' || r == '~' || r >= utf8.RuneSelf && r != '«' && r != '»'
}

// topLevel: the text begins like the last part of a host, with two letters. So does the
// punycode of one, "xn--…". The second may be a sign over the first, as in ".भारत".
func topLevel(text []char) bool {
	return len(text) > 1 && unicode.IsLetter(text[0].r) && (unicode.IsLetter(text[1].r) || unicode.IsMark(text[1].r))
}

// ipv4: four numbers of up to three digits with dots between them begin at i.
func ipv4(text []char, i int) bool {
	if i > 0 && decimal(text[i-1].r) {
		return false
	}
	for part := range 4 {
		if part > 0 {
			if i == len(text) || text[i].r != '.' {
				return false
			}
			i++
		}
		first := i
		for i < len(text) && decimal(text[i].r) {
			i++
		}
		if n := i - first; n == 0 || n > 3 {
			return false
		}
	}
	return true
}

// email: the text is a plain name, "@" and a host. With anything else in it, a port or a
// password, it is an address of a site.
func email(text []char) bool {
	at := 0
	for i, c := range text {
		switch {
		case c.r == '@':
			if i == 0 || at > 0 {
				return false
			}
			at = i
		case !inHost(c.r) && c.r != '.' && (c.r != '+' || at > 0):
			return false
		}
	}
	return at > 0
}

// mentions finds the @names from the offset on. Whatever stands before "@" is no matter: of
// "#sale@acme" Telegram makes a link to the channel. One letter is no name.
func mentions(text []char, from int, add func(kind LinkKind, from, to int)) {
	for i := from; i < len(text); i++ {
		if text[i].r != '@' {
			continue
		}
		end := i + 1
		for end < len(text) && (latin(text[end].r) || decimal(text[end].r) || text[end].r == '_') {
			end++
		}
		if end-i > 2 {
			add(LinkMention, i, end)
			i = end - 1
		}
	}
}
