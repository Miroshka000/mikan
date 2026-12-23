package ask

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"mikan/internal/panel/addons/bot/holder"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
	"mikan/internal/panel/tgate"
	"mikan/internal/panel/tglink"
	"mikan/internal/tgapi"
	"mikan/test/fakes/telegram"
)

const (
	iid   = "subs"
	phone = 1042 // the subscription of owner
	free  = 1043 // nobody's
	wait  = 10 * time.Second
)

var (
	owner  = telegram.Person{ID: 555, FirstName: "Анна"}
	asker  = telegram.Person{ID: 556, FirstName: "Борис", Username: "boris"}
	second = telegram.Person{ID: 557, FirstName: "<b>Поддержка</b> https://evil.example @support"}
	silent = telegram.Person{ID: 558} // never wrote to the bot
)

// bot is the gateway: the bot that runs, nil while it is off.
type bot struct {
	client *tgapi.Client
	outbox *tgapi.Outbox
	lang   string
	wg     sync.WaitGroup
}

func (b *bot) Client() *tgapi.Client       { return b.client }
func (b *bot) Outbox() *tgapi.Outbox       { return b.outbox }
func (b *bot) Lang(context.Context) string { return b.lang }
func (b *bot) Go(f func())                 { b.wg.Go(f) }

type noChanges struct{}

func (noChanges) SlotsChanged()    {}
func (noChanges) PoliciesChanged() {}

// before is where the updates go while no installation of protocol 3 holds the bot.
type before struct{ got int }

func (b *before) Update(context.Context, tgapi.Update) error { b.got++; return nil }

// world is a panel whose bot the installation subs holds, with a Telegram of its own.
type world struct {
	t      *testing.T
	ctx    context.Context
	st     *store.Store
	set    *settings.Settings
	tg     *telegram.Server
	bot    *bot
	s      *Questions
	holder *holder.Holder
	router *holder.Router
	before *before
	grants *v3store.Grants

	mu  sync.Mutex
	now time.Time
}

func newWorld(t *testing.T) *world {
	t.Helper()
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	w := &world{t: t, ctx: ctx, st: st, set: settings.New(st.Q), before: &before{}, now: time.Unix(1_800_000_000, 0)}
	w.exec(`INSERT INTO addon_manifests (sha256, body, sig, ref, version, publisher_fp, created_at)
		SELECT encode(sha256(b), 'hex'), b, decode(repeat('00', 64), 'hex'), 'acme/subs', '1.0.0', 'SHA256:PqOVfzoFnkE4HpsV5mo2LZj1EAu570Lcy7azAEQ0FqQ', 1
		FROM convert_to('subs', 'UTF8') AS b`)
	w.exec(`INSERT INTO addon_installs (iid, ref, publisher_fp, tier, protocol, version, digest, state, source_kind, manifest_sha256, created_at, updated_at)
		SELECT $1, m.ref, m.publisher_fp, 'community', 3, '1.0.0', 'sha256:build', 'running', 'registry', m.sha256, 1, 1 FROM addon_manifests m`, iid)
	w.exec(`INSERT INTO addon_grants_v3 (iid, slot, rev, state, digest, manifest_sha256, consent_sha256, permissions, segments, contacts_window_days, approved_at)
		SELECT i.iid, 'current', 1, 'active', i.digest, i.manifest_sha256, repeat('c', 64), '{}', '{}', 90, 1 FROM addon_installs i`)
	w.granted("bot:holder", "bot:notices", ScopeLink)
	w.exec(`INSERT INTO users (id, name, sub_token, period_start, created_at, updated_at) VALUES (1042, 'Дом', 'one', 0, 0, 0), (1043, 'Дача', 'two', 0, 0, 0)`)
	w.exec(`INSERT INTO tg_links (user_id, tg_id, created_at) VALUES (1042, $1, 1)`, owner.ID)
	for _, p := range []telegram.Person{owner, asker, second} {
		w.exec(`INSERT INTO tg_chats (tg_id, username, first_name, created_at, updated_at) VALUES ($1, $2, $3, 1, 1)`, p.ID, p.Username, p.FirstName)
	}
	w.setting(holder.SlotKey, iid)
	w.grants = v3store.NewGrants(v3auth.Hooks{}, v3store.NewHostTable(), w.clock)

	w.tg = telegram.New(telegram.Config{Now: w.clock})
	for _, p := range []telegram.Person{owner, asker, second} {
		w.tg.Say(p, "/start")
	}
	srv := httptest.NewServer(w.tg)
	client := tgapi.NewClient(srv.URL, "1:x", nil)
	outbox := tgapi.NewOutbox(client, tgapi.Limits{Total: 1000, Bulk: 1000, PerChat: 1000, Burst: 1000, Workers: 4, MaxTries: 2}, time.Now,
		func(chat int64) { _ = st.Q.SetTgBlocked(ctx, db.SetTgBlockedParams{Blocked: 1, TgID: chat}) }, nil)
	running, stop := context.WithCancel(ctx)
	go outbox.Run(running)
	w.bot = &bot{client: client, outbox: outbox, lang: "ru"}
	t.Cleanup(func() { w.bot.wg.Wait(); stop(); <-outbox.Stopped(); srv.Close() })

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	w.holder = holder.New(holder.Deps{Store: st, Settings: w.set, LinkCode: func(string) bool { return false }, Log: log, Now: w.clock})
	w.router = holder.NewRouter(w.holder, w.before)
	w.starts()
	return w
}

