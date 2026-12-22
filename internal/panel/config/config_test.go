package config

import (
	"net/netip"
	"slices"
	"testing"
)

// MIKAN_TRUSTED_PROXIES: addresses and networks split by commas; an address is the network
// of itself, a network is cut to its own bits, and a word that is neither stops the start.
func TestTrustedProxiesEnv(t *testing.T) {
	t.Setenv("MIKAN_TRUSTED_PROXIES", " 203.0.113.7, 198.51.100.9/24 ,2001:db8::1, 2001:db8:1::/48,, ::ffff:192.0.2.1 ")
	got, err := prefixesEnv("MIKAN_TRUSTED_PROXIES")
	want := []netip.Prefix{
		netip.MustParsePrefix("203.0.113.7/32"), netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("2001:db8::1/128"), netip.MustParsePrefix("2001:db8:1::/48"), netip.MustParsePrefix("192.0.2.1/32"),
	}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("got %v %v, want %v", got, err, want)
	}
	t.Setenv("MIKAN_TRUSTED_PROXIES", "")
	if got, err := prefixesEnv("MIKAN_TRUSTED_PROXIES"); err != nil || got != nil {
		t.Fatalf("unset: %v %v", got, err)
	}
	t.Setenv("MIKAN_TRUSTED_PROXIES", "203.0.113.7, cloudflare")
	if _, err := prefixesEnv("MIKAN_TRUSTED_PROXIES"); err == nil {
		t.Fatal("a word that is no address passed")
	}
	t.Setenv("MIKAN_TRUSTED_PROXIES", "203.0.113.0/24")
	c, err := FromEnv()
	if err != nil || len(c.TrustedProxies) != 1 || c.TrustedProxies[0] != netip.MustParsePrefix("203.0.113.0/24") {
		t.Fatalf("FromEnv: %v %v", c.TrustedProxies, err)
	}
}

// MIKAN_LOCAL_NODE=off is a panel installed alone: no node of its own and no socket to it,
// whatever MIKAN_NODE_SOCKET says. No key or any other word keeps the node, as before.
func TestLocalNodeEnv(t *testing.T) {
	t.Setenv("MIKAN_NODE_SOCKET", "/run/mikan/node.sock")
	for _, tc := range []struct {
		value  string
		off    bool
		socket string
	}{
		{"", false, "/run/mikan/node.sock"},
		{"on", false, "/run/mikan/node.sock"},
		{"OFF", false, "/run/mikan/node.sock"},
		{"no", false, "/run/mikan/node.sock"},
		{"off", true, ""},
	} {
		t.Setenv("MIKAN_LOCAL_NODE", tc.value)
		c, err := FromEnv()
		if err != nil || c.LocalNodeOff != tc.off || c.NodeSocket != tc.socket {
			t.Errorf("MIKAN_LOCAL_NODE=%q: off %v, socket %q, err %v; want off %v, socket %q", tc.value, c.LocalNodeOff, c.NodeSocket, err, tc.off, tc.socket)
		}
	}
}

// MIKAN_ADDONS_SUBNET is the addons' bridge as the host makes it: one private IPv4 network of
// /24 to /28, cut to its own bits. Any other stops the start: a wider one would take its trust
// from the admin's own networks, a public one is no bridge.
func TestAddonsSubnetEnv(t *testing.T) {
	for _, tc := range []struct {
		value, want string // want "": the start is refused
	}{
		{"172.30.0.0/24", "172.30.0.0/24"},
		{" 10.9.8.16/28 ", "10.9.8.16/28"},
		{"192.168.7.64/26", "192.168.7.64/26"},
		{"172.30.0.1/24", "172.30.0.0/24"},
		{"172.30.0.0/23", ""},
		{"172.30.0.0/29", ""},
		{"172.16.0.0/12", ""},
		{"0.0.0.0/0", ""},
		{"203.0.113.0/24", ""},
		{"172.32.0.0/24", ""}, // past 172.16.0.0/12: the internet
		{"127.0.0.0/24", ""},
		{"100.64.0.0/24", ""},
		{"169.254.0.0/24", ""},
		{"fd00::/24", ""}, // private and of the size, but IPv6
		{"fd00:30::/120", ""},
		{"::ffff:172.30.0.0/120", ""},
		{"172.30.0.0", ""},
		{"172.30.0.0/24, 172.29.0.0/24", ""},
		{"mikan-addons-v3", ""},
	} {
		t.Setenv("MIKAN_ADDONS_SUBNET", tc.value)
		c, err := FromEnv()
		if tc.want == "" {
			if err == nil {
				t.Errorf("%q: taken as %s", tc.value, c.AddonsSubnet)
			}
			continue
		}
		if err != nil || c.AddonsSubnet != netip.MustParsePrefix(tc.want) {
			t.Errorf("%q: %s %v, want %s", tc.value, c.AddonsSubnet, err, tc.want)
		}
	}
	t.Setenv("MIKAN_ADDONS_SUBNET", "")
	if c, err := FromEnv(); err != nil || c.AddonsSubnet.IsValid() {
		t.Errorf("unset: %s %v", c.AddonsSubnet, err)
	}
}

