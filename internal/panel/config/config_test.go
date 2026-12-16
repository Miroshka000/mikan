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

// MIKAN_ADDONS_LISTEN is off when unset and takes only an address of the server's own or
// private network with a port: a wildcard, a public address or a name stops the start.
func TestAddonsListenEnv(t *testing.T) {
	for _, tc := range []struct {
		value, want string
		bad         bool
	}{
		{value: "", want: ""},
		{value: "127.0.0.1:9311", want: "127.0.0.1:9311"},
		{value: "172.30.0.1:9311", want: "172.30.0.1:9311"},
		{value: "[::1]:9311", want: "[::1]:9311"},
		{value: "0.0.0.0:9311", bad: true},
		{value: "[::]:9311", bad: true},
		{value: "203.0.113.7:9311", bad: true},
		{value: "localhost:9311", bad: true},
		{value: "127.0.0.1", bad: true},
	} {
		t.Setenv("MIKAN_ADDONS_LISTEN", tc.value)
		got, err := addonsListenEnv("MIKAN_ADDONS_LISTEN")
		if tc.bad != (err != nil) || got != tc.want {
			t.Errorf("%q: got %q %v", tc.value, got, err)
		}
	}
}
