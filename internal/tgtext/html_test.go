package tgtext

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

// browserHTML reads src the way browsers do, by golang.org/x/net/html, into what parseHTML
// gives: a second opinion on the text, on what the tags cover and on their attributes, from a
// reader that knows nothing of Telegram. ok is false for a source the two are known to read
// each in its own way.
func browserHTML(src string) (plain string, entities []Entity, ok bool) {
	if strings.ContainsAny(src, "\x00\r\v\f") || !sameReferences(src) {
		return "", nil, false
	}
	b := browser{tokens: html.NewTokenizer(strings.NewReader(src))}
	for {
		raw := ""
		kind := b.tokens.Next()
		if kind != html.ErrorToken {
			raw = string(b.tokens.Raw())
		}
		switch kind {
		case html.ErrorToken:
			return b.text, b.found, len(b.open) == 0
		case html.TextToken:
			b.text += string(b.tokens.Text())
		case html.StartTagToken, html.SelfClosingTagToken:
			if !b.start(raw) {
				return "", nil, false
			}
		case html.EndTagToken, html.CommentToken: // "</>" is a comment there
			b.end()
		}
	}
}

// ampersand finds every "&" of a source, sameRead tells what a browser and Telegram both read
// there, or both leave alone.
var (
	ampersand = regexp.MustCompile(`&[^&]{0,12}`)
	sameRead  = regexp.MustCompile(`^&(?:(?:lt|gt|amp|quot);|#([0-9]{1,6});|#x([0-9a-fA-F]{1,5});|[^a-zA-Z#]|$)`)
)

func sameReferences(src string) bool {
	for _, ref := range ampersand.FindAllString(src, -1) {
		m := sameRead.FindStringSubmatch(ref)
		if m == nil {
			return false
		}
		digits, base := m[1], 10
		if digits == "" {
			digits, base = m[2], 16
		}
		if digits == "" {
			continue
		}
		n, err := strconv.ParseInt(digits, base, 32)
		// Browsers read the codes 0x80 to 0x9F as windows-1252 and turn half a pair into U+FFFD.
		if err != nil || n == 0 || n == '\r' || n >= 0x80 && n < 0xA0 || n >= 0xD800 && n < 0xE000 || n >= 0x10FFFF {
			return false
		}
	}
	return true
}

type browser struct {
	tokens *html.Tokenizer
	text   string
	open   []browserTag
	found  []Entity
}

type browserTag struct {
	name, value, format string
	start               int
}

// attributes are those that matter, by the tag.
var attributes = map[string]string{"a": "href", "tg-emoji": "emoji-id", "tg-time": "unix", "code": "class", "blockquote": "expandable"}

func (b *browser) start(raw string) bool {
	name, more := b.tokens.TagName()
	tag := browserTag{name: string(name), start: len(b.text)}
	for more {
		var key, value []byte
		key, value, more = b.tokens.TagAttr()
		attribute := string(key)
		if attribute != attributes[tag.name] && attribute != "format" {
			continue
		}
		// Of two attributes of one name a browser takes the first, and it takes a name in any case.
		if strings.Count(strings.ToLower(raw), attribute) != 1 || !strings.Contains(raw, attribute) {
			return false
		}
		switch {
		case attribute == "format":
			tag.format = string(value)
		case tag.name == "blockquote":
			tag.value = "yes"
		case tag.name == "code":
			tag.value, _ = strings.CutPrefix(string(value), "language-")
			if tag.value == string(value) {
				tag.value = ""
			}
		default:
			tag.value = string(value)
		}
	}
	b.open = append(b.open, tag)
	return true
}

