package api

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth/v3store"
)

// A batch of an addon spends a subscription of users_per_day for each it makes, makes all or
// none, only on the tariffs of the grant, and tells nothing of the names others have; what it made
// is the addon's own, and it deletes nothing else.
func TestAddonV3UsersBatch(t *testing.T) {
	w := newV3World(t)
	tariff := w.count(`SELECT min(id) FROM tariffs WHERE archived = 0`)
	w.grant(map[string]v3store.StoredPermission{
		scopeUsersCreate: {Limits: map[string]int64{"users_per_day": 49}, Lists: map[string][]int64{budgetTariffs: {tariff}}},
		"users:delete":   {Objects: []addonauth.Selector{addonauth.SelectorOwn}, Limits: map[string]int64{}},
	}, nil)
	bought := w.addUser("sub-1")
	users := func() int64 { return w.count(`SELECT count(*) FROM users`) }
	used := func() int64 {
		return w.count(`SELECT COALESCE(sum(used), 0) FROM addon_budget_use WHERE budget = 'users_per_day'`)
	}
	batch := func(count, tariff int64) addonAnswer {
		return w.addon(http.MethodPost, "/api/v1/users/batch", fmt.Sprintf(`{"count":%d,"name_pattern":"sub-{n}","tariff_id":%d}`, count, tariff))
	}

	other := w.count(`SELECT max(id) FROM tariffs`) + 1
	refused := batch(1, other)
	expect(t, "a tariff off the list", refused, http.StatusForbidden, "budget_exhausted")
	if refused.value != budgetTariffs {
		t.Errorf("a tariff off the list: value %q", refused.value)
	}

	// The name of the first is a subscriber's already.
	expect(t, "two", batch(2, tariff), http.StatusCreated, "")
	if users() != 3 || used() != 2 || w.count(`SELECT count(*) FROM users WHERE name = 'sub-1'`) != 2 {
		t.Errorf("%d subscriptions, %d spent", users(), used())
	}
	expect(t, "more than is left", batch(48, tariff), http.StatusTooManyRequests, "budget_exhausted")
	if users() != 3 || used() != 2 {
		t.Errorf("after the refusal: %d subscriptions, %d spent", users(), used())
	}
	if n := w.count(`SELECT count(*) FROM users WHERE source = 'addon'`); n != 2 {
		t.Errorf("%d subscriptions are from the addon", n)
	}

	expect(t, "one", w.addon(http.MethodPost, "/api/v1/users", fmt.Sprintf(`{"name":"solo","tariff_id":%d}`, tariff)), http.StatusCreated, "")
	solo := w.count(`SELECT id FROM users WHERE name = 'solo' AND source = 'addon'`)
	del := func(id int64) addonAnswer { return w.addon(http.MethodDelete, userPath(id), "") }
	expect(t, "its own", del(solo), http.StatusNoContent, "")
	expect(t, "its own of the batch", del(w.count(`SELECT max(id) FROM users WHERE source = 'addon'`)), http.StatusNoContent, "")
	expect(t, "another's", del(bought), http.StatusNotFound, "object_denied")
}
