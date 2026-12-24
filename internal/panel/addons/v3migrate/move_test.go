package v3migrate

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3install"
	"mikan/internal/panel/addons/v3pay/v3paytest"
	"mikan/internal/panel/addons/v3secrets"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
	"mikan/internal/panel/billing"
	"mikan/internal/panel/store/db"
)

// events puts n events into the feed, a second apart from the time 99 on.
func (w *moveWorld) events(n int) {
	w.t.Helper()
	w.exec(`INSERT INTO addon_events (type, data, created_at) SELECT 'user.expiring', '{}', 98 + n FROM generate_series(1, $1::INT) n`, n)
}

func (w *moveWorld) cursor(iid string) string {
	return w.text(`SELECT concat_ws(' ', floor_id, acked_id, delivered_id) FROM addon_event_cursors WHERE iid = $1`, iid)
}

// The seven official addons go over under the ids they had: the bot with its rights within its ceiling, its
// KV and its place in the feed, the ways of paying with what the admin had set. What the providers call and
// what the shop is paid by stays as it is, and a second and a third run change nothing.
func TestTheOfficialAddonsGoOver(t *testing.T) {
	w := newMoveWorld(t)
	w.botOfV2("telegram", rightsOfBot...)
	w.events(5)
	w.exec(`INSERT INTO addon_cursors (addon_id, last_id, updated_at) VALUES ('telegram', 3, 1)`)
	w.exec(`INSERT INTO settings (key, value) VALUES ('payments.provider', '"addon:yookassa"'), ($1, '"hook-token"')`, billing.KeyWebhookToken)
	w.saved("yookassa", `{"enabled": true, "values": {"shop_id": "500100", "secret_key": "test_shop-key"}}`)
	all := []string{"telegram", "cardlink", "cryptobot", "platega", "rollypay", "tribute", "yookassa"}
	p := w.planOf('a', all, nil)
	p.Holder = HolderOfficial
	w.carryOut(p)

	for _, iid := range all {
		want(t, iid, w.stood(iid), "3 getmikan/"+iid+" official catalog installing 3.0.0 migrated")
		want(t, "the outcome of "+iid, w.outcome(iid), "moved")
		want(t, "the data of "+iid, w.text(`SELECT migrate_from FROM addon_runtime WHERE iid = $1`, iid), "2.0.2")
	}
	want(t, "the scopes of the bot", w.scopes("telegram"),
		"accounts:act accounts:link accounts:read billing:invoice bot:holder bot:notices catalog:read devices:read service:read users:read")
	want(t, "the KV of the bot", w.text(`SELECT convert_from(value, 'UTF8') FROM addon_kv WHERE addon_id = 'telegram'`), "of telegram")
	want(t, "the place of the bot", w.cursor("telegram"), "1 3 3")
	want(t, "who approved it", w.text(`SELECT approved_by::TEXT FROM addon_grants_v3 WHERE iid = 'telegram'`), "1")
	want(t, "the method", w.text(`SELECT concat_ws(' ', enabled, values->>'shop_id') FROM addon_settings_v3 WHERE iid = 'yookassa'`), "t 500100")
	want(t, "the settings of v1", w.kept("yookassa"), "none")
	want(t, "what the shop is paid by", w.text(`SELECT value FROM settings WHERE key = 'payments.provider'`), `"addon:yookassa"`)
	want(t, "the address the providers call", w.text(`SELECT value FROM settings WHERE key = $1`, billing.KeyWebhookToken), `"hook-token"`)
	want(t, "the bot comes back by itself", w.text(`SELECT value FROM settings WHERE key = 'addons.bot_auto'`), "true")
	want(t, "the journal", w.text(`SELECT concat_ws(' ', admin_id, details::JSONB->>'from', details::JSONB->>'approved_version') FROM audit_log
		WHERE action = 'addon.migrated' AND target_id = 'telegram'`), "1 2.0.2 2.0.2")
	want(t, "runs that are over", w.text(`SELECT count(*)::TEXT FROM addon_migration_runs WHERE adopted_at > 0 AND finished_at > 0`), "1")

	before := w.snapshot()
	w.exec(`UPDATE settings SET value = 'false' WHERE key = 'addons.bot_auto'`) // the admin's word since
	for range 2 {
		w.carryOut(p)
	}
	want(t, "the admin's word on the bot", w.text(`SELECT value FROM settings WHERE key = 'addons.bot_auto'`), "false")
	w.exec(`UPDATE settings SET value = 'true' WHERE key = 'addons.bot_auto'`)
	w.wantSame(before)
}

