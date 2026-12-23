package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mikan/internal/panel/auth"
	"mikan/internal/panel/botpanel"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
	"mikan/internal/panel/support"
	"mikan/internal/tgapi"
)

// newLinkBot is the Bot API the message of a new link meets: sendMessage is answered with
// the error code refused (0: sent), and what was sent is kept.
type newLinkBot struct {
	mu      sync.Mutex
	refused int
	sent    []map[string]any
}

func (b *newLinkBot) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	b.mu.Lock()
	code := b.refused
	if strings.HasSuffix(r.URL.Path, "/sendMessage") {
		b.sent = append(b.sent, body)
	}
	b.mu.Unlock()
	if code != 0 {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": code, "description": http.StatusText(code)})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_id": 1, "chat": map[string]any{"id": body["chat_id"]}}})
}

// outbox sends to b while t runs.
func (b *newLinkBot) outbox(t *testing.T) *tgapi.Outbox {
	t.Helper()
	srv := httptest.NewServer(b)
	t.Cleanup(srv.Close)
	out := tgapi.NewOutbox(tgapi.NewClient(srv.URL, "1:x", nil), tgapi.Limits{Total: 1000, Bulk: 1000, PerChat: 1000, Burst: 1000, Workers: 1, MaxTries: 1},
		time.Now, nil, nil)
	running, stop := context.WithCancel(context.Background())
	go out.Run(running)
	t.Cleanup(func() { stop(); <-out.Stopped() })
	return out
}

func (b *newLinkBot) refuse(code int) {
	b.mu.Lock()
	b.refused = code
	b.mu.Unlock()
}

func (b *newLinkBot) messages() []map[string]any {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]map[string]any(nil), b.sent...)
}

// reissueAPI is the admin API with one client and, unless the panel runs without one, the bot
// on a fake Bot API.
type reissueAPI struct {
	t    *testing.T
	st   *store.Store
	tg   *newLinkBot
	user db.User
	off  atomic.Bool // the bot is switched off: it has no outbox
	post func(body, contentType string) (int, map[string]any)
}

const reissueSubBase = "https://203.0.113.10:21355/s"

func newReissueAPI(t *testing.T, withBot bool) *reissueAPI {
	t.Helper()
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	now := time.Unix(1_800_000_000, 0)
	clock := func() time.Time { return now }
	if err := domain.Seed(ctx, st, now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Q.CreateAdmin(ctx, db.CreateAdminParams{Username: "admin", PasswordHash: "x", CreatedAt: now.Unix()}); err != nil {
		t.Fatal(err)
	}
	pool := domain.NewPool(st, clock)
	users := domain.NewUsers(st, pool, noChanges{}, clock)
	tariffs, _ := st.Q.ListTariffs(ctx)
	a := &reissueAPI{t: t, st: st, tg: &newLinkBot{}}
	if a.user, err = users.Create(ctx, domain.CreateInput{Name: "Анна", TariffID: tariffs[1].ID}); err != nil {
		t.Fatal(err)
	}
	sessions := auth.NewSessions(st.Q, clock, nil)
	token, sess, err := sessions.Create(ctx, 1, "127.0.0.1", "test")
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	set := settings.New(st.Q)
	subBase := func(context.Context) string { return reissueSubBase }
	var bot *botpanel.Panel
	if withBot {
		out := a.tg.outbox(t)
		bot = botpanel.New(botpanel.Deps{
			Backend: &botpanel.Local{Store: st, Settings: set, SubBase: subBase, MiniApp: func() bool { return true }, Now: clock},
			Outbox: func() *tgapi.Outbox {
				if a.off.Load() {
					return nil
				}
				return out
			},
			Log: log, Now: clock,
		})
	}
	handler, _, err := New(Deps{
		Version: "test", Store: st, Settings: set, Sessions: sessions, Now: clock, Log: log,
		IPLimit: auth.NewLimiter(10, time.Minute, time.Minute, time.Hour), UserLimit: auth.NewLimiter(10, time.Minute, time.Minute, time.Hour), TOTP: auth.NewTOTPGuard(),
		Users: users, Pool: pool, Changes: noChanges{}, SubBase: subBase, Telegram: bot,
	})
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/users/" + strconv.FormatInt(a.user.ID, 10) + "/reissue"
	a.post = func(body, contentType string) (int, map[string]any) {
		t.Helper()
		var rd io.Reader
		if body != "" {
			rd = strings.NewReader(body)
		}
		req := httptest.NewRequest(http.MethodPost, path, rd)
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		req.AddCookie(&http.Cookie{Name: auth.CookieName, Value: token})
		req.Header.Set("X-CSRF-Token", sess.CsrfToken)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		out := map[string]any{}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s: %d %s", body, rec.Code, rec.Body)
		}
		return rec.Code, out
	}
	return a
}

