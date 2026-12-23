package chats

import (
	"context"
	"errors"
	"log/slog"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"mikan/internal/bottext"
	"mikan/internal/panel/addons/bot/proxy"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/billing"
	"mikan/internal/panel/infraalerts"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/storetest"
	"mikan/internal/panel/tgate"
	"mikan/internal/tgapi"
	"mikan/test/fakes/telegram"
)

const (
	iid       = "subs"
	botID     = int64(1)
	owner     = int64(500) // the account of the admin 1, by which he signs in
	alertsTo  = int64(777) // the chat of the panel's alerts
	stranger  = int64(999)
	staff     = int64(-1001000000001) // a private forum
	news      = int64(-1001000000002) // a public channel
	authors   = int64(-1001000000003) // the author's of the addon: the bot is in it
	alertsAre = int64(-1001000000004) // a public group with topics, by another name of its own in the settings
	statusIs  = int64(-1001000000005)
	required  = int64(-1001000000006)
	muted     = int64(-1001000000007)
	readOnly  = int64(-1001000000008)
	gone      = int64(-1001000000009)
	small     = int64(-55)
)

type world struct {
	t       *testing.T
	ctx     context.Context
	st      *store.Store
	set     *settings.Settings
	tg      *telegram.Server
	chats   *Service
	off     bool
	changed int
	now     time.Time
}

func as(status string, rights ...string) map[string]any {
	m := map[string]any{"status": status}
	for _, r := range rights {
		m[r] = true
	}
	return m
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, ctx: context.Background(), now: time.Unix(1_800_000_000, 0)}
	var err error
	if w.st, err = storetest.Open(w.ctx, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.st.Close() })
	w.set = settings.New(w.st.Q)
	w.exec(`INSERT INTO admins (id, username, password_hash, created_at) VALUES (1, 'admin', 'x', 1), (2, 'other', 'x', 1)`)
	w.exec(`INSERT INTO admin_identities (admin_id, provider, subject, name, created_at) VALUES (1, 'telegram', $1::BIGINT::TEXT, 'a', 1), (2, 'github', $1::BIGINT::TEXT, 'a', 1)`, owner)
	for _, id := range []string{iid, "rival"} {
		w.exec(`INSERT INTO addon_manifests (sha256, body, sig, ref, version, publisher_fp, created_at)
			SELECT encode(sha256(b), 'hex'), b, decode(repeat('00', 64), 'hex'), $1, '1.0.0', 'SHA256:PqOVfzoFnkE4HpsV5mo2LZj1EAu570Lcy7azAEQ0FqQ', 1
			FROM convert_to($1, 'UTF8') AS b`, "acme/"+id)
		w.exec(`INSERT INTO addon_installs (iid, ref, publisher_fp, tier, protocol, version, digest, state, source_kind, manifest_sha256, created_at, updated_at)
			SELECT $1, m.ref, m.publisher_fp, 'community', 3, '1.0.0', 'sha256:1', 'running', 'registry', m.sha256, 1, 1 FROM addon_manifests m WHERE m.ref = $2`, id, "acme/"+id)
		w.exec(`INSERT INTO addon_grants_v3 (iid, slot, rev, state, digest, manifest_sha256, consent_sha256, permissions, segments, contacts_window_days, approved_at)
			SELECT iid, 'current', 1, 'active', digest, manifest_sha256, repeat('c', 64), '{"bot:chats": {}}', '{}', 90, 1 FROM addon_installs WHERE iid = $1`, id)
	}
	bot := bottext.Default("en")
	bot.Channel = tgapi.Channel{Required: true, Chat: "@acme_required"}
	w.save(tgate.KeyConfig, bot)
	w.save(infraalerts.KeyConfig, infraalerts.AlertsConfig{GroupChat: "@Alerts_Too", PublicChannel: "-1001000000005"})

	both := func(b map[string]any) map[int64]map[string]any {
		return map[int64]map[string]any{botID: b, owner: as("creator")}
	}
	w.tg = telegram.New(telegram.Config{Token: "1:t"})
	w.tg.AddGroups(
		telegram.Group{Chat: telegram.Chat{ID: staff, Kind: "supergroup", Title: "Staff"}, Forum: true, Members: both(as("member"))},
		telegram.Group{Chat: telegram.Chat{ID: news, Kind: "channel", Title: "News", Username: "acme_news"}, Members: both(as("administrator", "can_post_messages"))},
		telegram.Group{Chat: telegram.Chat{ID: authors, Kind: "supergroup", Title: "Author"},
			Members: map[int64]map[string]any{botID: as("administrator"), owner: as("member"), stranger: as("creator")}},
		telegram.Group{Chat: telegram.Chat{ID: alertsAre, Kind: "supergroup", Title: "Alerts", Username: "alerts"}, Names: []string{"alerts_too"}, Forum: true, Members: both(as("administrator"))},
		telegram.Group{Chat: telegram.Chat{ID: statusIs, Kind: "channel", Title: "Status"}, Members: both(as("administrator", "can_post_messages"))},
		telegram.Group{Chat: telegram.Chat{ID: required, Kind: "channel", Title: "Required", Username: "acme_required"}, Members: both(as("administrator", "can_post_messages"))},
		telegram.Group{Chat: telegram.Chat{ID: muted, Kind: "supergroup", Title: "Muted"}, Muted: true, Members: both(as("member"))},
		telegram.Group{Chat: telegram.Chat{ID: readOnly, Kind: "channel", Title: "No posting"}, Members: both(as("administrator"))},
		telegram.Group{Chat: telegram.Chat{ID: gone, Kind: "supergroup", Title: "Kicked"}, Members: both(as("kicked"))},
		telegram.Group{Chat: telegram.Chat{ID: small, Kind: "group", Title: "Small"}, Members: map[int64]map[string]any{botID: as("restricted", "is_member", "can_send_messages"), alertsTo: as("administrator")}},
	)
	srv := httptest.NewServer(w.tg)
	t.Cleanup(srv.Close)
	client := tgapi.NewClient(srv.URL, "1:t", nil)
	now := func() time.Time { return w.now }
	w.chats = New(Deps{Store: w.st, Settings: w.set, Grants: v3store.NewGrants(v3auth.Hooks{}, v3store.NewHostTable(), now), Changed: func() { w.changed++ },
		Log: slog.New(slog.DiscardHandler), Now: now,
		Telegram: func() (*tgapi.Client, int64, error) {
			if w.off {
				return nil, 0, tgate.ErrOff
			}
			return client, botID, nil
		}})
	return w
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

