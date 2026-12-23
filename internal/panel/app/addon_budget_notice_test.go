package app

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/addons/egresslog"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
)

// A used-up budget is told of once a window, whoever asks how often, and after a restart of the panel
// too, as the mark is in the database. Each scope has its own; the two ways out share one; a budget
// that was never given is not used up.
func TestAddonBudgetIsToldOfOnce(t *testing.T) {
	l := newTrustLab(t, silentTelegram)
	l.queueNotices()
	l.approve(v3auth.SourceRegistry, "notes", v3trusttest.Notes, "2.0.0", v3trusttest.Key("beta"), v3auth.SlotCurrent)
	day := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	spent := func(scope, budget string, start time.Time, used int64) {
		l.exec(`INSERT INTO addon_budget_use (iid, scope, budget, window_start, used) VALUES ('notes', $1, $2, $3, $4)`, scope, budget, start.Unix(), used)
	}
	spent("users:write", "changes_per_day", day, 2)
	spent("org:write", "changes_per_day", day, 1)
	spent("users:write", "changes_per_day", day.AddDate(0, 0, 1), 2)
	spent("net/fetch", "egress_mib_per_day", day, 5)
	ctx := context.Background()
	call := func(scope string, start time.Time) {
		l.p.addonCallExhausted(ctx, v3auth.BudgetSpend{IID: "notes", Scope: scope, Budget: "changes_per_day", WindowStart: start})
	}
	for range 2 {
		call("users:write", day)
		call("org:write", day)
		call("users:grant", day) // nothing was given
		call("users:write", day.AddDate(0, 0, 1))
		l.p.addonEgressExhausted(ctx, egresslog.Exhaustion{IIDs: []string{"notes", "gone"}, Day: day})
		// The proxy's odometer comes later: the budget is the same.
		l.exec(`UPDATE addon_budget_use SET used = 9 WHERE scope = 'egress'`)
	}
	at := itoa(day.Unix())
	want := []string{"egress/egress_mib_per_day/" + at, "org:write/changes_per_day/" + at, "users:write/changes_per_day/" + at,
		"users:write/changes_per_day/" + itoa(day.AddDate(0, 0, 1).Unix())}
	var got []string
	for deadline := time.Now().Add(10 * time.Second); len(got) < len(want) && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		got = l.queued("addon-budget/")
	}
	for i, key := range got {
		got[i] = strings.TrimPrefix(key, "notice/addon-budget/notes/")
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("told of %q, want %q", got, want)
	}
	if marks := l.text(`SELECT count(*) FROM addon_budget_use WHERE notified_at IS NOT NULL`); marks != "4" {
		t.Errorf("%s marks", marks)
	}
}

func TestUsedBudgetText(t *testing.T) {
	day := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	calls := usedBudget{scope: "users:write", budget: "changes_per_day", start: day, end: day.AddDate(0, 0, 1)}
	out := usedBudget{scope: "egress", budget: "egress_mib_per_day", start: day, end: day.AddDate(0, 0, 1)}
	for _, c := range []struct {
		lang string
		b    usedBudget
		want string
	}{
		{"ru", calls, "📊 <b>Аддон исчерпал бюджет</b>\nАддон: crm\nБюджет: <code>changes_per_day</code> у права <code>users:write</code>. До 00:00 UTC панель такие вызовы отклоняет."},
		{"en", out, "📊 <b>An addon has used up its budget</b>\nAddon: crm\nIt has sent out and received its day's traffic (<code>egress_mib_per_day</code>). The panel lets nothing more of it out until 00:00 UTC."},
	} {
		if got := usedBudgetText(c.lang, "crm", c.b); got != c.want {
			t.Errorf("%s\nwant\n%s", got, c.want)
		}
	}
}
