package tgtext

import (
	"strconv"
	"strings"
	"unicode/utf16"
)

// htmlTags are the tags Telegram knows. Any other is a refusal.
var htmlTags = map[string]Type{
	"b": Bold, "strong": Bold, "i": Italic, "em": Italic, "u": Underline, "ins": Underline,
	"s": Strikethrough, "strike": Strikethrough, "del": Strikethrough, "tg-spoiler": Spoiler, "span": Spoiler,
	"blockquote": Blockquote, "code": Code, "pre": Pre, "a": TextLink, "tg-emoji": CustomEmoji, "tg-time": DateTime,
}

// htmlReader reads HTML the way Telegram does (TDLib, parse_html). It is stricter than a
// browser: every tag is closed, in order, and none is unknown. "</>" closes whatever is open.
type htmlReader struct {
	source
	output
	open []htmlTag
	half bool // a reference to half of a surrogate pair was read, which no text may hold
}

type htmlTag struct {
	name   string
	value  string // the attribute that matters to this tag
	format string // of a tg-time
	offset int    // where its text begins, in UTF-16 units
	start  int    // and in bytes of the text read
}

func parseHTML(src string) (string, []Entity, error) {
	p := htmlReader{source: source{src: src}}
	for p.more() {
		var err error
		switch p.at(0) {
		case '<':
			if p.at(1) == '/' {
				err = p.closing()
			} else {
				err = p.opening()
			}
		case '&':
			p.write(p.reference())
		default:
			p.write(p.word(func(c byte) bool { return c == '<' || c == '&' }))
		}
		if err != nil {
			return "", nil, err
		}
	}
	if n := len(p.open); n > 0 {
		return "", nil, unparsable("Can't find end tag corresponding to start tag \"%s\"", p.open[n-1].name)
	}
	if p.half {
		return "", nil, unparsable("Text contains invalid Unicode characters after decoding HTML entities, " +
			"check for unmatched surrogate code units")
	}
	for i := range p.entities {
		if p.entities[i].Type == Code {
			p.entities[i].Language = "" // it was for a pre around the code, and there is none
		}
	}
	return p.text.String(), p.entities, nil
}

// opening reads "<tag attribute=value …>".
func (p *htmlReader) opening() error {
	begin := p.i
	p.i++
	tag := htmlTag{name: lower(p.word(tagEnd)), offset: p.length, start: p.text.Len()}
	if p.at(0) == 0 {
		return unparsable("Unclosed start tag at byte offset %d", begin)
	}
	if _, ok := htmlTags[tag.name]; !ok {
		return unparsable("Unsupported start tag \"%s\" at byte offset %d", tag.name, begin)
	}
	for p.skipSpaces(); p.at(0) != '>'; p.skipSpaces() {
		if err := p.attribute(&tag, begin); err != nil {
			return err
		}
	}
	p.i++
	if tag.name == "span" && tag.value != "spoiler" {
		return unparsable("Tag \"span\" must have class \"tg-spoiler\" at byte offset %d", begin)
	}
	p.open = append(p.open, tag)
	return nil
}

func tagEnd(c byte) bool { return space(c) || c == '>' }

// attribute reads one attribute of a tag that began at begin.
func (p *htmlReader) attribute(tag *htmlTag, begin int) error {
	name := p.word(func(c byte) bool { return space(c) || strings.IndexByte(`=>/"'`, c) >= 0 })
	if name == "" {
		return unparsable("Empty attribute name in the tag \"%s\" at byte offset %d", tag.name, begin)
	}
	p.skipSpaces()
	value, err := p.value(begin)
	if err != nil {
		return err
	}
	if p.at(0) == 0 {
		return unparsable("Unclosed start tag \"%s\" at byte offset %d", tag.name, begin)
	}
	tag.set(name, value)
	return nil
}

// value reads "=" and the value of an attribute, in quotes or a plain word; "" when there is
// none.
func (p *htmlReader) value(begin int) (string, error) {
	if p.at(0) != '=' {
		return "", nil
	}
	p.i++
	p.skipSpaces()
	var value string
	switch first := p.at(0); first {
	case 0:
		return "", nil
	case '"', '\'':
		value = p.quoted(first)
	default:
		from := p.i
		value = lower(p.word(func(c byte) bool { return !alnum(c) && c != '.' && c != '-' }))
		if !tagEnd(p.at(0)) {
			return "", unparsable("Unexpected end of name token at byte offset %d", from)
		}
	}
	if p.at(0) == 0 {
		return "", unparsable("Unclosed start tag at byte offset %d", begin)
	}
	return value, nil
}

// quoted reads what is between two quotes, the second of which may be missing.
func (p *htmlReader) quoted(quote byte) string {
	p.i++
	var out strings.Builder
	for p.at(0) != quote && p.at(0) != 0 {
		if p.at(0) == '&' {
			out.WriteString(p.reference())
		} else {
			out.WriteString(p.word(func(c byte) bool { return c == quote || c == '&' || c == 0 }))
		}
	}
	if p.at(0) == quote {
		p.i++
	}
	return out.String()
}

