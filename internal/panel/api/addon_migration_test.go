package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/bot/holder"
	"mikan/internal/panel/addons/v3migrate"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/support"
)

const moveRun = "0123456789abcdef0123456789abcdef"

// newMovedWorld is a panel whose addons of v2 went over: shop stopped with its data, tribute did not go over,
// platega left its settings, and the data of shop held a key of the API.
func newMovedWorld(t *testing.T) *v3World {
	t.Helper()
	w := newV3World(t)
	w.exec(`INSERT INTO addon_migration_runs (id, release, from_release, basis, ack, holder, webhooks, started_at, adopted_at, finished_at)
		VALUES ($1, '3.0.0', '0.5.3.1', 'update', 'terminal', 'keep', '[{"id": 4, "name": "crm", "host": "127.0.0.1:18081", "iid": "shop"}]', 1, 1, 1)`, moveRun)
	w.exec(`INSERT INTO addon_migrations (iid, run_id, outcome, code, protocol, to_version, kv_scanned_at, at) VALUES
		('shop', $1, 'stopped', '', 2, '', 1, 1), ('tribute', $1, 'failed', 'secret_not_declared', 1, '3.0.0', 1, 1), ('platega', $1, 'leftover', '', 1, '', 1, 1)`, moveRun)
	w.exec(`INSERT INTO addon_installs (iid, ref, tier, protocol, version, digest, source_kind, state, state_reason, created_at, updated_at)
		VALUES ('shop', 'local/shop', 'local', 2, '2.1.0', '', 'local', 'stopped', 'protocol_removed', 1, 1)`)
	w.exec(`INSERT INTO addon_grants (addon_id, version, permissions, approved_at) VALUES ('shop', '2.1.0', '["bot"]', 1)`)
	w.exec(`INSERT INTO addon_kv (addon_id, key, value, version, updated_at) VALUES ('shop', 'user:77', '\x0102030405', 1, 1)`)
	w.exec(`INSERT INTO settings (key, value) VALUES ('addon.platega', '{"values": {"secret": "platega-key"}}'), ('addon.tribute', '{"values": {"api_key": "tribute-key"}}')`)
	w.exec(`INSERT INTO api_keys (id, admin_id, name, prefix, hash, scope, created_at) SELECT 91, id, 'subs-bot', 'mk_abcdef', 'hash-of-the-key', 'full', 1 FROM admins`)
	w.exec(`INSERT INTO addon_found_credentials (iid, source, kind, key_prefix, key_name, key_scope, api_key_id, count, decision, found_at)
		VALUES ('shop', 'kv', 'api_key', 'mk_abcdef', 'subs-bot', 'full', 91, 1, 'pending', 1), ('shop', 'kv', 'bot_token', '', '', '', NULL, 2, '', 1)`)
	return w
}

func (w *v3World) migration() AddonMigrationSummary {
	w.t.Helper()
	got := w.admin(http.MethodGet, addonMigrationPath, "")
	expect(w.t, "the summary", got, http.StatusOK, "")
	return decoded[AddonMigrationSummary](w.t, got)
}

