package v3migrate

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

// newOutcomeWorld is a panel whose move is over: the bot went over, tribute did not, the shop of a source
// stopped with a key of the API in its data, and platega had been gone long before with its settings left.
func newOutcomeWorld(t *testing.T) (*runnerWorld, *Desk) {
	t.Helper()
	w := newRunnerWorld(t)
	w.botOfV2("telegram", rightsOfBot...)
	w.saved("tribute", `{"enabled": true, "values": {"api_key": "tribute-key"}}`)
	w.saved("platega", `{"enabled": true, "values": {"secret": "platega-key"}}`)
	w.manifests["tribute"] = v3trusttest.Doc{"secrets": v3trusttest.Doc{}}
	shop := w.shop()
	w.exec(`INSERT INTO addon_origins (addon_id, source_id) VALUES ('shop', $1)`, w.source("github.com/acme/addons", ""))
	w.exec(`INSERT INTO addon_cursors (addon_id, last_id, updated_at) VALUES ('shop', 0, 1)`)
	w.exec(`INSERT INTO addon_community (addon_id, repo, key) VALUES ('shop', 'github.com/acme/shop', '')`)
	w.exec(`INSERT INTO users (id, name, sub_token, period_start, created_at, updated_at) VALUES (7, 'u', 'token-of-u', 0, 0, 0)`)
	w.exec(`INSERT INTO addon_grant_keys (addon_id, key, user_id, result, created_at) VALUES ('shop', 'k', 7, '', 1)`)
	w.host(w.planOf('a', []string{"telegram", "tribute"}, nil, shop))
	w.round(false)
	return w, NewDesk(w.mover, w.r)
}

func (w *runnerWorld) summary(d *Desk) Summary {
	w.t.Helper()
	s, err := d.Summary(w.t.Context())
	if err != nil {
		w.t.Fatal(err)
	}
	return s
}

func (s Summary) lines() string {
	var out []string
	for _, a := range s.Addons {
		out = append(out, strings.TrimSpace(fmt.Sprintf("%s %s %s", a.IID, a.Outcome, a.Code)))
	}
	return strings.Join(out, ", ")
}

// The summary tells of each addon, key and webhook the runs met, and how far the move is.
func TestTheSummaryOfTheMove(t *testing.T) {
	w := newRunnerWorld(t)
	d := NewDesk(w.mover, w.r)
	want(t, "with nothing to move", string(w.summary(d).Progress), "none")
	w.botOfV2("shop", "bot")
	want(t, "before the panel has looked", string(w.summary(d).Progress), "running")
	want(t, "without a host", string(w.summary(NewDesk(w.mover, nil)).Progress)+" "+w.summary(NewDesk(w.mover, nil)).Code, "waiting_host host_outdated")
	w.round(false)
	want(t, "without a plan", string(w.summary(d).Progress), "waiting_host")
	if err := d.Dismiss(t.Context()); !errors.Is(err, v3auth.ErrMigrationPending) {
		t.Errorf("a move under way is dismissed: %v", err)
	}

	w, d = newOutcomeWorld(t)
	s := w.summary(d)
	want(t, "the addons", s.lines(), "platega leftover, shop stopped, telegram moved, tribute failed secret_not_declared")
	if s.Progress != ProgressDone || s.FromRelease != "0.5.3.1" || s.Release != "3.0.0" || !s.OldBackups || s.Dismissed || s.FinishedAt.IsZero() {
		t.Errorf("the summary is %+v", s)
	}
	if len(s.Found) != 1 || s.Found[0].IID != "shop" || s.Found[0].Key.Name != "shop" || !s.Found[0].Key.Undecided() {
		t.Errorf("found %+v", s.Found)
	}
	if len(s.Webhooks) != 2 || s.Webhooks[0].IID != "shop" || !s.Webhooks[1].Unresolved {
		t.Errorf("the webhooks are %+v", s.Webhooks)
	}
}

