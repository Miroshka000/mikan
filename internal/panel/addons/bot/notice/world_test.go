package notice_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strconv"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/bot"

	"mikan/internal/panel/addons/bot/holder"
	"mikan/internal/panel/addons/bot/notice"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/billing"
	"mikan/internal/panel/events"
	"mikan/internal/panel/events/feed"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
	"mikan/internal/panel/tgate"
)

const (
	iid      = "subs"
	digest   = "sha256:build"
	buyer    = 555 // wrote to the bot and has the subscription phone
	phone    = 1042
	stranger = 777 // wrote to the bot too and has the subscription other
	other    = 1043
	gib      = 1 << 30
	day      = 24 * time.Hour
)

// world is a panel whose bot the installation subs holds, with the notices of the feed.
type world struct {
	t     *testing.T
	ctx   context.Context
	st    *store.Store
	set   *settings.Settings
	feed  *v3store.Feed
	now   time.Time
	looks int
}

func newWorld(t *testing.T) *world {
	t.Helper()
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	must(t, err)
	t.Cleanup(func() { st.Close() })
	w := &world{t: t, ctx: ctx, st: st, set: settings.New(st.Q), now: time.Unix(1_800_000_000, 0)}
	w.exec(`INSERT INTO addon_manifests (sha256, body, sig, ref, version, publisher_fp, created_at)
		SELECT encode(sha256(b), 'hex'), b, decode(repeat('00', 64), 'hex'), 'acme/subs', '1.0.0', 'SHA256:PqOVfzoFnkE4HpsV5mo2LZj1EAu570Lcy7azAEQ0FqQ', 1
		FROM convert_to('subs', 'UTF8') AS b`)
	w.exec(`INSERT INTO addon_installs (iid, ref, publisher_fp, tier, protocol, version, digest, state, source_kind, manifest_sha256, created_at, updated_at)
		SELECT $1, m.ref, m.publisher_fp, 'community', 3, '1.0.0', $2, 'running', 'registry', m.sha256, 1, 1 FROM addon_manifests m`, iid, digest)
	w.exec(`INSERT INTO addon_grants_v3 (iid, slot, rev, state, digest, manifest_sha256, consent_sha256, permissions, segments, contacts_window_days, approved_at)
		SELECT i.iid, 'current', 1, 'active', i.digest, i.manifest_sha256, repeat('c', 64), '{"bot:holder": {}, "bot:notices": {}}', '{}', 90, 1 FROM addon_installs i`)
	w.exec(`INSERT INTO tariffs (id, name, traffic_limit, duration_days, created_at) VALUES (3, 'Месяц', $1, 30, 1)`, 100*gib)
	w.exec(`INSERT INTO traffic_packages (name, bytes, lifetime, price_stars, on_sale, created_at) VALUES ('Пакет', $1, 'used', 70, 1, 1)`, gib)
	w.exec(`INSERT INTO users (id, name, sub_token, tariff_id, traffic_limit, device_limit, used_down, expires_at, period_start, created_at, updated_at) VALUES
		($1, 'Телефон', 'token one', 3, $3, 4, $4, $5, 7, 1, 1), ($2, 'Чужая', 'token two', 3, $3, 4, $4, $5, 7, 1, 1)`,
		phone, other, 100*gib, 95*gib, w.now.Add(3*day).Unix())
	w.exec(`INSERT INTO tg_links (user_id, tg_id, created_at) VALUES ($1, $2, 1), ($3, $4, 1)`, phone, buyer, other, stranger)
	w.exec(`INSERT INTO tg_chats (tg_id, created_at, updated_at) VALUES ($1, 1, 1), ($2, 1, 1)`, buyer, stranger)
	w.setting(holder.SlotKey, iid)
	w.feed = w.feedOver(st)
	must(t, v3store.StartEventCursor(ctx, st.Q, iid, w.now))
	return w
}

