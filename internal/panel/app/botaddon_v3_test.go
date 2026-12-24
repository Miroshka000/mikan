package app

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3host"
	"mikan/internal/panel/addons/v3migrate"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/tgate"
)

// keptBot is a panel whose bot is on and that nobody answers for, with a catalog of its own: the official bot
// asks what the test gives it. own-bot is installed and has nothing to do with the bot.
type keptBot struct {
	*movedAddon
	at  *releases
	log *logLines
}

func newKeptBot(t *testing.T, edit func(*v3trusttest.Release), asks ...v3trusttest.Doc) *keptBot {
	t.Helper()
	b := &keptBot{movedAddon: &movedAddon{hostedAddon: newHostedAddon(t, true)}, at: newReleases(t), log: &logLines{}}
	b.publish(edit, asks...)
	catalog, registry := v3trusttest.Catalog(b.clock()), v3trusttest.Registry(b.clock())
	b.at.publish("/registry/", registry)
	b.options.AddonsV3Catalog, b.options.AddonsV3Registry = b.at.site("/catalog/", catalog), b.at.site("/registry/", registry)
	b.options.Dev, b.options.TelegramAPI, b.options.Log = true, "http://127.0.0.1:1", b.log.newLogger() // Dev reads a catalog on this computer
	b.exec(`INSERT INTO addon_runtime (iid) VALUES ('own-bot')`)
	b.hostRuns(slices.Collect(maps.Keys(spec.HostFeatures)))
	b.run()
	b.set(tgate.KeyToken, "123:abc")
	b.set(tgate.KeyEnabled, true)
	return b
}

// publish puts the catalog in place, with edit made to it: the bot asks its ceiling and asks beside it.
func (b *keptBot) publish(edit func(*v3trusttest.Release), asks ...v3trusttest.Doc) {
	why := v3trusttest.Doc{"en": "It is needed"}
	permissions := []v3trusttest.Doc{}
	for _, p := range spec.OfficialBotCeiling {
		ask := v3trusttest.Doc{"scope": p.Scope, "why": why}
		if p.Objects != "" && p.Objects != spec.SelectorBotContacts { // which a manifest does not name
			ask["objects"] = p.Objects
		}
		if len(p.Fields) > 0 {
			ask["fields"] = p.Fields
		}
		permissions = append(permissions, ask)
	}
	for _, ask := range asks {
		ask["why"] = why
		permissions = append(permissions, ask)
	}
	r := v3trusttest.Catalog(b.clock())
	r.Edit = func(kind, id string, doc v3trusttest.Doc) {
		if kind == "manifest" && strings.HasPrefix(id, v3trusttest.Telegram) {
			doc["runtime"].(v3trusttest.Doc)["image"] = "ghcr.io/getmikan/tool-telegram"
			doc["contributes"], doc["permissions"] = v3trusttest.Doc{"bot": v3trusttest.Doc{"holder": true}}, permissions
		}
	}
	if edit != nil {
		edit(&r)
	}
	b.at.publish("/catalog/", r)
}

// logged is how often the log has what.
func (b *keptBot) logged(what string) int { return strings.Count(b.log.String(), what) }

func (b *keptBot) set(key string, v any) {
	b.t.Helper()
	if err := settings.Set(context.Background(), b.p.Settings, key, v); err != nil {
		b.t.Fatal(err)
	}
}

// hostRuns is the host telling that it has features.
func (b *keptBot) hostRuns(features []string) {
	b.t.Helper()
	said, err := json.Marshal(map[string]any{"adapters": map[string]any{}, "installs": map[string]any{}, "host_features": features})
	if err != nil {
		b.t.Fatal(err)
	}
	b.says("state.json", string(said))
	b.p.addonReader.Refresh()
}

func (b *keptBot) round() { b.p.botKeeper.round(context.Background()) }

// one is the text a query finds, "" for no row.
func (b *keptBot) one(q string, args ...any) string {
	b.t.Helper()
	var text string
	if err := b.st.DB.QueryRowContext(context.Background(), `SELECT COALESCE((`+q+`)::TEXT, '')`, args...).Scan(&text); err != nil {
		b.t.Fatal(err)
	}
	return text
}

