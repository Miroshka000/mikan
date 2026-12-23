package tgate

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/storetest"
	"mikan/internal/tgapi"
	"mikan/test/fakes/telegram"
)

// fakeTelegram is the fake Bot API with the waits of these tests.
type fakeTelegram struct{ *telegram.Server }

// patience is how long a wait of these tests lasts.
const patience = 3 * time.Second

// wait returns the calls made after the n-th, once one of them is method.
func (f fakeTelegram) wait(t *testing.T, from int, method string) []telegram.Call {
	t.Helper()
	f.until(t, from, func(cs []telegram.Call) bool { _, ok := find(cs, method); return ok })
	time.Sleep(50 * time.Millisecond) // let the rest of the handler's calls land
	return f.Calls(from)
}

// until waits for the calls after the n-th to satisfy ok.
func (f fakeTelegram) until(t *testing.T, from int, ok func([]telegram.Call) bool) []telegram.Call {
	t.Helper()
	got, reached := f.Until(from, patience, ok)
	if !reached {
		t.Fatalf("not reached after call %d: %v", from, got)
	}
	return got
}

// push queues an update a test wrote itself.
func (f fakeTelegram) push(t *testing.T, up tgapi.Update) {
	t.Helper()
	if _, err := f.Push(up); err != nil {
		t.Fatal(err)
	}
}

func find(calls []telegram.Call, method string) (telegram.Call, bool) {
	for _, c := range calls {
		if c.Method == method {
			return c, true
		}
	}
	return telegram.Call{}, false
}

// told: a message with want in it went to chat.
func told(calls []telegram.Call, chat int64, want string) bool {
	return slices.ContainsFunc(calls, func(c telegram.Call) bool {
		return c.Method == "sendMessage" && c.Int("chat_id") == chat && strings.Contains(c.Str("text"), want)
	})
}

// screens stands in for the bot addon's screens (tgbot): every message gets a menu back, as
// it does in the bot, sent through the gateway's outbox.
type screens struct{ e *env }

func (s screens) Update(_ context.Context, up tgapi.Update) error {
	if up.Message == nil {
		return nil
	}
	chat := up.Message.Chat.ID
	s.e.gate.Outbox().Reply(chat, "", 1, func(ctx context.Context, c *tgapi.Client) error {
		_, err := c.Send(ctx, chat, "menu", nil, false)
		return err
	})
	return nil
}

type env struct {
	t    *testing.T
	ctx  context.Context
	st   *store.Store
	set  *settings.Settings
	tg   fakeTelegram
	gate *Gateway
	now  time.Time
	mu   sync.Mutex
}

func (e *env) clock() time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.now
}

// setup starts a gateway on a fake Bot API, with a stand-in for the bot's screens unless
// a test takes them away (gate.SetHandler is not called then); with may change its deps
// before it starts.
func setup(t *testing.T, with ...func(e *env, d *Deps)) *env {
	t.Helper()
	return start(t, true, with...)
}

var fast = tgapi.Limits{Total: 1000, Bulk: 1000, PerChat: 1000, Burst: 1000, Workers: 1, MaxTries: 3}

func start(t *testing.T, withScreens bool, with ...func(e *env, d *Deps)) *env {
	t.Helper()
	e := &env{t: t, now: time.Unix(1_800_000_000, 0), tg: fakeTelegram{telegram.New(telegram.Config{})}}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	e.ctx = ctx
	var err error
	if e.st, err = storetest.Open(ctx, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.st.Close() })
	e.set = settings.New(e.st.Q)
	for k, v := range map[string]any{KeyEnabled: true, KeyToken: "123:test"} {
		if err := settings.Set(ctx, e.set, k, v); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(e.tg)
	t.Cleanup(srv.Close)
	deps := Deps{Store: e.st, Settings: e.set, API: srv.URL, Now: e.clock, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Limits: fast}
	for _, f := range with {
		f(e, &deps)
	}
	e.gate = New(deps)
	if withScreens {
		e.gate.SetHandler(screens{e})
	}
	go e.gate.Run(ctx)
	deadline := time.Now().Add(3 * time.Second)
	for !e.gate.Status().Running {
		if time.Now().After(deadline) {
			t.Fatalf("the gateway did not start: %+v", e.gate.Status())
		}
		time.Sleep(10 * time.Millisecond)
	}
	return e
}

// say sends a message from a Telegram user.
func (e *env) say(from int64, s string) {
	e.tg.Say(telegram.Person{ID: from, FirstName: "Anna", Username: "anna"}, s)
}