// feedOver is the feed with the notices as the panel wires them, over st.
func (w *world) feedOver(st *store.Store) *v3store.Feed {
	log, clock, set := slog.New(slog.DiscardHandler), func() time.Time { return w.now }, settings.New(st.Q)
	f := v3store.NewFeed(st)
	f.SetNotices(notice.New(notice.Deps{Settings: set, Log: log, Now: clock,
		Interactions: holder.New(holder.Deps{Store: st, Settings: set, Log: log, Now: clock, LinkCode: func(string) bool { return false }}),
		Available:    func(context.Context) billing.Available { return billing.Available{Stars: true} }}))
	return f
}

func (w *world) exec(query string, args ...any) {
	w.t.Helper()
	if _, err := w.st.DB.ExecContext(w.ctx, query, args...); err != nil {
		w.t.Fatalf("%s: %v", query, err)
	}
}

func (w *world) setting(key string, value any) {
	w.t.Helper()
	must(w.t, settings.Set(w.ctx, w.set, key, value))
}

func (w *world) emit(typ string, userID, tgID int64, data any) {
	w.t.Helper()
	w.emitTo("", typ, userID, tgID, data)
}

func (w *world) emitTo(to, typ string, userID, tgID int64, data any) {
	w.t.Helper()
	must(w.t, w.st.Tx(w.ctx, func(q *db.Queries) error {
		if to == "" {
			return feed.Emit(w.ctx, q, w.now, typ, userID, tgID, data, "")
		}
		return feed.EmitTo(w.ctx, q, to, w.now, typ, userID, tgID, data, "")
	}))
}

// take is the next batch of the installation, which reads no events of its own.
func (w *world) take(f *v3store.Feed) v3auth.EventBatch {
	w.t.Helper()
	w.looks++
	batch, err := f.Take(w.ctx, v3auth.EventLook{IID: iid, Notices: true, Digest: digest, Room: 100,
		LeaseSHA256: secure.SHA256Hex(strconv.Itoa(w.looks)), LeaseFor: time.Minute, Now: w.now})
	must(w.t, err)
	return batch
}

// told are the notices of the next batch, handled at once.
func (w *world) told() []bot.Notice {
	w.t.Helper()
	batch := w.take(w.feed)
	out := make([]bot.Notice, len(batch.Events))
	for i, e := range batch.Events {
		if !e.NoticeOnly {
			w.t.Errorf("event %d comes itself to a grant of no events", e.ID)
		}
		out[i] = w.read(e.Notice)
		_, err := w.feed.Ack(w.ctx, iid, e.ID, w.now)
		must(w.t, err)
	}
	return out
}

// read reads a body as the SDK does; a member the contract does not have fails the test.
func (w *world) read(raw json.RawMessage) bot.Notice {
	w.t.Helper()
	var n bot.Notice
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&n); err != nil {
		w.t.Fatalf("%s: %v", raw, err)
	}
	return n
}

// one is the only notice of the next batch.
func (w *world) one() bot.Notice {
	w.t.Helper()
	told := w.told()
	if len(told) != 1 {
		w.t.Fatalf("%d notices, want one: %+v", len(told), told)
	}
	return told[0]
}

func (w *world) none(what string) {
	w.t.Helper()
	if told := w.told(); len(told) != 0 {
		w.t.Errorf("%s: %+v", what, told)
	}
	var left int64
	must(w.t, w.st.DB.QueryRowContext(w.ctx, `SELECT (SELECT max(id) FROM addon_events) - acked_id FROM addon_event_cursors`).Scan(&left))
	if left != 0 {
		w.t.Errorf("%s: the cursor stays %d behind", what, left)
	}
}

// expiring is the reminder of the term phone has now.
func (w *world) expiring() events.Notice {
	return events.Notice{Days: 3, ExpiresAt: time.Unix(1_800_000_000, 0).Add(3 * day).Unix()}
}

func paidData() events.Payment {
	return events.Payment{PaymentID: 987654, Kind: "renew", Provider: "stars", Amount: 150, Currency: "XTR", TariffID: 3, TariffName: "Месяц", TermDays: 30}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