// The bot gets no more than the admin approved in v2, and waits for him where that is less than it needs.
func TestTheRightsOfTheBot(t *testing.T) {
	optional := v3trusttest.Doc{"scope": "users:write", "objects": "all", "optional": true, "why": v3trusttest.Doc{"en": "More"}}
	pageOfBot := v3trusttest.Doc{"bundle": "sha256:" + strings.Repeat("0", 64), "pages": []v3trusttest.Doc{{"id": "stats", "title": v3trusttest.Doc{"en": "Numbers"}}}}
	const ceiling = "accounts:act accounts:link accounts:read billing:invoice bot:holder bot:notices catalog:read devices:read service:read users:read"
	for name, c := range map[string]struct {
		grant                  string          // of v2, "" for none
		more, besides          v3trusttest.Doc // a scope and other fields of its manifest
		stood, outcome, scopes string
	}{
		"a scope beyond the ceiling": {grant: `["bot","users:read","users:write","users:all","billing:invoice"]`, more: optional,
			stood: "installing 3.0.0 migrated", outcome: "moved", scopes: ceiling},
		"a right of no kind": {grant: `["bot","users:read","users:write","billing:invoice","root"]`,
			stood: "installing 3.0.0 migrated", outcome: "moved right_unknown root", scopes: ceiling},
		"a page and a host": {grant: `["bot","users:read","users:write","billing:invoice"]`,
			besides: v3trusttest.Doc{"contributes": v3trusttest.Doc{"bot": v3trusttest.Doc{"holder": true}, "ui": pageOfBot}, "egress": []v3trusttest.Doc{{"host": "api.example.com"}}},
			stood:   "pending_consent 3.0.0 no grant", outcome: "pending_consent scope_withheld api.example.com:443, scope_withheld ui.bundle, scope_withheld ui.pages", scopes: "none"},
		"without users:write": {grant: `["bot","users:read","billing:invoice"]`,
			stood: "pending_consent 3.0.0 no grant", outcome: "pending_consent scope_withheld accounts:act, scope_withheld accounts:link", scopes: "none"},
		"rights that do not read": {grant: `{"bot"`,
			stood: "pending_consent 3.0.0 no grant", outcome: "pending_consent grant_unreadable", scopes: "none"},
		"no rights": {stood: "pending_consent 3.0.0 no grant", outcome: "pending_consent grant_missing", scopes: "none"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newMoveWorld(t)
			if c.grant != "" {
				w.exec(`INSERT INTO addon_grants (addon_id, version, permissions, approved_by, approved_at) VALUES ('telegram', '2.0.2', $1, 1, 100)`, c.grant)
			}
			if c.more != nil {
				w.perms = append(w.perms, c.more)
			}
			w.manifests["telegram"] = c.besides
			w.carryOut(w.planOf('a', []string{"telegram"}, nil))
			want(t, "the bot", w.stood("telegram"), "3 getmikan/telegram official catalog "+c.stood)
			if got := w.outcome("telegram"); !strings.HasPrefix(got, c.outcome) {
				t.Errorf("the outcome is %q, want %q", got, c.outcome)
			}
			want(t, "its scopes", w.scopes("telegram"), c.scopes)
			want(t, "lines of the journal", w.text(`SELECT count(*)::TEXT FROM audit_log WHERE action = 'addon.migrated'`), "1")
		})
	}
}

// A bot that waits for the admin runs nothing. His approval of a window has it installed until its handshake,
// at the version of now; what the host does not take leaves it waiting as it was.
func TestTheBotThatWaitsIsApproved(t *testing.T) {
	ctx, w := t.Context(), newMoveWorld(t)
	w.botOfV2("telegram", "bot")
	w.carryOut(w.planOf('a', []string{"telegram"}, nil))
	if asked, err := v3store.NewInstalls(w.st.Q, v3store.NewHostTable()).Wanted(ctx); err != nil || len(asked) != 0 {
		t.Fatalf("the host is to make %+v of it, %v", asked, err)
	}
	handshake := func(version string) error {
		return w.st.Tx(ctx, func(q *db.Queries) error {
			running := v3auth.Install{IID: "telegram", RunningDigest: v3trusttest.Digest("getmikan/telegram", version), Epoch: 1, CredentialEpoch: 1}
			_, err := w.grants.Exchange(ctx, q, running, settingsNow())
			return err
		})
	}
	if err := handshake("3.0.0"); err == nil || !strings.Contains(err.Error(), "not_approved") {
		t.Errorf("a handshake nobody approved: %v", err)
	}
	w.bot().Versions = []v3trusttest.Version{{Version: "3.0.0"}, {Version: "3.0.1"}}
	before := w.snapshot()
	w.host.err = errors.New("the disk is full")
	if err := w.approveWindow("telegram", "telegram"); err == nil {
		t.Fatal("installed by a host that does not take it")
	}
	want(t, "after a host that did not take it", w.stood("telegram"), "3 getmikan/telegram official catalog pending_consent 3.0.0 no grant")
	w.wantSame(before, "audit_log", "addon_manifests", "settings", "addon_event_cursors", "addon_installs") // updated_at alone of the last
	w.host.err = nil
	if err := w.approveWindow("telegram", ""); err != nil {
		t.Fatal(err)
	}
	want(t, "approved", w.stood("telegram"), "3 getmikan/telegram official catalog installing 3.0.1 admin")
	want(t, "its data", w.text(`SELECT migrate_from FROM addon_runtime WHERE iid = 'telegram'`), "2.0.2")
	if err := handshake("3.0.1"); err != nil {
		t.Fatal(err)
	}
	want(t, "after its handshake", w.stood("telegram"), "3 getmikan/telegram official catalog running 3.0.1 admin")
}

