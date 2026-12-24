package app

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	addon "github.com/Miroshka000/mikan/sdk/addon-go"
	"github.com/Miroshka000/mikan/sdk/addon-go/bot"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/telegrambot"
	"mikan/internal/tgapi"
)

// unpaced are limits a test never waits for.
var unpaced = tgapi.Limits{Total: 1000, Bulk: 1000, PerChat: 1000, Burst: 1000, Workers: 4, MaxTries: 3}

// botManifest is the manifest the official bot of 3.x has in its program.
func botManifest(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile("../../../cmd/mikan-telegram/mikan.addon.json")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// asksOf is what the panel reads the manifest of an official addon to ask for.
func (w *botWorld) asksOf(raw []byte) []spec.Permission {
	w.t.Helper()
	m, err := manifest.Parse(raw)
	w.must(err)
	host := append([]string{"addons-v3"}, spec.HostFeatures["addons-v3"].Requires...)
	checked, refused := spec.CheckManifest(m, spec.CheckEnv{Tier: spec.TierOfficial, PanelFeatures: spec.PanelFeatures(), HostFeatures: host})
	if refused != nil {
		w.t.Fatalf("the manifest of the bot: %+v", refused)
	}
	return checked.Grant.Permissions
}

// botConns are the connections of the bot to the panel, as the official one has them (connsToPanel in
// cmd/mikan-telegram): past its limit for an address the panel closes them.
const botConns = 49

// botFinishes is how long the bot has after a stop to send what is under way (finishTime of run.go).
const botFinishes = 7 * time.Second

// runningBot is the official bot of 3.x in the container of its installation: the screens of
// internal/telegrambot on the SDK, wired as cmd/mikan-telegram/run.go does, which no test can import. Its
// clock is the panel's, and its outbox keeps to botLimits of the world.
type runningBot struct {
	w     *botWorld
	app   *addon.App
	ready chan struct{} // closed once bot and out are there
	bot   *telegrambot.Bot
	out   *tgapi.Outbox
	// taken are the updates the bot is done with but for what busy counts and the outbox has.
	taken, busy atomic.Int64
	end         func()
}

// startBot runs the bot behind f until the test ends or end is called, and returns once the chats are set
// up.
func (w *botWorld) startBot(f *front) *runningBot {
	w.t.Helper()
	h := &runningBot{w: w, ready: make(chan struct{})}
	h.app = addon.New(addon.WithManifest(botManifest(w.t)), addon.WithPanel(f.url), addon.WithBootstrapFile(w.addons[officialBot].bootstrapFile),
		addon.WithLogger(slog.New(slog.NewTextHandler(w.t.Output(), &slog.HandlerOptions{Level: slog.LevelWarn}))))
	base, token := h.app.BotAPI()
	client := tgapi.NewClient(base, token, &http.Transport{MaxConnsPerHost: botConns, MaxIdleConnsPerHost: botConns})
	setUp := make(chan error, 1)
	h.app.Go("updates", func(c *addon.Ctx) error { return h.updates(c, client, setUp) })
	h.app.Handle("bot.notice", h.notice)

	ctx, stop := context.WithCancel(w.ctx)
	ended := make(chan error, 1)
	go func() { ended <- h.app.Run(ctx) }()
	h.end = sync.OnceFunc(func() {
		stop()
		if err := <-ended; err != nil {
			w.t.Errorf("the bot ended with %v", err)
		}
	})
	w.t.Cleanup(h.end)
	select {
	case err := <-setUp:
		w.must(err)
	case <-time.After(botPatience):
		w.t.Fatal("the bot does not start")
	}
	return h
}

func (h *runningBot) updates(c *addon.Ctx, client *tgapi.Client, setUp chan<- error) error {
	api := telegrambot.NewAPI(c.API)
	h.out = tgapi.NewOutbox(client, h.w.botLimits, time.Now, nil, func(err error) { c.Log.Warn("a message is not sent", "err", err) })
	h.bot = telegrambot.New(telegrambot.Deps{API: api, Client: client, Outbox: h.out, Status: c, Go: h.aside, Log: c.Log, Now: h.w.clock})
	// The outbox outlives a stop: the panel gives a notice again whose answer the bot has not heard.
	life, end := context.WithCancel(context.WithoutCancel(c))
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		h.out.Run(life)
	}()
	defer func() {
		for over := time.Now().Add(botFinishes); !h.idle() && time.Now().Before(over); {
			time.Sleep(5 * time.Millisecond)
		}
		end()
		<-sent
	}()
	close(h.ready)
	cfg, err := api.Config(c)
	if err == nil {
		err = h.bot.SetUp(c, cfg)
	}
	setUp <- err

	var offset int64
	for c.Err() == nil {
		ups, err := client.Updates(c, offset)
		if err != nil {
			if c.Err() == nil {
				c.Log.Error("getUpdates", "err", err)
				time.Sleep(10 * time.Millisecond)
			}
			continue
		}
		for _, up := range ups {
			h.take(c, up)
			offset = up.UpdateID + 1
		}
	}
	return nil
}

func (h *runningBot) take(c *addon.Ctx, up tgapi.Update) {
	defer h.taken.Add(1)
	u, err := h.app.FromUpdate(up.Raw)
	if err != nil {
		h.w.t.Errorf("update %d: %v", up.UpdateID, err)
		return
	}
	var acc string
	var link *bot.Link
	if u.Subject != nil {
		acc, link = u.Subject.Account, u.Subject.Link
	}
	if err := h.bot.Update(u, up, acc, link); err != nil && c.Err() == nil {
		h.w.t.Errorf("update %d: %v", up.UpdateID, err)
	}
}

