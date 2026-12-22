package tgtext

import (
	"strings"
	"unicode/utf8"
)

// source is a markup that is being read. Telegram's parser goes over it as a C string: at the
// end it reads a zero byte, and a zero byte inside the text looks like the end to it. at keeps
// to that.
type source struct {
	src string
	i   int
}

func (s *source) more() bool { return s.i < len(s.src) }

// at is the byte n past the current one.
func (s *source) at(n int) byte {
	if s.i+n < len(s.src) {
		return s.src[s.i+n]
	}
	return 0
}

// word takes the bytes up to one that stop tells.
func (s *source) word(stop func(byte) bool) string {
	from := s.i
	for s.more() && !stop(s.src[s.i]) {
		s.i++
	}
	return s.src[from:s.i]
}

func (s *source) skipSpaces() {
	for s.at(0) != 0 && space(s.at(0)) {
		s.i++
	}
}

// fence reads what may stand behind the "```" that opens a block in either Markdown: a word,
// which is its language when a space or a line break ends it, and one line break.
func (s *source) fence() (language string) {
	from := s.i
	word := s.word(func(c byte) bool { return space(c) || c == '`' })
	if s.more() && s.src[s.i] != '`' {
		language = word
	} else {
		s.i = from
	}
	if c, next := s.at(0), s.at(1); lineBreak(c) {
		s.i++
		if lineBreak(next) && next != c {
			s.i++
		}
	}
	return language
}

// output is what has been read from a source.
type output struct {
	text     strings.Builder
	length   int // of the text in UTF-16 units
	entities []Entity
	asked    int // how much of the text linkToItself has read, in bytes
}

func (o *output) write(s string) {
	o.text.WriteString(s)
	o.length += Len(s)
}

// mark adds an entity from offset to the end of what has been read, unless there is nothing.
func (o *output) mark(e Entity, offset int) {
	if o.length > offset {
		e.Offset, e.Length = offset, o.length-offset
		o.entities = append(o.entities, e)
	}
}

// linkToItself is the entity of a link that names no address: its text, from start on in bytes,
// is one, or it is no link. Links one in another would have the innermost text read once for
// each of them, so all such reading stops at eight times the text: no more than eight links
// deep there is always enough.
func (o *output) linkToItself(start int) (e Entity, ok bool) {
	text := o.text.String()
	if o.asked += len(text) - start; o.asked > 8*len(text) {
		return Entity{}, false
	}
	return linkTo(text[start:])
}

// character is the size in bytes of the character s starts with.
func character(s string) int {
	_, size := utf8.DecodeRuneInString(s)
	return size
}

// space tells what Telegram's parser takes for a space, a zero byte among them.
func space(c byte) bool {
	switch c {
	case ' ', '\t', '\r', '\n', '\v', 0:
		return true
	}
	return false
}

func lineBreak(c byte) bool { return c == '\n' || c == '\r' }

func letter(c byte) bool { return c|0x20 >= 'a' && c|0x20 <= 'z' }

func digit(c byte) bool { return c >= '0' && c <= '9' }

func hexDigit(c byte) bool { return digit(c) || c|0x20 >= 'a' && c|0x20 <= 'f' }

func alnum(c byte) bool { return letter(c) || digit(c) }

// lower puts the ASCII letters of s in lower case and leaves the rest.
func lower(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, s)
}
