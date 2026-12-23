package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/bottext"
	"mikan/internal/panel/addons/activity"
	"mikan/internal/panel/addons/bot/echo"
	"mikan/internal/panel/addons/bot/holder"
	"mikan/internal/panel/addons/bot/links"
	"mikan/internal/panel/addons/bot/values"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
	"mikan/internal/panel/tgate"
	"mikan/internal/tgapi"
	"mikan/test/fakes/telegram"
)

const (
	worldDigest = "sha256:build"
	account     = int64(500) // wrote to the bot, has the subscription 7
	adminChat   = int64(777) // wrote to the bot, and the panel keeps the chat for itself
	stranger    = int64(999) // never wrote
	group       = int64(-1001)
	subToken    = "Ab3dEf6hIj9kLm2nOp5qRs8t"
	subLink     = "https://vpn.example:2096/sub/" + subToken
	realToken   = "123456:REAL-token-of-the-bot-nobody-may-see"
	holderAddr  = "172.30.0.5:40000"
)

// botToken is the token of iid, unlike the others' by its first letter.
func botToken(iid string) string {
	return "7" + v3auth.BotTokenMarker + strings.Repeat(iid[:1], v3auth.TokenChars-1) + "A"
}

// logBuffer is a log a test reads while others write it.
type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// running is the gateway: the bot that runs, nil while it is off.
type running struct {
	client *tgapi.Client
	outbox *tgapi.Outbox
}

func (r *running) Client() *tgapi.Client { return r.client }
func (r *running) Outbox() *tgapi.Outbox { return r.outbox }

// granted are the topics of the chats granted to subs, and why a chat was lost.
type granted struct {
	mu     sync.Mutex
	topics map[int64][]int64
	lost   map[int64]Loss
}

func (g *granted) Topics(_ context.Context, iid string, chat int64) ([]int64, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if iid != "subs" {
		return nil, nil
	}
	return g.topics[chat], nil
}

func (g *granted) Lost(_ context.Context, chat int64, why Loss) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.topics, chat)
	g.lost[chat] = why
	return nil
}

// usage lets go what refuse does not stop, and notes what it is told.
type usage struct {
	mu     sync.Mutex
	refuse *Refusal
	level  Level
	taken  int
	back   int
	done   []string
}

func (u *usage) Count(v3auth.Principal, Target) (Pass, error) { return Pass{Level: u.level}, nil }

func (u *usage) Spend(_ context.Context, _ v3auth.Principal, t Target, _ Pass) (func(context.Context) error, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.refuse != nil {
		return nil, u.refuse
	}
	u.taken += t.Makes
	return func(context.Context) error {
		u.mu.Lock()
		defer u.mu.Unlock()
		u.back += t.Makes
		return nil
	}, nil
}

func (u *usage) Done(iid string, t Target, status int, code addonauth.Code) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.done = append(u.done, fmt.Sprintf("%s %s %d %s", iid, t.Method, status, code))
}

// callers are the tokens of the installations over the database, without the rate of the gate.
type callers struct{ tokens *v3auth.Tokens }

func (c callers) BotCaller(ctx context.Context, remote, token string, _ time.Time) (v3auth.Principal, time.Duration, error) {
	p, err := c.tokens.AuthenticateBot(ctx, token, netip.MustParseAddrPort(remote).Addr())
	return p, 0, err
}

// world is a panel whose bot the installation subs holds, with everything of the proxy real but the gate.
type world struct {
	t       *testing.T
	ctx     context.Context
	st      *store.Store
	set     *settings.Settings
	host    *v3store.HostTable
	tg      *telegram.Server
	running *running
	grants  *granted
	usage   *usage
	log     *logBuffer
	uploads string
	bot     *holder.Holder
	reads   *activity.Recorder
	h       *Handler

	mu  sync.Mutex
	now time.Time
}

