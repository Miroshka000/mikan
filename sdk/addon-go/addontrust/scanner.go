package addontrust

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// maxDepth is how deep arrays and objects may nest. The documents of trust v3 nest a few
// levels; the bound keeps a reader's recursion finite, and the host refuses past the same
// depth (testdata/addons-v3/strict-json.json).
const maxDepth = 64

// shortEscapes are the escapes of one character after the backslash and what they stand for.
var shortEscapes = map[byte]rune{'"': '"', '\\': '\\', '/': '/', 'b': '\b', 'f': '\f', 'n': '\n', 'r': '\r', 't': '\t'}

// literals are the JSON words, spelled in lower case only.
var literals = [...]string{"true", "false", "null"}

// pointerEscaper writes a key as a token of a JSON pointer (RFC 6901, 3).
var pointerEscaper = strings.NewReplacer("~", "~0", "/", "~1")

// scanner reads a document by the grammar of RFC 8259. It keeps the path to the value it
// reads, so a refusal names the value or member at fault; the path is as long as the objects
// and arrays around that value are deep.
type scanner struct {
	data []byte
	pos  int
	path []step
}

// step is one step of the path: an object member's key, or an array element's index.
type step struct {
	key   string
	index int // -1 for a member
}

func (s *scanner) atEnd() bool { return s.pos >= len(s.data) }

// peek is the byte at the scanner, 0 at the end.
func (s *scanner) peek() byte {
	if s.atEnd() {
		return 0
	}
	return s.data[s.pos]
}

func (s *scanner) consume(c byte) bool {
	if s.atEnd() || s.data[s.pos] != c {
		return false
	}
	s.pos++
	return true
}

// skipSpace skips JSON's whitespace: space, tab, CR and LF, nothing else.
func (s *scanner) skipSpace() {
	for !s.atEnd() {
		switch s.data[s.pos] {
		case ' ', '\t', '\r', '\n':
			s.pos++
		default:
			return
		}
	}
}

// fail is a refusal at the value the scanner reads.
func (s *scanner) fail(reason string) error {
	return &DecodeError{Pointer: s.pointer(), Reason: reason}
}

// pointer is the JSON pointer of the value the scanner reads.
func (s *scanner) pointer() string {
	var b strings.Builder
	for _, st := range s.path {
		b.WriteByte('/')
		if st.index >= 0 {
			b.WriteString(strconv.Itoa(st.index))
			continue
		}
		b.WriteString(pointerEscaper.Replace(st.key))
	}
	return b.String()
}

// object reads an object at its brace and calls each with the scanner at a member's value.
func (s *scanner) object(each func(key string) error) error {
	if err := s.open(); err != nil {
		return err
	}
	if s.consume('}') {
		return nil
	}
	for {
		key, err := s.memberKey()
		if err != nil {
			return err
		}
		s.path = append(s.path, step{key: key, index: -1})
		err = each(key)
		s.path = s.path[:len(s.path)-1]
		if err != nil {
			return err
		}
		s.skipSpace()
		if s.consume('}') {
			return nil
		}
		if !s.consume(',') {
			return s.fail("want , or } after a member")
		}
		s.skipSpace()
	}
}

// array reads an array at its bracket and calls each with the scanner at an element.
func (s *scanner) array(each func(index int) error) error {
	if err := s.open(); err != nil {
		return err
	}
	if s.consume(']') {
		return nil
	}
	for i := 0; ; i++ {
		s.path = append(s.path, step{index: i})
		err := each(i)
		s.path = s.path[:len(s.path)-1]
		if err != nil {
			return err
		}
		s.skipSpace()
		if s.consume(']') {
			return nil
		}
		if !s.consume(',') {
			return s.fail("want , or ] after an element")
		}
		s.skipSpace()
	}
}

// open enters an object or an array at its bracket. The path to it has a step for each
// object or array it is in, so it is the deepest allowed while that is below maxDepth.
func (s *scanner) open() error {
	if len(s.path) >= maxDepth {
		return s.fail(fmt.Sprintf("nested deeper than %d", maxDepth))
	}
	s.pos++
	s.skipSpace()
	return nil
}

// memberKey reads a member's key and the colon after it.
func (s *scanner) memberKey() (string, error) {
	if s.peek() != '"' {
		return "", s.fail("want a key in double quotes")
	}
	key, err := s.str()
	if err != nil {
		return "", err
	}
	s.skipSpace()
	if !s.consume(':') {
		return "", s.fail("want : after a key")
	}
	s.skipSpace()
	return key, nil
}

