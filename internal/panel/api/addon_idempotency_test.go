package api

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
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

// Of two budgets a call spends, one the admin gave none of refuses it for good: no end of a
// window goes with it, and neither the store nor the database is asked.
func TestSpendOfABudgetNotGivenHasNoWindow(t *testing.T) {
	err := spendBudgets(t.Context(), nil, nil, []v3auth.BudgetSpend{{Scope: "users:write", Budget: "changes_per_day", Amount: 1}})
	var exhausted *budgetExhausted
	if !errors.As(err, &exhausted) || exhausted.spend.Budget != "changes_per_day" || exhausted.spend.Limit != 0 {
		t.Fatalf("a budget of zero: %#v", err)
	}
}
