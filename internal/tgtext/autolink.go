package tgtext

import (
	"cmp"
	"slices"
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
//   - A "?" or "#" right behind a host may be in the name of a user to Telegram, which goes on up to
//     an "@": "ours.example?@,evil.example" is two links then. What stands behind that "@" is looked
//     through anew.
//   - A name behind "@" and an e-mail in a path are links of their own: Telegram looks for them
//     apart, and they are live where it takes the address around them for none, as behind "1.".

// char is a character of a text as a person sees it, with the invisible ones left out.
type char struct {
	r      rune
	at     int  // its place in the text, in bytes
	zone   int  // the piece of the text between borders of code it is in, odd for code
	hidden bool // something invisible stands right before it
	cut    bool // and that ends a path for certain (endsPath)
	// from and to are where it begins and ends with what is invisible right beside it: Telegram takes
	// that for a part of a host and of a path, but for what ends one.
	from, to int
}

func (c char) end() int     { return c.at + utf8.RuneLen(c.r) }
func (c char) inCode() bool { return c.zone%2 == 1 }

// follows and leads: something invisible that Telegram takes for a part of an address stands right
// before it, or right behind.
func (c char) follows() bool { return c.from < c.at }
func (c char) leads() bool   { return c.to > c.end() }

// wordJoiner is what Defuse puts behind a dot and "@".
const wordJoiner = '\u2060'

// visible is the text without what is invisible in it: "acme\u200b.dev" looks like an address
// and is one to some. A word joiner right behind a dot or "@" stays, as the mark of Defuse that
// there is no link here.
func visible(t Text) []char {
	borders := codeBorders(t)
	out := make([]char, 0, len(t.Plain))
	zone, hidden, cut, last := 0, false, false, rune(0)
	from := 0 // of what is invisible, in one zone and no end of a path, right before i
	for i, r := range t.Plain {
		for zone < len(borders) && borders[zone] <= i {
			zone, from = zone+1, i
		}
		end := i + utf8.RuneLen(r)
		switch {
		case !invisible(r) || r == wordJoiner && defusable(last):
			out = append(out, char{r: r, at: i, zone: zone, hidden: hidden, cut: cut, from: from, to: end})
			hidden, cut, from = false, false, end
		case endsPath(r):
			hidden, cut, from = true, true, end
		default:
			hidden = true
			if n := len(out); n > 0 && out[n-1].to == i && out[n-1].zone == zone {
				out[n-1].to = end
			}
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
//
// An address with a scheme on one side of a border of code and its host on the other is read as if
// the code were not there: where the panel writes it anew the code goes with the old one, and what
// stood behind the border is a part of the address. What Telegram makes of the text as it is counts
// too, so such a text is read both ways.
func addresses(t Text) []Link {
	text := visible(t)
	asIs := search{plain: t.Plain, text: text}
	asIs.all()
	out := asIs.links
	if len(asIs.across) > 0 {
		uncode(text, asIs.across)
		joined := search{plain: t.Plain, text: text, joined: true}
		joined.all()
		out = append(out, joined.links...)
	}
	slices.SortStableFunc(out, func(a, b Link) int { return cmp.Or(cmp.Compare(a.Start, b.Start), cmp.Compare(b.End, a.End)) })
	return slices.Compact(out)
}

// uncodedZone is that of the words uncode took out of code.
const uncodedZone = -2

// uncode takes the words around the places given, up to the spaces beside them, out of code.
func uncode(text []char, places []int) {
	space := func(c char) bool { return c.r == ' ' || c.r == '\n' }
	for _, place := range places {
		if text[place].zone == uncodedZone {
			continue
		}
		for place > 0 && !space(text[place-1]) {
			place--
		}
		for ; place < len(text) && !space(text[place]); place++ {
			text[place].zone = uncodedZone
		}
	}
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

// appSchemes are the schemes Telegram looks for apart from any other address and with whatever
// before them (TDLib, match_tg_urls): in the path of a site too, and in "xtg://" from the "t" on.
var appSchemes = []string{"tg", "ton", "tonsite"}

// appBefore tells whether "://" stands at i with one of appSchemes before it, and where that begins,
// not before from.
func appBefore(text []char, from, i int) (start int, ok bool) {
	if text[i].r != ':' || text[i+1].r != '/' || text[i+2].r != '/' {
		return 0, false
	}
	for _, name := range appSchemes {
		start = i - len(name)
		if start >= from && spells(text[start:i], name) {
			return start, true
		}
	}
	return 0, false
}

// spells: the text is name, in small letters or not. They are as long.
func spells(text []char, name string) bool {
	for i, c := range text {
		if unicode.ToLower(c.r) != rune(name[i]) {
			return false
		}
	}
	return true
}

// search looks through a text for addresses, from its start to its end.
type search struct {
	plain string
	text  []char
	links []Link
	// across are the places where a scheme begins with its "://" behind a border of code. Such an
	// address is a link of the second reading alone, the joined one.
	across []int
	joined bool
	// reach is the furthest an address went so far. One that begins before it is a piece of that
	// address and goes as far: to look for the end anew each time would take the square of the text.
	reach int
	// mark is the first "/" or "@" at or behind the last place asked about (nameEnd).
	mark int
	app  stretch
	// scheme is the address with a scheme that goes the furthest so far, and site the one without.
	scheme, site around
}

// around is an address others may be in, in bytes.
type around struct {
	start, end int
	url        string // Link.Outer of those in it
}

func (a around) holds(l Link) bool { return a.start <= l.Start && l.End <= a.end }

func (s *search) add(kind LinkKind, from, to int) {
	l := Link{Kind: kind, Start: s.text[from].from, End: s.text[to-1].to}
	switch kind {
	case LinkScheme: // its name begins the link whatever stands before it
		l.Start = s.text[from].at
	case LinkMention: // a name is of letters, digits and "_" alone
		l.Start, l.End = s.text[from].at, s.text[to-1].end()
	}
	l.URL = s.plain[l.Start:l.End]
	if s.scheme.holds(l) {
		l.Outer = s.scheme.url
	} else if s.site.holds(l) {
		l.Outer = s.site.url
	}
	if kind != LinkScheme && l.Start < s.scheme.end {
		l.Kind = LinkInside
	}
	s.links = append(s.links, l)
	if kind != LinkScheme && kind != LinkURL {
		return
	}
	a := around{start: l.Start, end: l.End}
	if standsFree(s.text, from) {
		a.url = l.URL
	}
	furthest := &s.scheme
	if kind == LinkURL {
		furthest = &s.site
	}
	if a.end > furthest.end {
		*furthest = a
	}
}

// standsFree: nothing before the address that begins at i keeps Telegram from making a link of it, as
// "1." does or "/". Nor may it be in the path of another: that of "a.b/(https://…" takes it along,
// and "a.b" is no address in the end. Only then what is in the address is no link of its own.
func standsFree(text []char, i int) bool {
	if i > 0 && !endsPath(text[i-1].r) && !strings.ContainsRune("([{,;:!", text[i-1].r) {
		return false
	}
	for ; i > 0 && !endsWord(text[i-1].r); i-- {
		if strings.ContainsRune("./?#@", text[i-1].r) {
			return false
		}
	}
	return true
}

// endsWord: no part of an address goes past r, be it the name of a user, the host or the path.
func endsWord(r rune) bool { return unicode.Is(unicode.Z, r) || strings.ContainsRune("\n<>\"«»", r) }

func (s *search) all() {
	text, done := s.text, 0
	for i := 0; i+len("://") <= len(text); i++ {
		start, ok := schemeBefore(text, done, i)
		if !ok {
			continue
		}
		s.bare(done, s.nameBefore(done, start, i))
		from := i + len("://")
		slashes := text[from-1]
		e := s.endsOf(from, len(text), slashes.zone, endsNamedHost)
		if _, ok := appBefore(text, start, i); ok {
			e.last = max(e.last, s.appEnd(from))
		}
		if s.joined || text[start].zone == slashes.zone {
			s.add(LinkScheme, start, e.last)
		} else {
			s.across = append(s.across, start)
		}
		if !slashes.inCode() {
			s.apps(from, e.first)
			s.mentions(e.host, e.first)
		}
		done = e.first
		i = done - 1
	}
	s.bare(done, len(text))
}

// nameBefore is how far to look for a host before the scheme that begins at start, with its "://" at i. The
// name of the scheme is the end of a host as well when a dot stands before it: "123.tg://user?id=1" is a
// link to the site 123.tg and one to an account. No host ends with "http" or "https", and "1.https://…" is
// an item of a list.
func (s *search) nameBefore(from, start, i int) int {
	name := s.text[start:i]
	web := len(name) == 4 && spells(name, "http") || len(name) == 5 && spells(name, "https")
	if start == from || s.text[start-1].r != '.' || web {
		return start
	}
	return i
}

// apps finds the links to apps of Telegram's own in an address, between from and to.
func (s *search) apps(from, to int) {
	for i := from; i+len("://") <= to; i++ {
		if start, ok := appBefore(s.text, from, i); ok {
			s.add(LinkScheme, start, max(s.appEnd(i+len("://")), i+len("://")))
		}
	}
}

// appEnd is where a link to an app of Telegram's own ends whose "://" is right before from. A bracket
// nobody opened does not end it, as it does the path of a site: "tg://resolve?domain=a)&domain=b" is
// one link.
func (s *search) appEnd(from int) int {
	zone := s.text[from-1].zone
	return s.app.endFrom(s.text, from, func(c char) bool { return c.zone != zone || c.cut || endsPath(c.r) })
}

// bare finds the links without a scheme between from and to.
func (s *search) bare(from, to int) {
	text := s.text
	for i := from; i < to; {
		if text[i].inCode() || endsHost(text[i].r) {
			i++
			continue
		}
		host := hostEnd(text, i, to, text[i].zone, endsHost)
		if !hasHost(text[:host], i) {
			s.mentions(i, host)
			i = host
			continue
		}
		for strings.ContainsRune(marksAround, text[i].r) && !hostAt(text[:host], i) && (text[i].r != '.' || !text[i].follows()) {
			i++
		}
		e := s.endsOf(i, s.nameEnd(host, to), text[i].zone, endsHost)
		if email(text[i:e.last]) {
			s.add(LinkEmail, i, e.last)
		} else {
			s.add(LinkURL, i, e.last)
			s.mentions(e.host, e.first)
		}
		i = e.first
	}
}

// nameEnd is where the name of a user ends that an address without a scheme begins with when "?" or
// "#" stands right behind its host at i: behind the "@", if no "/" is before it. It is to without
// one. Telegram takes what follows for the host, or nothing, and ends the address there. In turn of
// the calls i only grows.
func (s *search) nameEnd(i, to int) int {
	if i == to || s.text[i].r != '?' && s.text[i].r != '#' {
		return to
	}
	for s.mark = max(s.mark, i); s.mark < to && s.text[s.mark].r != '/' && s.text[s.mark].r != '@'; {
		s.mark++
	}
	if s.mark < to && s.text[s.mark].r == '@' {
		return s.mark + 1
	}
	return to
}

// ends is where an address ends: its host, the whole of it at the earliest, from where the text
// is looked through anew, and at the latest, up to where it is one address to the policy.
type ends struct{ host, first, last int }

// endsOf finds the ends of an address whose host begins at from, in the zone given, and ends where
// endsHost says. Only the last one may lie behind to, where an address with a scheme begins: Telegram
// may take that for a part of the path before it.
func (s *search) endsOf(from, to, zone int, endsHost func(rune) bool) ends {
	text := s.text
	host := hostEnd(text, from, to, zone, endsHost)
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
		_, copied := fullEnd(text, from, func(c char) bool { return c.zone != zone || c.r == ' ' || c.r == '\n' })
		e.last = max(e.last, copied)
	}
	s.reach = max(s.reach, e.last)
	return e
}

// stretch is a piece of the text no address in it goes past, and where those that go as far as they
// can end there.
type stretch struct{ limit, end int }

// endFrom is where an address with its host at from ends, which only grows from call to call.
func (s *stretch) endFrom(text []char, from int, stops func(char) bool) int {
	if from >= s.limit {
		s.limit, s.end = fullEnd(text, from, stops)
	}
	return s.end
}

// fullEnd is where an address ends that goes as far as it can: limit is the first character that stops
// it for certain, and of the marks at the end only those are left out that lead nowhere else. In code
// that is a space or a line break: Telegram makes no link there and so ends none, a tap copies the
// whole of the code, and the program it is pasted into may read on.
func fullEnd(text []char, from int, stops func(char) bool) (limit, end int) {
	var unopened [len(closing)]int
	for end = from; end < len(text) && !stops(text[end]); end++ {
		if n := strings.IndexRune(opening, text[end].r); n >= 0 {
			unopened[n]--
		}
		if n := strings.IndexRune(closing, text[end].r); n >= 0 {
			unopened[n]++
		}
	}
	limit = end
	for ; end > from; end-- {
		last := text[end-1].r
		n := strings.IndexRune(closing, last)
		if n >= 0 && unopened[n] > 0 {
			unopened[n]--
		} else if text[end-1].leads() || !strings.ContainsRune(marksAfterPath+marksAfterCode, last) {
			break
		}
	}
	return limit, end
}

// withoutMarks is the end of what is between from and to when the marks at its end are left out. One with
// something invisible behind it is not at the end to Telegram.
func withoutMarks(text []char, from, to int, marks string) int {
	for to > from && strings.ContainsRune(marks, text[to-1].r) && !text[to-1].leads() {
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

func hostEnd(text []char, from, to, zone int, endsHost func(rune) bool) int {
	for from < to && text[from].zone == zone && !endsHost(text[from].r) {
		from++
	}
	return from
}

// endsHost: a host without a scheme before it goes no further than r, endsNamedHost: nor does one with
// a scheme. That one goes on behind a control character, for up to "@" Telegram takes these for a part
// of the address, and what stands behind it is the host then.
func endsHost(r rune) bool { return unicode.IsControl(r) || endsNamedHost(r) }
func endsNamedHost(r rune) bool {
	return r == '\n' || unicode.Is(unicode.Z, r) || strings.ContainsRune("/?#", r)
}

func separator(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Z, r) }

const (
	opening = "([{"
	closing = ")]}"
)

// pathEnds is where the path that begins at from ends: at the first character Telegram may end it
// at, and at the first where it ends for certain. So it does at a bracket nobody opened in the path.
// Before reach the last end is known (search), and the path is read for the first one before to.
func pathEnds(text []char, from, to, reach int) (first, last int) {
	var open brackets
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
		if open.closesNone(c.r) {
			break
		}
	}
	if first < 0 {
		first = last
	}
	return first, last
}

// brackets are how many of each kind a path has open.
type brackets [len(opening)]int

// closesNone takes in the next character of the path: whether it closes a bracket nobody opened in it.
func (b *brackets) closesNone(r rune) bool {
	if n := strings.IndexRune(opening, r); n >= 0 {
		b[n]++
	}
	n := strings.IndexRune(closing, r)
	if n < 0 {
		return false
	}
	b[n]--
	return b[n] < 0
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
// address begins there. What the name begins with may belong to an address before it already, and all
// there is before the dot may be invisible.
func hostAt(text []char, i int) bool {
	if text[i].r != '.' {
		return ipv4(text, i)
	}
	named := i > 0 && text[i-1].zone == text[i].zone && inHost(text[i-1].r) || text[i].follows()
	return named && (text[i].leads() || topLevel(text[i+1:]))
}

// inHost: Telegram lets into a host the letters, the digits and three marks of ASCII, and any
// character from U+00C0 on. Those in between count here too, but for the quotation marks.
func inHost(r rune) bool {
	return latin(r) || decimal(r) || r == '-' || r == '_' || r == '~' || r >= utf8.RuneSelf && r != '«' && r != '»'
}

// topLevel: the text begins like the last part of a host, with two letters. So does the
// punycode of one, "xn--…". The second may be a sign over the first, as in ".भारत", and either of
// them invisible: among those are letters and signs too, U+3164 and U+FE0F.
func topLevel(text []char) bool {
	if len(text) == 0 || !unicode.IsLetter(text[0].r) {
		return false
	}
	return text[0].follows() || text[0].leads() || len(text) > 1 && (unicode.IsLetter(text[1].r) || unicode.IsMark(text[1].r))
}

// ipv4: four numbers of up to three digits with dots between them begin at i. To Telegram what is
// invisible and a border of code part them from the digits beside: "100\u200b1.2.3.4".
func ipv4(text []char, i int) bool {
	if i > 0 && decimal(text[i-1].r) && !text[i].hidden && text[i-1].zone == text[i].zone {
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
		for i < len(text) && i-first <= 3 && decimal(text[i].r) && (part < 3 || i == first || !text[i].hidden) {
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
func (s *search) mentions(from, to int) {
	text := s.text
	for i := from; i < to; i++ {
		if text[i].r != '@' {
			continue
		}
		if start, end := emailAround(text[:to], from, i); email(text[start:end]) && hasHost(text[:end], i+1) {
			s.add(LinkEmail, start, end)
			i = end - 1
			continue
		}
		end := i + 1
		for end < len(text) && text[end].zone == text[i].zone && (latin(text[end].r) || decimal(text[end].r) || text[end].r == '_') {
			end++
		}
		if end-i > 2 {
			s.add(LinkMention, i, end)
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
