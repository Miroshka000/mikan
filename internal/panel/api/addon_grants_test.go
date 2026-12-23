package api

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
)

const grantDay = 24 * 3600

// grantUsers is users:grant by sel with days and bytes a day, and one change of tariff.
func grantUsers(sel addonauth.Selector, days, bytes int64) map[string]v3store.StoredPermission {
	return map[string]v3store.StoredPermission{scopeUsersGrant: {Objects: []addonauth.Selector{sel},
		Limits: map[string]int64{"days_per_day": days, "bytes_per_day": bytes, "switches_per_day": 1}}}
}

func (w *v3World) usedOf(budget string) int64 {
	w.t.Helper()
	return w.count(`SELECT coalesce(sum(used), 0) FROM addon_budget_use WHERE budget = $1`, budget)
}

func (w *v3World) granted() int64 {
	w.t.Helper()
	return w.count(`SELECT count(*) FROM addon_events WHERE type = 'user.granted' AND data::JSONB->>'addon' = $1`, v3Ref)
}

// Each grant of users:grant spends what it gives: past the rest of the day 429 with Retry-After,
// past the whole day or without an amount 403, and a refused one changes and tells nothing (§4.6).
func TestAddonGrantsAnswerByTheirBudgets(t *testing.T) {
	const gib = int64(1) << 30
	w := newV3World(t)
	tariffs := map[int64]int64{}
	for _, days := range []int64{0, 5, 25, 31} {
		tariffs[days] = w.insertID(`INSERT INTO tariffs (name, duration_days, sort, created_at) VALUES ($1, $2, 99, 1) RETURNING id`, fmt.Sprintf("t%d", days), days)
	}
	pool := w.insertID(`INSERT INTO traffic_pools (name, created_at) VALUES ('g', 1) RETURNING id`)
	next := func(days int64) string { return fmt.Sprintf(`{"tariff_id": %d}`, tariffs[days]) }
	limit := func(mode string, n int64) string {
		if n == 0 {
			return fmt.Sprintf(`{"pools": [{"pool_id": %d, "mode": %q}]}`, pool, mode)
		}
		return fmt.Sprintf(`{"pools": [{"pool_id": %d, "mode": %q, "traffic_limit": %d}]}`, pool, mode, n)
	}
	gift := func(n int64) string { return fmt.Sprintf(`{"bytes": %d, "lifetime": "used"}`, n) }
	boost := func(more string) string { return `{"speed_mbps": 100000` + more + `}` }
	const reset = `UPDATE users SET used_down = %d WHERE id = $1`
	// Of a day of 30 days and 10 GiB the addon has spent 10 days and 4 GiB on another subscription.
	for _, c := range []struct {
		name, method, path, body string
		given                    string // what the subscription is before
		status                   int
		detail, value            string
		days, bytes              int64 // spent by the call
	}{
		{name: "days", method: http.MethodPost, path: "/extend", body: `{"days": 20}`, status: 200, days: 20},
		{name: "days past the rest", method: http.MethodPost, path: "/extend", body: `{"days": 21}`, status: 429, detail: "budget_exhausted", value: "days_per_day"},
		{name: "months past the day", method: http.MethodPost, path: "/extend", body: `{"months": 2}`, status: 403, detail: "budget_exhausted", value: "days_per_day"},
		{name: "days without an end", method: http.MethodPost, path: "/extend", body: `{"days": 1}`, given: `UPDATE users SET expires_at = NULL WHERE id = $1`, status: 409, detail: "no_term_end"},
		{name: "days of one turned off", method: http.MethodPost, path: "/extend", body: `{"days": 1}`, given: `UPDATE users SET status = 'disabled' WHERE id = $1`, status: 409, detail: "user_disabled"},
		{name: "traffic", method: http.MethodPost, path: "/grants", body: gift(6 * gib), status: 201, bytes: 6 * gib},
		{name: "traffic past the rest", method: http.MethodPost, path: "/grants", body: gift(6*gib + 1), status: 429, detail: "budget_exhausted", value: "bytes_per_day"},
		{name: "traffic past the day", method: http.MethodPost, path: "/grants", body: gift(10*gib + 1), status: 403, detail: "budget_exhausted", value: "bytes_per_day"},
		{name: "the next tariff", method: http.MethodPut, path: "/next-tariff", body: next(5), status: 200, days: 5},
		{name: "the next tariff past the rest", method: http.MethodPut, path: "/next-tariff", body: next(25), status: 429, detail: "budget_exhausted", value: "days_per_day"},
		{name: "the next tariff past the day", method: http.MethodPut, path: "/next-tariff", body: next(31), status: 403, detail: "budget_exhausted", value: "days_per_day"},
		{name: "an endless next tariff", method: http.MethodPut, path: "/next-tariff", body: next(0), status: 403, detail: "budget_exhausted", value: "days_per_day"},
		{name: "a group's limit", method: http.MethodPut, path: "/pools", body: limit("own", gib), status: 200, bytes: gib},
		{name: "a group's limit past the rest", method: http.MethodPut, path: "/pools", body: limit("own", 7*gib), status: 429, detail: "budget_exhausted", value: "bytes_per_day"},
		{name: "a group closed", method: http.MethodPut, path: "/pools", body: limit("closed", 0), status: 200},
		{name: "a group without a limit", method: http.MethodPut, path: "/pools", body: limit("unlimited", 0), status: 403, detail: "budget_exhausted", value: "bytes_per_day"},
		{name: "a boost", method: http.MethodPost, path: "/boost", body: boost(fmt.Sprintf(`, "volume_bytes": %d`, gib)), status: 200, bytes: gib},
		{name: "a boost of a time", method: http.MethodPost, path: "/boost", body: boost(`, "duration_minutes": 5`), status: 403, detail: "budget_exhausted", value: "bytes_per_day"},
		{name: "a reset", method: http.MethodPost, path: "/reset-traffic", given: fmt.Sprintf(reset, gib), status: 200, bytes: gib},
		{name: "a reset that would end paid traffic", method: http.MethodPost, path: "/reset-traffic", given: fmt.Sprintf(`WITH g AS (INSERT INTO traffic_grants (user_id, bytes, remaining, lifetime, source, created_at)
			VALUES ($1, 1, 1, 'period', 'purchase', 1)) `+reset, gib), status: 409, detail: "period_traffic"},
		{name: "a reset past the day", method: http.MethodPost, path: "/reset-traffic", given: fmt.Sprintf(reset, 11*gib), status: 403, detail: "budget_exhausted", value: "bytes_per_day"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w.exec(`DELETE FROM addon_budget_use`)
			w.exec(`DELETE FROM addon_events`)
			w.grant(grantUsers(addonauth.SelectorAll, 30, 10*gib), nil)
			first, user := w.addUser("first"), w.addUser("anna")
			w.exec(`UPDATE users SET speed_limit = 50 WHERE id = $1`, user)
			expect(t, "10 days before", w.addon(http.MethodPost, userPath(first)+"/extend", `{"days": 10}`), http.StatusOK, "")
			expect(t, "4 GiB before", w.addon(http.MethodPost, userPath(first)+"/grants", gift(4*gib)), http.StatusCreated, "")
			if c.given != "" {
				w.exec(c.given, user)
			}
			state := func() string {
				var s string
				if err := w.st.DB.QueryRow(`SELECT concat_ws('|', u.status, u.expires_at, u.used_down, (SELECT count(*) FROM traffic_grants g WHERE g.user_id = u.id),
					(SELECT count(*) FROM user_next_tariffs n WHERE n.user_id = u.id), (SELECT count(*) FROM user_pools p WHERE p.user_id = u.id),
					(SELECT count(*) FROM user_boosts b WHERE b.user_id = u.id)) FROM users u WHERE u.id = $1`, user).Scan(&s); err != nil {
					t.Fatal(err)
				}
				return s
			}
			before := state()
			got := w.addon(c.method, userPath(user)+c.path, c.body)
			if got.status != c.status || got.detail != c.detail || got.value != c.value || (got.retryAfter != "") != (c.status == http.StatusTooManyRequests) {
				t.Fatalf("%d %s, value %q, Retry-After %q: %s", got.status, got.detail, got.value, got.retryAfter, got.body)
			}
			if days, bytes := w.usedOf("days_per_day")-10, w.usedOf("bytes_per_day")-4*gib; days != c.days || bytes != c.bytes {
				t.Errorf("spent %d days and %d bytes, want %d and %d", days, bytes, c.days, c.bytes)
			}
			told := int64(2)
			if c.days+c.bytes > 0 {
				told++
			}
			if n := w.granted(); n != told {
				t.Errorf("%d events user.granted, want %d", n, told)
			}
			if c.status >= http.StatusBadRequest && state() != before {
				t.Errorf("refused, the subscription is %s, was %s", state(), before)
			}
		})
	}
}