// Where the bot goes on in the feed: after what the one of v2 took, or after its approval when that one never
// told, and never past the end.
func TestThePlaceOfTheBotInTheFeed(t *testing.T) {
	for name, c := range map[string]struct {
		last int // -1 for no cursor of v2
		want string
	}{
		"what it took": {last: 3, want: "1 3 3"}, "it never told": {last: -1, want: "1 1 1"},
		"behind its approval": {last: 0, want: "0 0 0"}, "a copy of another age": {last: 900, want: "1 5 5"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newMoveWorld(t)
			w.botOfV2("telegram", rightsOfBot...) // approved at 100, the time of the second event
			w.events(5)
			if c.last >= 0 {
				w.exec(`INSERT INTO addon_cursors (addon_id, last_id, updated_at) VALUES ('telegram', $1, 1)`, c.last)
			}
			w.carryOut(w.planOf('a', []string{"telegram"}, nil))
			want(t, "the cursor", w.cursor("telegram"), c.want)
		})
	}
}

// What the table of the seven does not have is not mikan's code, whatever id it runs under: it stops and
// keeps its data and its rights to itself, and the official bot comes under a name of its own.
func TestWhatIsNotOfficialStops(t *testing.T) {
	for name, from := range map[string]PlanFrom{
		"the image named after the id":   {Protocol: 2, Image: "ghcr.io/getmikan/telegram"},
		"the admin's own image":          {Protocol: 2, Source: "custom", Image: "ghcr.io/getmikan/tool-telegram"},
		"the bot by protocol 1":          {Protocol: 1, Image: "ghcr.io/getmikan/tool-telegram"},
		"a process of the admin's own":   {Protocol: 2, Source: "external"},
		"the image of an adapter for it": {Protocol: 2, Image: "ghcr.io/getmikan/adapter-yookassa"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newMoveWorld(t)
			w.botOfV2("telegram", rightsOfBot...)
			p := w.planOf('a', []string{"telegram"}, nil)
			p.Adopt[0].From = &from
			w.carryOut(p)
			if got := w.stood("telegram"); strings.HasPrefix(got, "3 ") || !strings.HasSuffix(got, " stopped 2.0.2 no grant") {
				t.Errorf("it went on as %q", got)
			}
			want(t, "its outcome", w.outcome("telegram"), "stopped")
		})
	}
	w := newMoveWorld(t)
	w.botOfV2("telegram", rightsOfBot...)
	w.exec(`INSERT INTO settings (key, value) VALUES ('addons.bot', '"telegram"')`)
	w.carryOut(w.planOf('a', nil, []string{"telegram"}, PlanStop{IID: "telegram", Protocol: 2, Source: "custom", Kind: "bot", Image: "ghcr.io/acme/shop-bot"}))
	want(t, "the admin's bot", w.stood("telegram"), "2 local/telegram local local stopped 2.0.2 no grant")
	official := w.text(`SELECT iid FROM addon_installs WHERE ref = 'getmikan/telegram'`)
	if !strings.HasPrefix(official, "telegram-") {
		t.Fatalf("the official bot is %q", official)
	}
	want(t, "the official bot", w.stood(official), "3 getmikan/telegram official catalog installing 3.0.0 auto_install")
	want(t, "its outcome", w.outcome(official), "moved")
	want(t, "who has the KV", w.text(`SELECT string_agg(addon_id, ' ') FROM addon_kv`), "telegram")
	want(t, "who has the bot", w.text(`SELECT value FROM settings WHERE key = 'addons.bot'`), `"telegram"`)
	want(t, "the version its data are of", w.text(`SELECT migrate_from FROM addon_runtime WHERE iid = $1`, official), "none")
	before := w.snapshot()
	w.carryOut(w.planOf('a', nil, []string{"telegram"}, PlanStop{IID: "telegram", Protocol: 2, Source: "custom", Kind: "bot", Image: "ghcr.io/acme/shop-bot"}))
	w.wantSame(before)
}

