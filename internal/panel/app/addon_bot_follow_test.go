package app

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/addons/bot/holder"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

// The panel gives the bot back by itself once the host tells that the build that took it did not start: at
// the host's word (botWatch), sooner than the worker looks by itself (followBot).
func TestBotComesBackAtTheHostsWord(t *testing.T) {
	a := newHostedAddon(t, true)
	ctx, cancel := context.WithCancel(context.Background())
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	goesTo := func(iid string) {
		t.Helper()
		var slot string
		for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			var err error
			slot, err = holder.Slot(ctx, settings.New(a.st.Q))
			must(err)
			if slot == iid {
				return
			}
		}
		t.Fatalf("the updates go to %q, want %q", slot, iid)
	}
	for _, q := range []string{
		`UPDATE addon_installs SET state = 'installing' WHERE iid = 'own-bot'`,
		`INSERT INTO addon_manifests (sha256, body, ref, version, created_at) VALUES (encode(sha256('{ }'::bytea), 'hex'), '{ }', 'local/before', '1.0.0', 1)`,
		`INSERT INTO addon_installs (iid, ref, tier, protocol, version, digest, manifest_sha256, source_kind, state, created_at, updated_at)
			SELECT 'before', ref, 'local', 3, version, 'sha256:' || sha256, sha256, 'local', 'running', 1, 1 FROM addon_manifests WHERE ref = 'local/before'`,
		`INSERT INTO addon_grants_v3 (iid, slot, rev, state, digest, manifest_sha256, consent_sha256, permissions, approved_at)
			SELECT iid, 'current', 1, 'active', digest, manifest_sha256, repeat('c', 64), '{"bot:holder": {}}', 1 FROM addon_installs WHERE iid = 'before'`,
	} {
		_, err := a.st.DB.ExecContext(ctx, q)
		must(err)
	}
	// own-bot has no bot:holder yet, so the first look of the worker takes the bot from it.
	must(settings.Set(ctx, a.p.Settings, holder.SlotKey, "own-bot"))
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		runAll(ctx, a.p.addonV3Workers...)
	}()
	t.Cleanup(func() {
		cancel()
		<-stopped
	})
	goesTo("")

	must(settings.Set(ctx, a.p.Settings, holder.SlotKey, "before"))
	const rev = 2 // of the grant of own-bot with the bot
	must(a.st.Tx(ctx, func(q *db.Queries) error {
		if err := q.LockAddonInstalling(ctx); err != nil {
			return err
		}
		taken, err := a.p.BotHolder.Evict(ctx, q, a.p.AddonGrants, "own-bot", 0)
		if err != nil {
			return err
		}
		if _, err := q.SetAddonGrantScopes(ctx, db.SetAddonGrantScopesParams{Iid: "own-bot", Slot: "current", Rev: rev, ConsentSha256: strings.Repeat("c", 64),
			Permissions: `{"bot:holder": {}}`, Segments: "{}", ContactsWindowDays: 30, DeniedOptional: []string{}, Events: []string{}}); err != nil {
			return err
		}
		if _, err := a.p.BotHolder.Take(ctx, q, "own-bot", 0); err != nil {
			return err
		}
		return a.p.BotHolder.Await(ctx, q, "own-bot", taken)
	}))
	goesTo("own-bot")
	a.says("state.json", fmt.Sprintf(`{"adapters": {}, "host_features": ["addons-v3"], "installs": {"own-bot": {"runtime": "external", "owner": "bot",
		"addr": "127.0.0.1", "epoch": 1, "digest": "sha256:%[1]s", "manifest_sha256": "%[1]s", "bootstrap_sha256": "%[2]s", "status": "failed",
		"last": {"gen": 1, "rev": %[3]d, "digest": "sha256:%[1]s", "manifest_sha256": "%[1]s", "state": "failed", "code": "no_handshake"}}}}`,
		a.build, secure.SHA256Hex(addonHostBootstrap(1)), rev))
	goesTo("before")
}