// The summary closes once no key waits, stays closed while an addon fails again, and opens again for one that
// has gone over since.
func TestDismissTheSummary(t *testing.T) {
	w, d := newOutcomeWorld(t)
	ctx := t.Context()
	if err := d.Dismiss(ctx); !errors.Is(err, ErrKeysUndecided) {
		t.Fatalf("with a key that waits: %v", err)
	}
	if w.summary(d).Dismissed {
		t.Error("the refused dismissal holds")
	}
	if err := d.Decide(ctx, Decision{Keep: []int64{w.summary(d).Found[0].ID}}, 1); err != nil {
		t.Fatal(err)
	}
	if err := d.Dismiss(ctx); err != nil || !w.summary(d).Dismissed {
		t.Fatalf("dismissed %t: %v", w.summary(d).Dismissed, err)
	}
	w.now = w.now.Add(time.Hour)
	w.host(w.planOf('b', []string{"tribute"}, nil))
	w.round(false)
	if s := w.summary(d); !s.Dismissed {
		t.Errorf("the same failure opens it again: %s", s.lines())
	}
	delete(w.manifests, "tribute")
	w.host(w.planOf('c', []string{"tribute"}, nil))
	w.round(false)
	if s := w.summary(d); s.Dismissed || !strings.Contains(s.lines(), "tribute moved") {
		t.Errorf("dismissed %t with %s", s.Dismissed, s.lines())
	}
}

