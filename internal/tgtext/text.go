package tgtext

import (
	"strings"
	"unicode/utf8"
)

// Mode is the markup a text is written in, by the value of parse_mode.
type Mode string

const (
	Plain      Mode = ""
	HTML       Mode = "HTML"
	MarkdownV2 Mode = "MarkdownV2"
	Markdown   Mode = "Markdown"
)

// ModeOf is the mode by the value of parse_mode, which Telegram reads in any case.
func ModeOf(parseMode string) (Mode, error) {
	switch strings.ToLower(parseMode) {
	case "", "none":
		return Plain, nil
	case "html":
		return HTML, nil
	case "markdownv2":
		return MarkdownV2, nil
	case "markdown":
		return Markdown, nil
	}
	return "", refuse("unsupported parse_mode")
}

// Text is a text as a person reads it and the entities that mark it up. As Parse and
// FromEntities give it the entities are in order, lie on whole characters, and of two with a
// common character one holds the other.
type Text struct {
	Plain    string
	Entities []Entity
}

// MaxSource is the longest text taken to be read, in bytes. The 4096 characters of a message
// and its markup fit in many times over; more is refused before anything of it is read.
const MaxSource = 16 << 10

// ErrTooLong is the refusal of a text over MaxSource.
var ErrTooLong error = &Error{Description: "Bad Request: text is too long"}

// Parse reads a text written in a mode. A markup Telegram would refuse is refused in the same
// words (Error); what it drops in silence, a link to what is no address, is dropped.
func Parse(mode Mode, src string) (Text, error) {
	if err := readable(src); err != nil {
		return Text{}, err
	}
	plain, entities, err := parse(mode, src)
	if err != nil {
		return Text{}, err
	}
	return finish(plain, entities), nil
}

func parse(mode Mode, src string) (string, []Entity, error) {
	switch mode {
	case Plain:
		return src, nil, nil
	case HTML:
		return parseHTML(src)
	case MarkdownV2:
		return parseMarkdownV2(src)
	case Markdown:
		return parseMarkdown(src)
	}
	return "", nil, refuse("unsupported parse_mode")
}

func readable(src string) error {
	if len(src) > MaxSource {
		return ErrTooLong
	}
	if !utf8.ValidString(src) {
		return refuse("text must be encoded in UTF-8")
	}
	return nil
}

// finish does what Telegram does to a text and its entities whichever way they came: it cleans
// the one (Clean) and settles the others.
func finish(plain string, entities []Entity) Text {
	if at := cleaning(plain); len(at) > 0 {
		edit := NewEdit(plain, at)
		plain, entities = edit.Text(), edit.move(entities)
	}
	return Text{Plain: plain, Entities: settle(entities)}
}

// Range is a piece of a text by its offsets in bytes, as Go slices a string.
type Range struct{ Start, End int }

// Ranges are the pieces of the text the entities cover, one for each in the same order.
func (t Text) Ranges() []Range {
	at := byteOffsets(t.Plain)
	out := make([]Range, len(t.Entities))
	for i, e := range t.Entities {
		out[i] = Range{Start: at[e.Offset], End: at[e.end()]}
	}
	return out
}
