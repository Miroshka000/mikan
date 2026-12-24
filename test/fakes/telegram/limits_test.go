package telegram

import (
	"fmt"
	"testing"
	"time"
)

// startLimited is a fake that holds the bot to Telegram's limits.
func startLimited(t *testing.T) *world {
	w := start(t)
	w.Server.cfg.Limited = true
	return w
}

// pause sends a message to the chat and returns the pause Telegram asks for, 0 when it went.
func (w *world) pause(chat int64) int {
	w.t.Helper()
	answer := w.call("sendMessage", fmt.Sprintf(`{"chat_id":%d,"text":"x"}`, chat))
	if answer["ok"] == true {
		return 0
	}
	parameters, _ := answer["parameters"].(map[string]any)
	after, _ := parameters["retry_after"].(float64)
	if answer["error_code"] != 429.0 || after < 1 {
		w.t.Fatalf("past the limits: %v", answer)
	}
	return int(after)
}

// A chat takes a burst and then a message a second; the other chats and the edits go on.
func TestLimitOfAChat(t *testing.T) {
	w := startLimited(t)
	for i := range chatBurst {
		if w.pause(555) != 0 {
			t.Fatalf("message %d of the burst is refused", i+1)
		}
	}
	for range 3 { // refused, so nothing is taken for them
		if got := w.pause(555); got != 1 {
			t.Fatalf("past the burst: a pause of %d", got)
		}
	}
	if w.pause(556) != 0 {
		t.Fatal("another chat waits with it")
	}
	if a := w.call("editMessageText", `{"chat_id":555,"message_id":1,"text":"y"}`); a["ok"] != true {
		t.Fatalf("an edit: %v", a)
	}
	w.now = w.now.Add(time.Second)
	if first, second := w.pause(555), w.pause(555); first != 0 || second != 1 {
		t.Fatalf("a second later: %d, %d", first, second)
	}
}

// All the chats together take thirty messages a second.
func TestLimitOfAll(t *testing.T) {
	w := startLimited(t)
	sent := func() (n int) {
		for chat := range int64(2 * allBurst) {
			if w.pause(1000+chat) == 0 {
				n++
			}
		}
		return n
	}
	if n := sent(); n != allBurst {
		t.Fatalf("%d at once, want %d", n, allBurst)
	}
	w.now = w.now.Add(time.Second / 2)
	if n := sent(); n != allRate/2 {
		t.Fatalf("%d after half a second, want %d", n, allRate/2)
	}
}

// An album is as many messages as it has, and goes whole.
func TestLimitOfAnAlbum(t *testing.T) {
	w := startLimited(t)
	photo := w.SendPicture(anna, []byte("a picture"), "")
	id := w.Messages(anna.ID)[0]["photo"].([]any)[0].(map[string]any)["file_id"]
	if photo.Message == 0 || id == nil {
		t.Fatal("no picture to send")
	}
	item := fmt.Sprintf(`{"type":"photo","media":%q}`, id)
	list := item
	for range 9 {
		list += "," + item
	}
	if a := w.call("sendMediaGroup", `{"chat_id":555,"media":[`+list+`]}`); a["ok"] != true {
		t.Fatalf("an album: %v", a)
	}
	if got := w.pause(555); got != 10-chatBurst+1 {
		t.Fatalf("after an album of ten: a pause of %d", got)
	}
}
