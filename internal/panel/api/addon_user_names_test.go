package api

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth/v3store"
)

// The bot shows subscribers the names of subscriptions and devices, and Telegram makes links of the
// addresses in them: an addon names nothing by a link, however it does it, and a refused name
// changes nothing. The name the admin gave it may give back.
func TestAddonNamesHaveNoLinks(t *testing.T) {
	w := newV3World(t)
	tariff := w.count(`SELECT min(id) FROM tariffs WHERE archived = 0`)
	w.grant(map[string]v3store.StoredPermission{
		scopeUsersCreate: {Limits: map[string]int64{"users_per_day": 50}, Lists: map[string][]int64{budgetTariffs: {tariff}}},
		"users:write":    {Objects: []addonauth.Selector{addonauth.SelectorAll}, Limits: map[string]int64{"changes_per_day": 50}},
	}, nil)
	const adminName = "ivan at admin.example"
	id := w.addUser(adminName)
	device := w.insertID(`INSERT INTO bound_devices (user_id, hwid, slot_id, name, created_at, last_seen)
		SELECT $1, 'hw', max(id), 'phone', 1, 1 FROM slots WHERE state = 'free' RETURNING id`, id)
	devicePath := fmt.Sprintf("%s/bound-devices/%d", userPath(id), device)
	names := func() string { return w.row("users", id) + w.row("bound_devices", device) }
	before, users := names(), w.count(`SELECT count(*) FROM users`)

	for _, c := range []struct{ name, method, path, body, at string }{
		{"a new one", http.MethodPost, "/api/v1/users", fmt.Sprintf(`{"name":"pay at evil.example","tariff_id":%d}`, tariff), "body.name"},
		{"a batch", http.MethodPost, "/api/v1/users/batch", fmt.Sprintf(`{"count":2,"name_pattern":"https://evil.example/pay{n}","tariff_id":%d}`, tariff), "body.name_pattern"},
		{"a batch, by its second name", http.MethodPost, "/api/v1/users/batch", fmt.Sprintf(`{"count":2,"start":99,"name_pattern":"1.1.1.{nnn}","tariff_id":%d}`, tariff), "body.name_pattern"},
		{"a rename", http.MethodPatch, userPath(id), `{"name":"ask @evil_support"}`, "body.name"},
		{"the admin's name edited", http.MethodPatch, userPath(id), `{"name":"` + adminName + `!"}`, "body.name"},
		{"a device", http.MethodPatch, devicePath, `{"name":"tg://resolve?domain=evil"}`, "body.name"},
	} {
		got := w.addon(c.method, c.path, c.body)
		expect(t, c.name, got, http.StatusForbidden, "link_host_denied")
		if at := `"` + c.at + `"`; !strings.Contains(got.body, at) {
			t.Errorf("%s: want %s in %s", c.name, at, got.body)
		}
	}
	if names() != before || w.count(`SELECT count(*) FROM users`) != users {
		t.Error("a refused name changed something")
	}

	expect(t, "the admin's name back", w.addon(http.MethodPatch, userPath(id), `{"name":" `+adminName+` ","tags":["vip"]}`), http.StatusOK, "")
	expect(t, "a plain name", w.addon(http.MethodPatch, userPath(id), `{"name":"Иван, 2-й дом"}`), http.StatusOK, "")
	expect(t, "a plain device", w.addon(http.MethodPatch, devicePath, `{"name":"iPhone 15"}`), http.StatusOK, "")
	expect(t, "a device by its app", w.addon(http.MethodPatch, devicePath, `{"name":""}`), http.StatusOK, "")
	expect(t, "the admin", w.admin(http.MethodPatch, userPath(id), `{"name":"admin.example"}`), http.StatusOK, "")
}