func (w *world) save(key string, v any) {
	w.t.Helper()
	w.must(settings.Set(w.ctx, w.set, key, v))
}

func (w *world) count(query string, args ...any) (n int64) {
	w.t.Helper()
	w.must(w.st.DB.QueryRowContext(w.ctx, query, args...).Scan(&n))
	return n
}

func (w *world) rev() int64 {
	return w.count(`SELECT rev FROM addon_grants_v3 WHERE iid = $1`, iid)
}

// granted checks ref and grants it to iid.
func (w *world) granted(ref string, thread int64) {
	w.t.Helper()
	chat, err := w.chats.Check(w.ctx, ref, thread, 1)
	w.must(err)
	w.must(w.chats.Grant(w.ctx, iid, w.rev(), chat, 1))
}

func (w *world) topics(chat int64) []int64 {
	w.t.Helper()
	topics, err := w.chats.Topics(w.ctx, iid, chat)
	w.must(err)
	return topics
}

// A chat the bot may post to and the admin runs is granted; any other is refused with the reason, that
// of an addon's author and those the panel uses among them, however the setting names them (§8.9).
func TestCheck(t *testing.T) {
	w := newWorld(t)
	for ref, want := range map[string]v3store.ChatGrant{
		"-1001000000001":              {ID: staff, Type: "supergroup", Title: "Staff"},
		"https://t.me/ACME_news/5":    {ID: news, Type: "channel", Title: "News", Username: "acme_news"},
		"https://t.me/c/1000000001/7": {ID: staff, Type: "supergroup", Title: "Staff"},
	} {
		got, err := w.chats.Check(w.ctx, ref, 0, 1)
		if err != nil || got.Members == nil || *got.Members != 2 {
			t.Fatalf("%s: %+v %v", ref, got, err)
		}
		got.Members = nil
		if got != want {
			t.Errorf("%s: %+v, want %+v", ref, got, want)
		}
	}
	w.save(tgate.KeyInfraAdminChat, alertsTo)
	for name, tc := range map[string]struct {
		ref  string
		want Reason
	}{
		"the author's chat":             {"-1001000000003", NotAdmin},
		"the bot was put out":           {"-1001000000009", BotNotMember},
		"a chat Telegram does not know": {"@nobody_here", BotNotMember},
		"nobody may write":              {"-1001000000007", BotCannotPost},
		"a channel the bot only reads":  {"-1001000000008", BotCannotPost},
		"the admin's own chat":          {"777", ClosedChat},
		"the group of the alerts":       {"-1001000000004", ClosedChat},
		"the channel of the status":     {"-1001000000005", ClosedChat},
		"the required channel":          {"@ACME_Required", ClosedChat},
		"somebody's private chat":       {"999", PrivateChat},
	} {
		var refused *NotOwnedError
		if _, err := w.chats.Check(w.ctx, tc.ref, 0, 1); !errors.As(err, &refused) || refused.Reason != tc.want {
			t.Errorf("%s: %v, want %s", name, err, tc.want)
		}
	}
	if _, err := w.chats.Check(w.ctx, "-55", 0, 2); err != nil {
		t.Errorf("a group of the account the alerts go to: %v", err)
	}
	if _, err := w.chats.Check(w.ctx, "-1001000000002", 5, 1); !errors.Is(err, ErrNoTopics) {
		t.Errorf("a topic of a channel: %v", err)
	}
	w.save(tgate.KeyInfraAdminChat, 0)
	var refused *NotOwnedError
	if _, err := w.chats.Check(w.ctx, "-55", 0, 2); !errors.As(err, &refused) || refused.Reason != NoAdminAccount {
		t.Errorf("an admin without Telegram: %v", err)
	}
	w.tg.Refuse("getChat", telegram.TooMany(1), 10)
	if _, err := w.chats.Check(w.ctx, "-1001000000001", 0, 1); err == nil || errors.As(err, &refused) {
		t.Errorf("Telegram does not answer now: %v", err)
	}
	w.off = true
	if _, err := w.chats.Check(w.ctx, "-1001000000001", 0, 1); !errors.Is(err, tgate.ErrOff) {
		t.Errorf("the bot is off: %v", err)
	}
}

