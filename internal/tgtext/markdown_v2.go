package tgtext

import "strings"

// markdownV2Reader reads MarkdownV2 the way Telegram does (TDLib, parse_markdown_v2). Every
// mark opens or closes something or is an error: text has a "\" before it. Entities nest in any
// order here, settle sorts them out later.
type markdownV2Reader struct {
	source
	output
	open   []markV2
	quoted bool // a block quotation is open: it ends with the first line that has no ">"
	fresh  bool // the line has no text yet, so a ">" starts a quotation or continues one
}

type markV2 struct {
	Type
	language string // of a pre
	begin    int    // the byte of the source it stands at
	offset   int    // where its text begins, in UTF-16 units
	start    int    // and in bytes of the text read
}

// reservedV2 are the characters that are marks, all of them outside of code. A line feed is
// here for the quotations.
const reservedV2 = "_*[]()~`>#+-=|{}.!\n"

func parseMarkdownV2(src string) (string, []Entity, error) {
	p := markdownV2Reader{source: source{src: src}, fresh: true}
	for p.more() {
		var err error
		switch c := p.at(0); {
		case c == '\\' && escapable(p.at(1)):
			p.i++
			feed := p.at(0) == '\n'
			p.plain(1)
			p.fresh = p.fresh || feed
		case !p.reserved(c):
			p.plain(character(src[p.i:]))
		case c == '\n' && p.quoted && p.at(1) != '>':
			err = p.endQuote()
		case p.ends(c):
			err = p.end()
		default:
			err = p.begin(c)
		}
		if err != nil {
			return "", nil, err
		}
	}
	if p.quoted {
		if err := p.endQuote(); err != nil {
			return "", nil, err
		}
	}
	if len(p.open) > 0 {
		return "", nil, p.unclosed()
	}
	return p.text.String(), p.entities, nil
}

// escapable: a "\" makes text of any character of ASCII behind it but the last one.
func escapable(c byte) bool { return c > 0 && c <= 126 }

// plain takes the next n bytes, a character, as text. A carriage return leaves a line as fresh as it was.
func (p *markdownV2Reader) plain(n int) {
	taken := p.src[p.i : p.i+n]
	p.write(taken)
	p.i += n
	p.fresh = p.fresh && taken == "\r"
}

func (p *markdownV2Reader) reserved(c byte) bool {
	if t := p.inner().Type; t == Code || t == Pre {
		return c == '`'
	}
	return strings.IndexByte(reservedV2, c) >= 0
}

// inner is the innermost of what is open, or nothing.
func (p *markdownV2Reader) inner() markV2 {
	if n := len(p.open); n > 0 {
		return p.open[n-1]
	}
	return markV2{}
}

// ends tells whether the mark at hand closes the innermost entity. "__" is read as one mark
// wherever it stands, so "_" closes italic text only when no other "_" is behind it.
func (p *markdownV2Reader) ends(c byte) bool {
	switch p.inner().Type {
	case Bold:
		return c == '*'
	case Italic:
		return c == '_' && p.at(1) != '_'
	case Underline:
		return c == '_' && p.at(1) == '_'
	case Strikethrough:
		return c == '~'
	case Spoiler:
		return c == '|' && p.at(1) == '|'
	case Code:
		return c == '`'
	case Pre:
		return p.atFence()
	case TextLink, CustomEmoji:
		return c == ']'
	}
	return false // a quotation ends with its line
}

func (p *markdownV2Reader) atFence() bool {
	return p.at(0) == '`' && p.at(1) == '`' && p.at(2) == '`'
}

// begin opens an entity with the mark at hand.
func (p *markdownV2Reader) begin(c byte) error {
	mark := markV2{begin: p.i}
	size := 1
	switch {
	case c == '\n':
		p.plain(1)
		p.fresh = true
		return nil
	case c == '>' && p.fresh && p.quoted:
		p.i++
		return nil
	case c == '>' && p.fresh:
		p.quoted = true
		mark.Type = Blockquote
	case c == '_' && p.at(1) == '_':
		mark.Type, size = Underline, 2
	case c == '_':
		mark.Type = Italic
	case c == '*':
		mark.Type = Bold
	case c == '~':
		mark.Type = Strikethrough
	case c == '|' && p.at(1) == '|':
		mark.Type, size = Spoiler, 2
	case c == '[':
		mark.Type = TextLink
	case c == '!' && p.at(1) == '[':
		mark.Type, size = CustomEmoji, 2
	case p.atFence():
		mark.Type, size = Pre, 3
	case c == '`':
		mark.Type = Code
	default:
		return unparsable("Character '%c' is reserved and must be escaped with the preceding '\\'", c)
	}
	p.i += size
	if mark.Type == Pre {
		mark.language = p.fence()
	}
	mark.offset, mark.start = p.length, p.text.Len()
	p.open = append(p.open, mark)
	return nil
}

