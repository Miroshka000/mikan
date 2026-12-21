package netfetch

import (
	"bytes"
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
	c := &jsonCutter{doc: doc, spans: spans, out: make([]byte, 0, len(doc))}
	for i := 0; i < len(doc); {
		switch b := doc[i]; {
		case b == '"':
			i = c.text(i)
		case b == '-' || '0' <= b && b <= '9':
			i = c.number(i)
		default:
			c.out = append(c.out, b)
			i++
		}
	}
	return c.out
}

// jsonCutter goes over a document of JSON and the parts to cut out of it together.
type jsonCutter struct {
	doc   []byte
	spans []span // not passed yet
	out   []byte
}

// touched says whether a part of the document is to be cut; the parts come in order.
func (c *jsonCutter) touched(from, to int) bool {
	for len(c.spans) > 0 && c.spans[0].to <= from {
		c.spans = c.spans[1:]
	}
	return len(c.spans) > 0 && c.spans[0].from < to
}

// text writes the text that starts at i, whole escapes cut or left, and gives what is behind it.
func (c *jsonCutter) text(i int) int {
	c.out = append(c.out, '"')
	i++
	for marked := false; c.doc[i] != '"'; {
		next := i + 1
		if c.doc[i] == '\\' {
			next = escapeEnd(c.doc, i)
		}
		if !c.touched(i, next) {
			c.out, marked = append(c.out, c.doc[i:next]...), false
		} else if !marked {
			c.out, marked = append(c.out, cutMark...), true
		}
		i = next
	}
	c.out = append(c.out, '"')
	return i + 1
}

// number writes the number that starts at i, or a text in place of one with a value in it, and
// gives what is behind it.
func (c *jsonCutter) number(i int) int {
	next := i
	for next < len(c.doc) && bytes.IndexByte([]byte("0123456789+-.eE"), c.doc[next]) >= 0 {
		next++
	}
	if c.touched(i, next) {
		c.out = append(c.out, `"`+cutMark+`"`...)
	} else {
		c.out = append(c.out, c.doc[i:next]...)
	}
	return next
}

// escapeEnd is behind the escape at i, a \uXXXX\uXXXX pair being one.
func escapeEnd(doc []byte, i int) int {
	if r, ok := unescape(plainChar, doc, i); ok {
		return r.next
	}
	return i + len(`\u0000`) // half of a pair alone, which is JSON all the same
}
