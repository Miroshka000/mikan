package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

// The housekeeping cuts what only grew: daily traffic after 400 days, the audit journal
// after 180; what is younger stays.
func TestMaintainCutsWhatOnlyGrows(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	if err := domain.Seed(ctx, h.st, h.now); err != nil {
		t.Fatal(err)
	}
	clock := func() time.Time { return h.now }
	tariffs, _ := h.st.Q.ListTariffs(ctx)
	u, err := domain.NewUsers(h.st, domain.NewPool(h.st, clock), noChanges{}, clock).Create(ctx, domain.CreateInput{Name: "a", TariffID: tariffs[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	today := h.now.Unix() / 86400
	for _, day := range []int64{today - 500, today - 401, today - 399, today - 1} {
		if err := h.st.Q.AddTrafficDaily(ctx, db.AddTrafficDailyParams{UserID: u.ID, Day: day, Up: 1, Down: 1}); err != nil {
			t.Fatal(err)
		}
	}
	// The nodes' days go with the users' days.
	for _, day := range []int64{today - 500, today - 399} {
		if _, err := h.st.DB.ExecContext(ctx, "INSERT INTO node_traffic_daily(node_id,day,up,down) VALUES (1,$1,1,1)", day); err != nil {
			t.Fatal(err)
		}
	}
	for _, age := range []time.Duration{200 * 24 * time.Hour, 181 * 24 * time.Hour, 179 * 24 * time.Hour, time.Hour} {
		if _, err := h.st.Q.InsertAudit(ctx, db.InsertAuditParams{Ts: h.now.Add(-age).Unix(), Action: "test"}); err != nil {
			t.Fatal(err)
		}
	}

	h.p.maintain(ctx)

	var days, entries int
	if err := h.st.DB.QueryRow("SELECT count(*) FROM traffic_daily").Scan(&days); err != nil || days != 2 {
		t.Fatalf("daily traffic rows: %d %v, want the two within 400 days", days, err)
	}
	if err := h.st.DB.QueryRow("SELECT count(*) FROM node_traffic_daily").Scan(&days); err != nil || days != 1 {
		t.Fatalf("daily node traffic rows: %d %v, want the one within 400 days", days, err)
	}
	if err := h.st.DB.QueryRow("SELECT count(*) FROM audit_log WHERE action = 'test'").Scan(&entries); err != nil || entries != 2 {
		t.Fatalf("audit rows: %d %v, want the two within 180 days", entries, err)
	}
}

// The housekeeping sweeps what addons v3 keep past its term: the answers of keys (§6.7), the
// windows of budgets that ended over a day ago (§4.6), tokens and interactions an hour after
// their end (§5.1, §4.7) and what an interaction or a slot opened (§4.7). What is live stays,
// and so does an object the installation made (own, without an end).
func TestMaintainSweepsAddonsV3(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := h.st.DB.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	exec(`INSERT INTO addon_manifests (sha256, body, ref, version, created_at)
		VALUES (encode(sha256('{}'::bytea), 'hex'), '{}', 'local/inst1', '1.0.0', 1)`)
	exec(`INSERT INTO addon_installs (iid, ref, tier, protocol, version, digest, manifest_sha256, source_kind, state, created_at, updated_at)
		VALUES ('inst1', 'local/inst1', 'local', 3, '1.0.0', 'sha256:build', encode(sha256('{}'::bytea), 'hex'), 'local', 'running', 1, 1)`)
	// Each row carries its label in a text column: the key, the scope, the digest, the account,
	// the object.
	const (
		answer      = `INSERT INTO addon_idempotency (iid, key, request_sha256, status, body, created_at, expires_at) VALUES ('inst1', $1, repeat('0', 64), 200, '', 1, $2)`
		window      = `INSERT INTO addon_budget_use (iid, scope, budget, window_start, used) VALUES ('inst1', $1, 'changes_per_day', $2, 1)`
		token       = `INSERT INTO addon_tokens (hash, iid, epoch, digest, addr, created_at, expires_at) VALUES (encode(sha256(convert_to($1, 'UTF8')), 'hex'), 'inst1', 1, $1, '172.30.0.5', 1, $2)`
		interaction = `INSERT INTO addon_interactions (hash, iid, account, tg_id, source, created_at, expires_at) VALUES (encode(sha256(convert_to($1, 'UTF8')), 'hex'), 'inst1', $1, 7, 'bot', 1, $2)`
		opened      = `INSERT INTO addon_object_access (iid, kind, object_id, source, expires_at) VALUES ('inst1', 'user', $1, 'interaction', $2)`
	)
	type row struct {
		insert, label string
		at            time.Time
		stays         bool
	}
	day := 24 * time.Hour
	today := h.now.UTC().Truncate(day)
	rows := []row{
		{answer, "answer-expired", h.now.Add(-time.Minute), false},
		{answer, "answer-live", h.now.Add(time.Hour), true},
		{window, "window-of-a-month-ago", today.Add(-30 * day), false},
		{window, "window-of-two-days-ago", today.Add(-2 * day), false},
		{window, "window-of-yesterday", today.Add(-day), true},
		{window, "window-of-today", today, true},
		{token, "token-of-a-past-epoch", h.now.Add(-9 * day), false},
		{token, "token-expired-just-now", h.now.Add(-10 * time.Minute), true},
		{interaction, "interaction-expired", h.now.Add(-2 * time.Hour), false},
		{interaction, "interaction-expired-just-now", h.now.Add(-10 * time.Minute), true},
		{opened, "object-of-an-ended-interaction", h.now.Add(-time.Minute), false},
		{opened, "object-of-a-live-interaction", h.now.Add(time.Minute), true},
	}
	for _, r := range rows {
		exec(r.insert, r.label, r.at.Unix())
	}
	exec(`INSERT INTO addon_object_access (iid, kind, object_id, source, expires_at) VALUES ('inst1', 'user', 'object-own', 'own', NULL)`)

	h.p.maintain(ctx)

	rows = append(rows, row{label: "object-own", stays: true})
	for _, r := range rows {
		var n int
		err := h.st.DB.QueryRowContext(ctx, `SELECT count(*) FROM (SELECT key AS label FROM addon_idempotency
			UNION ALL SELECT scope FROM addon_budget_use UNION ALL SELECT digest FROM addon_tokens
			UNION ALL SELECT account FROM addon_interactions UNION ALL SELECT object_id FROM addon_object_access) kept
			WHERE label = $1`, r.label).Scan(&n)
		if err != nil {
			t.Fatal(err)
		}
		if (n == 1) != r.stays {
			t.Errorf("%s: %d rows after the housekeeping, want it to stay: %v", r.label, n, r.stays)
		}
	}
}

// The housekeeping forgets what addons leave whatever protocol they speak: values past their term,
// updates of the bot no addon took for a day, events older than a week; and it marks how far
// the feed is gone, for the addons of v3 that fell behind.
func TestMaintainForgetsWhatAddonsLeave(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := h.st.DB.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	day := 24 * time.Hour
	exec(`INSERT INTO addon_kv (addon_id, key, value, version, updated_at, expires_at)
		VALUES ('a', 'past', '', 1, 1, $1), ('a', 'live', '', 1, 1, $1 + 1), ('a', 'kept', '', 1, 1, NULL)`, h.now.Unix())
	exec(`INSERT INTO addon_updates (update_id, body, created_at) VALUES (1, '{}', $1), (2, '{}', $2)`, h.now.Add(-25*time.Hour).Unix(), h.now.Add(-23*time.Hour).Unix())
	exec(`INSERT INTO addon_events (type, data, created_at) VALUES ('node.up', '{}', $1), ('node.up', '{}', $2)`, h.now.Add(-8*day).Unix(), h.now.Add(-6*day).Unix())

	h.p.maintain(ctx)

	var got string
	if err := h.st.DB.QueryRowContext(ctx, `SELECT concat_ws(' ', (SELECT string_agg(key, ',' ORDER BY key) FROM addon_kv),
		(SELECT string_agg(update_id::TEXT, ',') FROM addon_updates), (SELECT count(*) FROM addon_events),
		(SELECT min(id) FROM addon_events) - (SELECT pruned_upto FROM addon_feed_state))`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if want := "kept,live 2 1 1"; got != want {
		t.Errorf("the housekeeping leaves %q, want %q: the values, the updates, the events, and how far past the mark they begin", got, want)
	}
}

// The housekeeping's round moves the lifecycle on: a waiting term keeps its whole term, a
// next tariff takes over from a term that ends before the next round, and an inactive
// subscription goes by the admin's rules, only once they are on.
func TestMaintainMovesTheLifecycleOn(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	if err := domain.Seed(ctx, h.st, h.now); err != nil {
		t.Fatal(err)
	}
	tariffs, _ := h.st.Q.ListTariffs(ctx)
	yes := true
	waits, err := h.p.users.Create(ctx, domain.CreateInput{Name: "waits", TariffID: tariffs[1].ID, StartsOnConnect: &yes})
	if err != nil {
		t.Fatal(err)
	}
	next, err := h.p.users.Create(ctx, domain.CreateInput{Name: "next", TariffID: tariffs[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.p.users.SetNextTariff(ctx, next.ID, domain.NextTariff{TariffID: tariffs[2].ID}); err != nil {
		t.Fatal(err)
	}
	gone, err := h.p.users.Create(ctx, domain.CreateInput{Name: "gone", TariffID: tariffs[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.DB.ExecContext(ctx, "UPDATE users SET expires_at = $1 WHERE id = $2", h.now.Add(-60*24*time.Hour).Unix(), gone.ID); err != nil {
		t.Fatal(err)
	}

	h.advance(30*24*time.Hour - 5*time.Minute)
	h.p.maintain(ctx)
	if u, _ := h.p.users.Get(ctx, waits.ID); u.ExpiresAt.Int64 != h.now.Add(30*24*time.Hour).Unix() {
		t.Fatalf("the waiting term ends %v, want its whole term from now", u.ExpiresAt)
	}
	if u, _ := h.p.users.Get(ctx, next.ID); u.TariffID.Int64 != tariffs[2].ID {
		t.Fatalf("the next tariff did not take over: %+v", u)
	}
	if _, err := h.p.users.Get(ctx, gone.ID); err != nil {
		t.Fatalf("removed with the rules off: %v", err)
	}
	if err := settings.Set(ctx, h.p.Settings, domain.KeyLifecycle, domain.Lifecycle{Carry: domain.DefaultLifecycle.Carry, Removal: domain.RemovalRules{On: true, Days: 30}}); err != nil {
		t.Fatal(err)
	}
	h.p.maintain(ctx)
	if _, err := h.p.users.Get(ctx, gone.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("an inactive subscription is still there: %v", err)
	}
}

// The journal is readable page by page, newest first, by the session only: it holds the
// admins' addresses.
func TestAuditJournalOverHTTP(t *testing.T) {
	k := newKeyHarness(t)
	for i := 0; i < 5; i++ {
		if _, err := k.st.Q.InsertAudit(context.Background(), db.InsertAuditParams{Ts: k.now.Unix() + int64(i), Action: "test." + strconv.Itoa(i)}); err != nil {
			t.Fatal(err)
		}
	}
	type page struct {
		Items []struct {
			ID     int64  `json:"id"`
			Action string `json:"action"`
		} `json:"items"`
		Next int64 `json:"next"`
	}
	get := func(query string) page {
		t.Helper()
		resp, body := k.do(http.MethodGet, k.api+"/audit"+query, nil, nil)
		var p page
		if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &p) != nil {
			t.Fatalf("audit%s: %d %s", query, resp.StatusCode, body)
		}
		return p
	}
	first := get("?limit=3")
	if len(first.Items) != 3 || first.Items[0].Action != "test.4" || first.Next == 0 || first.Items[0].ID <= first.Items[1].ID {
		t.Fatalf("first page: %+v", first)
	}
	second := get("?limit=3&before=" + strconv.FormatInt(first.Next, 10))
	if len(second.Items) != 3 || second.Items[0].ID >= first.Next {
		t.Fatalf("second page: %+v", second)
	}
	if len(get("?limit=200").Items) < 5 {
		t.Fatal("the journal is missing entries")
	}
	for _, key := range []string{k.read, k.full} {
		if resp, body := k.asKey(key, http.MethodGet, "/audit", nil); resp.StatusCode != http.StatusForbidden || !strings.Contains(string(body), "session_only") {
			t.Fatalf("an API key reads the journal: %d %s", resp.StatusCode, body)
		}
	}
}
