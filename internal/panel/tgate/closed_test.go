package tgate

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/settings"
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
	if e.gate.SignedLinkCode(strings.Repeat("a", LinkCodeLen)) {
		t.Error("a word is a code before any was made")
	}
	secret, err := e.gate.secret(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	live, expired := LinkCode(secret, 1042, "token", e.clock()), LinkCode(secret, 1042, "token", e.clock().Add(-2*LinkTTL))
	if !e.gate.SignedLinkCode(live) || !e.gate.SignedLinkCode(expired) {
		t.Error("a code of the panel's is not known")
	}
	if e.gate.SignedLinkCode(LinkCode([]byte("another"), 1042, "token", e.clock())) {
		t.Error("another's code is taken for the panel's")
	}
}

// A code goes with the link it was taken from: once the link is replaced, whoever had the one before links
// nothing by it.
func TestCodeOfAReplacedLink(t *testing.T) {
	e := start(t, false)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := e.st.DB.ExecContext(e.ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO users (id, name, sub_token, period_start, created_at, updated_at) VALUES (1042, 'a', 'leaked', 0, 0, 0)`)
	_, code, ok := strings.Cut(e.gate.LinkURL(e.ctx, 1042), "?start=")
	if !ok {
		t.Fatal("no code")
	}
	if user, err := e.gate.UserOfCode(e.ctx, code); err != nil || user != 1042 {
		t.Fatalf("the code opens %d, %v", user, err)
	}
	exec(`UPDATE users SET sub_token = 'the next one' WHERE id = 1042`)
	if _, err := e.gate.UserOfCode(e.ctx, code); !errors.Is(err, ErrLinkExpired) {
		t.Errorf("after the link is replaced: %v", err)
	}
	exec(`DELETE FROM users WHERE id = 1042`)
	if _, err := e.gate.UserOfCode(e.ctx, code); !errors.Is(err, ErrLinkInvalid) {
		t.Errorf("after the subscription is removed: %v", err)
	}
}

// What is kept by the numbers of one bot's messages goes as another bot takes its place, and stays over a
// restart of the same one.
func TestAnotherBotForgetsTheMessages(t *testing.T) {
	kept := func(bot int64) (menus, updates int64) {
		t.Helper()
		e := start(t, false, func(e *env, _ *Deps) {
			if err := settings.Set(e.ctx, e.set, KeyOffset, offsetRecord{Bot: bot, Offset: 7}); err != nil {
				t.Fatal(err)
			}
			for _, query := range []string{`INSERT INTO tg_chats (tg_id, menu_msg_id, created_at, updated_at) VALUES (555, 12, 1, 1)`,
				`INSERT INTO addon_updates (update_id, body, created_at) VALUES (6, '{}', 1)`} {
				if _, err := e.st.DB.ExecContext(e.ctx, query); err != nil {
					t.Fatal(err)
				}
			}
		})
		e.say(777, "hi")
		until(t, "an update is taken", func() bool {
			rec, ok, _ := settings.Get[offsetRecord](e.ctx, e.set, KeyOffset)
			return ok && rec.Bot == 1 && rec.Offset > 7
		})
		if err := e.st.DB.QueryRowContext(e.ctx, `SELECT (SELECT count(*) FROM tg_chats WHERE menu_msg_id <> 0), (SELECT count(*) FROM addon_updates)`).Scan(&menus, &updates); err != nil {
			t.Fatal(err)
		}
		return menus, updates
	}
	if menus, updates := kept(1); menus != 1 || updates != 1 {
		t.Errorf("after a restart there are %d menus and %d updates", menus, updates)
	}
	if menus, updates := kept(2); menus != 0 || updates != 0 {
		t.Errorf("of the bot before there are %d menus and %d updates", menus, updates)
	}
}
