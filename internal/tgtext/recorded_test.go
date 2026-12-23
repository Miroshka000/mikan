package tgtext

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"
)

// recorded is a text that was sent to Telegram and what it answered (record/main.go): the
// message as it came out, or the description of a refusal.
type recorded struct {
	sample
	Answer struct {
		Text        string   `json:"text"`
		Entities    []Entity `json:"entities"`
		Description string   `json:"description"`
	} `json:"answer"`
}

// TestRecorded holds the package to Telegram itself, as soon as somebody has recorded it.
func TestRecorded(t *testing.T) {
	raw, err := os.ReadFile("testdata/telegram/recorded/answers.json")
	if errors.Is(err, fs.ErrNotExist) {
		t.Skip("Telegram's answers are not recorded yet, record/main.go tells how")
	}
	if err != nil {
		t.Fatal(err)
	}
	var all []recorded
	if err := json.Unmarshal(raw, &all); err != nil {
		t.Fatal(err)
	}
	for _, r := range all {
		if fault := r.differs(); fault != "" {
			t.Errorf("%q in %q, %+v\n%s", r.Text, r.Mode, r.Sent, fault)
		}
	}
}

// emptyMessage is what Telegram says to a text with nothing to see in it. Such a text is no
// error to this package.
const emptyMessage = "Bad Request: message text is empty"

// differs tells what is not the same here and at Telegram, "" for nothing.
func (r recorded) differs() string {
	text, err := r.read()
	if err != nil {
		if err.Error() != r.Answer.Description {
			return "refused with  " + err.Error() + "\nTelegram says " + r.Answer.Description + " " + r.Answer.Text
		}
		return ""
	}
	text = asMessage(text)
	want := Text{Plain: r.Answer.Text}
	for _, e := range r.Answer.Entities {
		if !foundByTelegram[e.Type] {
			want.Entities = append(want.Entities, e)
		}
	}
	want.Entities = settle(want.Entities)
	if countOf(want, CustomEmoji) == 0 { // the test bot may have no right to them
		text.Entities = settle(slices.DeleteFunc(text.Entities, func(e Entity) bool { return e.Type == CustomEmoji }))
	}
	if r.Answer.Description == emptyMessage && text.Plain == "" {
		return ""
	}
	if r.Answer.Description != "" || text.Plain != want.Plain || !slices.Equal(text.Entities, want.Entities) {
		return "reads as     " + strings.Join(append([]string{text.Plain}, shown(text.Entities)...), " | ") +
			"\nTelegram has " + strings.Join(append([]string{want.Plain, r.Answer.Description}, shown(r.Answer.Entities)...), " | ")
	}
	return ""
}

// asMessage does what Telegram still does to a text on its way (TDLib, fix_formatted_text) and
// what makes no difference to the checks: it cuts the spaces and the line breaks at both ends
// and drops the entities with nothing else in them but for the links.
func asMessage(t Text) Text {
	const blank = " \n"
	end := len(strings.TrimRight(t.Plain, blank))
	start := end - len(strings.TrimLeft(t.Plain[:end], blank))
	t = t.Splice([]Replacement{{Start: 0, End: start}, {Start: end, End: len(t.Plain)}})
	ranges := t.Ranges()
	var kept []Entity
	for i, e := range t.Entities {
		if e.Type == TextLink || e.Type == TextMention || strings.Trim(t.Plain[ranges[i].Start:ranges[i].End], blank) != "" {
			kept = append(kept, e)
		}
	}
	return Text{Plain: t.Plain, Entities: settle(kept)}
}

func TestDiffers(t *testing.T) {
	for name, c := range map[string]struct {
		line string
		want string
	}{
		"the same": {`{"mode": "HTML", "text": " <b>a <i> </i></b><u>\n</u> ", "answer": {"text": "a", "entities": [{"type": "bold", "offset": 0, "length": 1}]}}`, ""},
		"what Telegram found itself": {`{"text": "/start a.example", "answer": {"text": "/start a.example",
			"entities": [{"type": "bot_command", "offset": 0, "length": 6}, {"type": "url", "offset": 7, "length": 9}]}}`, ""},
		"another order": {`{"mode": "HTML", "text": "<b><i>a</i></b>", "answer": {"text": "a",
			"entities": [{"type": "italic", "offset": 0, "length": 1}, {"type": "bold", "offset": 0, "length": 1}]}}`, ""},
		"an emoji the bot may not send": {`{"mode": "HTML", "text": "<b>a<tg-emoji emoji-id=\"5\">👍</tg-emoji></b>", "answer": {"text": "a👍",
			"entities": [{"type": "bold", "offset": 0, "length": 3}]}}`, ""},
		"the same refusal": {`{"mode": "HTML", "text": "<x>", "answer": {"description": "Bad Request: can't parse entities: Unsupported start tag \"x\" at byte offset 0"}}`, ""},
		"nothing to see":   {`{"mode": "HTML", "text": "<b> </b>", "answer": {"description": "Bad Request: message text is empty"}}`, ""},
		"another text":     {`{"mode": "HTML", "text": "a\tb", "answer": {"text": "ab"}}`, "reads as     a b\nTelegram has ab | "},
		"another entity": {`{"mode": "HTML", "text": "<b>a</b>", "answer": {"text": "a", "entities": [{"type": "italic", "offset": 0, "length": 1}]}}`,
			"reads as     a | bold 0 1\nTelegram has a |  | italic 0 1"},
		"a refusal it has not": {`{"mode": "HTML", "text": "a", "answer": {"description": "Bad Request: no"}}`, "reads as     a\nTelegram has  | Bad Request: no"},
		"another refusal": {`{"mode": "HTML", "text": "<x>", "answer": {"text": "x"}}`,
			"refused with  Bad Request: can't parse entities: Unsupported start tag \"x\" at byte offset 0\nTelegram says  x"},
	} {
		var r recorded
		if err := json.Unmarshal([]byte(c.line), &r); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := r.differs(); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}
