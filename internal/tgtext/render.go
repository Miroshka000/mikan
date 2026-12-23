package tgtext

import (
	"fmt"
	"html"
	"slices"
	"strconv"
	"strings"
)

// HTML writes the text in Telegram's HTML: Parse(HTML, t.HTML()) is t. The entities are in the
// order Parse and FromEntities leave them in; those Telegram finds itself are left out.
func (t Text) HTML() string {
	var out strings.Builder
	t.walk(
		func(s string, _ int) { out.WriteString(html.EscapeString(s)) },
		func(e Entity, _ Range) { before, _ := htmlOf(e); out.WriteString(before) },
		func(e Entity) { _, behind := htmlOf(e); out.WriteString(behind) },
	)
	return out.String()
}

// walk goes over the text once: text takes the pieces between the borders of entities with
// their places, open an entity where it begins, the outer first, and shut where it ends, the
// outer last.
func (t Text) walk(text func(s string, at int), open func(Entity, Range), shut func(Entity)) {
	ranges := t.Ranges()
	var stack []int
	at := 0
	upTo := func(end int) {
		if at < end {
			text(t.Plain[at:end], at)
			at = end
		}
	}
	shutBy := func(end int) {
		for n := len(stack); n > 0 && ranges[stack[n-1]].End <= end; n-- {
			upTo(ranges[stack[n-1]].End)
			shut(t.Entities[stack[n-1]])
			stack = stack[:n-1]
		}
	}
	for i, r := range ranges {
		shutBy(r.Start)
		upTo(r.Start)
		open(t.Entities[i], r)
		stack = append(stack, i)
	}
	shutBy(len(t.Plain))
	upTo(len(t.Plain))
}

// htmlOf are the tags around an entity.
func htmlOf(e Entity) (before, behind string) {
	switch e.Type {
	case Bold:
		return "<b>", "</b>"
	case Italic:
		return "<i>", "</i>"
	case Underline:
		return "<u>", "</u>"
	case Strikethrough:
		return "<s>", "</s>"
	case Spoiler:
		return "<tg-spoiler>", "</tg-spoiler>"
	case Blockquote:
		return "<blockquote>", "</blockquote>"
	case ExpandableBlockquote:
		return "<blockquote expandable>", "</blockquote>"
	case Code:
		return "<code>", "</code>"
	case Pre:
		if e.Language == "" {
			return "<pre>", "</pre>"
		}
		return `<pre><code class="language-` + html.EscapeString(e.Language) + `">`, "</code></pre>"
	case TextLink, TextMention:
		return `<a href="` + html.EscapeString(e.address()) + `">`, "</a>"
	case CustomEmoji:
		return `<tg-emoji emoji-id="` + e.CustomEmojiID + `">`, "</tg-emoji>"
	case DateTime:
		return `<tg-time unix="` + strconv.FormatInt(e.UnixTime, 10) + `" format="` + html.EscapeString(e.DateTimeFormat) + `">`, "</tg-time>"
	}
	return "", ""
}

// address is what stands for the entity in the "(…)" of MarkdownV2.
func (e Entity) address() string {
	switch e.Type {
	case TextLink:
		return e.URL
	case TextMention:
		return fmt.Sprintf("tg://user?id=%d", e.User.ID)
	case CustomEmoji:
		return "tg://emoji?id=" + e.CustomEmojiID
	case DateTime:
		return fmt.Sprintf("tg://time?unix=%d&format=%s", e.UnixTime, e.DateTimeFormat)
	}
	return ""
}

// MarkdownV2 writes the text in MarkdownV2: Parse(MarkdownV2, t.MarkdownV2()) is t. What it
// cannot say does not come back: a quotation that is not made of whole lines, a style or a link
// over a quotation's last line break alone, a language with a space in it.
func (t Text) MarkdownV2() string {
	t.Entities = quotesInside(t)
	w := markdownV2Writer{}
	t.walk(w.text, w.open, w.shut)
	return w.out.String()
}

// quotesInside puts a quotation behind the other entities of the same range when it ends with
// a line break. The break ends the quotation, so what holds the break has to end behind it.
func quotesInside(t Text) []Entity {
	entities := slices.Clone(t.Entities)
	for i, r := range t.Ranges() {
		if entities[i].Type.layer() != quoteLayer || !strings.HasSuffix(t.Plain[r.Start:r.End], "\n") {
			continue
		}
		for j := i; j+1 < len(entities); j++ {
			next := entities[j+1]
			if next.Offset != entities[j].Offset || next.Length != entities[j].Length || next.Type == Code || next.Type == Pre {
				break
			}
			entities[j], entities[j+1] = next, entities[j]
		}
	}
	return entities
}

type markdownV2Writer struct {
	out        strings.Builder
	code       bool // inside code: only "`" and "\" are escaped
	quoteEnd   int  // where the text of the open quotation ends, in bytes; 0 for none
	expandable bool // and it still needs its "||"
	quoteBreak bool // the last thing written is the line break that ended a quotation
	italic     bool // the last thing written is a "_", which another one would join
}

var (
	escapeCodeV2 = strings.NewReplacer("`", "\\`", `\`, `\\`)
	escapeURLV2  = strings.NewReplacer(")", `\)`, `\`, `\\`)
)

func (w *markdownV2Writer) text(s string, at int) {
	w.italic, w.quoteBreak = false, false
	if w.code {
		w.out.WriteString(escapeCodeV2.Replace(s))
		return
	}
	for i, r := range s {
		switch {
		case r == '\n' && at+i+1 == w.quoteEnd:
			w.expand()
			w.out.WriteByte('\n')
			w.quoteBreak = true
		case r == '\n' && w.quoteEnd > 0:
			w.out.WriteString("\n>")
		case r == '\\' || r != '\n' && strings.ContainsRune(reservedV2, r):
			w.out.WriteByte('\\')
			fallthrough
		default:
			w.out.WriteRune(r)
		}
	}
}

// expand writes the mark of an expandable quotation at the end of its last line.
func (w *markdownV2Writer) expand() {
	if w.expandable {
		w.mark("||")
		w.expandable = false
	}
}

// mark writes a mark. An empty bold entity keeps two marks apart that would be read as one.
func (w *markdownV2Writer) mark(s string) {
	if w.italic && strings.HasPrefix(s, "_") || w.quoteBreak && s == ">" {
		w.out.WriteString("**")
	}
	w.out.WriteString(s)
	w.italic, w.quoteBreak = s == "_", false
}

// marksV2 are the entities one mark opens and closes.
var marksV2 = map[Type]string{Bold: "*", Italic: "_", Underline: "__", Strikethrough: "~", Spoiler: "||", Code: "`", Pre: "```"}

func (w *markdownV2Writer) open(e Entity, r Range) {
	switch e.Type {
	case Blockquote, ExpandableBlockquote:
		w.mark(">")
		w.quoteEnd, w.expandable = r.End, e.Type == ExpandableBlockquote
	case TextLink, TextMention:
		w.mark("[")
	case CustomEmoji, DateTime:
		w.mark("![")
	case Pre:
		w.mark("```" + e.Language + "\n")
	default:
		w.mark(marksV2[e.Type])
	}
	w.code = e.Type == Code || e.Type == Pre
}

func (w *markdownV2Writer) shut(e Entity) {
	w.code = false
	switch e.Type {
	case Blockquote, ExpandableBlockquote:
		w.expand()
		w.quoteEnd = 0
	case TextLink, TextMention, CustomEmoji, DateTime:
		w.mark("](" + escapeURLV2.Replace(e.address()) + ")")
	default:
		w.mark(marksV2[e.Type])
	}
}