// A decision goes by what was found: it holds for the key wherever it was, and an id that is of no key changes
// nothing.
func TestDecideOnTheKeysFound(t *testing.T) {
	w, d := newOutcomeWorld(t)
	shop := w.summary(d).Found[0].ID
	add := func(iid, kind, key string) (id int64) {
		row := w.st.DB.QueryRow(`INSERT INTO addon_found_credentials (iid, source, kind, key_prefix, key_name, api_key_id, count, decision, found_at)
			VALUES ($1, 'kv', $2, $3, $3, (SELECT id FROM api_keys WHERE name = $3), 1, CASE WHEN $2 = 'api_key' THEN 'pending' ELSE '' END, 1) RETURNING id`, iid, kind, key)
		if err := row.Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	w.exec(`INSERT INTO api_keys (admin_id, name, prefix, hash, scope, created_at) VALUES (1, 'other', 'mk_other', 'h1', 'read', 1), (1, 'mine', 'mk_mine', 'h2', 'full', 1)`)
	twin, other, token := add("telegram", "api_key", "shop"), add("shop", "api_key", "other"), add("shop", "bot_token", "")
	state := func() string {
		return w.text(`SELECT concat_ws(' / ', (SELECT string_agg(name, ' ' ORDER BY id) FROM api_keys),
			(SELECT string_agg(decision, ' ' ORDER BY id) FROM addon_found_credentials WHERE kind = 'api_key'))`)
	}
	const before = "shop other mine / pending pending pending"
	for name, c := range map[string]struct {
		x    Decision
		want error
	}{
		"an id nobody has":         {Decision{Revoke: []int64{shop, 1 << 40}}, v3auth.ErrNotFound},
		"the bot's token":          {Decision{Keep: []int64{token}}, v3auth.ErrNotFound},
		"one key revoked and kept": {Decision{Revoke: []int64{shop}, Keep: []int64{twin}}, ErrDecidedTwice},
		"nothing at all":           {Decision{}, nil},
	} {
		if err := d.Decide(t.Context(), c.x, 1); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
		want(t, name, state(), before)
	}
	if err := d.Decide(t.Context(), Decision{Revoke: []int64{twin}, Keep: []int64{other}}, 1); err != nil {
		t.Fatal(err)
	}
	want(t, "the keys", state(), "other mine / revoked revoked kept")
	want(t, "the journal", w.text(`SELECT string_agg(concat_ws(' ', admin_id, details::JSONB->>'name', details::JSONB->>'decision'), ', ' ORDER BY id) FROM audit_log
		WHERE action = 'credential.found' AND target_type = 'api_key'`), "1 shop revoked, 1 other kept")
	if err := d.Decide(t.Context(), Decision{Revoke: []int64{shop}}, 1); err != nil {
		t.Errorf("a key that is gone already: %v", err)
	}
}

// A key deleted on its own page needs no decision.
func TestADeletedKeyNeedsNoDecision(t *testing.T) {
	w, d := newOutcomeWorld(t)
	w.exec(`DELETE FROM api_keys`)
	if f := w.summary(d).Found[0]; f.Key.Undecided() || f.Key.Live {
		t.Errorf("found %+v", f)
	}
	if err := d.Dismiss(t.Context()); err != nil {
		t.Error(err)
	}
}

func (w *runnerWorld) remove(d *Desk, iid string) error {
	return w.st.Tx(w.t.Context(), func(q *db.Queries) error { return d.Remove(w.t.Context(), q, iid, 1) })
}

// left is how many rows v1 and v2 left of iid by table, its KV last.
func (w *runnerWorld) left(iid string) string {
	return w.text(`SELECT concat_ws(' ', (SELECT count(*) FROM addon_grants WHERE addon_id = $1), (SELECT count(*) FROM addon_origins WHERE addon_id = $1),
		(SELECT count(*) FROM addon_community WHERE addon_id = $1), (SELECT count(*) FROM addon_cursors WHERE addon_id = $1),
		(SELECT count(*) FROM addon_grant_keys WHERE addon_id = $1), (SELECT count(*) FROM settings WHERE key = 'addon.' || $1::TEXT),
		(SELECT count(*) FROM addon_kv WHERE addon_id = $1))`, iid)
}

// A stopped addon that is removed leaves its KV alone, for the 30 days, and lets its source go.
func TestRemoveAStoppedAddon(t *testing.T) {
	w, d := newOutcomeWorld(t)
	want(t, "before", w.left("shop"), "1 1 1 1 1 0 1")
	if n, err := d.KVBytes(t.Context(), "shop"); err != nil || n == 0 {
		t.Errorf("the shop keeps %d bytes: %v", n, err)
	}
	w.exec(`UPDATE addon_migrations SET kv_scanned_at = NULL WHERE iid = 'shop'`)
	if err := w.remove(d, "shop"); !errors.Is(err, v3auth.ErrMigrationPending) {
		t.Errorf("removed with the panel's credentials in its KV, perhaps: %v", err)
	}
	w.exec(`UPDATE addon_migrations SET kv_scanned_at = 1 WHERE iid = 'shop'`)
	if err := w.remove(d, "shop"); err != nil {
		t.Fatal(err)
	}
	want(t, "after", w.left("shop"), "0 0 0 0 0 0 1")
	want(t, "the outcome", w.outcome("shop"), "removed")
	w.exec(`DELETE FROM addon_sources`)
	if err := w.remove(d, "shop"); !errors.Is(err, v3auth.ErrNotFound) {
		t.Errorf("removed again: %v", err)
	}
	sweep := func(after time.Duration) {
		if err := v3store.Sweep(t.Context(), w.st.Q, w.now.Add(after)); err != nil {
			t.Fatal(err)
		}
	}
	sweep(v3store.RemovedKeep - time.Hour)
	want(t, "within the 30 days", w.left("shop"), "0 0 0 0 0 0 1")
	sweep(v3store.RemovedKeep + time.Hour)
	want(t, "past them", w.left("shop")+" "+w.stood("shop"), "0 0 0 0 0 0 0 none")
	if traces, err := w.mover.Traces(t.Context()); err != nil || len(traces) != 0 {
		t.Errorf("traces %v: %v", traces, err)
	}
}

// An addon that did not go over is removed too: an adapter leaves its name free and its provider's calls
// nowhere to come to, a bot keeps its KV for the 30 days under a row of its own.
func TestRemoveAnAddonThatDidNotGoOver(t *testing.T) {
	w, d := newOutcomeWorld(t)
	list, err := d.Unmoved(t.Context(), "")
	if err != nil || len(list) != 2 || list[1].Code != CodeSecretNotDeclared || list[1].Install.Ref != "getmikan/tribute" || list[1].Install.Tier != "official" ||
		list[0].Install.SourceTitle != "a source" {
		t.Fatalf("the addons without a version of v3: %+v, %v", list, err)
	}
	if err := w.remove(d, "tribute"); err != nil {
		t.Fatal(err)
	}
	want(t, "the adapter", w.left("tribute")+" "+w.stood("tribute")+" "+w.outcome("tribute"), "0 0 0 0 0 0 0 none removed")
	if known, err := w.st.Q.IsAddonPaymentKnown(t.Context(), "tribute"); err != nil || known {
		t.Errorf("a webhook to the removed adapter is to come again: %t, %v", known, err)
	}
	w.round(false)
	want(t, "the mark", string(w.mark().Installs["tribute"].Outcome), "stopped")
	if w.hasPlan() {
		t.Error("the plan of nothing that failed is still there")
	}

	// The pair of the second is the shop's, which is why it did not go over.
	for iid, ref := range map[string]string{"lost": "local/lost", "twin": "legacy/twin"} {
		w.botOfV2(iid, "bot")
		w.exec(`INSERT INTO addon_migrations (iid, run_id, outcome, code, protocol, kv_scanned_at, at) SELECT $1, max(id), 'failed', 'iid_taken', 2, 1, 1 FROM addon_migration_runs`, iid)
		if iid == "twin" {
			w.exec(`UPDATE addon_installs SET ref = 'local/twin' WHERE iid = 'shop'`)
		}
		if err := w.remove(d, iid); err != nil {
			t.Fatal(err)
		}
		want(t, iid, w.left(iid)+" "+w.text(`SELECT concat_ws(' ', ref, state) FROM addon_installs WHERE iid = $1`, iid), "0 0 0 0 0 0 1 "+ref+" removed")
	}
	for _, iid := range []string{"telegram", "platega", "nobody"} {
		if err := w.remove(d, iid); !errors.Is(err, v3auth.ErrNotFound) {
			t.Errorf("%s is removed as an addon of v2: %v", iid, err)
		}
	}
}

// Only the settings of an adapter that was gone before the move are deleted as left over.
func TestDropTheSettingsLeftOver(t *testing.T) {
	w, d := newOutcomeWorld(t)
	for _, iid := range []string{"telegram", "tribute", "shop", "nobody"} {
		before := w.snapshot()
		if err := d.DropLeftover(t.Context(), iid, 1); !errors.Is(err, v3auth.ErrNotFound) {
			t.Errorf("%s: %v", iid, err)
		}
		w.wantSame(before)
	}
	touched := settings.Generation()
	if err := d.DropLeftover(t.Context(), "platega", 1); err != nil {
		t.Fatal(err)
	}
	if settings.Generation() == touched {
		t.Error("the caches of the settings are not told")
	}
	want(t, "platega", w.left("platega")+" "+w.outcome("platega"), "0 0 0 0 0 0 0 removed")
	if strings.Contains(w.text(`SELECT string_agg(details::TEXT, ' ') FROM audit_log`), "platega-key") {
		t.Error("the journal has the provider's key")
	}
}

// Another try needs a host, and is of an addon that failed.
func TestTryAgainByTheAdmin(t *testing.T) {
	w, d := newOutcomeWorld(t)
	if err := NewDesk(w.mover, nil).Retry(t.Context(), ""); !errors.Is(err, v3auth.ErrHostOutdated) {
		t.Errorf("without a host: %v", err)
	}
	if err := d.Retry(t.Context(), "shop"); !errors.Is(err, v3auth.ErrNotFound) {
		t.Errorf("one that stopped: %v", err)
	}
	if err := errors.Join(d.Retry(t.Context(), "tribute"), d.Retry(t.Context(), "")); err != nil || len(w.r.pressed) != 1 {
		t.Errorf("one that failed: %v, %d presses", err, len(w.r.pressed))
	}
}
