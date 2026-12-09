package netaddr

import (
	"net/netip"
	"testing"

	"github.com/metacubex/mihomo/component/publicaddr"
)

// Global takes a literal for a host on the internet exactly when the Citrus core does: the
// node marks a REALITY dest public-dest only where the core starts the listener with it.
// The documentation ranges stay Public to Classify, which the panel's tests lean on.
func TestGlobalAsTheCore(t *testing.T) {
	for _, s := range []string{
		"8.8.8.8", "93.184.216.34", "2606:4700::1111", "64:ff9b::808:808", "2002:808:808::1", "::ffff:8.8.8.8",
		"2001:4860:4860::8888%eth0",
		"0.0.0.0", "0.1.2.3", "127.0.0.1", "10.1.2.3", "172.16.0.1", "192.168.0.1", "100.64.0.1", "100.100.100.200",
		"169.254.169.254", "192.0.0.9", "192.0.2.10", "198.18.0.1", "198.19.255.254", "198.51.100.7", "203.0.113.20",
		"224.0.0.1", "240.0.0.1", "255.255.255.255",
		"::", "::1", "::7f00:1", "::ffff:127.0.0.1", "64:ff9b::7f00:1", "64:ff9b::c000:20a", "64:ff9b:1::1",
		"100::1", "2001:db8::1", "2002:7f00:1::1", "2002:c000:20a::1", "2002:a00:1::1", "fc00::1", "fd00:ec2::254",
		"fe80::1", "fe80::1%eth0", "fec0::1", "ff02::1", "2001:db8::1%eth0",
	} {
		a := netip.MustParseAddr(s)
		if got, want := Global(a), publicaddr.IsPublicIP(a); got != want {
			t.Errorf("Global(%s) = %v, the core says %v", s, got, want)
		}
	}
	if Classify(netip.MustParseAddr("203.0.113.20")) != Public || Global(netip.MustParseAddr("203.0.113.20")) {
		t.Error("TEST-NET-3 is Public to Classify and not Global")
	}
}

func TestGlobalHost(t *testing.T) {
	for host, want := range map[string]bool{
		"www.example.org":   true,
		"Example.COM.":      true,
		"8.8.8.8":           true,
		"[2606:4700::1111]": true,
		"localhost":         false,
		"app.localhost.":    false,
		"intranet":          false,
		"127.0.0.1":         false,
		"[::1]":             false,
		"10.1.2.3":          false,
		"203.0.113.20":      false,
		"198.18.0.1":        false,
		"240.0.0.1":         false,
		"[2001:db8::1]":     false,
		"[2002:7f00:1::1]":  false,
		"[64:ff9b:1::1]":    false,
		"":                  false,
	} {
		if got := GlobalHost(host); got != want {
			t.Errorf("GlobalHost(%q) = %v, want %v", host, got, want)
		}
	}
}

func TestClassify(t *testing.T) {
	for s, want := range map[string]Kind{
		"8.8.8.8":            Public,
		"203.0.113.20":       Public,
		"2606:4700::1111":    Public,
		"64:ff9b::808:808":   Public, // 8.8.8.8 over NAT64
		"0.0.0.0":            Unspecified,
		"::":                 Unspecified,
		"127.0.0.1":          Loopback,
		"127.8.9.10":         Loopback,
		"::1":                Loopback,
		"::ffff:127.0.0.1":   Loopback,
		"10.1.2.3":           Private,
		"172.16.0.1":         Private,
		"192.168.0.1":        Private,
		"fd00:ec2::254":      Private,
		"100.64.0.1":         Shared,
		"100.127.255.254":    Shared,
		"::ffff:100.100.1.1": Shared,
		"100.128.0.1":        Public, // just past the carriers' range
		"169.254.169.254":    LinkLocal,
		"fe80::1":            LinkLocal,
		"64:ff9b::a9fe:a9fe": LinkLocal, // 169.254.169.254 over NAT64
		"::ffff:169.254.1.1": LinkLocal,
		"224.0.0.1":          Multicast,
		"ff02::1":            Multicast,
		"255.255.255.255":    Broadcast,
		"64:ff9b::7f00:1":    Loopback, // 127.0.0.1 over NAT64
		"64:ff9b::a00:1":     Private,  // 10.0.0.1 over NAT64
		"64:ff9b::6440:1":    Shared,   // 100.64.0.1 over NAT64
		"2001:db8::1":        Public,   // documentation, but a unicast address all the same
		"fe80::1%eth0":       LinkLocal,
		// A zone changes no dial to an address that is not link-local: the one behind NAT64
		// is judged all the same.
		"64:ff9b::a9fe:a9fe%eth0": LinkLocal,
		"64:ff9b::7f00:1%1":       Loopback,
		"64:ff9b::a00:1%eth0":     Private,
		"::ffff:255.255.255.255":  Broadcast,
	} {
		if got := Classify(netip.MustParseAddr(s)); got != want {
			t.Errorf("Classify(%s) = %d, want %d", s, got, want)
		}
	}
	if Classify(netip.Addr{}) != Invalid {
		t.Error("the zero Addr is an address")
	}
}