// newWorld is the world: subs holds the bot, and other has a grant for it and does not.
func newWorld(t *testing.T) *world {
	t.Helper()
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	w := &world{t: t, ctx: ctx, st: st, set: settings.New(st.Q), host: v3store.NewHostTable(), running: &running{}, log: &logBuffer{}, uploads: t.TempDir(),
		grants: &granted{topics: map[int64][]int64{}, lost: map[int64]Loss{}}, usage: &usage{level: LevelReply}, now: time.Unix(1_800_000_000, 0)}
	for i, iid := range []string{"subs", "other"} {
		w.exec(`INSERT INTO addon_manifests (sha256, body, sig, ref, version, publisher_fp, created_at)
			SELECT encode(sha256(b), 'hex'), b, decode(repeat('00', 64), 'hex'), $1, '1.0.0', 'SHA256:PqOVfzoFnkE4HpsV5mo2LZj1EAu570Lcy7azAEQ0FqQ', 1
			FROM convert_to($1, 'UTF8') AS b`, "acme/"+iid)
		w.exec(`INSERT INTO addon_installs (iid, ref, publisher_fp, tier, protocol, version, digest, state, source_kind, manifest_sha256, created_at, updated_at)
			SELECT $1, m.ref, m.publisher_fp, 'community', 3, '1.0.0', $3, 'running', 'registry', m.sha256, 1, 1 FROM addon_manifests m WHERE m.ref = $2`,
			iid, "acme/"+iid, worldDigest)
		w.exec(`INSERT INTO addon_grants_v3 (iid, slot, rev, state, digest, manifest_sha256, consent_sha256, permissions, segments, contacts_window_days, approved_at)
			SELECT i.iid, 'current', 1, 'active', i.digest, i.manifest_sha256, repeat('c', 64), '{"bot:holder": {}, "bot:chats": {}}', '{}', 90, 1 FROM addon_installs i WHERE i.iid = $1`, iid)
		w.host.Run(iid, v3store.HostRuntime{Epoch: 1, RunningDigest: worldDigest, Addr: netip.AddrFrom4([4]byte{172, 30, 0, byte(5 + i)})}, "",
			secure.SHA256Hex(botToken(iid)))
	}
	w.exec(`INSERT INTO users (id, name, sub_token, period_start, created_at, updated_at) VALUES (7, 'a', $1, 0, 0, 0)`, subToken)
	w.exec(`INSERT INTO tg_chats (tg_id, created_at, updated_at) VALUES ($1, 1, 1), ($2, 1, 1)`, account, adminChat)
	w.must(st.Q.LinkTg(ctx, db.LinkTgParams{UserID: 7, TgID: account, CreatedAt: 1}))
	for key, value := range map[string]any{holder.SlotKey: "subs", tgate.KeyInfraAdminChat: adminChat, settings.KeyDomain: "vpn.example",
		settings.KeyPanelPort: 2096, settings.KeySubPath: "sub", tgate.KeyBot: tgapi.User{ID: 1, Username: "service_bot"}} {
		w.must(settings.Set(ctx, w.set, key, value))
	}
	w.tg = telegram.New(telegram.Config{Token: realToken, Now: w.clock})
	w.runs(w.tg, tgapi.Limits{Total: 1000, Bulk: 1000, PerChat: 1000, Burst: 1000, Workers: 4, MaxTries: 5})
	w.h = w.over(st)
	return w
}

// runs has the bot run at api, and gives how to stop it.
func (w *world) runs(api http.Handler, limits tgapi.Limits) (stop func()) {
	w.t.Helper()
	srv := httptest.NewServer(api)
	ctx, cancel := context.WithCancel(w.ctx)
	client := tgapi.NewClient(srv.URL, realToken, nil)
	log := slog.New(slog.NewTextHandler(w.log, nil))
	outbox := tgapi.NewOutbox(client, limits, time.Now, nil, func(err error) { log.Warn("outbox", "err", err) })
	go outbox.Run(ctx)
	w.running.client, w.running.outbox = client, outbox
	w.t.Cleanup(func() { cancel(); <-outbox.Stopped(); srv.Close() })
	return cancel
}

// over is the proxy on st, which a test may trace.
func (w *world) over(st *store.Store) *Handler {
	w.t.Helper()
	log, set := slog.New(slog.NewTextHandler(w.log, nil)), settings.Cached(st.Q, time.Minute)
	noCode := func(string) bool { return false }
	w.reads = activity.NewRecorder(st.Q, log, w.clock)
	w.bot = holder.New(holder.Deps{Store: st, Settings: settings.New(st.Q), Reads: w.reads, LinkCode: noCode, Log: log, Now: w.clock})
	uploads, err := NewParser(w.uploads)
	if err != nil {
		w.t.Fatal(err)
	}
	policies := links.New(links.Deps{Q: st.Q, Settings: set, Bot: func(context.Context) bottext.Config { return bottext.Default("en") }, Now: w.clock})
	tokens := v3auth.NewTokens(v3store.NewInstalls(st.Q, w.host), nil, v3store.NewTokens(st), v3store.NewInteractions(st.Q), v3auth.NewLimiter(), w.clock)
	return New(Deps{Callers: callers{tokens}, Holder: w.bot, Telegram: w.running, Contacts: st.Q, Parser: uploads, Grants: w.grants, Usage: w.usage, Log: log, Now: w.clock,
		Links: func(ctx context.Context, p v3auth.Principal, chat links.Chat) (Policy, error) {
			return policies.For(ctx, p, chat)
		},
		Values: &values.Resolver{Subscriptions: st.Q, SubBase: func(context.Context) string { return strings.TrimSuffix(subLink, "/"+subToken) },
			MiniApp: func(context.Context) string { return "" }},
		Media: echo.NewMedia(st.Q, w.clock), Redactor: echo.New(echo.Deps{Secrets: st.Q, Ledger: w.bot.Ledger(), LinkCode: noCode})})
}

