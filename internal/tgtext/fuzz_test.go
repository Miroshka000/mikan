package tgtext

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func addSamples(f *testing.F) {
	for _, s := range allSamples(f) {
		f.Add(s.Text)
	}
}

// readsRight holds whatever is read in a mode to the rules: a refusal is in Telegram's words,
// a text is right (wrong), stays as it is when it is settled again, and comes back from both
// markups.
func readsRight(t *testing.T, mode Mode, src string) {
	t.Helper()
	start := time.Now()
	text, err := Parse(mode, src)
	if took := time.Since(start); took > time.Second {
		t.Fatalf("%d bytes of %s took %v", len(src), mode, took)
	}
	if err != nil {
		var refusal *Error
		if !errors.As(err, &refusal) || !strings.HasPrefix(refusal.Description, "Bad Request: ") {
			t.Fatalf("%q: %v is no refusal of Telegram's", src, err)
		}
		if utf8.ValidString(src) && len(src) <= MaxSource && !strings.HasPrefix(refusal.Description, "Bad Request: can't parse entities: ") {
			t.Fatalf("%q: %v", src, err)
		}
		return
	}
	if fault := wrong(text); fault != "" {
		t.Fatalf("%q gives %q with %q: %s", src, text.Plain, shown(text.Entities), fault)
	}
	// Of a language it reads, a control character has become a space (Clean).
	if mode == MarkdownV2 && !quotesWritable(text) {
		t.Fatalf("%q gives %q with %q, which MarkdownV2 cannot say", src, text.Plain, shown(text.Entities))
	}
	again, err := FromEntities(text.Plain, text.Entities)
	if err != nil || again.Plain != text.Plain || !slices.Equal(again.Entities, text.Entities) {
		t.Fatalf("%q gives %q with %q,\nand that gives %q with %q (%v)", src, text.Plain, shown(text.Entities), again.Plain, shown(again.Entities), err)
	}
	comesBack(t, text)
}

func FuzzParseHTML(f *testing.F) {
	addSamples(f)
	f.Fuzz(func(t *testing.T, src string) {
		readsRight(t, HTML, src)
		if len(src) <= MaxSource && utf8.ValidString(src) {
			sameHTML(t, src)
		}
	})
}

func FuzzParseMarkdownV2(f *testing.F) {
	addSamples(f)
	f.Fuzz(func(t *testing.T, src string) { readsRight(t, MarkdownV2, src) })
}

func FuzzParseMarkdown(f *testing.F) {
	addSamples(f)
	f.Fuzz(func(t *testing.T, src string) { readsRight(t, Markdown, src) })
}

// Of what the entities of the fuzz tests are made.
var (
	fuzzTypes = []Type{Bold, Italic, Underline, Strikethrough, Spoiler, Blockquote, ExpandableBlockquote, Code, Pre,
		TextLink, TextMention, CustomEmoji, DateTime, "hashtag"}
	fuzzURLs = []string{"https://a.example/", "http://a.example/b)c\\d?e=\"f\"&g=<h>#'i'", "tg://resolve?domain=durov", "a.example",
		"happ://add/x", "https://u:p@пример.рф:8443/a b", "tg://user?id=5", "ton://transfer/x"}
	fuzzLanguages = []string{"", "go", "c++", "a b", "`", "\"<&", "\\"}
	fuzzFormats   = []string{"", "r", "wDT", "t"}
)

// borders are the offsets of the characters of s and of its end, in UTF-16 units.
func borders(s string) []int {
	out := []int{0}
	for _, r := range s {
		out = append(out, out[len(out)-1]+Len(string(r)))
	}
	return out
}

// entitiesOf makes entities of a text out of data, four bytes for each.
func entitiesOf(plain string, data []byte) []Entity {
	at := borders(plain)
	var out []Entity
	for ; len(data) >= 4; data = data[4:] {
		from, to := at[int(data[1])%len(at)], at[int(data[2])%len(at)]
		if from > to {
			from, to = to, from
		}
		e := Entity{Type: fuzzTypes[int(data[0])%len(fuzzTypes)], Offset: from, Length: to - from}
		pick := int(data[3])
		switch e.Type {
		case Pre:
			e.Language = fuzzLanguages[pick%len(fuzzLanguages)]
		case TextLink:
			e.URL = fuzzURLs[pick%len(fuzzURLs)]
		case TextMention:
			e.User.ID = int64(pick) + 1
		case CustomEmoji:
			e.CustomEmojiID = "5368324170671202286"
		case DateTime:
			e.UnixTime, e.DateTimeFormat = int64(pick)+1, fuzzFormats[pick%len(fuzzFormats)]
		}
		out = append(out, e)
	}
	return out
}

