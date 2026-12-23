package settings

import (
	"slices"
	"testing"
	"time"

	"mikan/internal/panel/store/storetest"
)

// The addons' domain is one of the panel's names, followed like the others: the address reads
// it, the names the panel answers at count it, and a change of it alone is a change of the
// address. No former name is made of it: no link went out with it, the admin panel alone
// loads the pages it serves.
func TestAddressAddonsDomain(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	set := New(st.Q)
	for key, value := range map[string]any{KeyDomain: "vpn.example.com", KeyPublicHost: "203.0.113.7", KeyAddonsDomain: " Addons.Example.com "} {
		if err := Set(ctx, set, key, value); err != nil {
			t.Fatal(err)
		}
	}
	a, err := set.Address(ctx)
	if err != nil || a.AddonsDomain != "Addons.Example.com" {
		t.Fatalf("read: %+v %v", a, err)
	}
	if got := a.Names(); !slices.Equal(got, []string{"vpn.example.com", "addons.example.com"}) {
		t.Fatalf("the names the panel answers at: %v", got)
	}
	upper := a
	upper.AddonsDomain = "ADDONS.example.com"
	moved := a
	moved.AddonsDomain = "pages.example.com"
	if !a.Same(upper) || a.Same(moved) {
		t.Fatal("a change of the addons' domain is a change of the address, its case is not")
	}
	now := time.Unix(1_800_000_000, 0)
	if got := NextFormers(nil, a, moved, now); len(got) != 0 {
		t.Fatalf("the addons' domain left behind: %+v", got)
	}
	// A name the panel answers at again, as the addons' domain, leaves the former names.
	list := []Former{{Name: "pages.example.com", Since: now.Unix()}, {Name: "old.example.com", Since: now.Unix()}}
	if got := NextFormers(list, a, moved, now); !slices.Equal(names(got), []string{"old.example.com"}) {
		t.Fatalf("a former name taken back: %v", names(got))
	}
}

// The addons' domain the panel serves is never its own name, its domain or, without one, its
// address: the admin panel, its API and the links stay there. The settings page and the CLI
// refuse such an addons' domain; one written to the database some other way locks no admin
// out.
func TestAddonsNameIsNeverThePanelsOwn(t *testing.T) {
	for a, want := range map[Address]string{
		{PublicHost: "203.0.113.7"}:                                                                     "",
		{PublicHost: "203.0.113.7", AddonsDomain: "addons.example.com"}:                                 "addons.example.com",
		{Domain: "vpn.example.com", PublicHost: "203.0.113.7", AddonsDomain: "addons.example.com"}:      "addons.example.com",
		{Domain: "vpn.example.com", PublicHost: "203.0.113.7", AddonsDomain: "VPN.example.com."}:        "",
		{PublicHost: "panel.example.com", AddonsDomain: "Panel.Example.com"}:                            "",
		{Domain: "vpn.example.com", PublicHost: "panel.example.com", AddonsDomain: "panel.example.com"}: "panel.example.com",
	} {
		if got := a.AddonsName(); got != want {
			t.Errorf("%+v: %q, want %q", a, got, want)
		}
	}
}
