package api

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth/v3store"
)

// Taking the next tariff away is a switch the admin gave the addon none of: closed until the panel
// spends switches_per_day on it. The admin's own leaves what it was in the journal.
func TestAddonV3ClearNextTariffClosed(t *testing.T) {
	w := newV3World(t)
	id := w.addUser("a")
	tariff := w.count(`SELECT min(id) FROM tariffs`)
	w.exec(`INSERT INTO user_next_tariffs (user_id, tariff_id, term_days, created_at) VALUES ($1, $2, 30, 1)`, id, tariff)
	w.grant(map[string]v3store.StoredPermission{"users:grant": {Objects: []addonauth.Selector{addonauth.SelectorAll},
		Limits: map[string]int64{"days_per_day": 1, "switches_per_day": 5}}}, nil)
	path := fmt.Sprintf("/api/v1/users/%d/next-tariff", id)
	expect(t, "the addon", w.addon(http.MethodDelete, path, ""), http.StatusForbidden, "scope_denied")
	if n := w.count(`SELECT count(*) FROM user_next_tariffs`); n != 1 {
		t.Fatalf("%d next tariffs after the refusal", n)
	}
	expect(t, "the admin", w.adminChange(http.MethodDelete, path, ""), http.StatusNoContent, "")
	if line := lastAuditLine(t, w.st); line.Action != "user.next_tariff_clear" || !strings.Contains(line.Details.String, fmt.Sprintf(`"tariff_id":%d`, tariff)) ||
		!strings.Contains(line.Details.String, `"term_days":30`) {
		t.Errorf("the journal has %s %s", line.Action, line.Details.String)
	}
}
