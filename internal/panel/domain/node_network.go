package domain

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"time"

	"mikan/internal/netaddr"
	"mikan/internal/nodeapi"
	"mikan/internal/panel/store/db"
)

// A node's network beyond its address: the IPv6 address the admin gives it for the cascades
// of other nodes, how its traffic leaves for the internet, and the country of its server.

var (
	// ErrIPv6Host: a node's IPv6 address is not a public IPv6 address.
	ErrIPv6Host = errors.New("ipv6_host_invalid")
	// ErrIPVersion: not one of the ways to an address (nodeapi.IPVersion*, auto for a link).
	ErrIPVersion = errors.New("ip_version_invalid")
	// ErrCountry: not a country code of two letters (ISO 3166-1 alpha-2).
	ErrCountry = errors.New("country_invalid")
)

// NormalizeIPv6Host checks an IPv6 address of a node and writes it the one way: a public
// IPv6 address, not loopback, link-local, private or IPv4 written as IPv6, with no zone;
// brackets are taken off. "" is none.
func NormalizeIPv6Host(s string) (string, error) {
	s = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(s), "["), "]")
	if s == "" {
		return "", nil
	}
	a, err := netip.ParseAddr(s)
	if err != nil || !a.Is6() || a.Is4In6() || a.Zone() != "" || !netaddr.IsPublic(a) {
		return "", ErrIPv6Host
	}
	return a.String(), nil
}

// NormalizeEgressIPVersion checks how a node's traffic leaves for the internet: one of the
// nodeapi.IPVersion* ways, lowercase. "" and dual are both as the system has them: "".
func NormalizeEgressIPVersion(v string) (string, error) {
	v = strings.ToLower(strings.TrimSpace(v))
	if v == "" || v == nodeapi.IPVersionDual {
		return "", nil
	}
	if !nodeapi.ValidIPVersion(v) {
		return "", ErrIPVersion
	}
	return v, nil
}

// NormalizeCountry checks a country code and writes it in capitals; "" is unknown.
func NormalizeCountry(c string) (string, error) {
	c = strings.ToUpper(strings.TrimSpace(c))
	if c == "" {
		return "", nil
	}
	if len(c) != 2 || c[0] < 'A' || c[0] > 'Z' || c[1] < 'A' || c[1] > 'Z' {
		return "", ErrCountry
	}
	return c, nil
}

// checkNetwork refuses a patch whose network fields do not hold.
func (p NodePatch) checkNetwork() error {
	_, _, _, err := p.network(db.Node{})
	return err
}

// network is cur's network fields with the patch's over them, normalized; any refusal of a
// field is the error.
func (p NodePatch) network(cur db.Node) (ipv6Host, egress, country string, err error) {
	ipv6Host, egress, country = cur.Ipv6Host, cur.EgressIpVersion, cur.Country
	if p.IPv6Host != nil {
		if ipv6Host, err = NormalizeIPv6Host(*p.IPv6Host); err != nil {
			return "", "", "", err
		}
	}
	if p.EgressIPVersion != nil {
		if egress, err = NormalizeEgressIPVersion(*p.EgressIPVersion); err != nil {
			return "", "", "", err
		}
	}
	if p.Country != nil {
		if country, err = NormalizeCountry(*p.Country); err != nil {
			return "", "", "", err
		}
	}
	return ipv6Host, egress, country, nil
}

// writeNetwork writes the network fields the patch names over cur, on the caller's
// transaction; a patch that names none writes nothing.
func (p NodePatch) writeNetwork(ctx context.Context, q *db.Queries, cur db.Node, now time.Time) error {
	if p.IPv6Host == nil && p.EgressIPVersion == nil && p.Country == nil {
		return nil
	}
	ipv6Host, egress, country, err := p.network(cur)
	if err != nil {
		return err
	}
	return q.SetNodeNetwork(ctx, db.SetNodeNetworkParams{Ipv6Host: ipv6Host, EgressIpVersion: egress, Country: country, UpdatedAt: now.Unix(), ID: cur.ID})
}

// ReportedIPv6 is what a node said of its IPv6 (nodeapi.Health.IPv6), as far as it may be
// taken: an address only when it is a public IPv6 one, since the other nodes are sent to it.
// known is false when the node said nothing.
func ReportedIPv6(s *nodeapi.IPv6Status) (addr string, ok, known bool) {
	if s == nil {
		return "", false, false
	}
	addr, err := NormalizeIPv6Host(s.Addr)
	if err != nil || addr == "" {
		return "", false, true
	}
	return addr, s.OK, true
}