// Twenty extensions of a day at once with ten days to give: ten are done, and the subscription has
// ten days more. The conflicts of their transactions neither spend nor extend twice.
func TestAddonGrantsAtOnce(t *testing.T) {
	const calls, days = 20, 10
	w := newV3World(t)
	w.grant(grantUsers(addonauth.SelectorAll, days, 0), nil)
	user := w.addUser("anna")
	expires := func() int64 { return w.count(`SELECT expires_at FROM users WHERE id = $1`, user) }
	before := expires()
	statuses := make([]int, calls)
	var wg sync.WaitGroup
	for i := range calls {
		wg.Go(func() {
			// The panel works on a few at once, and one that has waited long comes again, as an addon's does.
			for statuses[i] == 0 {
				if got := w.addon(http.MethodPost, userPath(user)+"/extend", `{"days": 1}`); got.value != addonCallsLimit {
					statuses[i] = got.status
				}
			}
		})
	}
	wg.Wait()
	done := map[int]int{}
	for _, s := range statuses {
		done[s]++
	}
	if done[http.StatusOK] != days || done[http.StatusTooManyRequests] != calls-days {
		t.Errorf("answers: %v", done)
	}
	if got := expires() - before; got != days*grantDay || w.usedOf("days_per_day") != days || w.granted() != days {
		t.Errorf("%d seconds more, %d days spent, %d events, want %d days", got, w.usedOf("days_per_day"), w.granted(), days)
	}
}

