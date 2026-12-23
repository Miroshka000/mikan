package api

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/reach"
)

// bodyUnits are the units of windowed budgets reckoned from what a call gives, never one a
// call: an operation that spends them carries mark.Budget, which closes it for now.
var bodyUnits = []string{"days", "bytes", "tariff_switches", "minor_currency", "recipients", "MiB"}

// A new windowed budget is either a counter of calls or reckoned from the body: left in
// neither list it would be spent by no call at all.
func TestEveryCountedBudgetIsCallOrBody(t *testing.T) {
	for _, name := range slices.Sorted(maps.Keys(spec.Budgets)) {
		b := spec.Budgets[name]
		if _, counted := v3auth.BudgetWindows[b.Window]; !counted || b.Kind != "" {
			continue
		}
		if slices.Contains(callUnits, b.Unit) == slices.Contains(bodyUnits, b.Unit) {
			t.Errorf("budget %s: unit %q is in both or neither of callUnits and bodyUnits", name, b.Unit)
		}
	}
}

// A call spends one unit of its scope's counters and nothing of days, bytes or tariff
// switches: one unit of those a call would let one reset or extension give a whole volume
// for one byte (§4.6).
func TestAddonSpendsCountersOnly(t *testing.T) {
	p := v3auth.Principal{IID: "i", Tier: addonauth.TierCommunity, Grant: addonauth.Grant{
		"users:grant":    {Limits: map[string]int64{"days_per_day": 30, "bytes_per_day": 1 << 30, "switches_per_day": 5}},
		"users:moderate": {Limits: map[string]int64{"actions_per_day": 7}},
		"users:create":   {Limits: map[string]int64{"users_per_day": 3}},
	}}
	now := time.Unix(1_800_000_000, 0)
	if got := addonSpends(p, "users:grant", now); len(got) != 0 {
		t.Errorf("users:grant spends per call: %+v", got)
	}
	for scope, budget := range map[string]string{"users:moderate": "actions_per_day", "users:create": "users_per_day"} {
		got := addonSpends(p, scope, now)
		if len(got) != 1 || got[0].Scope != scope || got[0].Budget != budget || got[0].Amount != 1 || got[0].Limit != p.Grant[scope].Limits[budget] {
			t.Errorf("%s spends %+v, want one %s of its own", scope, got, budget)
		}
	}
}

// A refusal before any work outside the panel gives the unit back; one after the handler
// started such work (a node's probe) keeps it, the same key paying again on a retry.
func TestAddonRefusalRefundsUnlessWorkStarted(t *testing.T) {
	w := newAddonWorld(t)
	authz := []string{"Authorization", bearerAccess + testAccess}
	patch := func(key string) addonAnswer {
		return call(w.addon, http.MethodPatch, "/api/v1/users/7", `{"name":"a"}`, append(authz, idempotencyHeader, key)...)
	}
	used := func() int64 { return w.budgets.used["users:write changes_per_day"] }
	w.updateUser = func(context.Context) error { return huma.Error409Conflict("nothing_started") }
	expect(t, "refused before any work", patch("r1"), http.StatusConflict, "nothing_started")
	if used() != 0 {
		t.Fatalf("used %d after a refusal before any work, want 0", used())
	}
	w.updateUser = func(ctx context.Context) error {
		markOutsideWork(ctx)
		return huma.Error429TooManyRequests("probe_limited")
	}
	expect(t, "refused past a probe", patch("r2"), http.StatusTooManyRequests, "probe_limited")
	if used() != 1 {
		t.Fatalf("used %d after a refusal past a probe, want 1", used())
	}
	markOutsideWork(context.Background()) // outside an addon's call: nothing to flag, no panic
}