// token is the client's subscription token now.
func (a *reissueAPI) token() string {
	a.t.Helper()
	u, err := a.st.Q.GetUser(context.Background(), a.user.ID)
	if err != nil {
		a.t.Fatal(err)
	}
	return u.SubToken
}

// reissue asks for a new link with body and checks that it is there whatever came of the
// message: the answer is the user with the new link. It returns the answer's telegram_notified
// and telegram_error, "-" for one the answer does not have.
func (a *reissueAPI) reissue(body, contentType string) (notified, failed any) {
	a.t.Helper()
	old := a.token()
	code, out := a.post(body, contentType)
	now := a.token()
	if code != http.StatusOK || now == old || out["sub_url"] != reissueSubBase+"/"+now || out["name"] != "Анна" {
		a.t.Fatalf("%q: %d %v, the token %s → %s", body, code, out, old, now)
	}
	notified, failed = "-", "-"
	if v, ok := out["telegram_notified"]; ok {
		notified = v
	}
	if v, ok := out["telegram_error"]; ok {
		failed = v
	}
	return notified, failed
}

// journal is the details of the last user.reissue in the audit journal.
func (a *reissueAPI) journal() map[string]any {
	a.t.Helper()
	rows, err := a.st.Q.ListAudit(context.Background(), db.ListAuditParams{BeforeID: 1 << 62, Lim: 1})
	if err != nil || len(rows) != 1 || rows[0].Action != "user.reissue" {
		a.t.Fatalf("the journal: %+v %v", rows, err)
	}
	out := map[string]any{}
	if err := json.Unmarshal([]byte(rows[0].Details.String), &out); err != nil {
		a.t.Fatalf("details %q: %v", rows[0].Details.String, err)
	}
	return out
}