// The admin reads what came of the move, without a value, and settles it: a key by the id it was found under,
// the settings left over, and the summary itself once no key waits.
func TestTheAdminSettlesTheMove(t *testing.T) {
	w := newMovedWorld(t)
	raw := w.admin(http.MethodGet, addonMigrationPath, "").body
	for _, secret := range []string{"platega-key", "tribute-key", "user:77", "hash-of-the-key"} {
		if strings.Contains(raw, secret) {
			t.Errorf("the summary has %s", secret)
		}
	}
	s := w.migration()
	if s.State != "done" || s.FromRelease != "0.5.3.1" || !s.OldBackups || s.Dismissed || len(s.Addons) != 3 || len(s.Webhooks) != 1 || len(s.Found) != 2 || len(s.Hidden) != 0 {
		t.Fatalf("the summary is %+v", s)
	}
	if a := s.Addons[2]; a.IID != "tribute" || a.Text == nil || a.Text.En == "" {
		t.Errorf("tribute is %+v", a)
	}
	if k, token := s.Found[0].Key, s.Found[1].Key; k == nil || *k != (AddonFoundKey{Name: "subs-bot", Prefix: "mk_abcdef", Scope: "full", Live: true, Decision: "pending"}) || token != nil {
		t.Errorf("found %+v", s.Found)
	}

	post := func(path, body string) addonAnswer { return w.admin(http.MethodPost, addonMigrationPath+path, body) }
	expect(t, "closed with a key that waits", post("/dismiss", ""), http.StatusConflict, "addon_keys_undecided")
	expect(t, "the id of the key, not of what was found", post("/keys", `{"revoke": [91]}`), http.StatusNotFound, "not_found")
	id := s.Found[0].ID
	expect(t, "both", post("/keys", fmt.Sprintf(`{"revoke": [%d], "keep": [%[1]d]}`, id)), http.StatusUnprocessableEntity, "validation")
	if n := w.count(`SELECT count(*) FROM api_keys WHERE id = 91`); n != 1 {
		t.Fatal("a refused decision took the key")
	}
	expect(t, "revoked", post("/keys", fmt.Sprintf(`{"revoke": [%d]}`, id)), http.StatusNoContent, "")
	if k := w.migration().Found[0].Key; k.Live || k.Decision != "revoked" || w.count(`SELECT count(*) FROM api_keys WHERE id = 91`) != 0 {
		t.Errorf("the key is %+v", k)
	}
	expect(t, "closed", post("/dismiss", ""), http.StatusNoContent, "")
	if !w.migration().Dismissed {
		t.Error("the summary is still open")
	}

	leftover := func(iid string) addonAnswer {
		return w.admin(http.MethodDelete, addonMigrationPath+"/leftovers/"+iid, "")
	}
	expect(t, "the settings of one that failed", leftover("tribute"), http.StatusNotFound, "not_found")
	expect(t, "the settings of an addon of v3", leftover(v3IID), http.StatusNotFound, "not_found")
	expect(t, "the settings left over", leftover("platega"), http.StatusNoContent, "")
	if w.count(`SELECT count(*) FROM settings WHERE key = 'addon.platega'`) != 0 || w.count(`SELECT count(*) FROM settings WHERE key = 'addon.tribute'`) != 1 {
		t.Error("other settings went than those left over")
	}
	expect(t, "another try without a host", post("/retry", "{}"), http.StatusConflict, "host_outdated")
}

