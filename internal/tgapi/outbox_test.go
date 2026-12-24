package tgapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// sink is a Bot API that records sendMessage calls; reply decides the answer to each.
type sink struct {
	mu    sync.Mutex
	sent  []sent
	reply func(n int, chat int64) (code int, retryAfter int)
}

type sent struct {
	chat int64
	text string
	at   time.Time
}

func (s *sink) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ChatID int64  `json:"chat_id"`
		Text   string `json:"text"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	s.mu.Lock()
	n := len(s.sent)
	s.sent = append(s.sent, sent{body.ChatID, body.Text, time.Now()})
	reply := s.reply
	s.mu.Unlock()
	if reply != nil {
		if code, after := reply(n, body.ChatID); code != 200 {
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": code, "description": "nope", "parameters": map[string]int{"retry_after": after}})
			return
		}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_id": n + 1, "chat": map[string]any{"id": body.ChatID}}})
}

func (s *sink) all() []sent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]sent(nil), s.sent...)
}

var fast = Limits{Total: 1000, Bulk: 1000, PerChat: 1000, Burst: 1000, Workers: 1, MaxTries: 3}

func newSink(t *testing.T) (*sink, *Client) {
	t.Helper()
	s := &sink{}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	return s, NewClient(srv.URL, "1:x", nil)
}

func say(chat int64, text string) func(context.Context, *Client) error {
	return func(ctx context.Context, c *Client) error {
		_, err := c.Send(ctx, chat, text, nil, false)
		return err
	}
}

func run(t *testing.T, o *Outbox) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go o.Run(ctx)
}

// wait until n messages have gone out.
func (s *sink) wait(t *testing.T, n int) []sent {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if got := s.all(); len(got) >= n {
			return got
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("only %d of %d sent", len(s.all()), n)
	return nil
}

// A user waiting for an answer never waits behind a broadcast.
func TestOutboxRepliesFirst(t *testing.T) {
	s, c := newSink(t)
	o := NewOutbox(c, fast, time.Now, nil, nil)
	for chat := int64(1); chat <= 50; chat++ {
		o.Bulk(chat, say(chat, "news"), nil)
	}
	o.Notice(500, say(500, "expiring"), nil)
	o.Reply(999, "", 1, say(999, "menu"))
	run(t, o)
	got := s.wait(t, 52)
	if got[0].chat != 999 || got[1].chat != 500 {
		t.Fatalf("reply, then the notice, then the broadcast: %d %d", got[0].chat, got[1].chat)
	}
}

func TestChannelMessageMethodsUseChannelTarget(t *testing.T) {
	type request struct {
		method string
		body   map[string]any
	}
	var calls []request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		calls = append(calls, request{method, body})
		if method == "sendMessage" {
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_id": 17, "chat": map[string]any{"id": -100123, "type": "channel"}}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": true})
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "1:x", nil)
	msg, err := c.SendTo(context.Background(), "@status_channel", "working", true)
	if err != nil || msg.MessageID != 17 {
		t.Fatalf("send channel message: %+v %v", msg, err)
	}
	if err := c.EditTo(context.Background(), "@status_channel", msg.MessageID, "recovered"); err != nil {
		t.Fatal(err)
	}
	if err := c.PinTo(context.Background(), "@status_channel", msg.MessageID); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 3 || calls[0].body["chat_id"] != "@status_channel" || calls[1].body["chat_id"] != "@status_channel" || calls[2].body["chat_id"] != "@status_channel" || calls[2].body["disable_notification"] != true {
		t.Fatalf("channel calls: %+v", calls)
	}
}

// One chat gets about a message a second after a short burst, in order.
func TestOutboxPacesAChat(t *testing.T) {
	s, c := newSink(t)
	lim := fast
	lim.PerChat, lim.Burst, lim.Workers = 20, 2, 3 // 50 ms apart after two
	o := NewOutbox(c, lim, time.Now, nil, nil)
	for i := range 6 {
		o.Reply(7, "", 1, say(7, string(rune('a'+i))))
	}
	o.Reply(8, "", 1, say(8, "other chat"))
	run(t, o)
	got := s.wait(t, 7)
	var mine []sent
	for _, m := range got {
		if m.chat == 7 {
			mine = append(mine, m)
		}
	}
	for i, m := range mine {
		if m.text != string(rune('a'+i)) {
			t.Fatalf("order in a chat: %v", mine)
		}
	}
	if d := mine[5].at.Sub(mine[0].at); d < 150*time.Millisecond {
		t.Fatalf("six messages, burst of two, 20 a second: at least 200 ms, got %s", d)
	}
	if got[len(got)-1].chat == 8 && got[len(got)-1].at.Sub(got[0].at) > 100*time.Millisecond {
		t.Fatal("another chat does not wait for this one's pace")
	}
}

// The reminders of a morning come one after another for minutes: a broadcast, or an addon's own message,
// which gets a 429 after a while in the queue, has its turn among them.
func TestOutboxNoticesLeaveABroadcastItsTurn(t *testing.T) {
	lim := Limits{Total: 1000, Bulk: 1000, PerChat: 1000, Burst: 1000, Workers: 1, MaxTries: 1}
	o := NewOutbox(nil, lim, time.Now, nil, nil)
	for i := range int64(10) {
		o.Notice(i+1, nil, nil)
	}
	for i := range int64(3) {
		o.Bulk(100+i, nil, nil)
	}
	var went []priority
	for range 13 {
		j, _ := o.next()
		if j == nil {
			t.Fatalf("nothing goes after %v", went)
		}
		went = append(went, j.prio)
		o.finish(j, nil)
	}
	n, b := prioNotice, prioBulk
	if want := []priority{n, n, b, n, n, b, n, n, b, n, n, n, n}; !slices.Equal(went, want) {
		t.Errorf("they go as %v, want %v", went, want)
	}
}

// Fast taps: the menu shows the last screen; the stale ones are not sent at all.
func TestOutboxMergesScreens(t *testing.T) {
	s, c := newSink(t)
	o := NewOutbox(c, fast, time.Now, nil, nil)
	for _, screen := range []string{"sub", "devices", "connect", "renew"} {
		o.Reply(7, "edit:7:100", 1, say(7, screen))
	}
	run(t, o)
	s.wait(t, 1)
	time.Sleep(50 * time.Millisecond)
	if got := s.all(); len(got) != 1 || got[0].text != "renew" {
		t.Fatalf("one edit with the last screen: %+v", got)
	}
}

// A 429 is waited out and the message still goes; nothing is lost.
func TestOutboxWaitsOutFloodControl(t *testing.T) {
	s, c := newSink(t)
	s.reply = func(n int, _ int64) (int, int) {
		if n == 0 {
			return 429, 1
		}
		return 200, 0
	}
	o := NewOutbox(c, fast, time.Now, nil, nil)
	var done atomic.Value
	o.Bulk(1, say(1, "news"), func(err error) { done.Store(err == nil) })
	o.Bulk(2, say(2, "news"), nil)
	start := time.Now()
	run(t, o)
	got := s.wait(t, 3)
	if got[1].at.Sub(start) < 900*time.Millisecond {
		t.Fatalf("the bot waits retry_after before any other message: %s", got[1].at.Sub(start))
	}
	if got[1].chat != 1 {
		t.Fatalf("the refused message keeps its turn: %+v", got)
	}
	deadline := time.Now().Add(time.Second)
	for done.Load() == nil && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if ok, _ := done.Load().(bool); !ok {
		t.Fatal("delivered in the end")
	}
}

// A job that comes once Run has ended is given up at once, as those that waited are: whoever waits for it
// is told.
func TestOutboxAfterItsEnd(t *testing.T) {
	o := NewOutbox(NewClient("http://127.0.0.1:0", "1:test", nil), DefaultLimits, time.Now, nil, nil)
	ctx, stop := context.WithCancel(t.Context())
	stop()
	o.Run(ctx)
	var ended error
	o.Notice(1, func(context.Context, *Client) error { t.Error("it is sent"); return nil }, func(err error) { ended = err })
	if !errors.Is(ended, context.Canceled) || !o.Idle() {
		t.Errorf("it is told %v, idle %t", ended, o.Idle())
	}
}

// A user who blocked the bot is dropped at once, not retried.
func TestOutboxBlocked(t *testing.T) {
	s, c := newSink(t)
	s.reply = func(int, int64) (int, int) { return 403, 0 }
	var gone atomic.Int64
	o := NewOutbox(c, fast, time.Now, func(chat int64) { gone.Store(chat) }, nil)
	errs := make(chan error, 1)
	o.Notice(42, say(42, "expiring"), func(err error) { errs <- err })
	run(t, o)
	if err := <-errs; err == nil || gone.Load() != 42 {
		t.Fatalf("blocked: %v %d", err, gone.Load())
	}
	time.Sleep(50 * time.Millisecond)
	if n := len(s.all()); n != 1 {
		t.Fatalf("sent %d times", n)
	}
}

func TestBucket(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	b := newBucket(2, 3, now)
	for range 3 {
		if b.wait(now, 1) != 0 {
			t.Fatal("a full bucket gives its burst")
		}
		b.take(1)
	}
	if w := b.wait(now, 1); w != 500*time.Millisecond {
		t.Fatalf("empty at 2 a second: %s", w)
	}
	if b.wait(now.Add(10*time.Second), 3) != 0 || b.tokens != 3 {
		t.Fatalf("refills up to the burst: %v", b.tokens)
	}
}

// A call nobody waits for is out of the queue at once: the next one of the chat goes in its place and
// pays for itself alone.
func TestOutboxCallsLeft(t *testing.T) {
	s, c := newSink(t)
	lim := fast
	lim.PerChat, lim.Burst = 1, 1
	o := NewOutbox(c, lim, time.Now, nil, nil)
	for range 30 {
		o.Do(7, "bulk", 1, say(7, "left"), func(error) { t.Error("a call that was left is told of") })()
	}
	if !o.Idle() || o.Turn(7, "bulk") != 0 {
		t.Fatalf("the calls that were left wait still: %s", o.Turn(7, "bulk"))
	}
	o.Do(7, "bulk", 1, say(7, "one"), nil)
	o.Do(7, "bulk", 1, say(7, "two"), nil)
	if wait := o.Turn(7, "bulk"); wait < 1500*time.Millisecond || wait > 2*time.Second {
		t.Errorf("a third one would wait %s, want two seconds", wait)
	}
	if wait := o.Turn(7, ""); wait != 0 {
		t.Errorf("a reply goes before them, not in %s", wait)
	}
	run(t, o)
	if got := s.wait(t, 1); got[0].text != "one" {
		t.Errorf("sent %+v", got)
	}
}

// A call that was left while Telegram had it does not go again after a 429.
func TestOutboxLeftOnItsWay(t *testing.T) {
	_, c := newSink(t)
	o := NewOutbox(c, fast, time.Now, nil, nil)
	begun, left, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	leave := o.Do(7, "", 1, func(context.Context, *Client) error {
		close(begun)
		<-left
		return &APIError{Code: 429, RetryAfter: time.Millisecond}
	}, func(err error) { done <- err })
	run(t, o)
	<-begun
	leave()
	close(left)
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("it ended with %v", err)
	}
	if !o.Idle() {
		t.Error("it waits to go again")
	}
}

// The flood of a group is its own: it stops neither the replies nor the notices to the others.
func TestOutboxFloodOfAGroup(t *testing.T) {
	s, c := newSink(t)
	s.reply = func(_ int, chat int64) (int, int) {
		if chat < 0 {
			return 429, 40
		}
		return 200, 0
	}
	o := NewOutbox(c, fast, time.Now, nil, nil)
	run(t, o)
	o.Do(-100, "bulk", 1, say(-100, "post"), nil)
	s.wait(t, 1)
	o.Reply(1, "", 1, say(1, "menu"))
	o.Notice(2, say(2, "expiring"), nil)
	s.wait(t, 3)
	if wait := o.Turn(-100, "bulk"); wait < 38*time.Second {
		t.Errorf("the group is left alone for %s, want 40 seconds", wait)
	}
}

// To a bot behind a proxy that keeps the pace of all the flood of a chat is that chat's, of a notice too.
func TestOutboxFloodApart(t *testing.T) {
	s, c := newSink(t)
	s.reply = func(_ int, chat int64) (int, int) {
		if chat == 1 {
			return 429, 40
		}
		return 200, 0
	}
	apart := fast
	apart.Apart = true
	o := NewOutbox(c, apart, time.Now, nil, nil)
	run(t, o)
	o.Notice(1, say(1, "expiring"), nil)
	s.wait(t, 1)
	o.Reply(2, "", 1, say(2, "menu"))
	o.Notice(3, say(3, "expiring"), nil)
	s.wait(t, 3)
}

// A group has a pace of its own, and an album is as many messages as it has, more than the burst too.
func TestOutboxPaceOfAGroupAndAnAlbum(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	_, c := newSink(t)
	for _, tt := range []struct {
		name string
		chat int64
		cost float64
		want time.Duration
	}{
		{"a message to a chat", 1, 1, 0},
		{"a post to a group", -1, 1, 0},
		{"an album to a chat", 1, 10, 8 * time.Second},
		{"an album to a group", -1, 10, 24 * time.Second},
	} {
		o := NewOutbox(c, DefaultLimits, func() time.Time { return now }, nil, nil)
		o.Do(tt.chat, "bulk", tt.cost, say(tt.chat, "x"), nil)
		if j, _ := o.next(); j == nil {
			t.Errorf("%s: it does not go", tt.name)
			continue
		}
		if wait := o.Turn(tt.chat, "bulk").Round(time.Millisecond); wait != tt.want {
			t.Errorf("%s: the next one waits %s, want %s", tt.name, wait, tt.want)
		}
	}
}

// An album goes in its turn, whatever comes after it: neither the later messages of its chat nor a broadcast
// to others take the tokens it waits for.
func TestOutboxAlbumKeepsItsTurn(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	_, c := newSink(t)
	o := NewOutbox(c, DefaultLimits, func() time.Time { return now }, nil, nil)
	for range 5 { // the burst of the chat is spent
		o.Do(7, "bulk", 1, say(7, "before"), nil)
	}
	album := o.Do(7, "bulk", 10, say(7, "album"), nil)
	defer album()
	for range 100 {
		o.Do(7, "bulk", 1, say(7, "after"), nil)
	}
	for chat := range int64(1000) {
		o.Bulk(1000+chat, say(1000+chat, "news"), nil)
	}
	sent := 0 // to the chat
	for range 6 * 20 {
		for j, _ := o.next(); j != nil; j, _ = o.next() {
			o.finish(j, nil)
			if j.chat != 7 {
				continue
			}
			if sent++; (j.cost == 10) != (sent == 6) {
				t.Fatalf("the message %d of the chat costs %v", sent, j.cost)
			}
		}
		now = now.Add(50 * time.Millisecond)
	}
	if sent != 6 {
		t.Errorf("%d messages went to the chat, want the album as the sixth", sent)
	}
}

// The calls of an addon that Telegram is slow over leave requests to the panel's own messages.
func TestOutboxSlowCallsOfAnAddon(t *testing.T) {
	s, c := newSink(t)
	lim := fast
	lim.Workers, lim.Addon = DefaultLimits.Workers, DefaultLimits.Addon
	o := NewOutbox(c, lim, time.Now, nil, nil)
	held, free := make(chan struct{}, 10), make(chan struct{})
	for chat := int64(1); chat <= 10; chat++ {
		o.Do(chat, "", 1, func(context.Context, *Client) error {
			held <- struct{}{}
			<-free
			return nil
		}, nil)
	}
	run(t, o)
	for range lim.Addon {
		<-held
	}
	o.Reply(100, "", 1, say(100, "menu"))
	s.wait(t, 1)
	if n := len(held); n != 0 {
		t.Errorf("%d calls of the addon more than it may have", n)
	}
	close(free)
	for range 10 - lim.Addon {
		<-held
	}
}
