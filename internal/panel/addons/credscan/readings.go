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

// escapes are the characters an escape begins with.
var escapes = charsOf("%&\\\x00")

// standardAlphabet writes base64 of the alphabet for addresses in the standard one.
var standardAlphabet = strings.NewReplacer("-", "+", "_", "/")

// reading is a way to read a text: as it stands, or what is written in another reading of it.
type reading struct {
	text string
	in   *reading // the reading the text is written in; nil for the text as it stands
	undo escape   // the escapes undone in the whole of it; nil when run was decoded
	run  encodedRun
	// percent: a %XX was undone on the way here, so what is found may be none where it stands.
	percent bool
	begins  []int // positions, once they were asked for
}

// encodedRun is a run of base64 or hex: skip characters at its beginning are none of the
// encoding's, and each units of the rest write bytes bytes.
type encodedRun struct {
	span
	skip, units, bytes int
}

// readings yields the ways to read text: its layers, and in each what its runs of base64 and hex
// encode. A text of JSON is read here as it stands and by its %XX alone: its strings are read
// one by one, each as what it says.
func readings(text string, isJSON bool) iter.Seq[*reading] {
	return func(yield func(*reading) bool) {
		if len(text) < shortest {
			return
		}
		for r := range layers(text, isJSON) {
			if !yield(r) {
				return
			}
			if isJSON {
				continue
			}
			for d := range r.decoded() {
				if !yield(d) {
					return
				}
			}
		}
	}
}

// layers yields text as it stands, then with its escapes undone layer by layer: the %XX of an
// address inside another alone, and every kind at once, whichever was written over which.
func layers(text string, isJSON bool) iter.Seq[*reading] {
	return func(yield func(*reading) bool) {
		percent := &reading{text: text}
		if !yield(percent) {
			return
		}
		every := percent
		if isJSON {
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

// next is the first escape of text from from on: where it begins, how long it is and the
// character it stands for. With none left it is the end of text, of no length.
func (by escape) next(text string, from int) (at, size int, char string) {
	for at = from; at < len(text); at++ {
		if !escapes[text[at]] {
			continue
		}
		if char, size = by(text[at:]); size > 0 {
			return at, size, char
		}
	}
	return at, 0, ""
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
	return &reading{text: b.String(), in: r, undo: by, percent: percent}
}

// decoded yields what the runs of base64, in either alphabet, and of hex in r encode. A run may
// begin with letters of a word right before the encoding's, so it is read from each of its first
// characters that a byte can begin at.
func (r *reading) decoded() iter.Seq[*reading] {
	return func(yield func(*reading) bool) {
		for run := range base64Any.runs(r.text, minBase64) {
			chars := standardAlphabet.Replace(r.text[run.from:run.to])
			for skip := range 4 {
				end := len(chars)
				if (end-skip)%4 == 1 {
					end-- // six bits are no byte
				}
				text, err := base64.RawStdEncoding.DecodeString(chars[skip:end])
				if err == nil && !yield(&reading{text: string(text), in: r, run: encodedRun{run, skip, 4, 3}}) {
					return
				}
			}
		}
		for run := range hexDigits.runs(r.text, minHex) {
			for skip := range 2 {
				from := run.from + skip
				text, err := hex.DecodeString(r.text[from : from+(run.to-from)/2*2])
				if err == nil && !yield(&reading{text: string(text), in: r, run: encodedRun{run, skip, 2, 1}}) {
					return
				}
			}
		}
	}
}

// isDecoded: the text is what base64 or hex encodes. Only the panel's own secrets are looked for
// in it: a number, a colon and a password in base64 are somebody's sign-in, not a bot's token.
func (r *reading) isDecoded() bool { return r.in != nil && r.undo == nil }

// source is where in the text read the part s of r stands: whole escapes, and of base64 and hex
// the whole run, half of which is of no use. Beside a run in the bytes of a format may stand a
// byte of the format's, so there it is the characters that encode the part, no more.
func (r *reading) source(s span) span {
	switch {
	case r.in == nil:
		return s
	case !r.isDecoded():
		at := r.positions()
		s = span{at[s.from], at[s.to]}
	case isBinary(r.in.text):
		s = r.run.encoding(s)
	default:
		s = r.run.span
		s.to += len(r.in.text[s.to:]) - len(strings.TrimLeft(r.in.text[s.to:], "="))
	}
	return r.in.source(s)
}

// encoding is where in the text the run is in the characters stand that encode the part s of
// what it encodes.
func (run encodedRun) encoding(s span) span {
	from := run.from + run.skip
	return span{from + s.from/run.bytes*run.units, min(from+(s.to+run.bytes-1)/run.bytes*run.units, run.to)}
}

// positions are where in the reading r is written in each byte of its text begins and, one more,
// where the last one ends.
func (r *reading) positions() []int {
	if r.begins != nil {
		return r.begins
	}
	written := r.in.text
	r.begins = make([]int, 0, len(r.text)+1)
	for from := 0; from < len(written); {
		at, size, char := r.undo.next(written, from)
		for ; from < at; from++ {
			r.begins = append(r.begins, from)
		}
		for range len(char) {
			r.begins = append(r.begins, at)
		}
		from = at + size
	}
	r.begins = append(r.begins, len(written))
	return r.begins
}