// The metadata services outside the link-local range, however the address is written.
func TestMetadata(t *testing.T) {
	for s, want := range map[string]bool{
		"fd00:ec2::254":           true,
		"fd00:ec2::254%eth0":      true,
		"fd20:ce::254":            true,
		"100.100.100.200":         true,
		"168.63.129.16":           true,
		"::ffff:168.63.129.16":    true,
		"64:ff9b::a83f:8110":      true, // 168.63.129.16 over NAT64
		"64:ff9b::a83f:8110%eth0": true,
		"192.0.0.192":             true,
		"169.254.169.254":         false, // link-local: Classify's to tell
		"8.8.8.8":                 false,
		"168.63.129.17":           false,
		"fd00:ec2::253":           false,
		"::ffff:100.100.100.201":  false,
	} {
		if got := Metadata(netip.MustParseAddr(s)); got != want {
			t.Errorf("Metadata(%s) = %v, want %v", s, got, want)
		}
	}
	if Metadata(netip.Addr{}) {
		t.Error("the zero Addr is a metadata service")
	}
}

// A resolver reads a host of numbers alone the way inet_aton does: 127.1, 0177.0.0.1 and
// 0x7f.1 are 127.0.0.1, whatever netip makes of them. No TLD is a number, so a host that ends
// in one is an address in disguise or nothing, never a DNS name; nor is one with an empty
// label or a colon outside an IPv6 address.
func TestNumericHostsAreNoNames(t *testing.T) {
	for host, want := range map[string]bool{
		"127.1":              false,
		"127.1.":             false,
		"0177.0.0.1":         false,
		"0x7f.1":             false,
		"0X7F.0.0.1":         false,
		"0x7f000001.":        false,
		"10.0.0.010":         false,
		"0300.0250.0.1":      false, // 192.168.0.1 in octal
		"2130706433.":        false,
		"1.2.3.4.5":          false,
		"example.123":        false,
		"example.0x1f":       false,
		"a..example.com":     false,
		".example.com":       false,
		"example.com..":      false,
		"::ffff:127.1":       false,
		"1:2":                false,
		"123.example.com":    true,
		"0x7f.example.org":   true,
		"8.8.8.8.nip.io":     true, // a name: where it leads is the dialer's to check
		"xn--80ak6aa92e.com": true,
		"example.c0m":        true,
	} {
		if got := PublicHost(host); got != want {
			t.Errorf("PublicHost(%q) = %v, want %v", host, got, want)
		}
		if got := GlobalHost(host); got != want {
			t.Errorf("GlobalHost(%q) = %v, want %v", host, got, want)
		}
	}
}

func TestPublicHost(t *testing.T) {
	for host, want := range map[string]bool{
		"www.example.org":           true,
		"www.example.org.":          true,
		"203.0.113.20":              true,
		"2001:db8::1":               true,
		"localhost":                 false,
		"localhost.":                false,
		"LOCALHOST":                 false,
		"LocalHost.":                false,
		"app.localhost":             false,
		"app.localhost.":            false,
		"intranet":                  false,
		"127.0.0.1":                 false,
		"[::1]":                     false,
		"::ffff:127.0.0.1":          false,
		"10.1.2.3":                  false,
		"192.168.0.1":               false,
		"172.16.0.1":                false,
		"169.254.169.254":           false,
		"100.64.0.1":                false,
		"0.0.0.0":                   false,
		"224.0.0.1":                 false,
		"fe80::1":                   false,
		"fd00::1":                   false,
		"ff02::1":                   false,
		"::ffff:169.254.1.1":        false,
		"64:ff9b::a9fe:a9fe":        false,
		"255.255.255.255":           false,
		"Example.COM.":              true,
		"8.8.8.8":                   true,
		"[2606:4700::1111]":         true,
		"127.0.0.1.":                false,
		"::1":                       false,
		"":                          false,
		"2001:db8::1%25eth0x":       true, // a zone, not a host of this network: the dialer resolves and checks
		"[64:ff9b::a9fe:a9fe%eth0]": false,
	} {
		if got := PublicHost(host); got != want {
			t.Errorf("PublicHost(%q) = %v, want %v", host, got, want)
		}
	}
}