func (h *runningBot) notice(c *addon.Ctx, it *addon.Item) (any, error) {
	h.busy.Add(1)
	defer h.busy.Add(-1)
	select {
	case <-h.ready:
	case <-c.Done():
		return nil, c.Err()
	}
	var n bot.Notice
	if err := json.Unmarshal(it.Body, &n); err != nil {
		return nil, err
	}
	return nil, h.bot.Notice(c, it.ID, &n)
}

func (h *runningBot) aside(f func()) {
	h.busy.Add(1)
	go func() {
		defer h.busy.Add(-1)
		f()
	}()
}

// idle: the bot has nothing under way. busy is looked at on both sides of the outbox, as each may give
// the other something to do.
func (h *runningBot) idle() bool { return h.busy.Load() == 0 && h.out.Idle() && h.busy.Load() == 0 }

// front stands between the bot and the panel: it keeps every request with its answer, and may refuse one
// as the panel would for a change made between the button and the tap.
type front struct {
	url string
	srv *httptest.Server
	// down: the panel restarts, and nobody answers; deaf: getUpdates alone is not answered.
	down, deaf atomic.Bool

	mu      sync.Mutex
	calls   []*exchange
	refused map[string]string // how an operation's path ends: the reason its next call is refused for
	before  map[string]func() // how an operation's path ends: what happens as its next call comes
}

// exchange is a request of the bot and what the panel answered, as far as it came.
type exchange struct {
	Method, Path string
	Key          string // of the idempotency
	mu           sync.Mutex
	in, out      []byte
}

func newFront(t *testing.T, panel string) *front {
	t.Helper()
	to, err := url.Parse(panel)
	if err != nil {
		t.Fatal(err)
	}
	f := &front{refused: map[string]string{}, before: map[string]func(){}}
	way := &http.Transport{DisableCompression: true}
	proxy := &httputil.ReverseProxy{Transport: way, FlushInterval: -1, ErrorLog: slog.NewLogLogger(slog.DiscardHandler, slog.LevelError),
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(to)
			r.Out.Header.Del("Accept-Encoding") // the answers are to be read here
		}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f.down.Load() || f.deaf.Load() && operationAt(r.URL.Path) == "getUpdates" {
			panic(http.ErrAbortHandler)
		}
		e := &exchange{Method: r.Method, Path: r.URL.RequestURI(), Key: r.Header.Get("Idempotency-Key")}
		f.mu.Lock()
		f.calls = append(f.calls, e)
		reason, refuse := f.refusal(r.URL.Path)
		before := f.before[operationAt(r.URL.Path)]
		delete(f.before, operationAt(r.URL.Path))
		f.mu.Unlock()
		if before != nil {
			before()
		}
		if refuse {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]any{"status": http.StatusConflict, "title": "Refused", "detail": "account_refused",
				"errors": []any{map[string]any{"location": "reason", "message": "refused", "value": reason}}})
			return
		}
		r.Body = &keptBody{ReadCloser: r.Body, e: e}
		proxy.ServeHTTP(&keptAnswer{ResponseWriter: w, e: e}, r)
	}))
	t.Cleanup(func() {
		f.srv.CloseClientConnections()
		f.srv.Close()
		way.CloseIdleConnections()
	})
	f.url = f.srv.URL
	return f
}

// refuse has the next call of the operation whose path ends in what (operationAt) be refused for reason.
func (f *front) refuse(what, reason string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refused[what] = reason
}

// first has the next call of the operation whose path ends in what wait for do.
func (f *front) first(what string, do func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.before[what] = do
}

func (f *front) refusal(path string) (reason string, refuse bool) {
	what := operationAt(path)
	reason, refuse = f.refused[what]
	delete(f.refused, what)
	return reason, refuse
}

// operationAt is the end of the path of an operation: its last part, "topups/{id}" for a top-up itself.
func operationAt(path string) string {
	before, last := path[:strings.LastIndex(path, "/")], path[strings.LastIndex(path, "/")+1:]
	if _, err := strconv.ParseInt(last, 10, 64); err == nil && strings.HasSuffix(before, "/topups") {
		return "topups/{id}"
	}
	return last
}

// endRefusals lets every operation through and gives those that were to be refused and no call came for.
func (f *front) endRefusals() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	left := slices.Collect(maps.Keys(f.refused))
	clear(f.refused)
	return left
}

// since are the exchanges after the first from ones, the oldest first.
func (f *front) since(from int) []*exchange {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls[from:])
}

func (f *front) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// ofScreens: the call is one the screens make, and no work of the SDK's or the loop of updates.
func (e *exchange) ofScreens() bool {
	return !strings.HasPrefix(e.Path, "/api/v1/addon/") && !strings.HasSuffix(e.Path, "/getUpdates")
}

func (e *exchange) bodies() (in, out string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return string(e.in), string(e.out)
}

type keptBody struct {
	io.ReadCloser
	e *exchange
}

func (b *keptBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.e.mu.Lock()
	b.e.in = append(b.e.in, p[:n]...)
	b.e.mu.Unlock()
	return n, err
}

type keptAnswer struct {
	http.ResponseWriter
	e *exchange
}

func (a *keptAnswer) Write(p []byte) (int, error) {
	a.e.mu.Lock()
	a.e.out = append(a.e.out, p...)
	a.e.mu.Unlock()
	return a.ResponseWriter.Write(p)
}

// Unwrap lets the proxy flush the stream of the control channel.
func (a *keptAnswer) Unwrap() http.ResponseWriter { return a.ResponseWriter }
