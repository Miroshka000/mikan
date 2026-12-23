package credscan

import (
	"encoding/base64"
	"encoding/hex"
	"iter"
	"strings"
)

// maxLayers is how many times over a text is read again with its escapes undone: an address in
// an app's link (subpage.LinkURLEnc), that link in one shared on, and one more wrapping.
const maxLayers = 3

// shortest is the length no credential is under: "a://b/" and the shortest path of the
// subscriptions. The words of the tables and the secrets of the settings are longer.
const shortest = len("a://b/") + minSubPath

// The runs of base64 and hex worth decoding hold the shortest secret, minSecret bytes.
const (
	minBase64 = (minSecret*8 + 5) / 6
	minHex    = minSecret * 2
)

// standardAlphabet writes base64 of the alphabet for addresses in the standard one.
var standardAlphabet = strings.NewReplacer("-", "+", "_", "/")

// reading is a way to read a text: as it stands, or what is written in another reading of it.
type reading struct {
	text string
	// binary: a letter right beside a credential may be none of its own (isBinary).
	binary bool
	in     *reading   // the reading the text is written in; nil for the text as it stands
	undo   escape     // what was undone in the whole of it; nil when run was decoded
	run    encodedRun // what was decoded of it

	// What was undone on the way here: %XX, the breaks between lines, and base64 or hex, code being
	// the characters of that one.
	percent, joined bool
	code            *chars

	places []span // where in the reading in each byte of the text stands, once it was asked for
}

// encodedRun is a run of base64 or hex: skip characters at its beginning are none of the
// encoding's, and each units of the rest write bytes bytes.
type encodedRun struct {
	span
	code               *chars
	skip, units, bytes int
}

// read is text as it stands.
func read(text string) *reading { return &reading{text: text, binary: isBinary(text)} }

// readings yields the ways to read text: its layers, and what is written in each of them. A text
// of JSON is read here as it stands and by its %XX alone: its strings are read one by one, each
// as what it says.
func readings(text string, asJSON bool) iter.Seq[*reading] {
	return func(yield func(*reading) bool) {
		if len(text) < shortest {
			return
		}
		for r := range read(text).layers(asJSON) {
			if !yield(r) {
				return
			}
			if asJSON {
				continue
			}
			for within := range r.written() {
				if !yield(within) {
					return
				}
			}
		}
	}
}

// layers yields r as it stands, then with its escapes undone layer by layer: the %XX of an
// address inside another alone and, unless percentOnly, every kind at once, whichever was written
// over which.
func (r *reading) layers(percentOnly bool) iter.Seq[*reading] {
	return func(yield func(*reading) bool) {
		if !yield(r) {
			return
		}
		percent, every := r, r
		if percentOnly {
			every = nil
		}
		for range maxLayers {
			percent, every = percent.undone(percentEscape), every.undone(anyEscape)
			if percent != nil && !yield(percent) {
				return
			}
			if every != nil && (percent == nil || every.text != percent.text) && !yield(every) {
				return
			}
		}
	}
}

// written yields what the runs of base64 and hex in r encode, by its layers; and the same of r
// with its lines joined, that text first, as base64 and a long key are broken into lines. Nothing
// tells there where a line begins: a letter beside a credential may be the next line's.
func (r *reading) written() iter.Seq[*reading] {
	return func(yield func(*reading) bool) {
		joined := r.undone(lineBreak)
		if joined != nil {
			joined.joined, joined.binary = true, true
			if !yield(joined) {
				return
			}
		}
		for _, lines := range []*reading{r, joined} {
			for encoded := range lines.runs() {
				for layer := range encoded.layers(false) {
					if !yield(layer) {
						return
					}
				}
			}
		}
	}
}

// undone is r with its escapes undone once; nil when it has none, or r is nil.
func (r *reading) undone(by escape) *reading {
	if r == nil {
		return nil
	}
	var b strings.Builder
	percent, from := r.percent, 0
	for {
		at, size, char := by.next(r.text, from)
		if size == 0 {
			break
		}
		percent = percent || r.text[at] == '%'
		b.WriteString(r.text[from:at])
		b.WriteString(char)
		from = at + size
	}
	if from == 0 {
		return nil
	}
	b.WriteString(r.text[from:])
	u := read(b.String())
	u.in, u.undo, u.percent, u.joined, u.code = r, by, percent, r.joined, r.code
	return u
}

