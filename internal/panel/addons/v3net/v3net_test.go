package v3net

import (
	"net/netip"
	"testing"
)

// A server without the bridge has no address of it: before Set (the first test of the file, so
// before any), and after Set of the zero Prefix.
func TestNoSubnet(t *testing.T) {
	t.Cleanup(func() { Set(netip.Prefix{}) })
	addon := netip.MustParseAddr("172.30.0.5")
	if Contains(addon) {
		t.Error("before Set")
	}
	Set(netip.MustParsePrefix("172.30.0.0/24"))
	if !Contains(addon) {
		t.Error("after Set")
	}
	Set(netip.Prefix{})
	if Contains(addon) || Contains(netip.Addr{}) {
		t.Error("after Set of the zero Prefix")
	}
}

// Contains knows an address of the bridge however it is written, and none next to it.
func TestContains(t *testing.T) {
	t.Cleanup(func() { Set(netip.Prefix{}) })
	Set(netip.MustParsePrefix("172.30.0.0/24"))
	for addr, want := range map[string]bool{
		"172.30.0.0":              true,
		"172.30.0.1":              true, // the gateway: the panel's own addon listener
		"172.30.0.5":              true,
		"172.30.0.255":            true,
		"::ffff:172.30.0.5":       true, // on a dual-stack socket
		"64:ff9b::ac1e:5":         true, // over NAT64
		"64:ff9b::ac1e:5%eth0":    true,
		"172.29.255.255":          false,
		"172.30.1.0":              false,
		"172.18.0.5":              false, // another Docker network
		"127.0.0.1":               false,
		"::ffff:172.30.1.5":       false,
		"64:ff9b::ac1e:105":       false,
		"fd00::ac1e:5":            false,
		"fe80::42:acff:fe1e:5%br": false,
	} {
		if got := Contains(netip.MustParseAddr(addr)); got != want {
			t.Errorf("Contains(%s) = %v, want %v", addr, got, want)
		}
	}
	if Contains(netip.Addr{}) {
		t.Error("the zero address is on the bridge")
	}
}