// MIKAN_ADDONS_LISTEN is off when unset and takes a loopback address, or the gateway of the
// addons' bridge inside MIKAN_ADDONS_SUBNET, with a port. A gateway of a subnet that is not
// named, or outside the one that is, stops the start, as a wildcard, a public address, an IPv6
// one and a name do.
func TestAddonsListenEnv(t *testing.T) {
	const subnet = "172.30.0.0/24"
	for _, tc := range []struct {
		value, subnet, want string
		bad                 bool
	}{
		{value: "", want: ""},
		{value: "", subnet: subnet, want: ""},
		{value: "127.0.0.1:9311", want: "127.0.0.1:9311"},
		{value: "127.0.0.1:9311", subnet: subnet, want: "127.0.0.1:9311"},
		{value: "172.30.0.1:9311", subnet: subnet, want: "172.30.0.1:9311"},
		{value: "[::ffff:172.30.0.1]:9311", subnet: subnet, want: "172.30.0.1:9311"},
		{value: "172.30.0.1:9311", bad: true},
		{value: "172.30.1.1:9311", subnet: subnet, bad: true},
		{value: "10.0.0.1:9311", subnet: subnet, bad: true},
		{value: "0.0.0.0:9311", subnet: subnet, bad: true},
		{value: "[::]:9311", subnet: subnet, bad: true},
		{value: "203.0.113.7:9311", subnet: subnet, bad: true},
		{value: "[::1]:9311", bad: true},
		{value: "[fd00:30::1]:9311", subnet: subnet, bad: true},
		{value: "localhost:9311", bad: true},
		{value: "127.0.0.1", bad: true},
		{value: "127.0.0.1:0", bad: true},
	} {
		t.Setenv("MIKAN_ADDONS_LISTEN", tc.value)
		t.Setenv("MIKAN_ADDONS_SUBNET", tc.subnet)
		c, err := FromEnv()
		if tc.bad != (err != nil) || !tc.bad && c.AddonsListen != tc.want {
			t.Errorf("%q in %q: got %q %v", tc.value, tc.subnet, c.AddonsListen, err)
		}
	}
}

// A catalog and a registry of addons v3 of one's own are for development: a server whose settings
// name one does not start, as what it installs would hang on a key of whoever wrote them. Each comes
// with all its keys or not at all.
func TestAddonsSitesEnv(t *testing.T) {
	const catalog, registry = "MIKAN_ADDONS_CATALOG_V3", "MIKAN_ADDONS_REGISTRY_V3"
	all := map[string]string{catalog: "http://127.0.0.1:9000/index.v3.json", catalog + "_KEY": "ed25519:c", catalog + "_PUBLISHER": "ed25519:p",
		registry: "http://127.0.0.1:9001/index.v3.json", registry + "_KEY": "ed25519:r"}
	read := func(dev string, without ...string) (Config, error) {
		t.Setenv("MIKAN_DEV", dev)
		t.Setenv("MIKAN_PANEL_LISTEN", "127.0.0.1:2053")
		for name, value := range all {
			if slices.Contains(without, name) {
				value = ""
			}
			t.Setenv(name, value)
		}
		return FromEnv()
	}
	c, err := read("1")
	if want := (AddonsSite{URL: all[catalog], Key: "ed25519:c", Publisher: "ed25519:p"}); err != nil || c.AddonsCatalogV3 != want {
		t.Errorf("the catalog: %+v, %v", c.AddonsCatalogV3, err)
	}
	if want := (AddonsSite{URL: all[registry], Key: "ed25519:r"}); c.AddonsRegistryV3 != want {
		t.Errorf("the registry: %+v", c.AddonsRegistryV3)
	}
	if c, err := read("1", registry, registry+"_KEY"); err != nil || c.AddonsRegistryV3 != (AddonsSite{}) || c.AddonsCatalogV3.URL == "" {
		t.Errorf("the catalog alone: %+v, %v", c, err)
	}
	if c, err := read("", catalog, catalog+"_KEY", catalog+"_PUBLISHER", registry, registry+"_KEY"); err != nil || c.AddonsCatalogV3 != (AddonsSite{}) {
		t.Errorf("none on a server: %+v, %v", c, err)
	}
	for what, without := range map[string][]string{"a key without its catalog": {catalog}, "a catalog without its key": {catalog + "_KEY"},
		"a catalog without its publisher": {catalog + "_PUBLISHER"}, "a registry without its key": {registry + "_KEY"}} {
		if _, err := read("1", without...); err == nil {
			t.Errorf("%s is taken", what)
		}
	}
	for what, without := range map[string][]string{"a catalog": {registry, registry + "_KEY"}, "a registry": {catalog, catalog + "_KEY", catalog + "_PUBLISHER"}} {
		if _, err := read("", without...); err == nil {
			t.Errorf("%s of one's own is taken on a server", what)
		}
	}
}

// The listener on the bridge's gateway takes 127.0.0.1 on the same port too, for the addons
// that run on the server itself; one on a loopback address takes that alone.
func TestAddonListeners(t *testing.T) {
	t.Setenv("MIKAN_ADDONS_SUBNET", "172.30.0.0/24")
	for listen, want := range map[string][]netip.AddrPort{
		"":                nil,
		"127.0.0.1:9311":  {netip.MustParseAddrPort("127.0.0.1:9311")},
		"172.30.0.1:9311": {netip.MustParseAddrPort("172.30.0.1:9311"), netip.MustParseAddrPort("127.0.0.1:9311")},
	} {
		t.Setenv("MIKAN_ADDONS_LISTEN", listen)
		c, err := FromEnv()
		if got := c.AddonListeners(); err != nil || !slices.Equal(got, want) {
			t.Errorf("%q: %v %v, want %v", listen, got, err, want)
		}
	}
}
