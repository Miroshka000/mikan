package echo

import (
	"cmp"
	"encoding/base64"
	"iter"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"mikan/internal/panel/addons/credscan"
)

const (
	// nativeToken is the length of the panel's own tokens, letters and digits (domain.Users).
	nativeToken = 24
	// minToken and maxToken bound the words asked about anywhere in a text: the tokens of
	// imported links are of 16 characters and up to 128 (panelimport).
	minToken = 16
	maxToken = 128
	// linkCodeLen is the length of a code that links a subscription (tgate.LinkCode).
	linkCodeLen = 38
	// minBase64 is the shortest run read as base64: an address with a token is longer.
	minBase64 = 32
	// base64Starts is how many beginnings of a run are tried: "/" is a letter of base64 and
	// also what stands before it in an address.
	base64Starts = 8
	// maxLayers is how many times over a string is read decoded: an address in an app's link,
	// that link in one shared on, and one more wrapping.
	maxLayers = 3
)

// What stands for a value known by its form alone: whose it is, it does not say.
const (
	placeholderLink = "{{mikan:sub_link}}"
	placeholderHapp = "{{mikan:happ_link}}"
	placeholderApp  = "{{mikan:mini_app}}"
	startCommand    = "/start"
	// maskedSecret stands for what no placeholder gives.
	maskedSecret = "***"
)

