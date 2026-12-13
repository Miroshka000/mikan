package tgapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A message Telegram cannot parse goes again as plain text instead of failing; any other
// refusal stays an error.
func TestSendFallsBackToPlainText(t *testing.T) {
	var calls []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		calls = append(calls, body)
		switch {
		case body["parse_mode"] == "HTML":
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": 400, "description": "Bad Request: can't parse entities: Unsupported start tag \"x\" at byte offset 0"})
		case strings.HasSuffix(r.URL.Path, "/editMessageText"):
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": true})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_id": 5, "chat": map[string]any{"id": 1, "type": "private"}}})
		}
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "1:x", nil)
	m, err := c.Send(context.Background(), 1, "<x>a &lt; b</x>", nil, false)
	if err != nil || m.MessageID != 5 || len(calls) != 2 || calls[1]["text"] != "a < b" || calls[1]["parse_mode"] != nil {
		t.Fatalf("send: %+v %v %v", m, err, calls)
	}
	calls = nil
	if err := c.Edit(context.Background(), 1, 5, "<x>c</x>", nil); err != nil || len(calls) != 2 || calls[1]["text"] != "c" {
		t.Fatalf("edit: %v %v", err, calls)
	}

	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": 403, "description": "Forbidden: bot was blocked by the user"})
	}))
	defer other.Close()
	if _, err := NewClient(other.URL, "1:x", nil).Send(context.Background(), 1, "a", nil, false); err == nil {
		t.Fatal("a blocked bot is not a parse error")
	}
}

// PlainText is what is left of the HTML when Telegram refuses it: the text, unescaped.
func TestPlainText(t *testing.T) {
	if got := PlainText(`<b>a &lt; b</b> <a href="https://e.com">c &amp; d</a> &#34;e&#34;`); got != `a < b c & d "e"` {
		t.Fatalf("plain %q", got)
	}
}

// A premium emoji Telegram does not take costs the message nothing: it goes again with the
// plain emoji in the text and no icons on the buttons, the keyboard given untouched. A
// refusal of a request with none, and an edit to the same message, go once.
func TestSendDropsRefusedCustomEmoji(t *testing.T) {
	var calls []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		calls = append(calls, body)
		raw, _ := json.Marshal(body)
		switch {
		case strings.HasSuffix(r.URL.Path, "/editMessageText"):
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": 400, "description": "Bad Request: message is not modified"})
		case strings.Contains(string(raw), "emoji"):
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": 400, "description": "Bad Request: DOCUMENT_INVALID"})
		case body["chat_id"] == float64(2):
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": 400, "description": "Bad Request: chat not found"})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_id": 7, "chat": map[string]any{"id": 1, "type": "private"}}})
		}
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "1:x", nil)
	kb := &Keyboard{InlineKeyboard: [][]Button{{{Text: "Renew", IconCustomEmojiID: "5368324170671202286", CallbackData: "r"}, {Text: "Help", CallbackData: "h"}}}}
	m, err := c.Send(context.Background(), 1, `<b>Hi</b> <tg-emoji emoji-id="5368324170671202286">👍</tg-emoji>`, kb, false)
	if err != nil || m.MessageID != 7 || len(calls) != 2 || calls[1]["text"] != "<b>Hi</b> 👍" || calls[1]["parse_mode"] != "HTML" {
		t.Fatalf("send: %+v %v %v", m, err, calls)
	}
	if raw, _ := json.Marshal(calls[1]["reply_markup"]); strings.Contains(string(raw), "icon") || !strings.Contains(string(raw), `"Renew"`) {
		t.Fatalf("the buttons again: %s", raw)
	}
	if kb.InlineKeyboard[0][0].IconCustomEmojiID == "" {
		t.Fatal("the caller's keyboard lost its icon")
	}
	calls = nil
	if _, err := c.Send(context.Background(), 2, "a", nil, false); err == nil || len(calls) != 1 {
		t.Fatalf("no emoji to drop: %v %v", err, calls)
	}
	calls = nil
	if err := c.Edit(context.Background(), 1, 7, `<tg-emoji emoji-id="1">👍</tg-emoji>`, kb); err != nil || len(calls) != 1 {
		t.Fatalf("the same message: %v %v", err, calls)
	}
}

// The premium emoji of a message, each once, by Telegram's UTF-16 offsets: an emoji before
// them takes two units.
func TestMessageCustomEmoji(t *testing.T) {
	var m Message
	raw := `{"message_id":1,"chat":{"id":1,"type":"private"},"text":"/emoji 🔥👍 a 👍 🇷🇺","entities":[` +
		`{"type":"bot_command","offset":0,"length":6},` +
		`{"type":"custom_emoji","offset":9,"length":2,"custom_emoji_id":"5368324170671202286"},` +
		`{"type":"custom_emoji","offset":14,"length":2,"custom_emoji_id":"5368324170671202286"},` +
		`{"type":"custom_emoji","offset":17,"length":4,"custom_emoji_id":"5379748062124056162"},` +
		`{"type":"custom_emoji","offset":30,"length":2,"custom_emoji_id":"1"},` +
		`{"type":"custom_emoji","offset":7,"length":2,"custom_emoji_id":"not a number"}]}`
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	got := m.CustomEmoji()
	want := []CustomEmoji{{ID: "5368324170671202286", Emoji: "👍"}, {ID: "5379748062124056162", Emoji: "🇷🇺"}}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}