func (b *browser) end() {
	tag := b.open[len(b.open)-1]
	b.open = b.open[:len(b.open)-1]
	inside := b.text[tag.start:]
	if inside == "" {
		return
	}
	e := Entity{Type: map[string]Type{
		"b": Bold, "strong": Bold, "i": Italic, "em": Italic, "u": Underline, "ins": Underline, "s": Strikethrough,
		"strike": Strikethrough, "del": Strikethrough, "span": Spoiler, "tg-spoiler": Spoiler, "code": Code, "pre": Pre,
		"tg-emoji": CustomEmoji, "blockquote": Blockquote, "tg-time": DateTime, "a": TextLink,
	}[tag.name]}
	switch tag.name {
	case "blockquote":
		if tag.value != "" {
			e.Type = ExpandableBlockquote
		}
	case "tg-emoji":
		e.CustomEmojiID = tag.value
	case "tg-time":
		e.UnixTime, _ = strconv.ParseInt(tag.value, 10, 64)
		e.DateTimeFormat = tag.format
	case "code":
		e.Language = Clean(tag.value)
	case "a":
		if tag.value == "" {
			tag.value = inside
		}
		var ok bool
		if e, ok = linkTo(tag.value); !ok {
			return
		}
	}
	e.Offset = Len(b.text[:tag.start])
	e.Length = Len(inside)
	b.found = append(b.found, e)
}

// sameHTML fails when Telegram's HTML as this package reads it is not what a browser reads.
func sameHTML(t *testing.T, src string) (compared bool) {
	t.Helper()
	plain, entities, err := parseHTML(src)
	if err != nil {
		return false
	}
	wantPlain, want, ok := browserHTML(src)
	if !ok {
		return false
	}
	if plain != wantPlain {
		t.Fatalf("%q reads %q, a browser reads %q", src, plain, wantPlain)
	}
	// A word that is not in quotes loses its case for Telegram, and a block of code with a
	// language is one entity there.
	got, wanted := strings.ToLower(strings.Join(shown(entities), "\n")), strings.ToLower(strings.Join(shown(oneBlock(want)), "\n"))
	if got != wanted {
		t.Fatalf("%q has\n%s\na browser sees\n%s", src, got, wanted)
	}
	return true
}

// oneBlock makes one entity of a pre and a code around the same text when the code has a
// language, and takes the language from a code alone.
func oneBlock(entities []Entity) []Entity {
	var out []Entity
	for _, e := range entities {
		if n := len(out); n > 0 && out[n-1].Offset == e.Offset && out[n-1].Length == e.Length && out[n-1].Type != e.Type &&
			isCode(out[n-1].Type) && isCode(e.Type) && (e.Type == Code || out[n-1].Type == Code) {
			last := &out[n-1]
			language := e.Language
			if last.Type == Code {
				language = last.Language
			}
			if language != "" && (last.Type == Code || last.Language == "") {
				last.Type, last.Language = Pre, language
				continue
			}
		}
		out = append(out, e)
	}
	for i := range out {
		if out[i].Type == Code {
			out[i].Language = ""
		}
	}
	return out
}

func TestHTMLReadsAsInABrowser(t *testing.T) {
	compared := 0
	for _, s := range samplesOf(t, "testdata/telegram/html.json") {
		if sameHTML(t, s.Text) {
			compared++
		}
	}
	// Every sample that is no refusal, but for the few that Telegram reads in its own way.
	if compared < 65 {
		t.Errorf("only %d samples were compared", compared)
	}
}

// The text of a link is its address only as far as an address may go: links one in another
// would have it read again and again.
func TestLinkToItsLongText(t *testing.T) {
	long := "a.example/" + strings.Repeat("a", maxOwnAddress-len("a.example/"))
	for mode, markup := range map[Mode][2]string{HTML: {"<a>", "</a>"}, MarkdownV2: {"[", "]"}, Markdown: {"[", "]"}} {
		text := long
		if mode == MarkdownV2 {
			text = strings.Replace(text, ".", `\.`, 1)
		}
		got, err := Parse(mode, markup[0]+text+markup[1])
		if err != nil || !slices.Equal(shown(got.Entities), []string{"text_link 0 " + strconv.Itoa(maxOwnAddress) + " http://" + long}) {
			t.Errorf("%s: %.60q (%v)", mode, shown(got.Entities), err)
		}
		if got, err = Parse(mode, markup[0]+text+"a"+markup[1]); mode != Markdown && (err != nil || got.Entities != nil) {
			t.Errorf("%s, longer: %.60q (%v)", mode, shown(got.Entities), err)
		}
	}
}
