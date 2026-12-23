package netfetch

import (
	"bytes"
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"mikan/internal/egress"
)

// redactor cuts the values that went out with a request out of its answer, in every form of
// spec/addons/egress.yaml's redaction. %XX and the escapes of JSON are ways to read a text
// (readings), so they are seen in each of the other forms too, on some characters or on all.
type redactor struct {
	texts *needles
	mark  string // stands for what was cut out
	// beyondASCII: one of the values has a letter that is not ASCII.
	beyondASCII bool
}

// newRedactor looks for values, each with the blanks around it and without: a server takes them
// off. It is as large as the values are long and many, so there is one for a search alone (searches).
func newRedactor(values []string) *redactor {
	values = slices.Clone(values)
	for _, v := range values {
		if bare := strings.TrimSpace(v); utf8.RuneCountInString(bare) >= egress.RedactPartMin {
			values = append(values, bare)
		}
	}
	for _, v := range values {
		if other := otherUUID(strings.TrimSpace(v)); other != "" {
			values = append(values, other)
		}
	}
	slices.Sort(values)
	values = slices.Compact(values)
	var texts []pattern
	for _, v := range values {
		texts = append(texts, letterByLetter(v), inHex(v), inBase64(v, 0), inBase64(v, 1), inBase64(v, 2))
	}
	beyond := slices.ContainsFunc(values, func(v string) bool {
		return strings.ContainsFunc(v, func(r rune) bool { return r >= utf8.RuneSelf })
	})
	return &redactor{texts: newNeedles(texts), mark: markFor(values), beyondASCII: beyond}
}

// uuid is a UUID, with its dashes or without.
var uuid = regexp.MustCompile(`^([0-9A-Fa-f]{8})(-?)([0-9A-Fa-f]{4})(-?)([0-9A-Fa-f]{4})(-?)([0-9A-Fa-f]{4})(-?)([0-9A-Fa-f]{12})$`)

// otherUUID is a UUID with dashes when value is one without, and the other way round; "" for any
// other value. A host reads a key in either form and gives it back in the one it keeps.
func otherUUID(value string) string {
	if !uuid.MatchString(value) {
		return ""
	}
	if strings.Contains(value, "-") {
		return strings.ReplaceAll(value, "-", "")
	}
	return uuid.ReplaceAllString(value, "$1-$3-$5-$7-$9")
}

// markFor is three of a sign that no value has, an asterisk if it can be: what is left around a
// mark never makes up a value together with it, so one search of a text is enough.
func markFor(values []string) string {
	sign := '*'
	taken := func(v string) bool { return strings.ContainsRune(v, sign) }
	for next := '█'; slices.ContainsFunc(values, taken); next++ {
		sign = next
	}
	return strings.Repeat(string(sign), 3)
}

// clean cuts the values out of an answer, a body in UTF-16 or UTF-32 written in UTF-8 first. When
// that is too much work, there is no answer: what cannot be searched is not passed on.
func (r *redactor) clean(h http.Header, body []byte) (http.Header, []byte, error) {
	if r.beyondASCII && inOldCharset(h) {
		return nil, nil, errEncoding
	}
	read, err := inUTF8(h, body)
	if err != nil {
		return nil, nil, err
	}
	out := r.body(read.text)
	if slices.ContainsFunc(read.others, r.in) || read.wide != nil && r.inBytes(body, read.wide.encode(out)) {
		return nil, nil, errEncoding // read in a way it was not written in, which the addon could undo
	}
	h = r.headers(h)
	if r.texts.tired() {
		return nil, nil, errEncoding
	}
	if read.wide != nil {
		nameUTF8(h)
	}
	return h, out, nil
}

// inBytes says whether a body read as UTF-16 or UTF-32 is none and has a value in its bytes, or in
// those of its text once that is cut (rest). The first bytes of an answer and its charset may be the
// addon's, and the text it gets gives it the bytes back. The zeros of a body are left in: with them
// taken out, one that is in UTF-16 has every value that was cut.
func (r *redactor) inBytes(body, rest []byte) bool {
	return len(r.texts.find(body)) > 0 || r.in(rest)
}

// in says whether a text has one of the values.
func (r *redactor) in(text []byte) bool {
	return len(r.texts.find(text)) > 0 || bytes.IndexByte(text, 0) >= 0 && len(r.behindNULs(text)) > 0
}

// cut puts the mark in place of parts of a text.
func (r *redactor) cut(text []byte, spans []span) []byte {
	if len(spans) == 0 {
		return text
	}
	var out []byte
	from := 0
	for _, s := range spans {
		out = append(append(out, text[from:s.from]...), r.mark...)
		from = s.to
	}
	return append(out, text[from:]...)
}

// body cuts a body. JSON stays JSON: what is cut lies in its texts and numbers, and a number with
// a value in it becomes a text.
func (r *redactor) body(b []byte) []byte {
	spans := r.texts.find(b)
	if len(spans) > 0 && json.Valid(b) {
		b = cutJSON(b, spans, r.mark)
		spans = r.texts.find(b) // what is left lies across the texts and numbers
	}
	b = r.cut(b, spans)
	if bytes.IndexByte(b, 0) >= 0 {
		b = r.cut(b, r.behindNULs(b))
	}
	return b
}

// behindNULs finds the values with zero bytes between their characters: a text in UTF-16 or UTF-32
// that nothing says is one, in either order of bytes.
func (r *redactor) behindNULs(b []byte) []span {
	zeros := bytes.Count(b, []byte{0})
	dense, at := make([]byte, 0, len(b)-zeros), make([]int, 0, len(b)-zeros) // at: where in b each byte is
	for i, c := range b {
		if c != 0 {
			dense, at = append(dense, c), append(at, i)
		}
	}
	spans := r.texts.find(dense)
	for i, s := range spans {
		spans[i] = span{at[s.from], at[s.to-1] + 1}
	}
	return spans
}

// headers cuts the names and the values of the headers.
func (r *redactor) headers(h http.Header) http.Header {
	out := make(http.Header, len(h))
	for name, values := range h {
		name = string(r.cut([]byte(name), r.texts.find([]byte(name))))
		for _, v := range values {
			out[name] = append(out[name], string(r.cut([]byte(v), r.texts.find([]byte(v)))))
		}
	}
	return out
}

// cutJSON puts the mark into the texts and the numbers of a document that spans touch and leaves
// every other byte as it is.
func cutJSON(doc []byte, spans []span, mark string) []byte {
	c := &jsonCutter{doc: doc, spans: spans, mark: mark, out: make([]byte, 0, len(doc))}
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
	mark  string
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
			c.out, marked = append(c.out, c.mark...), true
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
		c.out = append(c.out, `"`+c.mark+`"`...)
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
