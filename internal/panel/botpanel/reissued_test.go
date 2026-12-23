package botpanel

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/tgate"
	"mikan/internal/tgapi"
)

// sentSince are the calls to the Bot API after the n-th.
func (e *env) sentSince(n int) []call {
	e.tg.mu.Lock()
	defer e.tg.mu.Unlock()
	return append([]call(nil), e.tg.calls[min(n, len(e.tg.calls)):]...)
}

// The admin's new link goes to the owner's chat while the admin waits: the link the
// subscription has now, not the old one, with the subscription page's button, and Telegram's
// answer is told back as it is.
func TestSendReissued(t *testing.T) {
	e := setup(t)
	const anna = 555
	old := e.user.SubToken
	u, err := e.users.Reissue(e.ctx, e.user.ID)
	if err != nil {
		t.Fatal(err)
	}
	n := e.tg.count()
	if err := e.panel.SendReissued(e.ctx, e.user.ID); !errors.Is(err, ErrNotLinked) {
		t.Fatalf("a subscription without Telegram: %v", err)
	}
	if _, sent := find(e.sentSince(n), "sendMessage"); sent {
		t.Fatal("a message went for a subscription without Telegram")
	}

	e.link(anna)
	n = e.tg.count()
	if err := e.panel.SendReissued(e.ctx, e.user.ID); err != nil {
		t.Fatal(err)
	}
	send, ok := find(e.sentSince(n), "sendMessage")
	if !ok || send.body["chat_id"] != float64(anna) {
		t.Fatalf("the message to the owner's chat: %+v", send)
	}
	if got := text(send); !strings.Contains(got, "<code>https://vpn.example.com:21355/sub/"+u.SubToken+"</code>") || strings.Contains(got, old) ||
		!strings.Contains(got, "«Анна»") {
		t.Fatalf("the message: %q", got)
	}
	if got := buttons(send)["🌐 Открыть страницу подписки"]; got != "webapp:https://vpn.example.com:21355/sub/tg" {
		t.Fatalf("the subscription page's button: %v", buttons(send))
	}

	// The subscriber blocked the bot: refused for good.
	e.tg.mu.Lock()
	e.tg.blocked[anna] = true
	e.tg.mu.Unlock()
	if err := e.panel.SendReissued(e.ctx, e.user.ID); !errors.Is(err, ErrBlocked) {
		t.Fatalf("blocked: %v", err)
	}
	e.tg.mu.Lock()
	e.tg.blocked[anna] = false
	e.tg.mu.Unlock()
	// Any other refusal is a message not sent, not a block.
	for _, code := range []int{400, 500} {
		e.tg.mu.Lock()
		e.tg.refuse = map[string]int{"sendMessage": code}
		e.tg.mu.Unlock()
		if err := e.panel.SendReissued(e.ctx, e.user.ID); !errors.Is(err, ErrNotSent) || errors.Is(err, ErrBlocked) {
			t.Fatalf("telegram %d: %v", code, err)
		}
	}

	// No answer in time: not sent, and the admin waits no longer than that.
	defer func(was time.Duration) { reissuedWait = was }(reissuedWait)
	reissuedWait = 100 * time.Millisecond
	e.tg.mu.Lock()
	e.tg.refuse = nil
	e.tg.stall = map[string]time.Duration{"sendMessage": 2 * time.Second}
	e.tg.mu.Unlock()
	start := time.Now()
	if err := e.panel.SendReissued(e.ctx, e.user.ID); !errors.Is(err, ErrNotSent) || !errors.Is(err, ErrLate) || time.Since(start) > time.Second {
		t.Fatalf("no answer: %v after %s", err, time.Since(start))
	}
}

// A bot that is off, or whose outbox stopped, sends nothing: the bot is off.
func TestSendReissuedBotOff(t *testing.T) {
	e := setup(t)
	e.link(555)
	off := New(Deps{Backend: e.local, Outbox: func() *tgapi.Outbox { return nil }, Log: e.panel.d.Log, Now: e.clock})
	if err := off.SendReissued(e.ctx, e.user.ID); !errors.Is(err, tgate.ErrOff) {
		t.Fatalf("no outbox: %v", err)
	}
	_, c := newSink(t)
	o := tgapi.NewOutbox(c, fast, time.Now, nil, nil)
	ctx, cancel := context.WithCancel(e.ctx)
	go o.Run(ctx)
	cancel()
	<-o.Stopped()
	stopped := New(Deps{Backend: e.local, Outbox: func() *tgapi.Outbox { return o }, Log: e.panel.d.Log, Now: e.clock})
	if err := stopped.SendReissued(e.ctx, e.user.ID); !errors.Is(err, tgate.ErrOff) {
		t.Fatalf("a stopped outbox: %v", err)
	}
}

// What the outbox answers is what the admin is told: a block only for Telegram's 403, the
// bot off for a message dropped as the bot stopped, anything else not sent.
func TestSendErrors(t *testing.T) {
	for _, c := range []struct {
		err  error
		want error
	}{
		{nil, nil},
		{&tgapi.APIError{Code: 403, Description: "Forbidden: bot was blocked by the user"}, ErrBlocked},
		{&tgapi.APIError{Code: 400, Description: "Bad Request: chat not found"}, ErrNotSent},
		{&tgapi.APIError{Code: 429, Description: "Too Many Requests"}, ErrNotSent},
		{context.Canceled, tgate.ErrOff},
		{fmt.Errorf("%w: dial tcp: i/o timeout", tgapi.ErrUnreachable), ErrNotSent},
		{context.DeadlineExceeded, ErrNotSent},
	} {
		if got := sendError(c.err); !errors.Is(got, c.want) || (c.want == nil) != (got == nil) {
			t.Errorf("%v: %v, want %v", c.err, got, c.want)
		}
	}
}