// The admin's new link goes to the client in Telegram only when asked: without a body, as
// before, nothing is sent and the answer is the user alone.
func TestReissueWithoutTelegram(t *testing.T) {
	a := newReissueAPI(t, true)
	if err := a.st.Q.LinkTg(context.Background(), db.LinkTgParams{UserID: a.user.ID, TgID: 555, CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ body, contentType string }{{"", ""}, {"", "application/json"}, {`{}`, "application/json"}, {`{"notify_telegram":false}`, "application/json"}} {
		if notified, failed := a.reissue(c.body, c.contentType); notified != "-" || failed != "-" {
			t.Fatalf("%q: telegram_notified %v, telegram_error %v", c.body, notified, failed)
		}
		if j := a.journal(); j["notify_telegram"] != false || j["telegram_notified"] != false {
			t.Fatalf("%q: the journal %v", c.body, j)
		}
	}
	if sent := a.tg.messages(); len(sent) != 0 {
		t.Fatalf("sent without being asked: %v", sent)
	}
}

// Asked to, the panel sends the client the new link once the link is reissued, and says
// whether it went; the link is new whatever comes of the message.
func TestReissueTellsTheClient(t *testing.T) {
	a := newReissueAPI(t, true)
	const ask = `{"notify_telegram":true}`
	if notified, failed := a.reissue(ask, "application/json"); notified != "-" || failed != "tg_not_linked" {
		t.Fatalf("no Telegram: %v %v", notified, failed)
	}
	if j := a.journal(); j["notify_telegram"] != true || j["telegram_notified"] != false {
		t.Fatalf("the journal: %v", j)
	}
	if err := a.st.Q.LinkTg(context.Background(), db.LinkTgParams{UserID: a.user.ID, TgID: 555, CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}

	old := a.token()
	if notified, failed := a.reissue(ask, "application/json"); notified != true || failed != "-" {
		t.Fatalf("sent: %v %v", notified, failed)
	}
	if j := a.journal(); j["notify_telegram"] != true || j["telegram_notified"] != true {
		t.Fatalf("the journal: %v", j)
	}
	sent := a.tg.messages()
	if len(sent) != 1 || sent[0]["chat_id"] != float64(555) {
		t.Fatalf("one message to the client's chat: %v", sent)
	}
	if text, _ := sent[0]["text"].(string); !strings.Contains(text, "<code>"+reissueSubBase+"/"+a.token()+"</code>") || strings.Contains(text, old) {
		t.Fatalf("the message has the new link only: %q", text)
	}

	// Telegram refuses: blocked for good, or anything else; the link is new all the same.
	for code, want := range map[int]string{403: "tg_blocked", 400: "tg_send_failed", 500: "tg_send_failed"} {
		a.tg.refuse(code)
		if notified, failed := a.reissue(ask, "application/json"); notified != "-" || failed != want {
			t.Fatalf("telegram %d: %v %v, want %s", code, notified, failed, want)
		}
		if j := a.journal(); j["telegram_notified"] != false {
			t.Fatalf("telegram %d: the journal %v", code, j)
		}
	}
	a.tg.refuse(0)

	// The bot switched off.
	a.off.Store(true)
	if notified, failed := a.reissue(ask, "application/json"); notified != "-" || failed != "bot_off" {
		t.Fatalf("the bot off: %v %v", notified, failed)
	}
}

// A panel without the bot still reissues; the message is the bot's to send, so it is off.
func TestReissueWithoutTheBot(t *testing.T) {
	a := newReissueAPI(t, false)
	if notified, failed := a.reissue(`{"notify_telegram":true}`, "application/json"); notified != "-" || failed != "bot_off" {
		t.Fatalf("no bot: %v %v", notified, failed)
	}
}

// An operator the admin did not let see the subscribers is not shown their Telegram accounts,
// and whether the new link went to one would tell it: it may reissue, not ask for the message,
// and a refused request reissues nothing. An operator who sees them asks as the admin does.
func TestReissueMessageNotForAnOperatorWithoutTheSubscribers(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	h, st, users := lifecycleEnv(t, &now)
	ctx := context.Background()
	tariffs, _ := st.Q.ListTariffs(ctx)
	u, err := users.Create(ctx, domain.CreateInput{Name: "Анна", TariffID: tariffs[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	blind := context.WithValue(ctx, keySupport, supportCtx{grant: db.SupportGrant{Level: support.LevelChange}})
	seeing := context.WithValue(ctx, keySupport, supportCtx{grant: db.SupportGrant{Level: support.LevelChange, ShowPeople: true}})
	in := func(body string) *reissueUserInput {
		r := &reissueUserInput{ID: u.ID}
		if err := json.Unmarshal([]byte(body), &r.Body); err != nil {
			t.Fatal(err)
		}
		return r
	}
	token := func() string {
		got, err := st.Q.GetUser(ctx, u.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got.SubToken
	}

	before := token()
	if _, err := h.reissueUser(blind, in(`{"notify_telegram":true}`)); err == nil {
		t.Fatal("an operator without the subscribers asked for the message")
	} else if status, _, code := refusalOf(err); status != http.StatusForbidden || code != "support_denied" {
		t.Fatalf("refused: %d %s", status, code)
	}
	if token() != before {
		t.Fatal("the refused request reissued the link")
	}
	if out, err := h.reissueUser(blind, in(`{"notify_telegram":false}`)); err != nil || out.Body.TelegramNotified || out.Body.TelegramError != "" {
		t.Fatalf("a reissue without the message: %+v %v", out, err)
	}
	if token() == before {
		t.Fatal("the operator's reissue without the message did not reissue")
	}
	// This panel has no bot: the operator who sees the subscribers gets the admin's answer.
	if out, err := h.reissueUser(seeing, in(`{"notify_telegram":true}`)); err != nil || out.Body.TelegramError != "bot_off" {
		t.Fatalf("an operator with the subscribers: %+v %v", out, err)
	}
}
