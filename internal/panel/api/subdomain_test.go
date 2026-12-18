package api

import (
	"slices"
	"testing"
	"time"

	"mikan/internal/panel/settings"
)

// Without a domain the panel is reached at its address, which may be a host name: the
// subscriptions' domain is not that name, nor does the address move onto the subscriptions'
// domain. Subscription requests to it would reach the admin panel, and the panel's own
// requests the subscriptions' listener.
func TestSubDomainIsNotThePanelsAddress(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	h, st, _ := lifecycleEnv(t, &now)
	set := settings.New(st.Q)
	setAll(t, set, map[string]any{settings.KeyPublicHost: "panel.example.com"})
	check := func(what string, b patchSettingsBody, want ...string) {
		t.Helper()
		if got := refusedNames(t, h, b); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", what, got, want)
		}
	}
	check("the panel's address", patchSettingsBody{SubDomain: ptrTo("Panel.example.com")}, "body.sub_domain sub_domain_panel <nil>")
	check("the address and the subscriptions' domain at once", patchSettingsBody{PublicHost: ptrTo("links.example.com"), SubDomain: ptrTo("links.example.com")},
		"body.sub_domain sub_domain_panel <nil>")
	check("a name of its own", patchSettingsBody{SubDomain: ptrTo("sub.example.com")})

	setAll(t, set, map[string]any{settings.KeySubDomain: "sub.example.com"})
	check("the address moved onto it", patchSettingsBody{PublicHost: ptrTo("Sub.example.com")}, "body.public_host sub_domain_taken <nil>")
	check("the domain moved onto it", patchSettingsBody{Domain: ptrTo("sub.example.com")}, "body.domain sub_domain_taken <nil>")
	check("an address of its own", patchSettingsBody{PublicHost: ptrTo("203.0.113.10")})

	setAll(t, set, map[string]any{settings.KeyDomain: "vpn.example.com", settings.KeyPublicHost: "sub.example.com"})
	check("the domain taken off alone", patchSettingsBody{Domain: ptrTo("")}, "body.domain sub_domain_taken <nil>")
	check("the domain taken off with the address", patchSettingsBody{Domain: ptrTo(""), PublicHost: ptrTo("sub.example.com")}, "body.public_host sub_domain_taken <nil>")
	check("the domain kept", patchSettingsBody{Brand: ptrTo("X")})
}