func addEntities(f *testing.F) {
	for _, plain := range []string{"abcdefgh", "a\nb\n\nc\nd", "😀a🇷🇺\nb👨‍👩‍👧‍👦", "_*[`>\\|<&", "a\r\n\u202eb\tc.d"} {
		f.Add(plain, []byte("\x00\x00\x05\x00\x01\x03\x07\x00"))
		f.Add(plain, []byte("\x05\x02\x04\x00\x09\x00\x03\x00\x00\x01\x05\x00"))
		f.Add(plain, []byte("\x00\x00\x08\x00\x07\x02\x04\x00\x02\x01\x06\x00\x01\x00\x03\x00"))
		f.Add(plain, []byte("\x06\x00\x02\x00\x05\x02\x05\x00\x04\x00\x02\x00\x08\x03\x05\x01"))
		f.Add(plain, []byte("\x0b\x00\x01\x00\x0c\x01\x02\x02\x0a\x02\x03\x05\x09\x03\x04\x01\x0d\x00\x08\x00"))
	}
}

// FuzzRoundTrip: any entities on a text give a text that is right, with every letter in the
// styles it was given but for those in code, and that comes back from both markups.
func FuzzRoundTrip(f *testing.F) {
	addEntities(f)
	f.Fuzz(func(t *testing.T, plain string, data []byte) {
		if len(plain) > MaxSource || !utf8.ValidString(plain) || len(data) > 4<<10 {
			t.Skip()
		}
		sent := entitiesOf(plain, data)
		text, err := FromEntities(plain, sent)
		if err != nil {
			t.Fatalf("%q with %q: %v", plain, shown(sent), err)
		}
		if fault := wrong(text); fault != "" {
			t.Fatalf("%q with %q gives %q with %q: %s", plain, shown(sent), text.Plain, shown(text.Entities), fault)
		}
		again, err := FromEntities(text.Plain, text.Entities)
		if err != nil || again.Plain != text.Plain || !slices.Equal(again.Entities, text.Entities) {
			t.Fatalf("%q with %q gives %q (%v)", text.Plain, shown(text.Entities), shown(again.Entities), err)
		}
		if text.Plain == plain && len(sent) <= 16 {
			keepsStyles(t, sent, text)
		}
		comesBack(t, text)
	})
}

// keepsStyles fails when a letter lost or got a style.
func keepsStyles(t *testing.T, sent []Entity, text Text) {
	t.Helper()
	given := letters(Text{Plain: text.Plain, Entities: sent})
	for i, l := range letters(text) {
		inCode := false
		for j := range l.others {
			inCode = inCode || isCode(text.Entities[j].Type)
		}
		for _, style := range []Type{Bold, Italic, Underline, Strikethrough, Spoiler} {
			if want := given[i].styles[style] && !inCode; l.styles[style] != want {
				t.Fatalf("%q with %q gives %q: letter %d, %s: %v", text.Plain, shown(sent), shown(text.Entities), i, style, !want)
			}
		}
	}
}

// FuzzSplice: what replaces pieces of a text leaves every other letter under what it was.
func FuzzSplice(f *testing.F) {
	addEntities(f)
	with := []string{"", "x", "\u2060", "https://a.example/😀", "漢\n字", "🇷🇺"}
	f.Fuzz(func(t *testing.T, plain string, data []byte) {
		if len(plain) > 256 || !utf8.ValidString(plain) || len(data) > 64 {
			t.Skip()
		}
		half := len(data) / 2
		text, err := FromEntities(plain, entitiesOf(plain, data[:half]))
		if err != nil {
			t.Fatal(err)
		}
		starts := []int{len(text.Plain)}
		for i := range text.Plain {
			starts = append(starts, i)
		}
		var places []int
		for _, b := range data[half:] {
			places = append(places, starts[int(b)%len(starts)])
		}
		slices.Sort(places)
		var at []Replacement
		for i := 0; i+1 < len(places); i += 2 {
			at = append(at, Replacement{Start: places[i], End: places[i+1], With: with[(places[i]+i)%len(with)]})
		}
		spliced(t, text, at)
	})
}