// Reach's refusals that send nothing (a bad host, a busy lock) give the units back; a refusal
// past a request that went out to Globalping does not.
func TestCheckTCPMarksOnlyWorkSent(t *testing.T) {
	release := make(chan struct{})
	reached := make(chan struct{}, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached <- struct{}{}
		<-release
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	letGo := sync.OnceFunc(func() { close(release) })
	defer letGo()
	h := &handlers{d: Deps{Reach: reach.New(srv.URL, srv.Client(), time.Now)}}
	marked := func(host string, ports []int) (bool, error) {
		flag := new(atomic.Bool)
		_, err := h.checkTCP(context.WithValue(context.Background(), keyOutsideWork, flag), host, ports)
		return flag.Load(), err
	}
	if m, err := marked("example.com", nil); m || !errors.Is(err, reach.ErrHost) {
		t.Fatalf("no ports: marked %v, %v", m, err)
	}
	sent := make(chan bool, 1)
	go func() {
		m, _ := marked("example.com", []int{22})
		sent <- m
	}()
	<-reached
	if m, err := marked("example.org", []int{22}); m || !errors.Is(err, reach.ErrBusy) {
		t.Fatalf("busy: marked %v, %v", m, err)
	}
	letGo()
	if !<-sent {
		t.Fatal("refused past a sent request: not marked")
	}
}

// The answer kept for a key goes out by the grant of now: a class that is closed since is cut out
// of it (§6.4, §6.7).
func TestAddonV3ReplayIsCutAnew(t *testing.T) {
	w := newV3World(t)
	w.grant(writeUsers(10), nil)
	path := fmt.Sprintf("/api/v1/users/%d", w.addUser("anna"))
	key := []string{idempotencyHeader, "job:1:0"}
	first := w.addon(http.MethodPatch, path, `{"name":"vera"}`, key...)
	expect(t, "the first", first, http.StatusOK, "")
	if again := w.addon(http.MethodPatch, path, `{"name":"vera"}`, key...); again.body != first.body {
		t.Errorf("again: %s, want %s", again.body, first.body)
	}
	// As a wider grant would have kept it.
	w.exec(`UPDATE addon_idempotency SET body = convert_to(jsonb_set(convert_from(body, 'UTF8')::JSONB, '{name}', '"vera"')::TEXT, 'UTF8')`)
	again := w.addon(http.MethodPatch, path, `{"name":"vera"}`, key...)
	if again.status != http.StatusOK || strings.Contains(again.body, "vera") || !strings.Contains(again.body, `"id"`) {
		t.Errorf("again after the grant is narrowed: %d %s", again.status, again.body)
	}
}

// An action over the real handlers: a campaign made while the panel loses its answer is one, its
// key says so, and its line of the journal is the handler's.
func TestAddonV3CampaignIsMadeOnce(t *testing.T) {
	w := newV3World(t)
	w.grant(map[string]v3store.StoredPermission{"campaigns:write": over(addonauth.SelectorOwn, fiveChanges)}, nil)
	w.gate.Idempotency = deafKeys{w.gate.Idempotency}
	key := []string{idempotencyHeader, "itx:1:0"}
	expect(t, "the first", w.addon(http.MethodPost, "/api/v1/campaigns", `{"name":"spring"}`, key...), http.StatusCreated, "")
	expect(t, "again", w.addon(http.MethodPost, "/api/v1/campaigns", `{"name":"spring"}`, key...), http.StatusConflict, "idempotency_answer_lost")
	if n := w.count(`SELECT count(*) FROM campaigns`); n != 1 {
		t.Errorf("%d campaigns, want 1", n)
	}
	if n := w.count(`SELECT count(*) FROM audit_log WHERE action = 'campaign.create' AND addon_iid = $1 AND details::JSONB->>'idempotency_key' = 'itx:1:0'`, v3IID); n != 1 {
		t.Errorf("%d lines of the campaign, want 1", n)
	}
	if n := w.count(`SELECT count(*) FROM audit_log WHERE action = $1`, addonCallLine); n != 0 {
		t.Errorf("%d lines beside it", n)
	}
}

// Of two budgets a call spends, one the admin gave none of refuses it for good: no end of a
// window goes with it, and neither the store nor the database is asked.
func TestSpendOfABudgetNotGivenHasNoWindow(t *testing.T) {
	err := spendBudgets(t.Context(), nil, nil, []v3auth.BudgetSpend{{Scope: "users:write", Budget: "changes_per_day", Amount: 1}})
	var exhausted *budgetExhausted
	if !errors.As(err, &exhausted) || exhausted.spend.Budget != "changes_per_day" || exhausted.spend.Limit != 0 {
		t.Fatalf("a budget of zero: %#v", err)
	}
}

// A key names one request: under it another object or operation is refused though its body is the
// same, as a deletion has none, and nothing is done to it (§6.7).
func TestAddonKeyIsOfOneRequest(t *testing.T) {
	w := newOpenWorld(t)
	all := over(addonauth.SelectorAll, nil)
	all.Limits = map[string]int64{"changes_per_day": 5, "days_per_day": 5, "actions_per_day": 5}
	w.grant(storedGrant{"users:write": all, "users:grant": all, "users:moderate": all, "users:delete": over(addonauth.SelectorOwn, nil)}, nil)
	for _, name := range []string{"plain", "other"} {
		w.own(v3auth.ResourceUser, w.ids[name])
	}
	path := func(name, more string) string { return fmt.Sprintf("/api/v1/users/%d%s", w.ids[name], more) }
	for i, c := range []struct {
		name, method, path, other, body string
		status                          int
	}{
		{"a change of another object", http.MethodPatch, path("tagged", ""), path("contact", ""), `{"name":"x"}`, http.StatusOK},
		{"another operation", http.MethodPost, path("tagged", "/reissue"), path("tagged", "/reset-traffic"), "", http.StatusOK},
		{"a deletion of another object", http.MethodDelete, path("plain", ""), path("other", ""), "", http.StatusNoContent},
	} {
		key := []string{idempotencyHeader, fmt.Sprintf("evt:7:%d", i+1)}
		expect(t, c.name+", the first", w.addon(c.method, c.path, c.body, key...), c.status, "")
		expect(t, c.name, w.addon(c.method, c.other, c.body, key...), http.StatusUnprocessableEntity, "idempotency_mismatch")
	}
	if n := w.count(`SELECT count(*) FROM users WHERE id = $1 OR (id = $2 AND name = 'contact')`, w.ids["other"], w.ids["contact"]); n != 2 {
		t.Errorf("%d of the two subscriptions of the refused calls are as they were", n)
	}
}

// An action may take its object out of the addon's reach, and the admin its budget: a retry under its
// key still learns that it is done, by 204. Any other call of the object is refused as before (§6.7).
func TestAddonRetryOfAnActionOutOfReach(t *testing.T) {
	w := newOpenWorld(t)
	segment := func(limits map[string]int64) v3store.StoredPermission { return over(addonauth.SelectorSegment, limits) }
	for _, c := range []struct {
		name, method, user, more, body string
		grant, after                   storedGrant // after: what the admin leaves of it, nil for all
		segments                       map[string]v3auth.Segment
		status                         int
		detail                         string
	}{
		{"it disabled one of a segment of active ones", http.MethodPatch, "tagged", "", `{"disabled":true}`,
			storedGrant{"users:moderate": segment(fiveActions)}, nil, map[string]v3auth.Segment{"users:moderate": {States: []string{"active"}}},
			http.StatusNotFound, "object_denied"},
		{"it extended one of a segment of expired ones", http.MethodPost, "expired", "/extend", `{"days":3}`,
			storedGrant{"users:grant": segment(map[string]int64{"days_per_day": 30})}, nil, map[string]v3auth.Segment{"users:grant": {States: []string{"expired"}}},
			http.StatusNotFound, "object_denied"},
		{"the admin took its budget back", http.MethodPatch, "plain", "", `{"name":"x"}`,
			storedGrant{"users:write": over(addonauth.SelectorAll, fiveChanges)}, storedGrant{"users:write": over(addonauth.SelectorAll, nil)}, nil,
			http.StatusForbidden, "budget_exhausted"},
	} {
		w.grant(c.grant, c.segments)
		path, key := fmt.Sprintf("/api/v1/users/%d%s", w.ids[c.user], c.more), []string{idempotencyHeader, "job:1:" + c.user}
		expect(t, c.name+", the first", w.addon(c.method, path, c.body, key...), http.StatusOK, "")
		if c.after != nil {
			w.grant(c.after, nil)
		}
		spent := w.spent()
		if got := w.addon(c.method, path, c.body, key...); got.status != http.StatusNoContent || got.body != "" {
			t.Errorf("%s, again: %d %s, want 204 without a body", c.name, got.status, got.body)
		}
		if n := w.spent(); n != spent {
			t.Errorf("%s: the retry spent %d", c.name, n-spent)
		}
		expect(t, c.name+", a new key", w.addon(c.method, path, c.body), c.status, c.detail)
		expect(t, c.name+", another request under the key", w.addon(c.method, path, c.body+" ", key...), c.status, c.detail)
		w.exec(`UPDATE addon_idempotency SET status = 0, body = ''`)
		expect(t, c.name+", its answer lost", w.addon(c.method, path, c.body, key...), http.StatusConflict, "idempotency_answer_lost")
	}
}

// A change of the own fields costs a unit even when it sets what is there: each is a line of the
// journal and a key, which nothing else bounds (§4.6).
func TestOwnFieldsSpendTheirBudget(t *testing.T) {
	w := newFieldsWorld(t)
	w.grant(storedGrant{scopeFieldsWrite: over(addonauth.SelectorAll, map[string]int64{"changes_per_day": 2})}, nil)
	for i, status := range []int{http.StatusOK, http.StatusOK, http.StatusTooManyRequests} {
		got := w.addon(http.MethodPatch, fmt.Sprintf("/api/v1/users/%d", w.ids["own"]), `{"custom_fields":{"city":""}}`)
		if got.status != status {
			t.Errorf("call %d: %d %s, want %d", i+1, got.status, got.body, status)
		}
	}
	if n := w.count(`SELECT count(*) FROM addon_idempotency`); n != 2 {
		t.Errorf("%d keys kept, want 2", n)
	}
}