// Where the alerts go to one topic of a group, the topic and the group as a whole are closed, and
// another topic is not.
func TestTopicOfTheAlertsIsClosed(t *testing.T) {
	w := newWorld(t)
	w.save(infraalerts.KeyConfig, infraalerts.AlertsConfig{GroupChat: "@alerts", GroupThread: 5})
	for thread, closed := range map[int64]bool{0: true, 5: true, 6: false} {
		var refused *NotOwnedError
		if _, err := w.chats.Check(w.ctx, "-1001000000004", thread, 1); errors.As(err, &refused) != closed || !closed && err != nil {
			t.Errorf("topic %d: %v", thread, err)
		}
	}
}

// A grant holds from the next call and for its installation alone, and so does its end, each with a new
// rev for the addon to hear of (§12.3) and a line of the journal.
func TestGrantAndRevoke(t *testing.T) {
	w := newWorld(t)
	w.granted("-1001000000001", 12)
	w.granted("-1001000000001", 13)
	w.granted("@acme_news", 0)
	if got := w.topics(staff); !slices.Equal(got, []int64{12, 13}) {
		t.Errorf("topics %v", got)
	}
	if got, err := w.chats.Topics(w.ctx, "rival", staff); err != nil || len(got) != 0 {
		t.Errorf("another installation: %v %v", got, err)
	}
	if names, err := w.chats.PublicNames(w.ctx, iid); err != nil || !slices.Equal(names, []string{"acme_news"}) {
		t.Errorf("names %v %v", names, err)
	}
	if w.rev() != 4 || w.changed != 3 {
		t.Errorf("rev %d, told %d times", w.rev(), w.changed)
	}
	if err := w.chats.Grant(w.ctx, iid, 3, v3store.ChatGrant{ID: small, Type: "group", Title: "x"}, 1); !errors.Is(err, v3auth.ErrStale) {
		t.Errorf("beside a grant that changed: %v", err)
	}
	w.must(w.chats.Revoke(w.ctx, iid, staff, 12, 1))
	if got := w.topics(staff); !slices.Equal(got, []int64{13}) || w.rev() != 5 || w.changed != 4 {
		t.Errorf("after it: topics %v, rev %d, told %d times", got, w.rev(), w.changed)
	}
	if err := w.chats.Revoke(w.ctx, iid, staff, 12, 1); !errors.Is(err, v3auth.ErrNotFound) {
		t.Errorf("again: %v", err)
	}
	if n := w.count(`SELECT count(*) FROM audit_log WHERE admin_id = 1 AND target_id = $1 AND details::jsonb->>'title' = 'Staff'
		AND (action = 'addon.chat_granted' OR action = 'addon.chat_revoked' AND details::jsonb->>'thread_id' = '12')`, iid); n != 3 {
		t.Errorf("%d lines of the journal", n)
	}
	// The host, which runs a build once a rev, is asked for nothing new.
	if n := w.count(`SELECT asked_rev FROM addon_grants_v3 WHERE iid = $1 AND slot = 'current'`, iid); n != 1 {
		t.Errorf("the host is asked for the build of the rev %d", n)
	}
}