// How each addon that stops is told of, by where the panel had it from; its key is in the form of v3.
func TestWhereTheStoppedAreFrom(t *testing.T) {
	w := newMoveWorld(t)
	key, fp := keyV2("acme")
	github, address := w.source("github.com/Acme-Labs/shop", key), w.source("https://addons.example.com/index.json", "")
	reserved := w.source("github.com/getmikan/fork", key)
	for _, id := range []string{"shop", "feed", "fork", "subs", "tail", "gone", "orphan"} {
		w.botOfV2(id, "bot")
	}
	w.exec(`INSERT INTO addon_origins (addon_id, source_id) VALUES ('shop', $1), ('tail', $1), ('feed', $2), ('fork', $3)`, github, address, reserved)
	w.exec(`INSERT INTO addon_community (addon_id, repo, key) VALUES ('subs', 'github.com/looksmm/subs-bot', $1), ('tail', 'github.com/old/tail', ''), ('gone', 'gitlab.com/x/y', '')`, key)
	of := func(iid, source, version string) PlanStop {
		return PlanStop{IID: iid, Protocol: 2, Source: source, Version: version, Kind: "bot"}
	}
	w.carryOut(w.planOf('a', nil, nil, of("shop", "", ""), of("feed", "", ""), of("fork", "", ""), of("subs", "", "2.1.0"), of("tail", "", ""), of("gone", "", ""),
		of("mine", "custom", ""), of("proc", "external", ""), PlanStop{IID: "wata", Protocol: 1, Version: "1.0.0", Kind: "payment"}))
	for iid, row := range map[string]string{
		"shop":   "2 acme-labs/shop community source stopped 2.0.2 " + fp,
		"feed":   "2 legacy/feed community source stopped 2.0.2 -",
		"fork":   "2 legacy/fork community source stopped 2.0.2 " + fp,
		"subs":   "2 looksmm/subs community registry stopped 2.1.0 " + fp,
		"tail":   "2 acme-labs/tail community source stopped 2.0.2 " + fp,
		"gone":   "2 legacy/gone community registry stopped 2.0.2 -",
		"mine":   "2 local/mine local local stopped  -",
		"proc":   "2 local/proc local local stopped  -",
		"wata":   "1 getmikan/wata official catalog stopped 1.0.0 -",
		"orphan": "2 local/orphan local local stopped 2.0.2 -",
	} {
		want(t, iid, w.text(`SELECT concat_ws(' ', protocol, ref, tier, source_kind, state, version, CASE publisher_fp WHEN '' THEN '-' ELSE publisher_fp END)
			FROM addon_installs WHERE iid = $1 AND state_reason = 'protocol_removed'`, iid), row)
	}
	want(t, "the orphans", w.text(`SELECT string_agg(iid, ' ') FROM addon_migrations WHERE orphan`), "orphan")
	want(t, "the journal", w.text(`SELECT count(*)::TEXT FROM audit_log WHERE action = 'addon.stopped' AND details::JSONB->>'reason' = 'protocol_removed'`), "10")

	// Nothing of protocol 3 takes them for its own.
	ctx := t.Context()
	if asked, err := v3store.NewInstalls(w.st.Q, v3store.NewHostTable()).Wanted(ctx); err != nil || len(asked) != 0 {
		t.Errorf("the host is asked for %+v, %v", asked, err)
	}
	if cards, err := w.grants.Cards(ctx, w.st.Q); err != nil || len(cards) != 0 {
		t.Errorf("the cards of protocol 3 are %+v, %v", cards, err)
	}
	if builds, err := w.st.Q.ListAddonBuildsToJudge(ctx); err != nil || len(builds) != 0 {
		t.Errorf("the scanner judges %+v, %v", builds, err)
	}
	if healths, err := inbox.NewHealths(nil, v3store.NewRuntimes(w.st.Q), nil, inbox.SystemClock{}).HealthList(ctx, []string{"shop", "wata"}); err != nil || len(healths) != 0 {
		t.Errorf("the healths of protocol 3 are %+v, %v", healths, err)
	}
	before := w.snapshot()
	if err := v3store.Sweep(ctx, w.st.Q, settingsNow().AddDate(1, 0, 0)); err != nil {
		t.Error(err)
	}
	w.wantSame(before)
}

// The settings of an adapter that was gone before the move wait for it: once the admin installs it from the
// catalog, or the host's next plan brings it, it has them.
func TestTheSettingsOfAnAdapterThatIsGone(t *testing.T) {
	const saved = `{"enabled": true, "values": {"api_token": "cardlink-key", "shop_id": "shop_1"}}`
	w := newMoveWorld(t)
	w.saved("cardlink", saved)
	w.exec(`INSERT INTO settings (key, value) VALUES ('addon.', '{}'), ('addon.Not/An/Id', '{}')`)
	if ids, err := w.mover.Traces(t.Context()); err != nil || !slices.Equal(ids, []string{"cardlink"}) {
		t.Fatalf("the traces are %q, %v", ids, err)
	}
	w.carryOut(w.planOf('a', nil, nil))
	want(t, "its outcome", w.outcome("cardlink"), "leftover")
	want(t, "its installation", w.stood("cardlink"), "none")
	if ids, err := w.mover.Traces(t.Context()); err != nil || len(ids) != 0 {
		t.Fatalf("traces are left: %q, %v", ids, err)
	}
	w.carryOut(w.planOf('b', nil, []string{"cardlink"}))
	want(t, "its installation by the next plan", w.stood("cardlink"), "3 getmikan/cardlink official catalog installing 3.0.0 auto_install")
	want(t, "its outcome then", w.outcome("cardlink"), "moved")
	want(t, "its method", w.text(`SELECT concat_ws(' ', enabled, values->>'shop_id') FROM addon_settings_v3 WHERE iid = 'cardlink'`), "t shop_1")
}

// Installed by the admin himself, the adapter has them too, and is no leftover any more; what the host does not
// take leaves it one, with its key where it was.
func TestALeftoverTheAdminInstalls(t *testing.T) {
	const saved = `{"enabled": true, "values": {"api_token": "cardlink-key", "shop_id": "shop_1"}}`
	w := newMoveWorld(t)
	w.saved("cardlink", saved)
	w.carryOut(w.planOf('a', nil, nil))
	w.host.err = errors.New("the disk is full")
	if err := w.approveWindow("cardlink", ""); err == nil {
		t.Fatal("installed by a host that does not take it")
	}
	want(t, "after a host that did not take it", w.stood("cardlink")+" "+w.outcome("cardlink")+" "+w.kept("cardlink"), "none leftover "+saved)
	w.host.err = nil
	if err := w.approveWindow("cardlink", ""); err != nil {
		t.Fatal(err)
	}
	want(t, "installed", w.stood("cardlink"), "3 getmikan/cardlink official catalog installing 3.0.0 admin")
	want(t, "its outcome", w.outcome("cardlink"), "replaced")
	want(t, "its method", w.text(`SELECT concat_ws(' ', enabled, values->>'shop_id') FROM addon_settings_v3 WHERE iid = 'cardlink'`), "t shop_1")
	want(t, "its key in the open", w.kept("cardlink"), "none")
	if key, err := w.secrets.Values(t.Context(), "cardlink", []string{"api_token"}, v3paytest.Secrets(t, "cardlink")); err != nil || key[0] != "cardlink-key" {
		t.Errorf("its key is another: %v", err)
	}
}

