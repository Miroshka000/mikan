package tgtext

import "strings"

// markdownReader reads the older Markdown the way Telegram does (TDLib, parse_markdown). An
// entity here holds no other and nothing in it is escaped: it runs to the next closing mark.
type markdownReader struct {
	source
	output
}

func parseMarkdown(src string) (string, []Entity, error) {
	p := markdownReader{source: source{src: src}}
	for p.more() {
		switch c := p.at(0); {
		case c == '\\' && markdownMark(p.at(1)):
			p.write(src[p.i+1 : p.i+2])
			p.i += 2
		case markdownMark(c):
			if err := p.entity(c); err != nil {
				return "", nil, err
			}
		default:
			n := character(src[p.i:])
			p.write(src[p.i : p.i+n])
			p.i += n
		}
	}
	return p.text.String(), p.entities, nil
}

func markdownMark(c byte) bool { return c == '_' || c == '*' || c == '`' || c == '[' }

// entity reads an entity that opens with mark.
func (p *markdownReader) entity(mark byte) error {
	begin := p.i
	e, closing := Entity{}, string(mark)
	p.i++
	switch {
	case mark == '_':
		e.Type = Italic
	case mark == '*':
		e.Type = Bold
	case mark == '[':
		closing = "]"
	case p.at(0) == '`' && p.at(1) == '`':
		p.i += 2
		e.Type, e.Language, closing = Pre, Clean(p.fence()), "```"
	default:
		e.Type = Code
	}
	inside, _, ok := strings.Cut(p.src[p.i:], closing)
	if !ok {
		return unparsable("Can't find end of the entity starting at byte offset %d", begin)
	}
	p.i += len(inside) + len(closing)
	offset := p.length
	p.write(inside)
	if mark == '[' && inside != "" {
		if e, ok = p.link(inside); !ok {
			return nil
		}
	}
	p.mark(e, offset)
	return nil
}

// link reads what a link with this text leads to: the address in "(…)" behind it, up to the
// first ")" or the end of all, or the text itself.
func (p *markdownReader) link(text string) (Entity, bool) {
	if p.at(0) != '(' {
		return linkTo(text)
	}
	p.i++
	address, _, closed := strings.Cut(p.src[p.i:], ")")
	p.i += len(address)
	if closed {
		p.i++
	}
	return linkTo(address)
}
