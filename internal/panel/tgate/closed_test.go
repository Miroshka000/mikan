package tgate

import (
	"context"
	"strings"
	"testing"
	"time"

	"mikan/internal/tgapi"
)

// closed is a holder that does not get the admin's chat.
type closed struct{ got chan int64 }

func (c closed) Update(_ context.Context, up tgapi.Update) error {
	if up.Message.Chat.ID == 4242 {
		c.got <- up.UpdateID
		return ErrClosedChat
	}
	return nil
}

// The admin whose chat the bot's holder does not get is told so, once an hour.
func TestClosedChatIsTold(t *testing.T) {
	e := start(t, false)
	h := closed{got: make(chan int64, 10)}
	e.gate.SetHandler(h)
	says := func(want int) {
		t.Helper()
		e.say(4242, "hi")
		select {
		case <-h.got:
		case <-time.After(5 * time.Second):
			t.Fatal("the update did not come")
		}
		deadline := time.Now().Add(5 * time.Second)
		for {
			n := 0
			for _, c := range e.tg.Calls(0) {
				if c.Method == "sendMessage" && c.Int("chat_id") == 4242 && strings.Contains(c.Str("text"), "отключите чат в панели") {
					n++
				}
			}
			if n == want {
				return
			}
			if n > want || time.Now().After(deadline) {
				t.Fatalf("told %d times, want %d", n, want)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	says(1)
	says(1)
	e.mu.Lock()
	e.now = e.now.Add(closedTellEvery)
	e.mu.Unlock()
	says(2)
}

// A code of the panel's is known by its signature, past its time as well.
func TestSignedLinkCode(t *testing.T) {
	e := start(t, false)
	if e.gate.SignedLinkCode(strings.Repeat("a", 38)) {
		t.Error("a word is a code before any was made")
	}
	secret, err := e.gate.secret(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	live, expired := LinkCode(secret, 1042, e.clock()), LinkCode(secret, 1042, e.clock().Add(-2*LinkTTL))
	if !e.gate.SignedLinkCode(live) || !e.gate.SignedLinkCode(expired) {
		t.Error("a code of the panel's is not known")
	}
	if e.gate.SignedLinkCode(LinkCode([]byte("another"), 1042, e.clock())) {
		t.Error("another's code is taken for the panel's")
	}
}