// str reads a string at its opening quote and returns its text with the escapes read.
func (s *scanner) str() (string, error) {
	s.pos++
	start := s.pos
	for !s.atEnd() {
		switch c := s.data[s.pos]; {
		case c == '"':
			s.pos++
			return string(s.data[start : s.pos-1]), nil
		case c == '\\':
			return s.escapedStr(s.data[start:s.pos])
		case c < 0x20:
			return "", s.fail("a control character in a string must be escaped")
		default:
			s.pos++
		}
	}
	return "", s.fail("the string is not closed")
}

// escapedStr reads the rest of a string from its first escape; read is the text before it.
func (s *scanner) escapedStr(read []byte) (string, error) {
	out := bytes.Clone(read)
	for !s.atEnd() {
		switch c := s.data[s.pos]; {
		case c == '"':
			s.pos++
			return string(out), nil
		case c == '\\':
			r, err := s.escape()
			if err != nil {
				return "", err
			}
			out = utf8.AppendRune(out, r)
		case c < 0x20:
			return "", s.fail("a control character in a string must be escaped")
		default:
			out = append(out, c)
			s.pos++
		}
	}
	return "", s.fail("the string is not closed")
}

// escape reads an escape at its backslash. A surrogate pair is read whole; a lone surrogate
// is refused, as it is no character: decoders replace it or refuse it, each its own way.
func (s *scanner) escape() (rune, error) {
	if s.pos+1 >= len(s.data) {
		return 0, s.fail("the string is not closed")
	}
	if r, ok := shortEscapes[s.data[s.pos+1]]; ok {
		s.pos += 2
		return r, nil
	}
	r, err := s.hexEscape()
	if err != nil || !utf16.IsSurrogate(r) {
		return r, err
	}
	if r >= 0xdc00 || !bytes.HasPrefix(s.data[s.pos:], []byte(`\u`)) {
		return 0, s.fail("a lone surrogate in an escape")
	}
	low, err := s.hexEscape()
	if err != nil {
		return 0, err
	}
	pair := utf16.DecodeRune(r, low)
	if pair == utf8.RuneError {
		return 0, s.fail("a lone surrogate in an escape")
	}
	return pair, nil
}

// hexEscape reads \u and four hex digits at the backslash.
func (s *scanner) hexEscape() (rune, error) {
	if s.data[s.pos+1] != 'u' {
		return 0, s.fail(fmt.Sprintf("unknown escape %q", s.data[s.pos:s.pos+2]))
	}
	if s.pos+6 > len(s.data) {
		return 0, s.fail(`\u wants four hex digits`)
	}
	n, err := strconv.ParseUint(string(s.data[s.pos+2:s.pos+6]), 16, 16)
	if err != nil {
		return 0, s.fail(`\u wants four hex digits`)
	}
	s.pos += 6
	return rune(n), nil
}

// number reads a number by RFC 8259 and returns its text.
func (s *scanner) number() (string, error) {
	start := s.pos
	s.consume('-')
	switch {
	case s.consume('0'):
		if isDigit(s.peek()) {
			return "", s.fail("a number with a leading zero")
		}
	case !s.skipDigits():
		return "", s.fail("a number wants digits")
	}
	if s.consume('.') && !s.skipDigits() {
		return "", s.fail("a number wants digits after its point")
	}
	if s.consume('e') || s.consume('E') {
		if !s.consume('+') {
			s.consume('-')
		}
		if !s.skipDigits() {
			return "", s.fail("a number wants digits in its exponent")
		}
	}
	return string(s.data[start:s.pos]), s.delimited()
}

// skipDigits skips decimal digits and says whether there was one.
func (s *scanner) skipDigits() bool {
	start := s.pos
	for isDigit(s.peek()) {
		s.pos++
	}
	return s.pos > start
}

func isDigit(c byte) bool { return '0' <= c && c <= '9' }

// literal reads true, false or null.
func (s *scanner) literal() (string, error) {
	for _, word := range literals {
		if bytes.HasPrefix(s.data[s.pos:], []byte(word)) {
			s.pos += len(word)
			return word, s.delimited()
		}
	}
	return "", s.fail("want a JSON value")
}

// delimited refuses a number or a word run into more text, such as 0x10 or truex.
func (s *scanner) delimited() error {
	if s.atEnd() {
		return nil
	}
	switch s.data[s.pos] {
	case ' ', '\t', '\r', '\n', ',', ']', '}':
		return nil
	}
	return s.fail(fmt.Sprintf("the value runs into %q", s.data[s.pos:s.pos+1]))
}
