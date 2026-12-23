package egress

import (
	"errors"
	"net"
	"net/netip"
	"testing"

	"mikan/internal/panel/safefetch"
)

var testSubnet = netip.MustParsePrefix("172.30.0.0/24")

// ifaces are the addresses of the server's interfaces as net.InterfaceAddrs gives them.
func ifaces(cidrs ...string) func() ([]net.Addr, error) {
	return func() ([]net.Addr, error) {
		var out []net.Addr
		for _, c := range cidrs {
			ip, n, err := net.ParseCIDR(c)
			if err != nil {
				return nil, err
			}
			out = append(out, &net.IPNet{IP: ip, Mask: n.Mask})
		}
		return out, nil
	}
}

// testLocal is a server with a public address, a second one on the same interface, a global
// IPv6 one and the bridge.
func testLocal(o Options) *Local {
	o.Subnet = testSubnet
	if o.Interfaces == nil {
		o.Interfaces = ifaces("127.0.0.1/8", "198.41.0.4/24", "198.41.0.99/24", "2a01:4f8:c0c:1::1/64", "fe80::1/64", "172.30.0.1/24")
	}
	return NewLocal(o)
}

// A connection goes to an address on the internet alone, and to none of this server's, the
// panel's, a node's or Telegram's, however the address is written.
func TestAddrPolicy(t *testing.T) {
	policy := AddrPolicy(mustPolicy(t, testDoc), testLocal(Options{}))
	for addr, why := range map[string]string{
		"0.0.0.0": "unspecified", "::": "unspecified",
		"127.0.0.1": "loopback", "127.8.8.8": "loopback", "::1": "loopback",
		"10.0.0.1": "private", "172.16.0.1": "private", "192.168.1.1": "private", "fd00::1": "private",
		"100.64.0.1":      "carrier's NAT",
		"169.254.169.254": "metadata", "fd00:ec2::254": "metadata", "fd20:ce::254": "metadata", "100.100.100.200": "metadata",
		"168.63.129.16": "metadata", "192.0.0.192": "metadata",
		"fe80::1": "link-local", "fe80::1%eth0": "zone", "2606:4700::1111%eth0": "zone", "2606:4700::1111%1": "zone",
		"192.0.2.1": "documentation", "198.51.100.1": "documentation", "203.0.113.9": "documentation", "2001:db8::1": "documentation",
		"198.18.0.1": "benchmarking", "240.0.0.1": "reserved", "255.255.255.255": "broadcast", "224.0.0.1": "multicast", "ff02::1": "multicast",
		"100::1": "discard", "fec0::1": "site-local", "64:ff9b:1::1": "local NAT64",
		"200:1234::1": "an overlay network outside 2000::/3", "300::1": "an overlay network outside 2000::/3", "4000::1": "unassigned", "::ffff:0:7f00:1": "SIIT",

		// An IPv4 address inside an IPv6 one.
		"::ffff:127.0.0.1": "mapped", "::ffff:10.0.0.1": "mapped", "::ffff:198.41.0.4": "mapped, this server",
		"64:ff9b::a9fe:a9fe": "NAT64 of metadata", "64:ff9b::7f00:1": "NAT64 of loopback", "64:ff9b::a83f:8110": "NAT64 of 168.63.129.16",
		"2002:7f00:1::1": "6to4 of loopback", "2002:a9fe:a9fe::": "6to4 of metadata", "2002:a83f:8110::1": "6to4 of 168.63.129.16", "2002:0a00:1::1": "6to4 of 10.0.0.1",

		// This server: every address of its interfaces.
		"198.41.0.4": "this server", "198.41.0.99": "its second address", "2a01:4f8:c0c:1::1": "its IPv6 address",
		"64:ff9b::c629:4": "NAT64 of this server", "2002:c629:4::": "6to4 of this server", "2002:c629:63::1": "6to4 of its second address",
		// The addons' bridge.
		"172.30.0.1": "the gateway", "172.30.0.7": "a neighbour", "::ffff:172.30.0.7": "a neighbour", "64:ff9b::ac1e:7": "a neighbour",
		// Nodes and the panel's public address.
		"203.0.114.7": "a node", "::ffff:203.0.114.7": "a node", "64:ff9b::cb00:7207": "a node", "2002:cb00:7207::1": "a node", "2a01:4f8:1:2::7": "a node",
		"203.0.114.10": "a node the policy has as a mapped address", "203.0.114.11": "a node the policy has as a 6to4 one",
		// Telegram.
		"149.154.167.220": "Telegram", "91.108.56.1": "Telegram", "185.76.151.1": "Telegram", "2001:67c:4e8:f004::9": "Telegram", "2a0a:f280::1": "Telegram",
		"::ffff:149.154.167.220": "Telegram", "64:ff9b::959a:a7dc": "Telegram", "2002:959a:a7dc::1": "Telegram",
	} {
		if err := policy(netip.MustParseAddr(addr)); !errors.Is(err, ErrAddress) {
			t.Errorf("%s (%s): %v, want it closed", addr, why, err)
		}
	}
	for _, addr := range []string{
		"1.1.1.1", "8.8.8.8", "2606:4700::1111", "::ffff:1.1.1.1", "64:ff9b::101:101", "2002:101:101::1",
		"198.41.0.5", "2a01:4f8:c0c:1::2", "203.0.114.8", "149.154.176.1", "11.77.0.5",
	} {
		if err := policy(netip.MustParseAddr(addr)); err != nil {
			t.Errorf("%s: %v, want it open", addr, err)
		}
	}
	if policy(netip.Addr{}) == nil {
		t.Error("no address is open")
	}
}

// Without a policy nobody knows the nodes' addresses, so no connection is made.
func TestAddrPolicyWithoutPolicy(t *testing.T) {
	if err := AddrPolicy(nil, testLocal(Options{}))(netip.MustParseAddr("1.1.1.1")); !errors.Is(err, ErrAddress) {
		t.Errorf("%v", err)
	}
}

// Allowed lets a test's own server in, and nothing else with it.
func TestAddrPolicyAllowed(t *testing.T) {
	loopback := netip.MustParseAddr("127.0.0.1")
	policy := AddrPolicy(mustPolicy(t, testDoc), testLocal(Options{Allowed: func(a netip.Addr) bool { return a == loopback }}))
	for addr, open := range map[string]bool{"127.0.0.1": true, "::ffff:127.0.0.1": true, "127.0.0.2": false, "10.0.0.1": false, "1.1.1.1": true} {
		if err := policy(netip.MustParseAddr(addr)); (err == nil) != open {
			t.Errorf("%s: %v, want open=%v", addr, err, open)
		}
	}
}

// The check runs on the address the connection is made to, and the caller tells the refusal
// from any other error of the dial.
func TestDialRefusesTheAddress(t *testing.T) {
	srv, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	policy := AddrPolicy(mustPolicy(t, testDoc), testLocal(Options{}))
	conn, err := safefetch.Dialer(policy, DialTimeout).DialContext(t.Context(), "tcp", srv.Addr().String())
	if err == nil {
		conn.Close()
	}
	if !errors.Is(err, ErrAddress) {
		t.Errorf("%v, want ErrAddress", err)
	}
}