// An official adapter without a version of v3 at the move stops. The version that comes later takes its place by the
// admin's word: under the id the provider calls and the payments name, with all he had set and the key sealed. What the
// host does not take leaves it as it was, and removed first it has its id again without its settings.
func TestAVersionOfAnOfficialAdapterThatStopped(t *testing.T) {
	const saved = `{"enabled": true, "values": {"api_token": "cardlink-key", "shop_id": "shop_1"}}`
	stopped := func(t *testing.T) *moveWorld {
		t.Helper()
		w := newMoveWorld(t)
		w.saved("cardlink", saved)
		w.carryOut(w.planOf('a', nil, nil, PlanStop{IID: "cardlink", Protocol: 1, Version: "1.0.0", Kind: "payment", Image: "ghcr.io/getmikan/adapter-cardlink"}))
		w.exec(`UPDATE addon_migrations SET kv_scanned_at = 1`)
		want(t, "stopped", w.stood("cardlink"), "1 getmikan/cardlink official catalog stopped 1.0.0 no grant")
		return w
	}
	w := stopped(t)
	var undecided *v3install.KeptDataError
	if err := w.approveKept("cardlink", v3install.KeptData{}); !errors.As(err, &undecided) || undecided.IID != "cardlink" {
		t.Errorf("without the admin's word: %v", err)
	}
	before := w.snapshot()
	w.host.err = errors.New("the disk is full")
	if err := w.approveKept("cardlink", v3install.KeptData{Transfer: "cardlink"}); err == nil {
		t.Fatal("installed by a host that does not take it")
	}
	w.wantSame(before, "addon_manifests", "audit_log")
	w.host.err = nil
	if err := w.approveKept("cardlink", v3install.KeptData{Transfer: "cardlink"}); err != nil {
		t.Fatal(err)
	}
	want(t, "installed", w.stood("cardlink"), "3 getmikan/cardlink official catalog installing 3.0.0 admin")
	want(t, "its outcome", w.outcome("cardlink"), "replaced")
	want(t, "its method", w.text(`SELECT concat_ws(' ', enabled, values->>'shop_id') FROM addon_settings_v3 WHERE iid = 'cardlink'`), "t shop_1")
	want(t, "its key in the open", w.kept("cardlink"), "none")
	if key, err := w.secrets.Values(t.Context(), "cardlink", []string{"api_token"}, v3paytest.Secrets(t, "cardlink")); err != nil || key[0] != "cardlink-key" {
		t.Errorf("its key is another: %v", err)
	}

	w = stopped(t)
	if err := w.approveKept("cardlink", v3install.KeptData{Discard: true}); err != nil {
		t.Fatal(err)
	}
	want(t, "discarded", w.stood("cardlink")+" "+w.kept("cardlink")+" "+w.written("cardlink"), "3 getmikan/cardlink official catalog installing 3.0.0 admin none 0 0 0 3")

	w = stopped(t)
	if err := w.st.Tx(t.Context(), func(q *db.Queries) error { return NewDesk(w.mover, nil).Remove(t.Context(), q, "cardlink", 1) }); err != nil {
		t.Fatal(err)
	}
	if err := w.approveWindow("cardlink", ""); err != nil {
		t.Fatal(err)
	}
	want(t, "removed and installed again", w.stood("cardlink")+" "+w.kept("cardlink"), "3 getmikan/cardlink official catalog installing 3.0.0 admin none")
}