const (
	// SentenceEnd is the punctuation of the sentence an address is in, not of the address.
	SentenceEnd = ".,;:!?"
	// partEnds are the characters a part of an address's path ends at; the backslash is of JSON.
	partEnds = `/?#&\`
	// miniAppPath is the Mini App behind the path of the subscriptions (botpanel.Local.MiniAppURL).
	miniAppPath = "/tg"
)

var happLink = regexp.MustCompile(`(?i)happ://crypt`)

// span is a piece of a string to cut out, by its bytes, and what to put there.
type span struct {
	start, end int
	with       string
}

// finder finds what of a string to cut out.
type finder struct {
	known []Known // the longest first
	judge judge
}

// byLength are the values from the longest to the shortest: an address may begin with another.
func byLength(known []Known) []Known {
	known = slices.DeleteFunc(slices.Clone(known), func(k Known) bool { return k.Value == "" })
	slices.SortStableFunc(known, func(a, b Known) int { return len(b.Value) - len(a.Value) })
	return known
}

// spans are the pieces of s to cut out, in order and apart.
func (f finder) spans(s string) []span {
	var out []span
	for _, k := range f.known {
		for from := 0; ; {
			i := strings.Index(s[from:], k.Value)
			if i < 0 {
				break
			}
			start := from + i
			from = start + len(k.Value)
			out = append(out, span{start, from, k.Placeholder})
		}
	}
	return apart(append(out, f.secrets(s, maxLayers, true)...))
}

// apart makes pieces that overlap one, with what the first of them puts in; of those that begin
// together the first is the one found first.
func apart(spans []span) []span {
	slices.SortStableFunc(spans, func(a, b span) int { return a.start - b.start })
	out := spans[:0]
	for _, s := range spans {
		if n := len(out); n > 0 && s.start < out[n-1].end {
			out[n-1].end = max(out[n-1].end, s.end)
			continue
		}
		out = append(out, s)
	}
	return out
}

// secrets finds what is known by its form or by the judge. layers is how many times over s may
// be read decoded, inBase64 whether out of base64 too.
func (f finder) secrets(s string, layers int, inBase64 bool) []span {
	var out []span
	for start, end := range runs(s) {
		r := newRun(s[start:end])
		found := f.inRun(r, layers, inBase64)
		for from, to := range f.linkCodes(r.text) {
			found = append(found, r.code(s[:start], from, to))
		}
		for _, in := range found {
			out = append(out, span{start + in.start, start + in.end, in.with})
		}
	}
	return out
}

// inRun finds the subscriptions' addresses and tokens in a run of an address's characters.
func (f finder) inRun(r *run, layers int, inBase64 bool) []span {
	var out []span
	if at := happLink.FindStringIndex(r.text); at != nil {
		start, end := r.address(at[0], r.trimmed(at[1]))
		out = append(out, span{start, end, placeholderHapp})
	}
	for from, to := range words(r.text) {
		if f.judge.token(r.text[from:to]) {
			out = append(out, r.link(from, to))
		}
	}
	out = append(out, f.inPath(r)...)
	for from, to := range credscan.SignedTokens(r.text) {
		if f.judge.signed(r.text[from:to]) {
			out = append(out, r.link(from, to))
		}
	}
	if layers == 0 {
		return out
	}
	return append(out, f.encoded(r, layers, inBase64)...)
}

// inPath finds what the parts of an address's path give away in a run: the path of the panel's
// subscriptions and the tokens of imported links.
func (f finder) inPath(r *run) []span {
	var out []span
	for from, to := range segments(r) {
		part := r.text[from:to]
		if decoded, ok := credscan.PercentDecoded(part); ok {
			part = decoded // 3x-ui's admin may have put a space into one
		}
		if f.judge.path(part) {
			if own, ok := r.own(from, to); ok {
				out = append(out, own)
			}
		}
		if f.judge.segment(r.text[:from], part) {
			out = append(out, r.link(from, to))
		}
	}
	return out
}

// encoded finds what a run holds escaped or in base64, by reading it decoded once more.
func (f finder) encoded(r *run, layers int, inBase64 bool) []span {
	var out []span
	hidden := func(from, to int, decoded string, inBase64 bool) {
		if found := f.secrets(decoded, layers-1, inBase64); len(found) > 0 {
			start, end := r.address(from, to)
			out = append(out, span{start, end, cmp.Or(found[0].with, startCommand)})
		}
	}
	if decoded, ok := credscan.PercentDecoded(r.text); ok {
		hidden(0, r.trimmed(0), decoded, inBase64)
	}
	if strings.Contains(r.text, `\/`) {
		hidden(0, r.trimmed(0), strings.ReplaceAll(r.text, `\/`, "/"), inBase64)
	}
	if inBase64 {
		for from, to := range runsOf(r.text, isBase64) {
			if decoded, ok := fromBase64(r.text[from:to]); ok {
				hidden(from, to, decoded, false)
			}
		}
	}
	return out
}

// EndsValue: rest, what a text has right behind a value the panel puts in, does not go on with its
// address: it is empty, or begins, past the punctuation of a sentence, with what is in no address.
// A letter there makes another word of the token, and a value nobody named (Known) is known by its
// words.
func EndsValue(rest string) bool {
	next, n := utf8.DecodeRuneInString(strings.TrimLeft(rest, SentenceEnd))
	return n == 0 || !inAddress(next)
}

// linkCodes yields the words of a run that hold a code of the panel's, whatever is glued to it.
func (f finder) linkCodes(run string) iter.Seq2[int, int] {
	return func(yield func(from, to int) bool) {
		for from, to := range runsOf(run, isWord) {
			for i := from; i+linkCodeLen <= to; i++ {
				if f.judge.linkCode(run[i : i+linkCodeLen]) {
					if !yield(from, to) {
						return
					}
					break
				}
			}
		}
	}
}

// words yields the words of a run a token could be: whole, without the "_" and "-" a markup may
// have left around, and between them for the panel's own tokens, which have none. Behind a "/" also
// the beginning of a longer one, as long as such a token: letters may be glued to its end.
func words(run string) iter.Seq2[int, int] {
	return func(yield func(from, to int) bool) {
		fits := func(from, to int) bool { return to-from >= minToken && to-from <= maxToken }
		for from, to := range runsOf(run, isWord) {
			if fits(from, to) && !yield(from, to) {
				return
			}
			for a, b := range marked(run[from:to]) {
				if fits(a, b) && !yield(from+a, from+b) {
					return
				}
			}
			if from > 0 && run[from-1] == '/' && glued(run[from:to]) && !yield(from, from+nativeToken) {
				return
			}
		}
	}
}

// glued: word begins with what could be the panel's own token and goes on with a letter or a digit.
func glued(word string) bool {
	return len(word) > nativeToken && strings.IndexFunc(word[:nativeToken+1], notAlnum) < 0
}

// marked yields the pieces of a word with "_" or "-" in it that a token could be: the word
// without those around it, and between them what is as long as the panel's own.
func marked(word string) iter.Seq2[int, int] {
	return func(yield func(from, to int) bool) {
		if !strings.ContainsAny(word, "_-") {
			return
		}
		left := len(word) - len(strings.TrimLeft(word, "_-"))
		right := len(strings.TrimRight(word, "_-"))
		if (left > 0 || right < len(word)) && !yield(left, right) {
			return
		}
		for from, to := range runsOf(word, isAlnum) {
			if to-from == nativeToken && !yield(from, to) {
				return
			}
		}
	}
}

// segments yields what stands in a run between a "/" and what ends a part of a path.
func segments(r *run) iter.Seq2[int, int] {
	return func(yield func(from, to int) bool) {
		for i := range len(r.text) {
			if r.text[i] != '/' {
				continue
			}
			from := i + 1
			var to int
			if n := strings.IndexAny(r.text[from:], partEnds); n >= 0 {
				to = from + n
			} else {
				to = r.trimmed(from)
			}
			if to > from && to-from <= maxToken && !yield(from, to) {
				return
			}
		}
	}
}

// fromBase64 is the text a run of base64 of either alphabet holds; ok is false when it is none.
func fromBase64(run string) (decoded string, ok bool) {
	run = strings.NewReplacer("-", "+", "_", "/").Replace(run)
	for range base64Starts {
		if len(run) < minBase64 {
			return "", false
		}
		whole := run
		if len(whole)%4 == 1 {
			whole = whole[:len(whole)-1] // no text ends so: the last letter is not of it
		}
		if b, err := base64.RawStdEncoding.DecodeString(whole); err == nil && readable(b) {
			return string(b), true
		}
		_, rest, cut := strings.Cut(run, "/")
		if !cut {
			return "", false
		}
		run = rest
	}
	return "", false
}

// readable: b is a text and not the bytes something else decodes to.
func readable(b []byte) bool {
	return utf8.Valid(b) && !strings.ContainsFunc(string(b), func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t'
	})
}

// runs yields the pieces of s an address could be whole in.
func runs(s string) iter.Seq2[int, int] { return runsOf(s, inAddress) }

// runsOf yields the longest pieces of s of the characters in.
func runsOf(s string, in func(rune) bool) iter.Seq2[int, int] {
	return func(yield func(from, to int) bool) {
		from := -1
		for i, r := range s {
			switch {
			case in(r) && from < 0:
				from = i
			case !in(r) && from >= 0:
				if !yield(from, i) {
					return
				}
				from = -1
			}
		}
		if from >= 0 {
			yield(from, len(s))
		}
	}
}

// inAddress: r may be in an address as people send it, a name in their own letters included. A
// backslash is where JSON is in a string of JSON.
func inAddress(r rune) bool {
	if r < utf8.RuneSelf {
		return isAlnum(r) || strings.ContainsRune(`-._~:/?#@!$&*+,;=%\`, r)
	}
	return unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsDigit(r)
}

func isAlnum(r rune) bool {
	return 'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9'
}

func notAlnum(r rune) bool { return !isAlnum(r) }

func isWord(r rune) bool { return isAlnum(r) || r == '_' || r == '-' }

func isBase64(r rune) bool { return isWord(r) || r == '+' || r == '/' }