// PercentDecoded is text with each %XX of it decoded, once; what is no %XX, a lone "%" say, stays
// as it is. ok is false when text holds none.
func PercentDecoded(text string) (decoded string, ok bool) {
	u := read(text).undone(percentEscape)
	if u == nil {
		return "", false
	}
	return u.text, true
}

// runs yields what the runs of base64, in either alphabet, and of hex in r encode. A run may
// begin with letters of a word right before the encoding's, so it is read from each of its first
// characters that a byte can begin at. Most runs are words and encode nothing: what they decode
// to has no text in it, and is passed over. A nil reading has none.
func (r *reading) runs() iter.Seq[*reading] {
	return func(yield func(*reading) bool) {
		if r != nil && r.base64Runs(yield) {
			r.hexRuns(yield)
		}
	}
}

// base64Runs yields what the runs of base64 in r encode; false once yield wants no more.
func (r *reading) base64Runs(yield func(*reading) bool) bool {
	for run := range base64Any.runs(r.text, minBase64) {
		chars := standardAlphabet.Replace(r.text[run.from:run.to])
		for skip := range 4 {
			end := len(chars)
			if (end-skip)%4 == 1 {
				end-- // six bits are no byte
			}
			b, err := base64.RawStdEncoding.DecodeString(chars[skip:end])
			if err == nil && hasText(b) && !yield(r.decoded(encodedRun{run, base64Any, skip, 4, 3}, b)) {
				return false
			}
		}
	}
	return true
}

// hexRuns yields what the runs of hex in r encode; false once yield wants no more.
func (r *reading) hexRuns(yield func(*reading) bool) bool {
	for run := range hexDigits.runs(r.text, minHex) {
		for skip := range 2 {
			from := run.from + skip
			b, err := hex.DecodeString(r.text[from : from+(run.to-from)/2*2])
			if err == nil && hasText(b) && !yield(r.decoded(encodedRun{run, hexDigits, skip, 2, 1}, b)) {
				return false
			}
		}
	}
	return true
}

// decoded is what run of r encodes, the bytes b.
func (r *reading) decoded(run encodedRun, b []byte) *reading {
	d := read(string(b))
	d.in, d.run, d.percent, d.code = r, run, r.percent, run.code
	return d
}

// source is where in the text read the part s of r stands: whole escapes, and all characters of
// base64 or hex that encode a part of it. No part is where the next character begins.
func (r *reading) source(s span) span {
	switch {
	case r.in == nil:
		return s
	case r.undo == nil:
		s = r.run.encoding(s)
	default:
		s = placed(r.sources(), s, len(r.in.text))
	}
	return r.in.source(s)
}

// placed is where the part s of a text stands whose bytes stand at places in another, length
// long.
func placed(places []span, s span, length int) span {
	switch {
	case s.from < s.to:
		return span{places[s.from].from, places[s.to-1].to}
	case s.from < len(places):
		return span{places[s.from].from, places[s.from].from}
	}
	return span{length, length}
}

// encoding is where in the text the run is in the characters stand that encode the part s of
// what it encodes.
func (run encodedRun) encoding(s span) span {
	from := run.from + run.skip
	return span{from + s.from/run.bytes*run.units, min(from+(s.to+run.bytes-1)/run.bytes*run.units, run.to)}
}

// sources are where in the reading r is written in each byte of its text stands.
func (r *reading) sources() []span {
	if r.places != nil {
		return r.places
	}
	written := r.in.text
	r.places = make([]span, 0, len(r.text))
	for from := 0; from < len(written); {
		at, size, char := r.undo.next(written, from)
		for ; from < at; from++ {
			r.places = append(r.places, span{from, from + 1})
		}
		for range len(char) {
			r.places = append(r.places, span{at, at + size})
		}
		from = at + size
	}
	return r.places
}