// set keeps the value of an attribute that means something in this tag, the last one if there
// are several.
func (t *htmlTag) set(attribute, value string) {
	switch t.name + " " + attribute {
	case "a href", "tg-emoji emoji-id", "tg-time unix":
		t.value = value
	case "tg-time format":
		t.format = value
	case "blockquote expandable":
		t.value = attribute
	case "code class":
		if language, ok := strings.CutPrefix(value, "language-"); ok {
			t.value = language
		}
	case "span class":
		if class, ok := strings.CutPrefix(value, "tg-"); ok {
			t.value = class
		}
	}
}

// closing reads "</tag>" and marks the text of the tag.
func (p *htmlReader) closing() error {
	begin := p.i
	n := len(p.open)
	if n == 0 {
		return unparsable("Unexpected end tag at byte offset %d", begin)
	}
	p.i += len("</")
	name := lower(p.word(tagEnd))
	p.skipSpaces()
	if p.at(0) != '>' {
		return unparsable("Unclosed end tag at byte offset %d", begin)
	}
	p.i++
	tag := p.open[n-1]
	if name != "" && name != tag.name {
		return unparsable("Unmatched end tag at byte offset %d, expected \"</%s>\", found \"</%s>\"", begin, tag.name, name)
	}
	p.open = p.open[:n-1]
	if p.length == tag.offset {
		return nil // empty: no entity, and nobody asks about the attributes
	}
	return p.close(tag)
}

func (p *htmlReader) close(tag htmlTag) error {
	e := Entity{Type: htmlTags[tag.name]}
	switch e.Type {
	case Blockquote:
		if tag.value != "" {
			e.Type = ExpandableBlockquote
		}
	case Pre, Code:
		e.Language = Clean(tag.value)
		if p.blockOfCode(e, tag.offset) {
			return nil
		}
	case TextLink:
		var ok bool
		if tag.value != "" {
			e, ok = linkTo(tag.value)
		} else {
			e, ok = p.linkToItself(tag.start)
		}
		if !ok {
			return nil
		}
	case CustomEmoji:
		if !validEmoji(tag.value) {
			return unparsable("Invalid custom emoji identifier specified")
		}
		e.CustomEmojiID = tag.value
	case DateTime:
		var err error
		if e, err = dateTime(tag.value, tag.format); err != nil {
			return err
		}
	}
	p.mark(e, tag.offset)
	return nil
}

// blockOfCode makes one block out of a pre and a code around the same text, whichever is the
// inner, when the code names a language. e is the outer of them.
func (p *htmlReader) blockOfCode(e Entity, offset int) bool {
	n := len(p.entities)
	if n == 0 {
		return false
	}
	inner := &p.entities[n-1]
	if inner.Offset != offset || inner.end() != p.length {
		return false
	}
	switch {
	case e.Type == Pre && inner.Type == Code && inner.Language != "":
		inner.Type = Pre
	case e.Type == Code && inner.Type == Pre && inner.Language == "" && e.Language != "":
		inner.Language = e.Language
	default:
		return false
	}
	return true
}

// dateTime is the entity of a date written into a markup.
func dateTime(unix, format string) (Entity, error) {
	n, ok := integer(unix)
	if !ok || n <= 0 {
		return Entity{}, unparsable("Invalid Unix time specified")
	}
	if !dateTimeFormat.MatchString(format) {
		return Entity{}, unparsable("Invalid date-time format specified")
	}
	return Entity{Type: DateTime, UnixTime: n, DateTimeFormat: format}, nil
}

// references are the names HTML has for characters that Telegram knows.
var references = map[string]string{"lt": "<", "gt": ">", "amp": "&", "quot": `"`}

// maxReference is the longest number a reference may be written in, "&" and "#" included.
const maxReference = 9

// reference reads what stands at "&": "&lt;", "&#60;", "&#x3c;", the ";" or not, or the "&"
// alone when it is none of them.
func (p *htmlReader) reference() string {
	begin := p.i
	p.i++
	var out string
	if p.at(0) == '#' {
		p.i++
		out = p.number(begin)
	} else {
		out = references[p.word(func(c byte) bool { return !letter(c) })]
	}
	if out == "" {
		p.i = begin + 1
		return "&"
	}
	if p.at(0) == ';' {
		p.i++
	}
	return out
}

// number reads the digits of a reference that began at begin; "" for no character.
func (p *htmlReader) number(begin int) string {
	base, isDigit := 10, digit
	if c := p.at(0); c == 'x' || c == 'X' {
		p.i++
		base, isDigit = 16, hexDigit
	}
	digits := p.word(func(c byte) bool { return !isDigit(c) })
	if digits == "" || p.i-begin > maxReference {
		return ""
	}
	n, err := strconv.ParseUint(digits, base, 32)
	if err != nil || n == 0 || n >= 0x10FFFF {
		return ""
	}
	if utf16.IsSurrogate(rune(n)) {
		p.half = true
	}
	return string(rune(n))
}
