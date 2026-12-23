package cli

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"

	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/storetest"
)

// `mikan domain` and `mikan address` change the panel's address from the server: the name
// left behind becomes a former name, a move of the address alone leaves none, and a domain
// is never taken away from a panel that would have no address left.
func TestDomainAndAddressCommands(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	set := settings.New(st.Q)
	for k, v := range map[string]any{settings.KeyAdminPath: "adminpath0123456", settings.KeyPanelPort: 2053} {
		if err := settings.Set(ctx, set, k, v); err != nil {
			t.Fatal(err)
		}
	}
	formers := func() []string {
		t.Helper()
		list, err := set.Formers(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, f := range list {
			out = append(out, f.Name)
		}
		return out
	}
	var out bytes.Buffer
	if err := domainCmd(ctx, st, set, []string{"--clear"}, nil, &out); err == nil || !strings.Contains(err.Error(), "`mikan admin address IP`") {
		t.Fatalf("a panel with no address at all: %v", err)
	}
	if err := addressCmd(ctx, st, set, []string{"203.0.113.10"}, nil, &out); err != nil {
		t.Fatal(err)
	}
	if err := domainCmd(ctx, st, set, []string{"not a domain"}, nil, &out); err == nil {
		t.Fatal("a bad name")
	}
	out.Reset()
	if err := domainCmd(ctx, st, set, []string{"VPN.example.com."}, nil, &out); err != nil {
		t.Fatal(err)
	}
	if a, _ := set.Address(ctx); a.Domain != "vpn.example.com" || !slices.Equal(formers(), []string{"203.0.113.10"}) {
		t.Fatalf("the domain: %+v %v", a, formers())
	}
	if !strings.Contains(out.String(), "now vpn.example.com") || !strings.Contains(out.String(), "https://vpn.example.com:2053/adminpath0123456/") {
		t.Fatalf("said: %s", out.String())
	}
	// The server moved: the address it left is no former name.
	if err := addressCmd(ctx, st, set, []string{"198.51.100.9"}, nil, &out); err != nil {
		t.Fatal(err)
	}
	if a, _ := set.Address(ctx); a.PublicHost != "198.51.100.9" || !slices.Equal(formers(), []string{"203.0.113.10"}) {
		t.Fatalf("the address: %+v %v", a, formers())
	}
	if err := domainCmd(ctx, st, set, []string{"--clear"}, nil, &out); err != nil {
		t.Fatal(err)
	}
	if a, _ := set.Address(ctx); a.Domain != "" || !slices.Contains(formers(), "vpn.example.com") {
		t.Fatalf("no domain: %+v %v", a, formers())
	}
	out.Reset()
	if err := domainCmd(ctx, st, set, nil, nil, &out); err != nil || !strings.Contains(out.String(), "Former name:     vpn.example.com") {
		t.Fatalf("shown: %v %s", err, out.String())
	}
}

// The panel's domain is a name of its own: `mikan domain` does not take the subscriptions'
// or the addons' domain, whose requests reach the subscriptions or the addons' pages alone,
// and the address it shows names both.
func TestDomainCommandKeepsTheOtherNames(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	set := settings.New(st.Q)
	for k, v := range map[string]any{settings.KeyAdminPath: "adminpath0123456", settings.KeyPanelPort: 2053, settings.KeyPublicHost: "203.0.113.10",
		settings.KeySubDomain: "sub.example.com", settings.KeyAddonsDomain: "addons.example.com"} {
		if err := settings.Set(ctx, set, k, v); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	for name, says := range map[string]string{"Addons.example.com": "the addons' domain", "sub.example.com.": "the subscriptions' domain"} {
		if err := domainCmd(ctx, st, set, []string{name}, nil, &out); err == nil || !strings.Contains(err.Error(), says) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if a, _ := set.Address(ctx); a.Domain != "" {
		t.Fatalf("a refused name was saved: %+v", a)
	}
	if err := domainCmd(ctx, st, set, []string{"vpn.example.com"}, nil, &out); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := domainCmd(ctx, st, set, nil, nil, &out); err != nil || !strings.Contains(out.String(), "Addons:          addons.example.com") ||
		!strings.Contains(out.String(), "Subscriptions:   sub.example.com") {
		t.Fatalf("shown: %v %s", err, out.String())
	}
}

// Without a domain the panel is reached at its address, which may be a host name: `mikan admin
// address` does not move it onto the subscriptions' or the addons' domain, whose requests reach
// the subscriptions or the addons' pages alone, and `mikan admin domain --clear` does not leave
// the panel at such an address. With a domain the address is no name the panel is reached at.
func TestAddressCommandKeepsTheOtherNames(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	set := settings.New(st.Q)
	for k, v := range map[string]any{settings.KeyAdminPath: "adminpath0123456", settings.KeyPanelPort: 2053, settings.KeyPublicHost: "203.0.113.10",
		settings.KeySubDomain: "sub.example.com", settings.KeyAddonsDomain: "addons.example.com"} {
		if err := settings.Set(ctx, set, k, v); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	for name, says := range map[string]string{"Addons.example.com": "the addons' domain", "SUB.example.com": "the subscriptions' domain"} {
		if err := addressCmd(ctx, st, set, []string{name}, nil, &out); err == nil || !strings.Contains(err.Error(), says) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if a, _ := set.Address(ctx); a.PublicHost != "203.0.113.10" {
		t.Fatalf("a refused address was saved: %+v", a)
	}
	if err := addressCmd(ctx, st, set, []string{"panel.example.com"}, nil, &out); err != nil {
		t.Fatal(err)
	}
	if err := domainCmd(ctx, st, set, []string{"vpn.example.com"}, nil, &out); err != nil {
		t.Fatal(err)
	}
	if err := addressCmd(ctx, st, set, []string{"addons.example.com"}, nil, &out); err != nil {
		t.Fatalf("an address behind the panel's domain: %v", err)
	}
	if err := domainCmd(ctx, st, set, []string{"--clear"}, nil, &out); err == nil || !strings.Contains(err.Error(), "the addons' domain") {
		t.Fatalf("the domain taken off an address that is the addons' domain: %v", err)
	}
	if a, _ := set.Address(ctx); a.Domain != "vpn.example.com" {
		t.Fatalf("the refused change was saved: %+v", a)
	}
}
