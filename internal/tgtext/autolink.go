package tgtext

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Telegram looks for addresses in a text by rules nobody wrote down (TDLib, match_urls and
// fix_url). What is here is wider than what is known of them, and leans to the safe side:
//
//   - A host goes on up to a space, "/", "?" or "#", whatever is in it, so that no other host
//     than the one Telegram takes is ever shown to the policy of links.
//   - What stands behind a host goes on up to the first character Telegram ends it at for
//     certain, for the policy speaks of a path and an anchor too. From the first one it may end
//     at the rest is looked through anew: a second address there may be a link of its own.
//   - A name behind "@" and an e-mail in a path are links of their own: Telegram looks for them
//     apart, and they are live where it takes the address around them for none, as behind "1.".

// char is a character of a text as a person sees it, with the invisible ones left out.
type char struct {
	r      rune
	at     int  // its place in the text, in bytes
	zone   int  // the piece of the text between borders of code it is in, odd for code
	hidden bool // something invisible stands right before it
	cut    bool // and that ends a path for certain (endsPath)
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
	zone, hidden, cut, last := 0, false, false, rune(0)
	for i, r := range t.Plain {
		for zone < len(borders) && borders[zone] <= i {
			zone++
		}
		if invisible(r) && !(r == wordJoiner && defusable(last)) {
			hidden, cut = true, cut || endsPath(r)
		} else {
			out = append(out, char{r: r, at: i, zone: zone, hidden: hidden, cut: cut})
			hidden, cut = false, false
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

// addresses are the links in the text itself, by where they start. One may have others in it.
func addresses(t Text) []Link {
	text := visible(t)
	var out []Link
	inScheme := 0 // where the last address with a scheme ends, in bytes
	add := func(kind LinkKind, from, to int) {
		start, end := text[from].at, text[to-1].end()
		if kind == LinkScheme {
			inScheme = max(inScheme, end)
		} else if start < inScheme {
			kind = LinkInside
		}
		out = append(out, Link{Kind: kind, URL: t.Plain[start:end], Start: start, End: end})
	}
	s := search{text: text, add: add}
	done := 0
	for i := 0; i+len("://") <= len(text); i++ {
		start, ok := schemeBefore(text, done, i)
		if !ok {
			continue
		}
		s.bare(done, start)
		slashes := text[i+len("://")-1]
		e := s.endsOf(i+len("://"), len(text), slashes.zone)
		add(LinkScheme, start, e.last)
		if !slashes.inCode() {
			mentions(text, e.host, e.first, add)
		}
		done = e.first
		i = done - 1
	}
	s.bare(done, len(text))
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

// search looks through a text for addresses, from its start to its end.
type search struct {
	text []char
	add  func(kind LinkKind, from, to int)
	// reach is the furthest an address went so far. One that begins before it is a piece of that
	// address and goes as far: to look for the end anew each time would take the square of the text.
	reach int
}

// bare finds the links without a scheme between from and to.
func (s *search) bare(from, to int) {
	text, add := s.text, s.add
	for i := from; i < to; {
		if text[i].inCode() || endsHost(text[i].r) {
			i++
			continue
		}
		host := hostEnd(text, i, to, text[i].zone)
		if !hasHost(text[:host], i) {
			mentions(text, i, host, add)
			i = host
			continue
		}
		for strings.ContainsRune(marksAround, text[i].r) && !hostAt(text[:host], i) {
			i++
		}
		e := s.endsOf(i, to, text[i].zone)
		if email(text[i:e.last]) {
			add(LinkEmail, i, e.last)
		} else {
			add(LinkURL, i, e.last)
			mentions(text, e.host, e.first, add)
		}
		i = e.first
	}
}

// ends is where an address ends: its host, the whole of it at the earliest, from where the text
// is looked through anew, and at the latest, up to where it is one address to the policy.
type ends struct{ host, first, last int }

// endsOf finds the ends of an address whose host begins at from, in the zone given. Only the last
// one may lie behind to, where an address with a scheme begins: Telegram may take that for a part
// of the path before it.
func (s *search) endsOf(from, to, zone int) ends {
	text := s.text
	host := hostEnd(text, from, to, zone)
	bare := withoutMarks(text, from, host, marksAround+marksBehind)
	e := ends{host: host, first: bare, last: bare}
	if host < to && text[host].zone == zone && !separator(text[host].r) {
		first, last := pathEnds(text, host, to, s.reach)
		if first = withoutMarks(text, host, min(first, to), marksAfterPath); first > host {
			e.first, e.last = first, first
		}
		if last = withoutMarks(text, host, last, marksAfterPath); last > host {
			e.last = last
		}
	}
	if from < s.reach {
		e.last = max(e.last, s.reach)
	} else if from < len(text) && zone%2 == 1 {
		e.last = max(e.last, copiedEnd(text, from, zone))
	}
	s.reach = max(s.reach, e.last)
	return e
}

// copiedEnd is where an address in code ends whose host begins at from. Telegram makes no link
// there and so ends none: a tap copies the whole of the code, and the program it is pasted into
// may read on up to a space or a line break. Of the marks at the end only those go that lead
// nowhere else.
func copiedEnd(text []char, from, zone int) int {
	var unopened [len(closing)]int
	end := from
	for end < len(text) && text[end].zone == zone && text[end].r != ' ' && text[end].r != '\n' {
		if n := strings.IndexRune(opening, text[end].r); n >= 0 {
			unopened[n]--
		}
		if n := strings.IndexRune(closing, text[end].r); n >= 0 {
			unopened[n]++
		}
		end++
	}
	for ; end > from; end-- {
		last := text[end-1].r
		n := strings.IndexRune(closing, last)
		if n >= 0 && unopened[n] > 0 {
			unopened[n]--
		} else if !strings.ContainsRune(marksAfterPath+marksAfterCode, last) {
			break
		}
	}
	return end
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
	// marksAfterCode go with those from the end of an address in code: the quotation marks.
	marksAfterCode = "\"«»“”‘’"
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

// pathEnds is where the path that begins at from ends: at the first character Telegram may end it
// at, and at the first where it ends for certain. So it does at a bracket nobody opened in the path.
// Before reach the last end is known (search), and the path is read for the first one before to.
func pathEnds(text []char, from, to, reach int) (first, last int) {
	var open [len(opening)]int
	first = -1
	for last = from; last < len(text); last++ {
		c := text[last]
		if c.zone != text[from].zone || c.cut && last > from || endsPath(c.r) {
			break
		}
		if first < 0 && (c.hidden && last > from || mayEndPath(c.r)) {
			first = last
		}
		if from < reach && (first >= 0 || last >= to) {
			break
		}
		if n := strings.IndexRune(opening, c.r); n >= 0 {
			open[n]++
		}
		if n := strings.IndexRune(closing, c.r); n >= 0 {
			if open[n] == 0 {
				break
			}
			open[n]--
		}
	}
	if first < 0 {
		first = last
	}
	return first, last
}

// endsPath: a path goes no further than r for certain: a space, a line break, a quotation mark or
// a mark of General Punctuation but for those in mayEndPath.
func endsPath(r rune) bool {
	switch {
	case r == '\n', r == '<', r == '>', r == '"', r == '«', r == '»':
		return true
	case 0x2000 <= r && r <= 0x206F:
		return !joinsPath(r)
	}
	return unicode.Is(unicode.Z, r)
}

// mayEndPath: Telegram may take these for a part of a path, and nobody has recorded that it does.
// So it is with what is invisible (char.hidden).
func mayEndPath(r rune) bool { return unicode.IsControl(r) || joinsPath(r) }

// joinsPath: the joiners without a width and the dashes, U+2010 to U+2015.
func joinsPath(r rune) bool { return r == 0x200C || r == 0x200D || 0x2010 <= r && r <= 0x2015 }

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

// mentions finds the @names between from and to, and in the path of an address the e-mails. A name
// goes on past to, which may be where a scheme begins: "@acme_https://…".
// Whatever stands before "@" is no matter to a name: of "#sale@acme" Telegram makes a link to the
// channel. One letter is no name.
func mentions(text []char, from, to int, add func(kind LinkKind, from, to int)) {
	for i := from; i < to; i++ {
		if text[i].r != '@' {
			continue
		}
		if start, end := emailAround(text[:to], from, i); email(text[start:end]) && hasHost(text[:end], i+1) {
			add(LinkEmail, start, end)
			i = end - 1
			continue
		}
		end := i + 1
		for end < len(text) && text[end].zone == text[i].zone && (latin(text[end].r) || decimal(text[end].r) || text[end].r == '_') {
			end++
		}
		if end-i > 2 {
			add(LinkMention, i, end)
			i = end - 1
		}
	}
}

// emailAround is what may be an e-mail with its "@" at i, not before from.
func emailAround(text []char, from, i int) (start, end int) {
	start, end = i, i+1
	for start > from && (inHost(text[start-1].r) || strings.ContainsRune(".+", text[start-1].r)) {
		start--
	}
	for end < len(text) && (inHost(text[end].r) || text[end].r == '.') {
		end++
	}
	return start, withoutMarks(text, i+1, end, ".")
}
