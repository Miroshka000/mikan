package api

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth/v3store"
)

// Taking the next tariff away is a switch of the day's budget, as setting one is, and what it was stays
// in the journal, whoever took it. Past the budget it stays where it is, and none there costs nothing.
func TestAddonV3ClearNextTariffIsASwitch(t *testing.T) {
	w := newV3World(t)
	id := w.addUser("a")
	tariff := w.count(`SELECT min(id) FROM tariffs`)
	set := func() {
		w.exec(`INSERT INTO user_next_tariffs (user_id, tariff_id, term_days, created_at) VALUES ($1, $2, 30, 1)`, id, tariff)
	}
	left := func() int64 { return w.count(`SELECT count(*) FROM user_next_tariffs`) }
	noted := func(who string) {
		t.Helper()
		if line := lastAuditLine(t, w.st); line.Action != "user.next_tariff_clear" || !strings.Contains(line.Details.String, fmt.Sprintf(`"tariff_id":%d`, tariff)) ||
			!strings.Contains(line.Details.String, `"term_days":30`) {
			t.Errorf("%s: the journal has %s %s", who, line.Action, line.Details.String)
		}
	}
	w.grant(map[string]v3store.StoredPermission{"users:grant": {Objects: []addonauth.Selector{addonauth.SelectorAll},
		Limits: map[string]int64{"days_per_day": 1, "switches_per_day": 1}}}, nil)
	path := fmt.Sprintf("/api/v1/users/%d/next-tariff", id)
	clearNext := func(key string) addonAnswer { return w.addon(http.MethodDelete, path, "", idempotencyHeader, key) }
	expect(t, "none set", clearNext("job:0"), http.StatusNoContent, "")
	set()
	expect(t, "the addon", clearNext("job:1"), http.StatusNoContent, "")
	if n := left(); n != 0 {
		t.Fatalf("%d next tariffs after the addon took it", n)
	}
	noted("the addon")
	set()
	expect(t, "past the budget", clearNext("job:2"), http.StatusTooManyRequests, "budget_exhausted")
	if n := left(); n != 1 {
		t.Fatalf("%d next tariffs after the refusal", n)
	}
	expect(t, "the admin", w.adminChange(http.MethodDelete, path, ""), http.StatusNoContent, "")
	noted("the admin")
}