// bot is the state of the official bot by its iid, "" for one that is not installed.
func (b *keptBot) bot(iid string) string {
	b.t.Helper()
	return b.one(`SELECT state FROM addon_installs WHERE iid = $1`, iid)
}

func (b *keptBot) slot() string {
	b.t.Helper()
	return b.one(`SELECT value FROM settings WHERE key = 'addons.bot'`)
}

func (b *keptBot) want() v3host.Want {
	b.t.Helper()
	var want v3host.Want
	body, err := os.ReadFile(b.wantFile())
	if err == nil {
		err = json.Unmarshal(body, &want)
	}
	if err != nil {
		b.t.Fatal(err)
	}
	return want
}

// lookedUp is how often anything but the root of the catalog was read: what a look for a version alone reads.
func (b *keptBot) lookedUp() (n int) {
	b.at.mu.Lock()
	defer b.at.mu.Unlock()
	for path, times := range b.at.asked {
		if strings.HasPrefix(path, "/catalog/") && !strings.Contains(path, "index.v3") && !strings.Contains(path, "timestamp.v3") {
			n += times
		}
	}
	return n
}

// installs is the addon of another author with its grant as an approval of the admin leaves them.
func (b *keptBot) installs(iid, state, reason, permissions string) {
	b.t.Helper()
	b.exec(`INSERT INTO addon_installs (iid, ref, tier, protocol, version, digest, manifest_sha256, source_kind, state, state_reason, created_at, updated_at)
		SELECT $1, 'local/' || $1, 'local', 3, version, digest, manifest_sha256, 'local', $2, $3, 1, 1 FROM addon_installs WHERE iid = 'own-bot'`, iid, state, reason)
	b.exec(`INSERT INTO addon_grants_v3 (iid, slot, rev, state, digest, manifest_sha256, consent_sha256, permissions, approved_at)
		SELECT iid, 'current', 1, 'active', digest, manifest_sha256, repeat('c', 64), $2::JSONB, 1 FROM addon_installs WHERE iid = $1`, iid, permissions)
}

// The panel whose bot is on, and that nobody answers for, installs the official bot by itself: with its ceiling
// and nothing beside it, by no admin, on the record. The bot is given to it once it runs, and to nobody else's
// harm; the panel of v2 does nothing about it then.
func TestOfficialBotOfV3InstallsItself(t *testing.T) {
	b := newKeptBot(t, nil, v3trusttest.Doc{"scope": "users:write", "objects": "all", "optional": true})
	ctx := context.Background()
	for name, off := range map[string]func(on bool){
		"the bot is off":       func(on bool) { b.set(tgate.KeyEnabled, on) },
		"the admin removed it": func(on bool) { b.set("addons.bot_auto", on) },
		"the host runs no v3": func(on bool) {
			var features []string
			if on {
				features = slices.Collect(maps.Keys(spec.HostFeatures))
			}
			b.hostRuns(features)
		},
	} {
		off(false)
		b.round()
		if b.lookedUp() != 0 || b.bot("telegram") != "" {
			t.Errorf("%s: the catalog was asked %d times, the bot is %q", name, b.lookedUp(), b.bot("telegram"))
		}
		off(true)
	}

	old := &botAddon{p: b.p}
	for range 2 { // the second finds it done
		old.check(ctx)
		b.round()
	}
	if n := len(b.p.Addons.Pending()); n != 0 {
		t.Errorf("the panel of v2 asked its host for %d addons", n)
	}
	if got := b.one(`SELECT string_agg(iid || ' ' || version || ' ' || state, ',') FROM addon_installs WHERE ref = $1`, v3trusttest.Telegram); got != "telegram 3.0.2 installing" {
		t.Fatalf("installed: %q", got)
	}
	var ceiling []string
	for _, p := range spec.OfficialBotCeiling {
		ceiling = append(ceiling, p.Scope)
	}
	slices.Sort(ceiling)
	var granted map[string]json.RawMessage
	if err := json.Unmarshal([]byte(b.one(`SELECT permissions FROM addon_grants_v3 WHERE iid = 'telegram' AND approval = 'auto_install' AND approved_by IS NULL`)), &granted); err != nil {
		t.Fatal(err)
	}
	if got := slices.Sorted(maps.Keys(granted)); !slices.Equal(got, ceiling) {
		t.Errorf("granted %v, want %v", got, ceiling)
	}
	var told struct{ Scopes, Withheld []string }
	if err := json.Unmarshal([]byte(b.one(`SELECT details FROM audit_log WHERE action = 'addon.auto_installed' AND target_id = 'telegram'`)), &told); err != nil ||
		!slices.Equal(told.Scopes, ceiling) || len(told.Withheld) != 1 || !strings.Contains(told.Withheld[0], "users:write") {
		t.Errorf("the journal tells %+v, %v", told, err)
	}
	if in := b.want().Installs["telegram"]; !in.Run {
		t.Errorf("the host is asked for %+v", in)
	}
	if b.slot() != "" {
		t.Errorf("the bot went to %s before the official bot runs", b.slot())
	}

	b.exec(`UPDATE addon_installs SET state = 'running' WHERE iid = 'telegram'`)
	b.round()
	b.round()
	if taken := b.one(`SELECT count(*) FROM audit_log WHERE action = 'addon.bot_taken'`); b.slot() != `"telegram"` || taken != "1" {
		t.Errorf("the bot is %s's after %s changes", b.slot(), taken)
	}
}

