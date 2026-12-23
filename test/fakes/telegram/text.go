package telegram

import (
	"fmt"
	"html"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"
)

// maxText and maxCaption are what a message and a caption hold, in characters shown.
const (
	maxText    = 4096
	maxCaption = 1024
)

// tagEntities are the tags of parse mode HTML by the entity each makes.
var tagEntities = map[string]string{"b": "bold", "strong": "bold", "i": "italic", "em": "italic", "u": "underline", "ins": "underline",
	"s": "strikethrough", "strike": "strikethrough", "del": "strikethrough", "code": "code", "pre": "pre", "a": "text_link",
	"tg-spoiler": "spoiler", "tg-emoji": "custom_emoji", "blockquote": "blockquote"}

var (
	tagRe       = regexp.MustCompile(`^<(/?)([a-zA-Z0-9-]+)([^<>]*)>`)
	attributeRe = regexp.MustCompile(`([a-zA-Z-]+)="([^"]*)"`)
	entityRe    = regexp.MustCompile(`&(?:lt|gt|amp|quot|#[0-9]{1,7}|#x[0-9a-fA-F]{1,6});`)
)

func utf16Len(s string) int { return len(utf16.Encode([]rune(s))) }

// openTag is a tag not closed yet.
type openTag struct {
	name   string
	entity map[string]any
	from   int
}

// htmlReader reads a text in parse mode HTML.
type htmlReader struct {
	src      string
	i        int // of src
	out      strings.Builder
	at       int // of out, in UTF-16
	open     []openTag
	entities []any
}

// parseHTML reads a text in parse mode HTML: what is shown, and its entities. The error is
// Telegram's.
func parseHTML(src string) (string, []any, *Refusal) {
	r := &htmlReader{src: src}
	for r.i < len(src) {
		next := strings.IndexByte(src[r.i:], '<')
		if next < 0 {
			r.put(src[r.i:])
			break
		}
		r.put(src[r.i : r.i+next])
		if refused := r.tag(); refused != nil {
			return "", nil, refused
		}
	}
	if n := len(r.open); n > 0 {
		return "", nil, unparsed(`Can't find end tag corresponding to start tag "%s"`, r.open[n-1].name)
	}
	text, entities := trimmed(r.out.String(), r.entities)
	return text, entities, nil
}

// put takes a run of text without tags.
func (r *htmlReader) put(run string) {
	r.i += len(run)
	shown := entityRe.ReplaceAllStringFunc(run, html.UnescapeString)
	r.out.WriteString(shown)
	r.at += utf16Len(shown)
}

// tag takes the tag that starts here.
func (r *htmlReader) tag() *Refusal {
	tag := tagRe.FindStringSubmatch(r.src[r.i:])
	if tag == nil {
		return unparsed("Unsupported start tag at byte offset %d", r.i)
	}
	name := strings.ToLower(tag[2])
	if tag[1] == "" {
		entity := newEntity(name, tag[3])
		if entity == nil {
			return unparsed(`Unsupported start tag "%s" at byte offset %d`, name, r.i)
		}
		r.open = append(r.open, openTag{name, entity, r.at})
		r.i += len(tag[0])
		return nil
	}
	n := len(r.open)
	if n == 0 {
		return unparsed("Unexpected end tag at byte offset %d", r.i)
	}
	last := r.open[n-1]
	if last.name != name {
		return unparsed(`Unmatched end tag at byte offset %d, expected "</%s>", found "</%s>"`, r.i, last.name, name)
	}
	r.open = r.open[:n-1]
	if r.at > last.from {
		last.entity["offset"], last.entity["length"] = last.from, r.at-last.from
		r.entities = append(r.entities, last.entity)
	}
	r.i += len(tag[0])
	return nil
}

func unparsed(format string, args ...any) *Refusal {
	return badRequest("can't parse entities: " + fmt.Sprintf(format, args...))
}

// newEntity is the entity a tag starts, nil for a tag Telegram does not know.
func newEntity(name, attributes string) map[string]any {
	kind, ok := tagEntities[name]
	if !ok {
		return nil
	}
	e := map[string]any{"type": kind}
	for _, a := range attributeRe.FindAllStringSubmatch(attributes, -1) {
		value := entityRe.ReplaceAllStringFunc(a[2], html.UnescapeString)
		switch {
		case name == "a" && a[1] == "href":
			e["url"] = value
		case name == "tg-emoji" && a[1] == "emoji-id":
			e["custom_emoji_id"] = value
		}
	}
	if name == "blockquote" && strings.Contains(attributes, "expandable") {
		e["type"] = "expandable_blockquote"
	}
	return e
}

// trimmed is a text without the space around it, as Telegram keeps a message, and its entities
// moved with it, in the order Telegram gives them: from the start, the longer first.
func trimmed(text string, entities []any) (string, []any) {
	inner := strings.TrimLeftFunc(text, unicode.IsSpace)
	cut := utf16Len(text) - utf16Len(inner)
	inner = strings.TrimRightFunc(inner, unicode.IsSpace)
	end := utf16Len(inner)
	kept := entities[:0]
	for _, entity := range entities {
		e, ok := entity.(map[string]any)
		if !ok {
			continue
		}
		from := max(0, int(number(e["offset"]))-cut)
		to := min(end, int(number(e["offset"])+number(e["length"]))-cut)
		if to > from {
			e["offset"], e["length"] = from, to-from
			kept = append(kept, e)
		}
	}
	slices.SortStableFunc(kept, func(a, b any) int {
		x, _ := a.(map[string]any)
		y, _ := b.(map[string]any)
		if d := number(x["offset"]) - number(y["offset"]); d != 0 {
			return int(d)
		}
		return int(number(y["length"]) - number(x["length"]))
	})
	return inner, kept
}

// number is an entity's offset or length, the fake's own (an int) or one read from JSON.
func number(v any) int64 {
	if n, ok := v.(int); ok {
		return int64(n)
	}
	return integerOf(v)
}

// textOf are the text and the entities of a call: its text or caption (param) read by its parse
// mode, or with the entities the call gives.
func textOf(call map[string]any, param string, limit int) (string, []any, *Refusal) {
	text, _ := call[param].(string)
	mode, _ := call["parse_mode"].(string)
	entities := []any{}
	switch strings.ToLower(mode) {
	case "":
		name := "entities"
		if param == "caption" {
			name = "caption_entities"
		}
		given, _ := call[name].([]any)
		for _, e := range given {
			if e, ok := e.(map[string]any); ok {
				entities = append(entities, clone(e))
			}
		}
		text, entities = trimmed(text, entities)
	case "html":
		var refused *Refusal
		if text, entities, refused = parseHTML(text); refused != nil {
			return "", nil, refused
		}
	default:
		return "", nil, badRequest("the fake Telegram reads no parse mode but HTML, not " + mode)
	}
	if len([]rune(text)) > limit {
		return "", nil, badRequest(map[bool]string{true: "message caption is too long", false: "message is too long"}[param == "caption"])
	}
	return text, entities, nil
}

func clone(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
