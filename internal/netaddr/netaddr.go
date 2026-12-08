// Package netaddr says where an address leads: to the internet, or to this host, its network,
// a carrier's NAT or nowhere a unicast dial can go. Every check of mikan that asks whether an
// address is public is Classify, each with its own policy on top: what a CA can validate, what
// the panel may dial for the admin, what an import may reach.
package netaddr

import (
	"net/netip"
	"slices"
	"strings"
)

// Kind is what an address is.
type Kind int

const (
	Public      Kind = iota
	Invalid          // not an address at all
	Unspecified      // 0.0.0.0, ::
	Loopback         // 127.0.0.0/8, ::1
	Private          // RFC 1918, fc00::/7
	Shared           // 100.64.0.0/10: carrier-grade NAT (RFC 6598), where Tailscale puts its peers
	LinkLocal        // 169.254.0.0/16, fe80::/10: the cloud's metadata service lives here
	Multicast
	Broadcast // 255.255.255.255
)

var (
	shared    = netip.MustParsePrefix("100.64.0.0/10")
	nat64     = netip.MustParsePrefix("64:ff9b::/96")
	sixToFour = netip.MustParsePrefix("2002::/16")
	broadcast = netip.AddrFrom4([4]byte{255, 255, 255, 255})
)

// reserved are the ranges of the IANA special-purpose registries that no host on the internet
// holds and that Classify still counts as Public: examples and tests use the documentation
// ranges for addresses of the internet. The Citrus core refuses them as a public REALITY
// target (component/publicaddr), and so does Global.
var reserved = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),       // "this network"
	netip.MustParsePrefix("192.0.0.0/24"),    // IETF protocol assignments
	netip.MustParsePrefix("192.0.2.0/24"),    // TEST-NET-1
	netip.MustParsePrefix("198.18.0.0/15"),   // benchmarking, the default fake-ip range
	netip.MustParsePrefix("198.51.100.0/24"), // TEST-NET-2
	netip.MustParsePrefix("203.0.113.0/24"),  // TEST-NET-3
	netip.MustParsePrefix("240.0.0.0/4"),     // reserved
	netip.MustParsePrefix("::/96"),           // IPv4-compatible, deprecated
	netip.MustParsePrefix("64:ff9b:1::/48"),  // local-use NAT64
	netip.MustParsePrefix("100::/64"),        // discard-only
	netip.MustParsePrefix("2001:db8::/32"),   // documentation
	netip.MustParsePrefix("fec0::/10"),       // site-local, deprecated
}

// metadata are the clouds' metadata services outside the link-local range, which Classify
// already tells apart: a panel's server may sit in a cloud, and an address a policy otherwise
// lets through (a public one, one of the server's network) must still not be one of these.
var metadata = []netip.Addr{
	netip.MustParseAddr("fd00:ec2::254"),   // AWS, over IPv6
	netip.MustParseAddr("fd20:ce::254"),    // Google Cloud, over IPv6
	netip.MustParseAddr("100.100.100.200"), // Alibaba Cloud
	netip.MustParseAddr("168.63.129.16"),   // Azure's WireServer
	netip.MustParseAddr("192.0.0.192"),     // Oracle Cloud, the older service
}

// Metadata says whether a is a cloud's metadata service outside the link-local range, judged
// as Unwrap has it.
func Metadata(a netip.Addr) bool { return slices.Contains(metadata, Unwrap(a)) }

// Unwrap is the address a dial judges: an IPv4-mapped one as IPv4, an IPv4 address inside
// the NAT64 prefix as itself, so 64:ff9b::a9fe:a9fe does not reach 169.254.169.254, and none
// with a zone. No prefix holds an address with a zone (netip), while Linux dials one that is
// not link-local the same with a zone or without: 64:ff9b::a9fe:a9fe%eth0 is the metadata
// service all the same.
func Unwrap(a netip.Addr) netip.Addr {
	a = a.WithZone("").Unmap()
	if nat64.Contains(a) {
		b := a.As16()
		return netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]})
	}
	return a
}

// Classify says what a is, judged as Unwrap has it.
func Classify(a netip.Addr) Kind {
	if !a.IsValid() {
		return Invalid
	}
	a = Unwrap(a)
	switch {
	case a.IsUnspecified():
		return Unspecified
	case a.IsLoopback():
		return Loopback
	case a.IsPrivate():
		return Private
	case shared.Contains(a):
		return Shared
	case a.IsLinkLocalUnicast():
		return LinkLocal
	case a.IsMulticast():
		return Multicast
	case a == broadcast:
		return Broadcast
	}
	return Public
}

// IsPublic: an address on the internet, not one of this host's, its network's or a carrier's
// NAT, and not one no unicast dial goes to.
func IsPublic(a netip.Addr) bool { return Classify(a) == Public }

// Global: an address of a host on the internet as the Citrus core judges a public REALITY
// target (publicaddr.IsPublicIP): IsPublic and outside reserved, a 6to4 address judged by the
// IPv4 address inside it and one with a zone by the address alone. The core refuses to start
// a listener whose public-dest is a literal it does not take for one.
func Global(a netip.Addr) bool {
	a = a.WithZone("")
	if sixToFour.Contains(a) {
		b := a.As16()
		a = netip.AddrFrom4([4]byte(b[2:6]))
	}
	a = Unwrap(a)
	return IsPublic(a) && !slices.ContainsFunc(reserved, func(p netip.Prefix) bool { return p.Contains(a) })
}

// PublicHost is the syntax of a host that may be dialed on behalf of the admin: DNS names
// and public addresses pass, literal private addresses, localhost in any spelling, bare
// names and what is no DNS name (127.1, 0x7f.1: an address to a resolver) do not. It does
// not resolve: a name that leads to a private address passes here, and whoever dials it
// checks the address it gets (scan.Check, Inbounds.CheckTemplate).
func PublicHost(h string) bool { return judgeHost(h, IsPublic) }

// GlobalHost is PublicHost with a literal address held to Global: a host the Citrus core
// takes for one on the internet when it starts a listener.
func GlobalHost(h string) bool { return judgeHost(h, Global) }

// judgeHost passes DNS names and refuses localhost in any spelling and bare names; a literal
// address is public's to judge.
func judgeHost(h string, public func(netip.Addr) bool) bool {
	// "localhost." and "LOCALHOST" are the same name; so is anything under .localhost.
	h = strings.ToLower(strings.TrimSuffix(strings.Trim(h, "[]"), "."))
	if h == "localhost" || strings.HasSuffix(h, ".localhost") || !strings.Contains(h, ".") && !strings.Contains(h, ":") {
		return false
	}
	if a, err := netip.ParseAddr(h); err == nil {
		return public(a)
	}
	return dnsName(h)
}

// dnsName: labels none of which is empty, no colon (that is an IPv6 address netip did not
// take), and a last label that is no number. A resolver reads a host that ends in a number as
// an IPv4 address in inet_aton's forms (127.1, 0177.0.0.1, 0x7f.1 are 127.0.0.1), and no TLD
// is a number, so such a host is an address in disguise or nothing.
func dnsName(h string) bool {
	if strings.Contains(h, ":") {
		return false
	}
	labels := strings.Split(h, ".")
	return !slices.Contains(labels, "") && !numeric(labels[len(labels)-1])
}

// numeric: a label inet_aton takes for a number: decimal or octal digits, or 0x and hex ones.
func numeric(label string) bool {
	if hex, ok := strings.CutPrefix(label, "0x"); ok {
		return strings.Trim(hex, "0123456789abcdef") == ""
	}
	return strings.Trim(label, "0123456789") == ""
}