// A bot that does not work without more than its ceiling waits for the admin, once and for all: with a scope
// beyond it as with a host outside the panel.
func TestOfficialBotOverItsCeilingWaits(t *testing.T) {
	for name, c := range map[string]struct {
		edit func(*v3trusttest.Release)
		asks []v3trusttest.Doc
	}{
		"a scope": {asks: []v3trusttest.Doc{{"scope": "users:write", "objects": "all"}}},
		"a host": {edit: func(r *v3trusttest.Release) {
			manifest := r.Edit
			r.Edit = func(kind, id string, doc v3trusttest.Doc) {
				manifest(kind, id, doc)
				if kind == "manifest" && strings.HasPrefix(id, v3trusttest.Telegram) {
					doc["egress"] = []v3trusttest.Doc{{"host": "api.example.com"}}
				}
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			b := newKeptBot(t, c.edit, c.asks...)
			b.installs("theirs", "stopped", "admin", `{"bot:holder": {}}`)
			for range 3 {
				b.round()
				b.advance(2 * time.Hour)
			}
			if b.bot("telegram") != "pending_consent" || b.one(`SELECT count(*) FROM addon_grants_v3 WHERE iid = 'telegram'`) != "0" ||
				b.one(`SELECT count(*) FROM audit_log WHERE action = 'addon.auto_installed'`) != "1" {
				t.Errorf("the bot is %q with %s grants", b.bot("telegram"), b.one(`SELECT count(*) FROM addon_grants_v3 WHERE iid = 'telegram'`))
			}
			if b.one(`SELECT permissions ? 'bot:holder' FROM addon_grants_v3 WHERE iid = 'theirs'`) != "true" {
				t.Error("another addon lost the bot to one that does not run")
			}
		})
	}
}

// What the admin, or the catalog, decided about the official bot stands. One the host did not bring up is started
// again an hour after, by the approval of the panel alone.
func TestOfficialBotAsItWasLeft(t *testing.T) {
	b := newKeptBot(t, nil)
	b.round()
	if b.bot("telegram") != "installing" {
		t.Fatalf("the bot is %q", b.bot("telegram"))
	}
	row := func() string {
		return b.one(`SELECT (state, state_reason, version, updated_at) FROM addon_installs WHERE iid = 'telegram'`)
	}
	for _, c := range []struct {
		state, reason, approval string
		starts                  bool
	}{
		{"suspended", "admin", "auto_install", false},
		{"revoked", "revoked", "auto_install", false},
		{"removed", "", "auto_install", false},
		{"pending_consent", "", "auto_install", false},
		{"crashloop", "", "auto_install", false},
		{"stopped", "admin", "auto_install", false},
		{"stopped", "start_failed", "admin", false},
		{"stopped", "start_failed", "auto_install", true},
		{"stopped", "host_refused", "auto_install", true},
	} {
		b.exec(`UPDATE addon_installs SET state = $1, state_reason = $2, updated_at = $3, removed_at = CASE WHEN $1 = 'removed' THEN $3::BIGINT END WHERE iid = 'telegram'`,
			c.state, c.reason, b.clock().Unix())
		b.exec(`UPDATE addon_grants_v3 SET approval = $1 WHERE iid = 'telegram'`, c.approval)
		was, name := row(), c.state+" "+c.reason+" by "+c.approval
		b.advance(59 * time.Minute)
		b.round()
		if row() != was {
			t.Errorf("%s: %s became %s within the hour", name, was, row())
		}
		b.advance(2 * time.Minute)
		b.round()
		if (row() != was) != c.starts || c.starts && b.bot("telegram") != "installing" {
			t.Errorf("%s: %s became %s after the hour", name, was, row())
		}
	}
	if n := b.one(`SELECT count(*) FROM addon_installs WHERE ref = $1`, v3trusttest.Telegram); n != "1" {
		t.Errorf("%s installations of the bot", n)
	}

	// One the plan of the move installed is started by addonStartRetry, which gives up after the last wait.
	b.exec(`INSERT INTO addon_migration_runs (id, release, basis, ack, holder, started_at, adopted_at, finished_at)
		VALUES (repeat('a', 32), '3.0.0', 'update', 'none', 'official', 1, 1, 1)`)
	b.exec(`INSERT INTO addon_migrations (iid, run_id, outcome, protocol, at) VALUES ('telegram', repeat('a', 32), 'moved', 2, 1)`)
	b.exec(`UPDATE addon_installs SET state = 'stopped', state_reason = 'start_failed', updated_at = $1 WHERE iid = 'telegram'`, b.clock().Unix())
	b.advance(2 * time.Hour)
	b.round()
	if b.bot("telegram") != "stopped" {
		t.Errorf("a bot that came by the move is %q after two hours", b.bot("telegram"))
	}
}

// The official bot takes nothing from another addon but the scopes of the bot, and those of one the admin stopped
// alone: with that he let the bot go.
func TestOfficialBotAmongOthers(t *testing.T) {
	t.Run("its name is taken", func(t *testing.T) {
		b := newKeptBot(t, nil)
		b.exec(`INSERT INTO addon_installs (iid, ref, tier, protocol, version, digest, source_kind, state, state_reason, created_at, updated_at)
			VALUES ('telegram', 'local/telegram', 'local', 2, '1.0.0', '', 'local', 'stopped', 'protocol_removed', 1, 1)`)
		was := b.one(`SELECT i FROM addon_installs i WHERE iid = 'telegram'`)
		b.round()
		iid := b.one(`SELECT iid FROM addon_installs WHERE ref = $1`, v3trusttest.Telegram)
		if !strings.HasPrefix(iid, "telegram-") || b.bot(iid) != "installing" || b.one(`SELECT i FROM addon_installs i WHERE iid = 'telegram'`) != was {
			t.Errorf("installed as %q, the other is %s", iid, b.bot("telegram"))
		}
	})
	t.Run("one that is stopped", func(t *testing.T) {
		b := newKeptBot(t, nil)
		b.installs("theirs", "stopped", "admin", `{"bot:holder": {}, "users:read": {"objects": ["all"]}}`)
		// The host does not take it first: all is as it was, and it is asked again in an hour.
		if err := os.Remove(b.wantFile()); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(b.wantFile()+"/in the way", 0o755); err != nil {
			t.Fatal(err)
		}
		grant := func() string {
			return b.one(`SELECT string_agg(scope, ' ' ORDER BY scope) FROM addon_grants_v3, jsonb_object_keys(permissions) scope WHERE iid = 'theirs'`)
		}
		was, tries := grant(), func() string { return b.one(`SELECT count(*) FROM audit_log WHERE action = 'addon.auto_installed'`) }
		b.round()
		b.advance(59 * time.Minute)
		b.round()
		if b.bot("telegram") != "" || grant() != was || tries() != "1" {
			t.Fatalf("the host refused: the bot is %q, the other has %s, %s tries", b.bot("telegram"), grant(), tries())
		}
		if err := os.RemoveAll(b.wantFile()); err != nil {
			t.Fatal(err)
		}
		b.advance(2 * time.Minute)
		b.round()
		if b.bot("telegram") != "installing" || grant() != "users:read" || b.bot("theirs") != "stopped" {
			t.Errorf("the bot is %q, the other is %s with %s", b.bot("telegram"), b.bot("theirs"), grant())
		}
	})
	t.Run("one that holds the bot", func(t *testing.T) {
		b := newKeptBot(t, nil)
		b.installs("theirs", "suspended", "admin", `{"bot:holder": {}}`)
		b.set("addons.bot", "theirs")
		b.round()
		if b.lookedUp() != 0 || b.bot("telegram") != "" {
			t.Errorf("the bot is %q", b.bot("telegram"))
		}
		// It got the bot after the panel looked, or the admin decided so.
		found, err := b.p.botKeeper.find(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		bot, err := v3migrate.AutoInstall(found.Verified, found.Indexes, b.p.addonReader.HostFeatures())
		if err != nil {
			t.Fatal(err)
		}
		before := b.one(`SELECT count(*) FROM audit_log`)
		_, _, err = b.p.botKeeper.installer.AutoInstall(context.Background(), bot, func(context.Context, *db.Queries) error { return nil })
		if _, _, err := b.p.botKeeper.installer.AutoInstall(context.Background(), bot, b.p.botKeeper.missing); !errors.Is(err, errBotSettled) {
			t.Errorf("installed over a holder: %v", err)
		}
		var refused *spec.InstallError
		if !errors.As(err, &refused) || refused.Code != "holder_taken" || b.bot("telegram") != "" || b.slot() != `"theirs"` || b.one(`SELECT count(*) FROM audit_log`) != before {
			t.Errorf("refused with %v, the bot is %q", err, b.bot("telegram"))
		}
	})
	t.Run("one of v2 that is gone", func(t *testing.T) {
		b := newKeptBot(t, nil)
		b.exec(`INSERT INTO addon_grants (addon_id, version, permissions, approved_at) VALUES ('shop', '2.0.0', '["bot"]', 1)`)
		b.set("addons.bot", "shop")
		b.round()
		b.exec(`UPDATE addon_installs SET state = 'running' WHERE iid = 'telegram'`)
		b.round()
		if b.slot() != `"telegram"` {
			t.Errorf("the bot is still of %s", b.slot())
		}
	})
}

// A version the catalog does not vouch for is not installed, and the log says why once an hour. Of a catalog that
// has gone on to another major version the latest one of this panel's is taken.
func TestOfficialBotByTheCatalog(t *testing.T) {
	const why = "cannot have the official bot answer"
	bot := func(r *v3trusttest.Release) *v3trusttest.Addon { return &r.Addons[0] }
	for name, c := range map[string]struct {
		edit func(*v3trusttest.Release)
		code string
	}{
		"the version is revoked": {func(r *v3trusttest.Release) {
			bot(r).Revoked = append(bot(r).Revoked, v3trusttest.Revoked{What: "3.0.2", Reason: "leaks"})
		}, "addon_revoked"},
		"the freshness is out of date": {func(r *v3trusttest.Release) {
			r.Timestamp.Seq, r.Timestamp.Expires = r.Timestamp.Seq-900_000, r.Timestamp.Expires.AddDate(0, 0, -10)
		}, "catalog_stale"},
		"another key signed it": {func(r *v3trusttest.Release) {
			bot(r).Versions[2].Signer = v3trusttest.Key("stranger")
		}, "publisher_mismatch"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newKeptBot(t, c.edit)
			b.round()
			b.advance(time.Minute)
			b.round()
			if n := b.logged(why); n != 1 || b.logged("code="+c.code) != 1 || b.bot("telegram") != "" {
				t.Errorf("told %d times, the bot is %q:\n%s", n, b.bot("telegram"), b.log.String())
			}
			b.advance(time.Hour)
			b.round()
			if n := b.logged(why); n != 2 {
				t.Errorf("told %d times in an hour and a minute", n)
			}
		})
	}
	t.Run("a later major version", func(t *testing.T) {
		b := newKeptBot(t, func(r *v3trusttest.Release) {
			bot(r).Versions = append(bot(r).Versions, v3trusttest.Version{Version: "4.0.0"})
		})
		b.round()
		if v := b.one(`SELECT version FROM addon_installs WHERE iid = 'telegram'`); v != "3.0.2" {
			t.Errorf("installed %q", v)
		}
	})
}