// The addons without a version of v3 are among the installations and can only be removed.
func TestAnAddonOfV2AmongTheInstallations(t *testing.T) {
	w := newMovedWorld(t)
	list := w.admin(http.MethodGet, addonInstallsPath, "")
	expect(t, "the list", list, http.StatusOK, "")
	var got []string
	for _, i := range decoded[struct{ Installs []AddonInstallBrief }](t, list).Installs {
		line := fmt.Sprintf("%s %d %s %s", i.IID, i.Protocol, i.State, i.StateReason)
		if i.MoveFailure != nil {
			line += strings.Join(i.Degraded, " ") + " " + i.MoveFailure.Code
		}
		got = append(got, line)
	}
	if lines := strings.Join(got, "\n"); lines != v3IID+" 3 running \nshop 2 stopped protocol_removed\ntribute 1 degraded adoption_failed secret_not_declared" {
		t.Errorf("the installations:\n%s", lines)
	}
	path := func(iid, action string) string { return addonInstallsPath + "/" + iid + action }
	card := decoded[AddonInstallView](t, w.admin(http.MethodGet, path("shop", ""), ""))
	if card.Ref != "local/shop" || card.KeptBytes == nil || *card.KeptBytes != int64(len("user:77")+5) || card.Grant != nil {
		t.Errorf("the card of shop is %+v", card)
	}
	for _, action := range []string{"/stop", "/start", "/suspend", "/resume"} {
		expect(t, action, w.admin(http.MethodPost, path("shop", action), "{}"), http.StatusNotFound, "not_found")
	}
	w.exec(`INSERT INTO settings (key, value) VALUES ('addons.bot', '"shop"') ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`)
	for iid, warnings := range map[string]int{"shop": 1, "tribute": 0} {
		removed := w.admin(http.MethodPost, path(iid, "/remove"), "")
		expect(t, iid+" removed", removed, http.StatusOK, "")
		if r := decoded[AddonActionResult](t, removed); r.State != "removed" || len(r.Warnings) != warnings {
			t.Errorf("%s: %+v", iid, r)
		}
		expect(t, iid+" once removed", w.admin(http.MethodGet, path(iid, ""), ""), http.StatusNotFound, "not_found")
		expect(t, iid+" removed again", w.admin(http.MethodPost, path(iid, "/remove"), ""), http.StatusNotFound, "not_found")
	}
	if slot := w.slot(); slot != "" {
		t.Errorf("the bot is still held by %q", slot)
	}
	// The official bot of v2 that did not go over and had stored nothing: the panel does not bring it back.
	w.exec(`INSERT INTO addon_migrations (iid, run_id, outcome, code, protocol, to_version, at) VALUES ('telegram', $1, 'failed', 'internal', 2, '3.0.0', 1)`, moveRun)
	w.exec(`UPDATE settings SET value = '"telegram"' WHERE key = 'addons.bot'`)
	expect(t, "the bot removed", w.admin(http.MethodPost, path("telegram", "/remove"), ""), http.StatusOK, "")
	if auto, err := holder.Auto(t.Context(), w.st.Q); err != nil || auto || w.slot() != "" {
		t.Errorf("the panel brings the bot back: %t, %v; it is held by %q", auto, err, w.slot())
	}
	if calls := w.outside.asked(); slices.ContainsFunc(calls, func(call string) bool {
		return strings.HasPrefix(call, "host.Stop") || strings.HasPrefix(call, "addon.Stop")
	}) {
		t.Errorf("the host was asked of addons it does not have: %v", calls)
	}
}

// What is left to do about the move is the admin's alone. A support operator reads the summary without the
// keys, and without the webhooks unless he is in the extended mode; neither he nor a key of the API changes it.
func TestTheMoveIsTheOwners(t *testing.T) {
	w := newMovedWorld(t)
	h := &handlers{d: Deps{AddonMove: v3migrate.NewDesk(v3migrate.NewMover(v3migrate.MoverDeps{Store: w.st, Now: w.now}), nil)}}
	for hidden, extended := range map[string]bool{"found": true, "found webhooks": false} {
		got, err := h.getAddonMigration(withSupportGrant(t.Context(), db.SupportGrant{Level: support.LevelChange, Extended: extended}), nil)
		if err != nil {
			t.Fatal(err)
		}
		if s := got.Body; strings.Join(s.Hidden, " ") != hidden || len(s.Found) != 0 || (len(s.Webhooks) == 1) != extended || len(s.Addons) != 3 {
			t.Errorf("extended %t: %+v", extended, s)
		}
	}
	for name, change := range map[string]func(ctx context.Context) error{
		"keys": func(ctx context.Context) error {
			_, err := h.decideAddonMigrationKeys(ctx, &addonMigrationKeysInput{})
			return err
		},
		"leftover": func(ctx context.Context) error {
			_, err := h.deleteAddonLeftover(ctx, &addonInstallInput{IID: "platega"})
			return err
		},
		"dismiss": func(ctx context.Context) error { _, err := h.dismissAddonMigration(ctx, nil); return err },
		"retry": func(ctx context.Context) error {
			_, err := h.retryAddonMigration(ctx, &addonMigrationRetryInput{})
			return err
		},
	} {
		for code, ctx := range map[string]context.Context{
			"session_only":   context.WithValue(t.Context(), keyAPIKey, db.ApiKey{Scope: "full"}),
			"support_denied": withSupportGrant(t.Context(), db.SupportGrant{Level: support.LevelChange, Extended: true}),
		} {
			var refused huma.StatusError
			if err := change(ctx); !errors.As(err, &refused) || refused.GetStatus() != http.StatusForbidden || refused.Error() != code {
				t.Errorf("%s: %v, want 403 %s", name, err, code)
			}
		}
	}
}
