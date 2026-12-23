package netfetch

import (
	"bytes"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// reading is one way to read a text at a position: the bytes it stands for and where the text
// goes on. A server writes a value into its answer with some of the characters escaped and others
// as they are, by rules of its own, so each position is read on its own, in every way there is.
type reading struct {
	next  int
	n     int
	bytes [utf8.UTFMax]byte
}

const (
	// maxReadings are the ways of readings: as it stands, an escape, an escape inside of a text
	// inside of a text, and %XX.
	maxReadings = 4
	// maxReading is the longest: a %XX inside of both texts, each of its characters \uXXXX, and each
	// character of that \uXXXX in turn.
	maxReading = 3 * 6 * 6
)

// fourSlashes are a backslash in a text of JSON inside of another one.
var fourSlashes = []byte(`\\\\`)

// readings adds to out every way to read text at i, which is not its end.
func readings(text []byte, i int, out []reading) []reading {
	out = append(out, reading{next: i + 1, n: 1, bytes: [utf8.UTFMax]byte{text[i]}})
	if text[i] != '\\' && text[i] != '%' {
		return out
	}
	if text[i] == '\\' {
		if bytes.HasPrefix(text[i:], fourSlashes) {
			// The usual ways come to this, and a text of nothing else would have each byte of it
			// read in all of them.
			slash := [utf8.UTFMax]byte{'\\'}
			return append(out, reading{next: i + 2, n: 1, bytes: slash}, reading{next: i + 4, n: 1, bytes: slash})
		}
		if r, ok := unescape(plainChar, text, i); ok {
			out = append(out, r)
		}
		if r, ok := unescape(jsonChar, text, i); ok {
			out = append(out, r)
		}
	}
	if r, ok := unpercent(text, i); ok {
		out = append(out, r)
	}
	return out
}

// charAt reads one ASCII character of a text at i and gives where the next one is; behind the end
// it gives 0 and stays.
type charAt func(text []byte, i int) (c byte, next int)

func plainChar(text []byte, i int) (byte, int) {
	if i >= len(text) {
		return 0, i
	}
	return text[i], i + 1
}

// jsonChar reads a character of a text of JSON, escaped or not.
func jsonChar(text []byte, i int) (byte, int) {
	if r, ok := unescape(plainChar, text, i); ok && r.n == 1 {
		return r.bytes[0], r.next
	}
	return plainChar(text, i)
}

// nestedChar reads a character of a text of JSON inside of another one.
func nestedChar(text []byte, i int) (byte, int) {
	if r, ok := unescape(jsonChar, text, i); ok && r.n == 1 {
		return r.bytes[0], r.next
	}
	return jsonChar(text, i)
}

// unescape reads an escape of JSON at i, its own characters as read gives them.
func unescape(read charAt, text []byte, i int) (reading, bool) {
	c, i := read(text, i)
	if c != '\\' {
		return reading{}, false
	}
	c, i = read(text, i)
	if c == 'u' {
		return unescapeRune(read, text, i)
	}
	at := strings.IndexByte(`"\/bfnrt`, c)
	if at < 0 {
		return reading{}, false
	}
	return reading{next: i, n: 1, bytes: [utf8.UTFMax]byte{"\"\\/\b\f\n\r\t"[at]}}, true
}

// unescapeRune reads what follows a \u: four digits, and for one half of a pair the other half.
func unescapeRune(read charAt, text []byte, i int) (reading, bool) {
	r, i, ok := hexRune(read, text, i)
	if !ok {
		return reading{}, false
	}
	if utf16.IsSurrogate(r) {
		slash, next := read(text, i)
		u, next := read(text, next)
		low, next, ok := hexRune(read, text, next)
		if r = utf16.DecodeRune(r, low); slash != '\\' || u != 'u' || !ok || r == utf8.RuneError {
			return reading{}, false
		}
		i = next
	}
	out := reading{next: i}
	out.n = utf8.EncodeRune(out.bytes[:], r)
	return out, true
}

func hexRune(read charAt, text []byte, i int) (r rune, next int, ok bool) {
	for range 4 {
		var c byte
		c, i = read(text, i)
		half := hexDigits[c]
		if half == noSymbol {
			return 0, i, false
		}
		r = r<<4 | rune(half)
	}
	return r, i, true
}

// unpercent reads a %XX at i, any character of it escaped as JSON does or not.
func unpercent(text []byte, i int) (reading, bool) {
	c, i := nestedChar(text, i)
	if c != '%' {
		return reading{}, false
	}
	high, i := nestedChar(text, i)
	low, i := nestedChar(text, i)
	if hexDigits[high] == noSymbol || hexDigits[low] == noSymbol {
		return reading{}, false
	}
	return reading{next: i, n: 1, bytes: [utf8.UTFMax]byte{hexDigits[high]<<4 | hexDigits[low]}}, true
}