// No chat is granted while an approved update waits: the admin has not seen what that one reads.
func TestNoGrantBesideAnUpdate(t *testing.T) {
	w := newWorld(t)
	w.exec(`INSERT INTO addon_grants_v3 (iid, slot, rev, state, digest, manifest_sha256, consent_sha256, permissions, segments, contacts_window_days, approved_at)
		SELECT iid, 'next', 2, 'active', 'sha256:2', manifest_sha256, repeat('c', 64), '{}', '{}', 90, 1 FROM addon_installs WHERE iid = $1`, iid)
	if err := w.chats.Grant(w.ctx, iid, 1, v3store.ChatGrant{ID: staff, Type: "supergroup", Title: "Staff"}, 1); !errors.Is(err, v3auth.ErrUpdateWaits) {
		t.Errorf("granted: %v", err)
	}
}

// A chat the bot is out of is closed with all its topics for every installation, and the admin sees why
// until he grants it anew or takes it off the list.
func TestLost(t *testing.T) {
	w := newWorld(t)
	w.granted("-1001000000001", 12)
	w.granted("-1001000000001", 13)
	chat, err := w.chats.Check(w.ctx, "-1001000000001", 0, 1)
	w.must(err)
	w.must(w.chats.Grant(w.ctx, "rival", 1, chat, 1))
	w.must(w.chats.Lost(w.ctx, staff, proxy.LossMigrated))
	if got := w.topics(staff); len(got) != 0 {
		t.Errorf("topics %v", got)
	}
	list, err := w.chats.List(w.ctx, iid)
	if err != nil || len(list) != 2 || list[0].Reason != "migrated" || list[0].Open() {
		t.Errorf("the admin sees %+v %v", list, err)
	}
	rev, told := w.rev(), w.changed
	w.must(w.chats.Lost(w.ctx, staff, proxy.LossNotMember))
	w.must(w.chats.Revoke(w.ctx, iid, staff, 12, 1))
	if w.rev() != rev || w.changed != told+1 {
		t.Errorf("what was closed changed the grant: rev %d, want %d", w.rev(), rev)
	}
	if n := w.count(`SELECT count(*) FROM audit_log WHERE action = 'addon.chat_revoked' AND admin_id IS NULL AND details::jsonb->>'reason' = 'migrated'`); n != 3 {
		t.Errorf("%d lines of the journal", n)
	}
	w.granted("-1001000000001", 13)
	if got := w.topics(staff); !slices.Equal(got, []int64{13}) {
		t.Errorf("granted anew: %v", got)
	}
}

// A chat the panel takes for itself after the grant is closed to the addon, and the admin sees it.
func TestChatThePanelTookSince(t *testing.T) {
	w := newWorld(t)
	w.granted("@acme_news", 0)
	w.save(tgate.KeyConfig, bottext.Config{Channel: tgapi.Channel{Chat: "@Acme_News"}})
	if got := w.topics(news); len(got) != 1 {
		t.Errorf("a channel nobody must join: %v", got)
	}
	w.save(billing.KeyConfig, billing.Config{FreeCondition: billing.FreeChannel})
	list, err := w.chats.List(w.ctx, iid)
	if err != nil || len(list) != 1 || list[0].Reason != string(ClosedChat) || len(w.topics(news)) != 0 {
		t.Errorf("%+v %v", list, err)
	}
}

