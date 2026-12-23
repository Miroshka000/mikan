package holder

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/storetest"
	"mikan/internal/panel/tgate"
	"mikan/internal/tgapi"
)

const (
	digest   = "sha256:build"
	account  = 555
	adminTg  = 777
	subToken = "Ab3dEf6hIj9kLm2nOp5qRs8t"
)

var linkSecret = []byte("0123456789abcdef0123456789abcdef")

// buffer is a log a test reads while others write it.
type buffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *buffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *buffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// before is the buffer of protocol 2: what it got.
type before struct{ got []int64 }

func (b *before) Update(_ context.Context, up tgapi.Update) error {
	b.got = append(b.got, up.UpdateID)
	return nil
}

type world struct {
	t      *testing.T
	ctx    context.Context
	st     *store.Store
	set    *settings.Settings
	h      *Holder
	before *before
	router *Router
	log    *buffer

	mu  sync.Mutex
	now time.Time
}

// newWorld is a panel with the community addon subs that holds the bot, another one, other, that may,
// the official telegram, and the infrastructure admin's chat.
func newWorld(t *testing.T) *world {
	t.Helper()
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	w := &world{t: t, ctx: ctx, st: st, set: settings.New(st.Q), before: &before{}, log: &buffer{}, now: time.Unix(1_800_000_000, 0)}
	for iid, from := range map[string][3]string{"subs": {"acme/", "community", "registry"}, "other": {"acme/", "community", "registry"},
		"telegram": {"getmikan/", "official", "catalog"}} {
		ref := from[0] + iid
		w.exec(`INSERT INTO addon_manifests (sha256, body, sig, ref, version, publisher_fp, created_at)
			SELECT encode(sha256(b), 'hex'), b, decode(repeat('00', 64), 'hex'), $1, '1.0.0', 'SHA256:PqOVfzoFnkE4HpsV5mo2LZj1EAu570Lcy7azAEQ0FqQ', 1
			FROM convert_to($1, 'UTF8') AS b`, ref)
		w.exec(`INSERT INTO addon_installs (iid, ref, publisher_fp, tier, protocol, version, digest, state, source_kind, manifest_sha256, created_at, updated_at)
			SELECT $1, m.ref, m.publisher_fp, $3, 3, '1.0.0', $4, 'running', $5, m.sha256, 1, 1 FROM addon_manifests m WHERE m.ref = $2`,
			iid, ref, from[1], digest, from[2])
		w.exec(`INSERT INTO addon_grants_v3 (iid, slot, rev, state, digest, manifest_sha256, consent_sha256, permissions, segments, contacts_window_days, approved_at)
			SELECT i.iid, 'current', 1, 'active', i.digest, i.manifest_sha256, repeat('c', 64), '{"bot:holder": {}}', '{}', 90, 1 FROM addon_installs i WHERE i.iid = $1`, iid)
	}
	w.exec(`INSERT INTO users (id, name, sub_token, period_start, created_at, updated_at) VALUES (1042, 'a', $1, 0, 0, 0)`, subToken)
	w.setting(tgate.KeyInfraAdminChat, int64(adminTg))
	w.h = w.holderOver(st)
	w.router = NewRouter(w.h, w.before)
	w.holds("subs")
	return w
}

func (w *world) holderOver(st *store.Store) *Holder {
	return New(Deps{Store: st, Settings: settings.New(st.Q), Log: slog.New(slog.NewTextHandler(w.log, nil)), Now: w.clock,
		LinkCode: func(word string) bool { _, err := tgate.ParseLinkCode(linkSecret, word, w.clock()); return err == nil }})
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

func (w *world) exec(query string, args ...any) {
	w.t.Helper()
	if _, err := w.st.DB.ExecContext(w.ctx, query, args...); err != nil {
		w.t.Fatalf("%s: %v", query, err)
	}
}

func (w *world) count(query string, args ...any) (n int64) {
	w.t.Helper()
	if err := w.st.DB.QueryRowContext(w.ctx, query, args...).Scan(&n); err != nil {
		w.t.Fatalf("%s: %v", query, err)
	}
	return n
}

func (w *world) setting(key string, value any) {
	w.t.Helper()
	if err := settings.Set(w.ctx, w.set, key, value); err != nil {
		w.t.Fatal(err)
	}
}

// holds gives the bot to the addon of iid.
func (w *world) holds(iid string) { w.t.Helper(); w.setting(SlotKey, iid) }

func (w *world) suspended(iid string, on bool) {
	w.t.Helper()
	if on {
		w.exec(`UPDATE addon_grants_v3 SET state = 'suspended', suspend_reason = 'admin', suspended_at = 1 WHERE iid = $1`, iid)
		return
	}
	w.exec(`UPDATE addon_grants_v3 SET state = 'active', suspend_reason = '', suspended_at = NULL WHERE iid = $1`, iid)
}

func principal(iid string) v3auth.Principal { return v3auth.Principal{IID: iid, Digest: digest} }

// parsed is an update as the gateway reads it.
func (w *world) parsed(raw string) tgapi.Update {
	w.t.Helper()
	var up tgapi.Update
	if err := json.Unmarshal([]byte(raw), &up); err != nil {
		w.t.Fatalf("%s: %v", raw, err)
	}
	return up
}

// comes has an update come from Telegram.
func (w *world) comes(raw string) {
	w.t.Helper()
	if err := w.router.Update(w.ctx, w.parsed(raw)); err != nil {
		w.t.Fatalf("%s: %v", raw, err)
	}
}

// message is an update id with the message number id*10 of chat, and more members of it.
func message(id, chat int64, more string) string {
	return fmt.Sprintf(`{"update_id":%d,"message":{"message_id":%d,"from":{"id":%d},"chat":{"id":%d,"type":"private"}%s}}`, id, id*10, chat, chat, more)
}

func said(id int64, text string) string { return message(id, account, fmt.Sprintf(`,"text":%q`, text)) }

func press(id, messageID int64, data string) string {
	return fmt.Sprintf(`{"update_id":%d,"callback_query":{"id":"q","from":{"id":%d},"data":%q,"message":{"message_id":%d,"chat":{"id":%d,"type":"private"},"text":"menu"}}}`,
		id, account, data, messageID, account)
}

// given is an update as the holder reads it.
type given struct {
	ID      int64 `json:"update_id"`
	Message struct {
		Text string `json:"text"`
	} `json:"message"`
	Mikan struct {
		Account     string `json:"account"`
		Interaction string `json:"interaction"`
		Link        *Link  `json:"link"`
	} `json:"mikan"`
}

// polled is what getUpdates gives iid.
func (w *world) polled(iid string, q PollQuery) []given {
	w.t.Helper()
	raw, err := w.h.Poll(w.ctx, principal(iid), q)
	if err != nil {
		w.t.Fatal(err)
	}
	return w.read(raw)
}

func (w *world) read(raw []json.RawMessage) []given {
	w.t.Helper()
	out := make([]given, len(raw))
	for i, u := range raw {
		if err := json.Unmarshal(u, &out[i]); err != nil {
			w.t.Fatalf("%s: %v", u, err)
		}
	}
	return out
}

func idsOf(updates []given) []int64 {
	ids := make([]int64, len(updates))
	for i, u := range updates {
		ids[i] = u.ID
	}
	return ids
}