// end closes the innermost entity with the mark at hand.
func (p *markdownV2Reader) end() error {
	mark := p.inner()
	p.open = p.open[:len(p.open)-1]
	e := Entity{Type: mark.Type, Language: Clean(mark.language)}
	switch mark.Type {
	case Underline, Spoiler:
		p.i += 2
	case Pre:
		p.i += 3
	case TextLink:
		p.i++
		var ok bool
		var err error
		if p.at(0) == '(' {
			var address string
			if address, err = p.address("a URL"); err == nil {
				e, ok = linkTo(address)
			}
		} else {
			e, ok = p.linkToItself(mark.start)
		}
		if err != nil || !ok {
			return err
		}
	case CustomEmoji:
		p.i++
		var err error
		if e, err = p.emoji(); err != nil {
			return err
		}
	default:
		p.i++
	}
	p.mark(e, mark.offset)
	return nil
}

// address reads "(…)" behind the text of a link, up to the first ")" without a "\".
func (p *markdownV2Reader) address(what string) (string, error) {
	p.i++
	begin := p.i
	var out strings.Builder
	for p.more() && p.at(0) != ')' {
		if p.at(0) == '\\' && escapable(p.at(1)) {
			p.i++
		}
		out.WriteByte(p.at(0))
		p.i++
	}
	if !p.more() {
		return "", unparsable("Can't find end of %s at byte offset %d", what, begin)
	}
	p.i++
	return out.String(), nil
}

// emoji reads the address behind "![…]": of a custom emoji or of a date.
func (p *markdownV2Reader) emoji() (Entity, error) {
	if p.at(0) != '(' {
		return Entity{}, unparsable("Custom emoji entity must contain a tg://emoji URL")
	}
	address, err := p.address("a custom emoji URL")
	if err != nil {
		return Entity{}, err
	}
	if params, ok := appLink(address, "time"); ok {
		unix, _ := param(params, "unix")
		format, _ := param(params, "format")
		return dateTime(unix, format)
	}
	rest, ok := cutFold(address, "tg:")
	if !ok {
		return Entity{}, unparsable("Custom emoji URL must have scheme tg")
	}
	if _, ok := cutHost(rest, "emoji"); !ok {
		return Entity{}, unparsable("Custom emoji URL must have host \"emoji\"")
	}
	params, _ := hostParams(rest, "emoji")
	id, ok := param(params, "id")
	if !ok {
		return Entity{}, unparsable("Custom emoji URL must have an emoji identifier")
	}
	if !validEmoji(id) {
		return Entity{}, unparsable("Invalid custom emoji identifier specified")
	}
	return Entity{Type: CustomEmoji, CustomEmojiID: id}, nil
}

// endQuote closes the quotation at the end of its last line, the line break with it. A "||"
// with nothing behind it on that line opens no spoiler: it makes the quotation expandable.
func (p *markdownV2Reader) endQuote() error {
	e := Entity{Type: Blockquote}
	if n := len(p.open); p.inner().Type == Spoiler && p.inner().offset == p.length && p.open[n-2].Type == Blockquote {
		p.open = p.open[:n-1]
		e.Type = ExpandableBlockquote
	}
	mark := p.inner()
	if mark.Type != Blockquote {
		return p.unclosed()
	}
	p.open = p.open[:len(p.open)-1]
	p.quoted = false
	if p.more() {
		p.plain(1)
		p.fresh = true
	}
	p.mark(e, mark.offset)
	return nil
}

// typeNames are the names TDLib has for the entities MarkdownV2 opens, where they are not the
// Bot API's: its errors speak of these.
var typeNames = map[Type]string{
	Bold: "Bold", Italic: "Italic", Underline: "Underline", Strikethrough: "Strikethrough", Spoiler: "Spoiler",
	Code: "Code", Pre: "Pre", TextLink: "TextUrl", CustomEmoji: "CustomEmoji", Blockquote: "BlockQuote",
}

// unclosed is the refusal of a text that ends inside its innermost entity.
func (p *markdownV2Reader) unclosed() error {
	mark := p.inner()
	name := typeNames[mark.Type]
	if mark.language != "" {
		name = "PreCode"
	}
	return unparsable("Can't find end of %s entity at byte offset %d", name, mark.begin)
}