// By an event the addon does not learn why its grant was refused: a subscription turned off, one
// without an end, one deleted and one the event is not of answer alike (§4.1, И5).
func TestAddonGrantByAnEventTellsNoReason(t *testing.T) {
	w := newContractWorld(t)
	off, endless, gone, other := w.addUser("off"), w.addUser("endless"), w.addUser("gone"), w.addUser("other")
	for _, user := range []int64{off, endless, gone} {
		w.paid(user)
	}
	w.exec(`UPDATE users SET status = 'disabled' WHERE id = $1`, off)
	w.exec(`UPDATE users SET expires_at = NULL WHERE id = $1`, endless)
	items := w.polledEvents()
	if len(items) != 3 {
		t.Fatalf("the poll got %+v", items)
	}
	expect(t, "the admin deletes it", w.admin(http.MethodDelete, userPath(gone), ""), http.StatusNoContent, "")
	key := func(i int) string { return v3auth.EventKeyPrefix + string(items[i].ID) + ":0" }
	var first string
	for _, c := range []struct {
		name string
		user int64
		key  string
	}{{"turned off", off, key(0)}, {"without an end", endless, key(1)}, {"deleted", gone, key(2)}, {"not of the event", other, key(0)}} {
		got := w.addon(http.MethodPost, userPath(c.user)+"/extend", `{"days": 1}`, idempotencyHeader, c.key)
		expect(t, c.name, got, http.StatusNotFound, "object_denied")
		if first == "" {
			first = got.body
		}
		if got.body != first || got.retryAfter != "" {
			t.Errorf("%s is told apart: %s, another %s", c.name, got.body, first)
		}
	}
}

// Under users:moderate alone the panel sends the owner the new link when asked: the addon has none
// of it, nor of the owner.
func TestAddonReissueTellsTheOwner(t *testing.T) {
	w := newV3World(t)
	w.grant(map[string]v3store.StoredPermission{"users:moderate": {Objects: []addonauth.Selector{addonauth.SelectorAll}, Limits: map[string]int64{"actions_per_day": 5}}}, nil)
	tg := &newLinkBot{}
	w.outbox.Store(tg.outbox(t))
	user := w.linkSubscription("anna", 555, 0)
	got := w.addon(http.MethodPost, userPath(user)+"/reissue", `{"notify_telegram": true}`)
	expect(t, "the reissue", got, http.StatusOK, "")
	card, err := w.st.Q.GetUser(t.Context(), user)
	if err != nil {
		t.Fatal(err)
	}
	sent := tg.messages()
	if len(sent) != 1 || sent[0]["chat_id"] != float64(555) || !strings.Contains(fmt.Sprint(sent[0]["text"]), card.SubToken) {
		t.Errorf("sent to the owner: %v", sent)
	}
	if !strings.Contains(got.body, `"telegram_notified":true`) {
		t.Errorf("the addon does not hear that it went: %s", got.body)
	}
	for what, secret := range map[string]string{"the link": card.SubToken, "the name": "anna", "the account": strconv.Itoa(555)} {
		if strings.Contains(got.body, secret) {
			t.Errorf("the answer holds %s: %s", what, got.body)
		}
	}
}
