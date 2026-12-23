package api

import (
	"context"
	"net/http"
	"testing"

	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/settings"
)

const servicePath = "/api/v1/service"

// An addon with service:read is told of the service what a subscriber sees anyway, the name the
// bot uses while the admin set none; a support address Telegram would not open is none.
func TestAddonReadsTheService(t *testing.T) {
	w := newV3World(t)
	w.grant(map[string]v3store.StoredPermission{}, nil)
	expect(t, "without service:read", w.addon(http.MethodGet, servicePath, ""), http.StatusForbidden, "scope_denied")
	w.grant(map[string]v3store.StoredPermission{"service:read": {}}, nil)
	ctx, set := context.Background(), settings.New(w.st.Q)
	for _, c := range []struct {
		name  string
		saved map[string]any
		want  string
	}{
		{"nothing set", nil, `{"brand":"VPN","device_binding":true,"langs":["ru","en"],"subscriptions_max":5,"support_url":null}`},
		{"set", map[string]any{settings.KeyBrand: "Acme VPN", settings.KeySupportURL: "https://t.me/acme_support", settings.KeyDeviceBinding: false},
			`{"brand":"Acme VPN","device_binding":false,"langs":["ru","en"],"subscriptions_max":5,"support_url":"https://t.me/acme_support"}`},
		{"no address of support", map[string]any{settings.KeySupportURL: "javascript:alert(1)"},
			`{"brand":"Acme VPN","device_binding":false,"langs":["ru","en"],"subscriptions_max":5,"support_url":null}`},
	} {
		for key, v := range c.saved {
			if err := settings.Set(ctx, set, key, v); err != nil {
				t.Fatal(err)
			}
		}
		wantJSON(t, c.name, w.addon(http.MethodGet, servicePath, ""), c.want)
	}
}
