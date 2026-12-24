package main

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	addon "github.com/Miroshka000/mikan/sdk/addon-go"

	"mikan/internal/telegrambot"
	"mikan/test/fakes/addonpanel"
	"mikan/test/fakes/telegram"
)

// patience is how long the bot may take over something; nothing waits for it to pass.
const patience = 30 * time.Second

var scopes = []string{"bot:holder", "bot:notices", "accounts:read", "accounts:act", "accounts:link", "service:read", "catalog:read", "users:read"}

var (
	anna  = telegram.Person{ID: 555, FirstName: "Anna"}
	boris = telegram.Person{ID: 777, FirstName: "Boris"}
)

// leaks are the credentials of an addon: its journal has none of them.
var leaks = regexp.MustCompile(`m(ab|at|bt)_`)

// world is the panel and its proxy of the Bot API at one address, as an addon has them. Processes of the
// bot come and go in it.
type world struct {
	t         *testing.T
	panel     *addonpanel.Server
	tg        *telegram.Server
	address   string
	bootstrap string
	journal   *journal
	cut       atomic.Int64 // so many calls of the Bot API get no answer
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, panel: addonpanel.New(scopes...), tg: telegram.New(telegram.Config{Token: "1:mbt_test"}), bootstrap: addonpanel.Credentials(t), journal: &journal{}}
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		switch {
		case !strings.HasPrefix(r.URL.Path, "/bot"):
			w.panel.ServeHTTP(rw, r)
		case w.cut.Add(-1) >= 0:
			panic(http.ErrAbortHandler)
		default:
			w.tg.ServeHTTP(rw, r)
		}
	}))
	t.Cleanup(func() {
		srv.Close()
		if leak := leaks.FindString(w.journal.String()); leak != "" {
			t.Errorf("the journal has %q in it", leak)
		}
		if t.Failed() {
			t.Logf("journal:\n%s", w.journal)
		}
	})
	w.address = srv.URL
	w.panel.Answer("get-bot-config", func(addonpanel.Call) addonpanel.Reply {
		return addonpanel.Reply{Body: telegrambot.BotConfig{Lang: "ru", Texts: telegrambot.Texts{Main: "MENU", Welcome: "WELCOME"}}}
	})
	w.panel.Answer("get-service", func(addonpanel.Call) addonpanel.Reply {
		return addonpanel.Reply{Body: telegrambot.Service{Brand: "Mikan VPN", SubscriptionsMax: 5}}
	})
	w.panel.Answer("get-account", func(addonpanel.Call) addonpanel.Reply {
		return addonpanel.Reply{Body: map[string]any{"account": "acc", "lang": "ru", "current": 1, "subscriptions": []any{map[string]any{"user": 1, "name": "Sub", "state": "active"}}}}
	})
	return w
}

// process is one start of the bot.
type process struct {
	t    *testing.T
	stop context.CancelFunc
	done chan error
}

// start runs the bot; with rested it does not wait out its pauses but tells of each.
func (w *world) start(rested func(time.Duration), change ...func(*holder)) *process {
	w.t.Helper()
	h := newHolder(addon.New(addon.WithManifest(manifestJSON), addon.WithPanel(w.address), addon.WithBootstrapFile(w.bootstrap),
		addon.WithLogger(slog.New(slog.NewTextHandler(w.journal, nil)))))
	if rested != nil {
		h.rest = func(ctx context.Context, d time.Duration, wake <-chan struct{}) {
			rested(d)
			if d < pauses.Max {
				d = time.Millisecond
			}
			rest(ctx, d, wake)
		}
	}
	for _, f := range change {
		f(h)
	}
	ctx, stop := context.WithCancel(context.Background())
	p := &process{t: w.t, stop: stop, done: make(chan error, 1)}
	go func() { p.done <- h.app.Run(ctx) }()
	w.t.Cleanup(stop)
	return p
}

// end stops the process, which has nothing to complain of.
func (p *process) end() {
	p.t.Helper()
	p.stop()
	p.ended()
}

func (p *process) ended() {
	p.t.Helper()
	select {
	case err := <-p.done:
		if err != nil {
			p.t.Errorf("the bot ended with %v", err)
		}
	case <-time.After(patience):
		p.t.Fatal("the bot does not stop")
	}
}

// say is a message to the bot with the field the panel puts into the update.
func (w *world) say(from telegram.Person, text string) {
	w.push(from, map[string]any{"message": map[string]any{"text": text, "chat": map[string]any{"id": from.ID, "type": "private"},
		"from": map[string]any{"id": from.ID, "first_name": from.FirstName}}})
}

// press is a tap of a button under a message the bot of today has not sent.
func (w *world) press(from telegram.Person, message int64, data string) {
	w.push(from, map[string]any{"callback_query": map[string]any{"id": "q" + strconv.FormatInt(message, 10), "data": data, "from": map[string]any{"id": from.ID},
		"message": map[string]any{"message_id": message, "chat": map[string]any{"id": from.ID, "type": "private"}}}})
}

func (w *world) push(from telegram.Person, update map[string]any) {
	w.t.Helper()
	id := strconv.FormatInt(from.ID, 10)
	update["mikan"] = map[string]any{"account": "acc_" + id, "interaction": "itx_" + id}
	if _, err := w.tg.Push(update); err != nil {
		w.t.Fatal(err)
	}
}

// sent are the texts of the messages the bot has sent to a chat.
func (w *world) sent(to telegram.Person) []string { return sentIn(w.tg.Calls(0), to) }

func sentIn(calls []telegram.Call, to telegram.Person) []string {
	var texts []string
	for _, c := range calls {
		if c.Method == "sendMessage" && c.Int("chat_id") == to.ID && c.Refused == nil {
			texts = append(texts, c.Str("text"))
		}
	}
	return texts
}

// awaitSent waits for n messages in a chat.
func (w *world) awaitSent(to telegram.Person, n int) []string {
	w.t.Helper()
	calls, ok := w.tg.Until(0, patience, func(calls []telegram.Call) bool { return len(sentIn(calls, to)) >= n })
	if !ok {
		w.t.Fatalf("%s has got %q, want %d messages", to.FirstName, sentIn(calls, to), n)
	}
	return sentIn(calls, to)
}

type journal struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (j *journal) Write(p []byte) (int, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.buf.Write(p)
}

func (j *journal) String() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.buf.String()
}