// Removed after the move, the bot can be installed again under its name once its 30 days are over, though its
// grant of v2 is in the database still.
func TestTheBotIsInstalledAgain(t *testing.T) {
	ctx, w := t.Context(), newMoveWorld(t)
	w.botOfV2("telegram", rightsOfBot...)
	w.carryOut(w.planOf('a', []string{"telegram"}, nil))
	err := w.st.Tx(ctx, func(q *db.Queries) error {
		_, err := w.grants.Remove(ctx, q, "telegram", 1)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := v3store.Sweep(ctx, w.st.Q, settingsNow().AddDate(0, 0, 31)); err != nil {
		t.Fatal(err)
	}
	want(t, "after its 30 days", w.stood("telegram"), "none")
	want(t, "its grant of v2", w.text(`SELECT version FROM addon_grants WHERE addon_id = 'telegram'`), "2.0.2")
	if err := w.approveWindow("telegram", ""); err != nil {
		t.Fatal(err)
	}
	want(t, "installed again", w.stood("telegram"), "3 getmikan/telegram official catalog installing 3.0.0 admin")
}

// One that does not go over holds no other back, and keeps all it had. The same plan again tries it alone; a
// plan with a better version brings it over.
func TestOneThatFailsHoldsNoOther(t *testing.T) {
	w := newMoveWorld(t)
	w.botOfV2("telegram", rightsOfBot...)
	w.botOfV2("shop", "bot")
	w.saved("tribute", `{"enabled": true, "values": {"api_key": "tribute-key"}}`)
	w.manifests["tribute"] = v3trusttest.Doc{"secrets": v3trusttest.Doc{}}
	bad := w.planOf('a', []string{"tribute", "telegram"}, nil, PlanStop{IID: "shop", Protocol: 2, Source: "custom", Kind: "bot"})
	w.carryOut(bad)
	want(t, "the adapter", w.outcome("tribute"), "failed secret_not_declared")
	want(t, "its installation", w.stood("tribute"), "none")
	want(t, "its keys", w.kept("tribute"), `{"enabled": true, "values": {"api_key": "tribute-key"}}`)
	want(t, "the bot", w.outcome("telegram"), "moved")
	want(t, "the other", w.outcome("shop"), "stopped")

	before := w.snapshot()
	w.carryOut(bad)
	w.wantSame(before, "addon_migrations")
	want(t, "tries", w.text(`SELECT string_agg(iid || ' ' || attempts, ', ' ORDER BY iid) FROM addon_migrations`), "shop 1, telegram 1, tribute 2")

	delete(w.manifests, "tribute")
	for i := range w.catalog.Addons {
		if w.catalog.Addons[i].IID == "tribute" {
			w.catalog.Addons[i].Versions = append(w.catalog.Addons[i].Versions, v3trusttest.Version{Version: "3.0.1"})
		}
	}
	w.carryOut(w.planOf('b', []string{"tribute"}, nil))
	want(t, "the adapter by the next plan", w.stood("tribute"), "3 getmikan/tribute official catalog installing 3.0.1 migrated")
	want(t, "its keys", w.kept("tribute"), "none")
	want(t, "the runs", w.text(`SELECT string_agg(iid || ' ' || left(run_id, 1), ', ' ORDER BY iid) FROM addon_migrations`), "shop a, telegram a, tribute b")
}

// A plan over one that was cut off goes on with what that one has not settled, and one nobody has anything of
// any more is forgotten.
func TestAnotherPlanTakesOver(t *testing.T) {
	ctx, w := t.Context(), newMoveWorld(t)
	w.botOfV2("telegram", rightsOfBot...)
	w.botOfV2("shop", "bot")
	first := w.planOf('a', []string{"cardlink", "telegram", "yookassa"}, nil, PlanStop{IID: "shop", Protocol: 2, Source: "custom", Kind: "bot"})
	run, err := w.mover.Begin(ctx, w.verify(first))
	if err != nil {
		t.Fatal(err)
	}
	run.moves = run.moves[:1] // cut off after the first
	if err := w.mover.Items(ctx, run); err != nil {
		t.Fatal(err)
	}
	want(t, "the first", w.outcome("cardlink"), "moved")
	w.carryOut(w.planOf('b', []string{"telegram"}, nil))
	want(t, "the runs", w.text(`SELECT string_agg(concat_ws(' ', iid, outcome, left(run_id, 1), CASE WHEN orphan THEN 'orphan' END), ', ' ORDER BY iid) FROM addon_migrations`),
		"cardlink moved a, shop stopped b orphan, telegram moved b")
	want(t, "runs that are open", w.text(`SELECT count(*)::TEXT FROM addon_migration_runs WHERE finished_at IS NULL`), "0")
}

// Two panels that carry one plan out at once write each installation once.
func TestTwoRunsAtOnce(t *testing.T) {
	w := newMoveWorld(t)
	w.botOfV2("telegram", rightsOfBot...)
	w.saved("yookassa", `{"enabled": true, "values": {"shop_id": "500100", "secret_key": "test_shop-key"}}`)
	p := w.planOf('a', []string{"telegram", "yookassa"}, nil)
	done := make(chan error)
	for range 2 {
		go func() { done <- w.tryOut(p) }()
	}
	if err := errors.Join(<-done, <-done); err != nil {
		t.Fatal(err)
	}
	want(t, "what is installed", w.text(`SELECT string_agg(concat_ws(' ', iid, outcome, attempts), ', ' ORDER BY iid) FROM addon_migrations`), "telegram moved 1, yookassa moved 1")
	want(t, "the lines of the journal", w.text(`SELECT count(*)::TEXT FROM audit_log WHERE action = 'addon.migrated'`), "2")
}

// What the host has already as protocol 3 comes without an entry of v2, after a restore of the database
// alone. It is official only where the panel had it from nowhere else.
func TestARestoredDatabase(t *testing.T) {
	w := newMoveWorld(t)
	w.botOfV2("telegram", rightsOfBot...)
	p := w.planOf('a', []string{"telegram"}, nil)
	p.Adopt[0].From = nil
	w.exec(`INSERT INTO addon_origins (addon_id, source_id) VALUES ('telegram', $1)`, w.source("github.com/acme/bot", ""))
	w.carryOut(p)
	want(t, "one of a source", w.outcome("telegram"), "failed not_official")
	w.exec(`DELETE FROM addon_origins`)
	w.carryOut(p)
	want(t, "one of the catalog", w.outcome("telegram"), "moved")
	want(t, "the version of its data", w.text(`SELECT migrate_from FROM addon_runtime WHERE iid = 'telegram'`), "2.0.2")
}

// A plan is taken by its documents alone: what they do not prove is refused before anything is written, the
// addon alone where they fail it alone.
func TestWhatTheDocumentsDoNotProve(t *testing.T) {
	stranger := v3trusttest.Key("stranger")
	for name, c := range map[string]struct {
		spoil func(w *moveWorld, p *Plan)
		later time.Duration
		whole error  // of the plan
		code  string // of the bot alone
	}{
		"the manifest of a stranger": {code: "publisher_mismatch", spoil: func(w *moveWorld, p *Plan) {
			w.bot().Versions[0].Signer = stranger
			*p = w.planOf('a', []string{"telegram", "yookassa"}, nil)
		}},
		"the manifest of another version":     {code: CodeDocumentInvalid, spoil: func(w *moveWorld, p *Plan) { p.Adopt[0].ManifestSHA256 = p.Adopt[1].ManifestSHA256 }},
		"a version the catalog does not list": {code: CodeDocumentInvalid, spoil: func(_ *moveWorld, p *Plan) { p.Adopt[0].Version = "3.0.9" }},
		"another image":                       {code: CodePlanMismatch, spoil: func(_ *moveWorld, p *Plan) { p.Adopt[0].Digest = p.Adopt[1].Digest }},
		"the document of another addon":       {code: CodeDocumentInvalid, spoil: func(_ *moveWorld, p *Plan) { p.Adopt[0].DocSHA256 = p.Adopt[1].DocSHA256 }},
		"another ref under the id":            {code: CodeNotOfficial, spoil: func(_ *moveWorld, p *Plan) { p.Adopt[0].Ref = "getmikan/yookassa" }},
		"a version that is revoked": {code: v3trust.CodeAddonRevoked, spoil: func(w *moveWorld, p *Plan) {
			w.bot().Revoked = []v3trusttest.Revoked{{What: "3.0.0", Reason: "lost data"}}
			*p = w.planOf('a', []string{"telegram", "yookassa"}, nil)
		}},
		"a host that cannot run it": {code: "host_outdated", spoil: func(w *moveWorld, p *Plan) {
			*p = w.planOf('a', []string{"telegram", "yookassa"}, nil)
			p.HostFeatures = []string{}
		}},
		"an adapter that asks for a scope": {code: CodeNotCovered, spoil: func(w *moveWorld, p *Plan) {
			w.manifests["cardlink"] = v3trusttest.Doc{"permissions": []v3trusttest.Doc{{"scope": "service:read", "why": v3trusttest.Doc{"en": "The name"}}}}
			*p = w.planOf('a', []string{"cardlink", "yookassa"}, nil)
		}},
		"the catalog of a stranger": {whole: v3trust.ErrSignature, spoil: func(w *moveWorld, p *Plan) {
			w.catalog.Key = stranger
			*p = w.planOf('a', []string{"telegram", "yookassa"}, nil)
			w.catalog.Key = v3trusttest.Key("catalog")
		}},
		"a document that is not there": {whole: fs.ErrNotExist, spoil: func(w *moveWorld, p *Plan) {
			if err := os.Remove(at(w.dir, DocumentDir+"/"+p.Adopt[0].ManifestSHA256)); err != nil {
				w.t.Fatal(err)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newMoveWorld(t)
			p := w.planOf('a', []string{"telegram", "yookassa"}, nil)
			c.spoil(w, &p)
			checked, err := p.Verify(w.dir, w.catalog.Origin(), settingsNow())
			if c.whole != nil {
				if !errors.Is(err, c.whole) {
					t.Fatalf("got %v, want %v", err, c.whole)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(checked.Refused) == 0 || Code(checked.Refused[0].Err) != c.code || checked.Refused[0].IID != p.Adopt[0].IID {
				t.Fatalf("refused %+v, want %s", checked.Refused, c.code)
			}
		})
	}
	w := newMoveWorld(t)
	p := w.planOf('a', []string{"telegram"}, nil)
	if _, err := p.Verify(w.dir, w.catalog.Origin(), settingsNow().Add(8*24*time.Hour)); err == nil || Code(err) != v3trust.CodeCatalogStale {
		t.Errorf("a catalog out of date: %v", err)
	}
	p.Adopt[0].Version = "3.0.9"
	w.botOfV2("telegram", rightsOfBot...)
	w.carryOut(p)
	want(t, "the bot the documents do not prove", w.outcome("telegram"), "failed "+CodeDocumentInvalid)
	want(t, "its installation", w.stood("telegram"), "none")
	want(t, "its grant of v2", w.text(`SELECT version FROM addon_grants WHERE addon_id = 'telegram'`), "2.0.2")
}

func (w *moveWorld) bot() *v3trusttest.Addon {
	return &w.catalog.Addons[slices.IndexFunc(w.catalog.Addons, func(a v3trusttest.Addon) bool { return a.IID == "telegram" })]
}

// Without the master key the ways of paying stay as they are, and the same plan brings them over once there is
// one.
func TestTheKeysWaitForTheMasterKey(t *testing.T) {
	w := newMoveWorld(t)
	w.saved("yookassa", `{"enabled": true, "values": {"shop_id": "500100", "secret_key": "test_shop-key"}}`)
	settings := w.mover.d.Settings
	w.mover.d.Settings = NewAdapterSettings(v3secrets.NewService(nil, v3store.NewSecrets(w.st.Q, settingsNow)), settingsNow)
	p := w.planOf('a', []string{"yookassa"}, nil)
	w.carryOut(p)
	want(t, "without a key", w.outcome("yookassa"), "failed secrets_unavailable")
	if !strings.Contains(w.kept("yookassa"), "test_shop-key") {
		t.Error("the provider's key is lost")
	}
	w.mover.d.Settings = settings
	w.carryOut(p)
	want(t, "with the key", w.outcome("yookassa"), "moved")
	want(t, "tries and causes", w.text(`SELECT concat_ws(' ', attempts, (SELECT count(*) FROM audit_log WHERE action = 'addon.adoption_failed')) FROM addon_migrations`), "2 1")
}

// A plan is tried again for days. What the panel has read of the catalog since holds a version back that the
// plan's own does not speak against yet, and what it cannot tell holds nothing back.
func TestAVersionRevokedSinceThePlan(t *testing.T) {
	const saved = `{"enabled": true, "values": {"shop_id": "500100", "secret_key": "test_shop-key"}}`
	w := newMoveWorld(t)
	w.botOfV2("telegram", rightsOfBot...)
	w.saved("yookassa", saved)
	p := w.planOf('a', []string{"telegram", "yookassa"}, nil)
	i := slices.IndexFunc(w.catalog.Addons, func(a v3trusttest.Addon) bool { return a.IID == "yookassa" })
	w.catalog.Seq++
	w.catalog.Addons[i].Revoked = []v3trusttest.Revoked{{What: "3.0.0", Reason: "charged twice"}}
	w.newer = w.catalog.Index(t, settingsNow())
	w.carryOut(p)
	want(t, "the adapter", w.outcome("yookassa"), "failed "+v3trust.CodeAddonRevoked)
	want(t, "its installation", w.stood("yookassa"), "none")
	want(t, "its keys", w.kept("yookassa"), saved)
	want(t, "the bot", w.outcome("telegram"), "moved")

	delete(w.newer.Docs, officialRef("yookassa"))
	w.carryOut(p)
	want(t, "the adapter whose doc is not to be had", w.outcome("yookassa"), "moved")
}

// An outage of the database in the middle of an addon leaves it as it was, at each statement of its
// transaction, and the next run ends as one without an outage.
func TestAnAddonCutOffAnywhere(t *testing.T) {
	whole := newMoveWorld(t)
	seed := func(w *moveWorld) Plan {
		w.botOfV2("telegram", rightsOfBot...)
		w.saved("yookassa", `{"enabled": true, "values": {"shop_id": "500100", "secret_key": "test_shop-key"}}`)
		return w.planOf('a', []string{"telegram", "yookassa"}, nil)
	}
	whole.carryOut(seed(whole))
	for _, table := range []string{"addon_manifests", "addon_installs", "addon_runtime", "addon_grants_v3", "addon_settings_v3", "addon_secrets", "audit_log"} {
		t.Run(table, func(t *testing.T) {
			w := newMoveWorld(t)
			p := seed(w)
			kept := w.kept("yookassa")
			w.exec(`CREATE FUNCTION cut_off() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'cut off'; END $$`)
			w.exec(fmt.Sprintf(`CREATE TRIGGER cut_off BEFORE INSERT ON %s FOR EACH ROW EXECUTE FUNCTION cut_off()`, table))
			run, err := w.mover.Begin(t.Context(), w.verify(p))
			if err != nil {
				t.Fatal(err)
			}
			if err := w.mover.Items(t.Context(), run); err != nil && table != "audit_log" { // where not even the failure is noted
				t.Fatal(err)
			}
			want(t, "installed", w.text(`SELECT count(*)::TEXT FROM addon_installs WHERE iid = 'yookassa'`), "0")
			want(t, "the provider's key", w.kept("yookassa"), kept)
			w.exec(fmt.Sprintf(`DROP TRIGGER cut_off ON %s`, table))
			w.carryOut(p)
			want(t, "the bot", w.stood("telegram"), whole.stood("telegram"))
			want(t, "the adapter", w.stood("yookassa"), whole.stood("yookassa"))
			want(t, "its method", w.text(`SELECT values::TEXT || enabled FROM addon_settings_v3`), whole.text(`SELECT values::TEXT || enabled FROM addon_settings_v3`))
			want(t, "outcomes", w.outcome("telegram")+w.outcome("yookassa"), "movedmoved")
		})
	}
}

// A run that is stopped says so and marks nothing failed.
func TestAStoppedRunFailsNothing(t *testing.T) {
	w := newMoveWorld(t)
	w.botOfV2("telegram", rightsOfBot...)
	run, err := w.mover.Begin(t.Context(), w.verify(w.planOf('a', []string{"telegram"}, nil)))
	if err != nil {
		t.Fatal(err)
	}
	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	if err := w.mover.Items(stopped, run); !errors.Is(err, context.Canceled) {
		t.Errorf("a run that was stopped: %v", err)
	}
	want(t, "the bot", w.outcome("telegram"), "pending")
}