// The panel takes a chat by a name the grant does not have: another of its public names, or one it got
// after the grant. It is closed from the next call all the same, and stays so while Telegram is silent.
func TestChatTakenByAnotherName(t *testing.T) {
	w := newWorld(t)
	w.save(infraalerts.KeyConfig, infraalerts.AlertsConfig{})
	w.granted("@alerts", 0)
	w.granted("-1001000000001", 0)
	if len(w.topics(alertsAre)) != 1 || len(w.topics(staff)) != 1 {
		t.Fatal("not granted")
	}
	w.save(infraalerts.KeyConfig, infraalerts.AlertsConfig{GroupChat: "@Alerts_Too"})
	if got := w.topics(alertsAre); len(got) != 0 {
		t.Errorf("taken by its second name: %v", got)
	}
	w.tg.AddGroups(telegram.Group{Chat: telegram.Chat{ID: staff, Kind: "supergroup", Title: "Staff", Username: "acme_staff"}})
	w.save(tgate.KeyConfig, bottext.Config{Channel: tgapi.Channel{Required: true, Chat: "@acme_staff"}})
	w.save(infraalerts.KeyConfig, infraalerts.AlertsConfig{})
	if got := w.topics(staff); len(got) != 0 {
		t.Errorf("taken by a name given since: %v", got)
	}
	list, err := w.chats.List(w.ctx, iid)
	if err != nil || len(list) != 2 || list[0].Reason == list[1].Reason {
		t.Errorf("the admin sees %+v %v", list, err)
	}
	w.now = w.now.Add(time.Hour)
	w.tg.Refuse("getChat", telegram.TooMany(1), 10)
	if got := w.topics(staff); len(got) != 0 {
		t.Errorf("while Telegram tells nothing: %v", got)
	}
}

// While Telegram has never told whose a name of the settings is, no granted chat is taken for open.
func TestUnknownOwnChatOpensNone(t *testing.T) {
	w := newWorld(t)
	w.granted("-1001000000001", 0)
	w.save(infraalerts.KeyConfig, infraalerts.AlertsConfig{GroupChat: "@just_set"})
	w.tg.Refuse("getChat", telegram.TooMany(1), 10)
	if topics, err := w.chats.Topics(w.ctx, iid, staff); err == nil {
		t.Errorf("open: %v", topics)
	}
	if list, err := w.chats.List(w.ctx, iid); err != nil || len(list) != 1 || list[0].Reason != "" {
		t.Errorf("the admin sees %+v %v", list, err)
	}
}

// A granted chat is known by the name and the title it has now. One that became public is a change of
// the grant (К7), with a rev for the addon to hear of and a line of the journal; another name is not.
func TestGrantedChatIsRenamed(t *testing.T) {
	w := newWorld(t)
	w.granted("-1001000000001", 12)
	w.granted("-1001000000001", 13)
	rev, told := w.rev(), w.changed
	names := func(want ...string) {
		t.Helper()
		w.must(w.chats.refresh(w.ctx))
		if got, err := w.chats.PublicNames(w.ctx, iid); err != nil || !slices.Equal(slices.Compact(got), want) {
			t.Errorf("names %q %v, want %q", got, err, want)
		}
	}
	renamed := func(title, name string) {
		w.tg.AddGroups(telegram.Group{Chat: telegram.Chat{ID: staff, Kind: "supergroup", Title: title, Username: name}})
	}
	names()
	renamed("Our staff", "acme_staff")
	names("acme_staff")
	if w.rev() != rev+1 || w.changed != told+1 {
		t.Errorf("public now: rev %d, want %d; told %d times", w.rev(), rev+1, w.changed-told)
	}
	renamed("Our staff", "acme_people")
	names("acme_people")
	names("acme_people")
	renamed("Our staff", "")
	names()
	if w.rev() != rev+1 || w.changed != told+1 {
		t.Errorf("another name, then none: rev %d, want %d; told %d times", w.rev(), rev+1, w.changed-told)
	}
	list, err := w.chats.List(w.ctx, iid)
	if err != nil || len(list) != 2 || list[0].Title != "Our staff" {
		t.Errorf("the admin sees %+v %v", list, err)
	}
	if n := w.count(`SELECT count(*) FROM audit_log WHERE action = 'addon.chat_published' AND admin_id IS NULL AND details::jsonb->>'username' = 'acme_staff'`); n != 1 {
		t.Errorf("%d lines of the journal", n)
	}
	w.off = true
	w.must(w.chats.refresh(w.ctx))
}
