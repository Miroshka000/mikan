package echo

import (
	"regexp"
	"strings"

	"mikan/internal/panel/addons/bot/rules"
	"mikan/internal/panel/addons/credscan"
)

// spaces may stand between /start and what is said with it.
const spaces = " \t\n\f\r"

var (
	// scheme begins an address; JSON may write its slashes escaped.
	scheme = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*:(?://|\\/\\/)`)
	// importPage is the panel's page that opens a subscription in an app (part 7.15).
	importPage = regexp.MustCompile(`^https?://[^?#]*\?(?:[^#]*&)?import=([a-z0-9_-]{1,32})(?:[&#]|$)`)
	// startWord is what a code to link a subscription is sent with.
	startWord = regexp.MustCompile(`^/start(?:@[A-Za-z0-9_]+)?$`)
)

// run is a run of an address's characters. What tells the address a piece of it is in is read
// once: a text of anybody's may hold hundreds of pieces, and going over the run for each holds the
// bot for everybody.
type run struct {
	text              string
	scheme, schemeEnd int  // the first scheme, behind the run's end when there is none
	separator         int  // the first "/" or "?", the same
	end               int  // without the punctuation of the sentence the run is in
	last              span // what the link made last is, mostly that of the next piece too
}

func newRun(text string) *run {
	r := &run{text: text, scheme: len(text), schemeEnd: len(text) + 1, separator: len(text), end: len(strings.TrimRight(text, SentenceEnd))}
	if at := scheme.FindStringIndex(text); at != nil {
		r.scheme, r.schemeEnd = at[0], at[1]
	}
	if at := strings.IndexAny(text, "/?"); at >= 0 {
		r.separator = at
	}
	return r
}

// address is the address a piece of a run is in: from its scheme, the first of the run as one
// address may carry another, or without one from the start of the run, to the run's end. A piece
// with nothing of an address before it stands alone.
func (r *run) address(from, to int) (start, end int) {
	switch {
	case r.scheme < from && r.schemeEnd <= to:
		return r.scheme, r.trimmed(to)
	case r.separator < from:
		return 0, r.trimmed(to)
	}
	return from, to
}

// trimmed is the end of the run without the punctuation of the sentence it is in, not before
// least.
func (r *run) trimmed(least int) int { return max(least, r.end) }

// link is the address around a token, or the token alone where it stands so.
func (r *run) link(from, to int) span {
	start, end := r.address(from, to)
	if r.last.start == start && r.last.end == end {
		return r.last
	}
	with := placeholderLink
	if app := importPage.FindStringSubmatch(r.text[start:end]); app != nil {
		with = "{{mikan:import:" + app[1] + "}}"
	}
	r.last = span{start, end, with}
	return r.last
}

// own is the address around the path of the panel's subscriptions, whatever its host is: the
// Mini App's, or any other with a path long enough to be a secret; behind a shorter one only
// tokens are looked for.
func (r *run) own(from, to int) (out span, ok bool) {
	start, end := r.address(from, to)
	if behind, ok := strings.CutPrefix(r.text[to:end], miniAppPath); ok && (behind == "" || strings.ContainsRune(partEnds, rune(behind[0]))) {
		with := placeholderApp
		if _, anchor, _ := strings.Cut(behind, "#"); rules.Placeholders["mini_app"].Anchor.MatchString(anchor) {
			with = "{{mikan:mini_app#" + anchor + "}}"
		}
		return span{start, end, with}, true
	}
	return r.link(from, to), to-from >= credscan.MinSubPath
}

// code is what goes with a code at from to to of the run, which stands in a text behind before:
// behind /start the code with the space before it, elsewhere the address around it or the code
// alone for /start. The offsets are of the run, and the space is before it.
func (r *run) code(before string, from, to int) span {
	if from == 0 {
		said := strings.TrimRight(before, spaces)
		if len(said) < len(before) && startWord.MatchString(said[strings.LastIndexAny(said, spaces)+1:]) {
			return span{len(said) - len(before), to, ""}
		}
	}
	start, end := r.address(from, to)
	return span{start, end, startCommand}
}