func (w *world) clock() time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.now
}

func (w *world) pass(d time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.now = w.now.Add(d)
}

func (w *world) must(err error) {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) exec(query string, args ...any) {
	w.t.Helper()
	_, err := w.st.DB.ExecContext(w.ctx, query, args...)
	w.must(err)
}

// suspends ends the grant of subs as the admin does: in the database, and then what is under way.
func (w *world) suspends() {
	w.t.Helper()
	w.exec(`UPDATE addon_grants_v3 SET state = 'suspended', suspend_reason = 'admin', suspended_at = 1 WHERE iid = 'subs'`)
	w.bot.Revoke("subs")
}

// got is an answer as a framework reads it.
type got struct {
	status      int
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	Code        int             `json:"error_code"`
	Description string          `json:"description"`
	Parameters  struct {
		RetryAfter int `json:"retry_after"`
	} `json:"parameters"`
}

// message is the number of the message in the answer.
func (g got) message(t *testing.T) int64 {
	t.Helper()
	var m struct {
		ID int64 `json:"message_id"`
	}
	if err := json.Unmarshal(g.Result, &m); err != nil || m.ID == 0 {
		t.Fatalf("no message in %+v", g)
	}
	return m.ID
}

func (w *world) request(ctx context.Context, method, body string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "http://panel/bot"+botToken("subs")+"/"+method, strings.NewReader(body)).WithContext(ctx)
	r.Header.Set("Content-Type", "application/json")
	r.RemoteAddr = holderAddr
	return r
}

func (w *world) serve(r *http.Request) got { return w.serveBy(w.h, r) }

func (w *world) serveBy(h *Handler, r *http.Request) got {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	g := got{status: rec.Code}
	if err := json.Unmarshal(rec.Body.Bytes(), &g); err != nil || !g.OK && g.Code != g.status {
		w.t.Errorf("%s: the answer is not of the Bot API: %d %s", r.URL.Path[strings.LastIndexByte(r.URL.Path, '/'):], rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), realToken) || strings.Contains(rec.Body.String(), subToken) {
		w.t.Errorf("a secret in the answer %s", rec.Body)
	}
	return g
}

// calls the method of the Bot API as subs, with parameters in JSON.
func (w *world) calls(method, body string, args ...any) got {
	w.t.Helper()
	return w.serve(w.request(w.ctx, method, fmt.Sprintf(body, args...)))
}

// done is calls that Telegram is to do.
func (w *world) done(method, body string, args ...any) got {
	w.t.Helper()
	g := w.calls(method, body, args...)
	if !g.OK || g.status != http.StatusOK {
		w.t.Fatalf("%s: %+v", method, g)
	}
	return g
}

// denied checks that a call is refused with code and that Telegram does not hear of it.
func (w *world) denied(name string, code addonauth.Code, method, body string, args ...any) {
	w.t.Helper()
	before := w.tg.Count()
	g := w.calls(method, body, args...)
	if g.status != http.StatusForbidden || !strings.HasPrefix(g.Description, string(code)+": ") {
		w.t.Errorf("%s: %+v, want 403 %s", name, g, code)
	}
	if n := w.tg.Count() - before; n != 0 {
		w.t.Errorf("%s: Telegram got %d calls", name, n)
	}
}

// incoming is a message of the account's the holder got.
func (w *world) incoming(text string) int64 {
	w.t.Helper()
	sent := w.tg.Say(telegram.Person{ID: account, FirstName: "A"}, text)
	w.must(w.bot.Ledger().Record(w.ctx, "subs", account, []int64{sent.Message}, "incoming"))
	return sent.Message
}

// filesLeft are the files of calls on the disk.
func (w *world) filesLeft() int {
	w.t.Helper()
	left, err := os.ReadDir(w.uploads)
	w.must(err)
	return len(left)
}