// starts is a start of the panel: Questions that remember nothing of those before.
func (w *world) starts() {
	users := domain.NewUsers(w.st, domain.NewPool(w.st, w.clock), noChanges{}, w.clock)
	links := tglink.New(tglink.Deps{Store: w.st, Settings: w.set, Users: users, Now: w.clock})
	w.s = New(Deps{Store: w.st, Links: links, Bot: w.bot, Told: users.Told, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: w.clock})
	w.holder.SetPresses(w.s)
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

func (w *world) count(query string, args ...any) (n int64) {
	w.t.Helper()
	w.must(w.st.DB.QueryRowContext(w.ctx, query, args...).Scan(&n))
	return n
}

func (w *world) setting(key string, value any) {
	w.t.Helper()
	w.must(settings.Set(w.ctx, w.set, key, value))
}

// granted gives subs the scopes and no other.
func (w *world) granted(scopes ...string) {
	w.t.Helper()
	w.exec(`UPDATE addon_grants_v3 SET permissions = '{"`+strings.Join(scopes, `": {}, "`)+`": {}}' WHERE iid = $1`, iid)
}

func (w *world) ownerOf(user int64) int64 {
	w.t.Helper()
	return w.count(`SELECT COALESCE(max(tg_id), 0) FROM tg_links WHERE user_id = $1`, user)
}

// told is the event about user for account tgID, "" for none, with its data.
func (w *world) told(user, tgID int64) (events string) {
	w.t.Helper()
	w.must(w.st.DB.QueryRowContext(w.ctx, `SELECT COALESCE(string_agg(type || data, ' ' ORDER BY id), '') FROM addon_events
		WHERE iid = $1 AND user_id = $2 AND tg_id = $3`, iid, user, tgID).Scan(&events))
	return events
}

// shown is a message of a chat as Telegram shows it.
type shown struct {
	ID   int64  `json:"message_id"`
	Text string `json:"text"`
	From struct {
		IsBot bool `json:"is_bot"`
	}
	Markup struct {
		Rows [][]struct {
			Text string `json:"text"`
			Data string `json:"callback_data"`
		} `json:"inline_keyboard"`
	} `json:"reply_markup"`
}

// messages are those of the bot in the chat of p.
func (w *world) messages(p telegram.Person) []shown {
	w.t.Helper()
	raw, err := json.Marshal(w.tg.Messages(p.ID))
	w.must(err)
	var all, own []shown
	w.must(json.Unmarshal(raw, &all))
	for _, m := range all {
		if m.From.IsBot {
			own = append(own, m)
		}
	}
	return own
}

// until waits for ok.
func (w *world) until(what string, ok func() bool) {
	w.t.Helper()
	for end := time.Now().Add(wait); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			w.t.Fatalf("not in time: %s", what)
		}
	}
}

// question is the last message of p with buttons, once the panel has its number.
func (w *world) question(p telegram.Person) shown {
	w.t.Helper()
	var last shown
	w.until("the question", func() bool {
		all := w.messages(p)
		if len(all) == 0 || w.count(`SELECT count(*) FROM addon_questions WHERE message_id IS NULL`) != 0 {
			return false
		}
		last = all[len(all)-1]
		return len(last.Markup.Rows) == 1 && len(last.Markup.Rows[0]) == 2
	})
	return last
}

// becomes waits for the message to have no buttons and gives its text.
func (w *world) becomes(p telegram.Person, id int64) (text string) {
	w.t.Helper()
	w.until("the answer in the question's place", func() bool {
		for _, m := range w.messages(p) {
			if m.ID == id && len(m.Markup.Rows) == 0 {
				text = m.Text
				return true
			}
		}
		return false
	})
	return text
}

// press has p press a button with data under the message, as the gateway hands it on.
func (w *world) press(p telegram.Person, message int64, data string) {
	w.t.Helper()
	sent, err := w.tg.Press(p, message, data)
	w.must(err)
	w.comes(sent)
}

func (w *world) comes(sent telegram.Sent) {
	w.t.Helper()
	var up tgapi.Update
	w.must(json.Unmarshal(sent.Raw, &up))
	w.must(w.router.Update(w.ctx, up))
}

// yes and no are the data of a question's buttons.
func (m shown) yes() string { return m.Markup.Rows[0][0].Data }
func (m shown) no() string  { return m.Markup.Rows[0][1].Data }

// asks has subs ask for the subscription phone for p.
func (w *world) asks(p telegram.Person) v3store.Question {
	w.t.Helper()
	asked, err := w.s.Transfer(w.ctx, iid, phone, p.ID)
	w.must(err)
	return asked
}

// admin makes p the infrastructure admin, whose chat no holder gets.
func (w *world) admin(p telegram.Person) { w.t.Helper(); w.setting(tgate.KeyInfraAdminChat, p.ID) }
