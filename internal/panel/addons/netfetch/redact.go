package netfetch

import (
	"cmp"
	"encoding/json"
	"net/http"
	"slices"
)

// cutMark stands in an answer for what was cut out. It is shorter than any needle, so a text only
// gets shorter by cutting.
const cutMark = "***"

// redactor cuts the values that went out with a request out of its answer, in every form of
// spec/addons/egress.yaml's redaction. %XX and the escapes of JSON are ways to read a text
// (readings), so they are seen in each of the other forms too, on some characters or on all.
type redactor struct {
	needles []*needle
	names   []*needle // for the names of headers, whose letters net/http puts into a case of its own
}

// newRedactor looks for values; nil for none.
func newRedactor(values []string) *redactor {
	if len(values) == 0 {
		return nil
	}
	r := new(redactor)
	slices.Sort(values)
	for _, v := range slices.Compact(values) {
		hexed := inHex(v)
		r.needles = append(r.needles, writtenAs(plainText, v), hexed, inBase64(v, 0), inBase64(v, 1), inBase64(v, 2))
		r.names = append(r.names, writtenAs(anyCase, v), hexed)
	}
	return r
}

// find gives the parts of text to cut out, in order and apart from each other.
func find(needles []*needle, text []byte) []span {
	var all []span
	for _, n := range needles {
		all = append(all, n.find(text)...)
	}
	slices.SortFunc(all, func(a, b span) int { return cmp.Compare(a.from, b.from) })
	joined := all[:0]
	for _, s := range all {
		if last := len(joined) - 1; last >= 0 && s.from <= joined[last].to {
			joined[last].to = max(joined[last].to, s.to)
		} else {
			joined = append(joined, s)
		}
	}
	return joined
}

// cut takes every form of the values out of a text. What is left is searched again, as the mark
// itself may complete a value that has one inside.
func cut(needles []*needle, text []byte) []byte {
	for {
		spans := find(needles, text)
		if len(spans) == 0 {
			return text
		}
		var out []byte
		from := 0
		for _, s := range spans {
			out = append(append(out, text[from:s.from]...), cutMark...)
			from = s.to
		}
		text = append(out, text[from:]...)
	}
}

// body cuts a body. JSON stays JSON: what is cut lies in its texts and numbers, and a number with
// a value in it becomes a text.
func (r *redactor) body(b []byte) []byte {
	if spans := find(r.needles, b); len(spans) == 0 {
		return b
	} else if json.Valid(b) {
		b = cutJSON(b, spans)
	}
	return cut(r.needles, b)
}

// headers cuts the names and the values of the headers.
func (r *redactor) headers(h http.Header) http.Header {
	out := make(http.Header, len(h))
	for name, values := range h {
		name = string(cut(r.names, []byte(name)))
		for _, v := range values {
			out[name] = append(out[name], string(cut(r.needles, []byte(v))))
		}
	}
	return out
}

// cutJSON puts the mark into the texts and the numbers of a document that spans touch and leaves
// every other byte as it is.
func cutJSON(doc []byte, spans []span) []byte {
	out := make([]byte, 0, len(doc))
	// touched says whether a part of the document is to be cut; the parts come in order.
	touched := func(from, to int) bool {
		for len(spans) > 0 && spans[0].to <= from {
			spans = spans[1:]
		}
		return len(spans) > 0 && spans[0].from < to
	}
	for i := 0; i < len(doc); {
		switch c := doc[i]; {
		case c == '"':
			out = append(out, c)
			i++
			for marked := false; doc[i] != '"'; {
				next := i + 1
				if doc[i] == '\\' {
					next = escapeEnd(doc, i)
				}
				if !touched(i, next) {
					out, marked = append(out, doc[i:next]...), false
				} else if !marked {
					out, marked = append(out, cutMark...), true
				}
				i = next
			}
			out = append(out, '"')
			i++
		case c == '-' || '0' <= c && c <= '9':
			next := numberEnd(doc, i)
			if touched(i, next) {
				out = append(out, `"`+cutMark+`"`...)
			} else {
				out = append(out, doc[i:next]...)
			}
			i = next
		default:
			out = append(out, c)
			i++
		}
	}
	return out
}

// escapeEnd is behind the escape at i, a \uXXXX\uXXXX pair being one.
func escapeEnd(doc []byte, i int) int {
	if r, ok := unescape(plainChar, doc, i); ok {
		return r.next
	}
	return i + len(`\u0000`) // half of a pair alone, which is JSON all the same
}

func numberEnd(doc []byte, i int) int {
	for i < len(doc) && (doc[i] >= '0' && doc[i] <= '9' || doc[i] == '-' || doc[i] == '+' || doc[i] == '.' || doc[i] == 'e' || doc[i] == 'E') {
		i++
	}
	return i
}
