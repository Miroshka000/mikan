package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3auth"
)

// An installation whose requests are slow has addonCallsAtOnce of them at work, on the addons'
// connections: the next is refused, its poll and the admin go on.
func TestAddonV3SlowCallsHoldNobodyElse(t *testing.T) {
	w := newV3World(t)
	ctx := context.Background()
	// Whoever holds the lock of the addon's store makes its writes wait.
	lock, err := w.st.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Rollback() }()
	if _, err := lock.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('mikan-addon-kv:' || $1::TEXT, 0))`, v3IID); err != nil {
		t.Fatal(err)
	}
	slow := make([]addonAnswer, addonCallsAtOnce)
	var wg sync.WaitGroup
	for i := range slow {
		wg.Go(func() { slow[i] = w.addon(http.MethodPut, fmt.Sprintf("/api/v1/addon/kv/k%d", i), "v") })
	}
	const waiting = `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted
		AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`
	for deadline := time.Now().Add(3 * time.Second); w.count(waiting) < addonCallsAtOnce; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the writes do not wait for the lock")
		}
	}
	if used := w.st.DB.Stats().InUse; used != 1 {
		t.Errorf("%d connections of the panel are taken, want the test's own", used)
	}
	expect(t, "the admin", w.admin(http.MethodGet, "/api/v1/users", ""), http.StatusOK, "")
	expect(t, "a poll", w.addon(http.MethodPost, addonInboxPath+"/poll", `{"lanes": ["control"], "max": 1, "wait_ms": 0}`), http.StatusOK, "")
	got := w.addon(http.MethodGet, "/api/v1/addon/kv", "")
	expect(t, "one more", got, http.StatusTooManyRequests, "rate_limited")
	if got.value != addonCallsLimit || got.retryAfter != "1" {
		t.Errorf("one more: value %q, Retry-After %q", got.value, got.retryAfter)
	}
	if err := lock.Rollback(); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	for i, a := range slow {
		if a.status >= http.StatusBadRequest {
			t.Errorf("write %d once the lock is free: %d %s", i, a.status, a.body)
		}
	}
	expect(t, "afterwards", w.addon(http.MethodGet, "/api/v1/addon/kv", ""), http.StatusOK, "")
}

// An addon that turns from degraded to ok and back with every report leaves a few lines an hour, the
// next of which counts the rest; the journal without the addons has what people did.
func TestAddonStatusFloodLeavesTheJournal(t *testing.T) {
	w := newV3World(t)
	w.exec(`INSERT INTO audit_log (ts, action, details) VALUES (1, 'auth.login_failed', '{"username":"x"}'), (1, 'auth.logout', NULL)`)
	bodies := []string{`{"status": "degraded", "code": "down"}`, `{"status": "ok"}`}
	const reports = 40
	for i := range reports {
		expect(t, "a report", w.addon(http.MethodPost, addonStatusPath, bodies[i%2]), http.StatusNoContent, "")
		w.clock.Add(int64(v3auth.ReportEvery / time.Second))
	}
	if n := w.count(`SELECT count(*) FROM audit_log WHERE action = 'addon.status'`); n != v3auth.ReportLines {
		t.Errorf("%d lines for %d changes, want %d", n, reports, v3auth.ReportLines)
	}
	w.clock.Add(int64(v3auth.ReportLinesEvery / time.Second))
	w.token = w.session(v3Peer, v3Bootstrap(1))
	expect(t, "an hour later", w.addon(http.MethodPost, addonStatusPath, bodies[0]), http.StatusNoContent, "")
	if line := lastAuditLine(t, w.st); !strings.Contains(line.Details.String, fmt.Sprintf(`"changes_not_noted":%d`, reports-v3auth.ReportLines)) {
		t.Errorf("the line does not count the changes left out: %s", line.Details.String)
	}

	type journal struct {
		Items []AuditEntry `json:"items"`
	}
	path := "/api/v1/audit?limit=200"
	all, people := decoded[journal](t, w.adminGet(path)), decoded[journal](t, w.adminGet(path+"&without_addons=true"))
	if len(people.Items) != 2 || people.Items[0].Action != "auth.logout" || people.Items[1].Action != "auth.login_failed" || len(all.Items) <= len(people.Items) {
		t.Errorf("without the addons: %+v of %d lines", people.Items, len(all.Items))
	}
}
