package domain

import (
	"context"
	"errors"
	"net/netip"
	"strings"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/store/db"
)

// How a source node of a cascade reaches its exit's relay, per link (relay_users.ip_version):
// over IPv4 or IPv6 alone, either one first, or as the panel picks (auto). The scheme it is
// for: clients reach a node over IPv4, that node goes on to the exit over IPv6, and the exit
// leaves for the internet over IPv4 (the exit's egress_ip_version).

// TransportAuto leaves the way to the panel: over IPv6 (IPv4 next) when both nodes reach the
// internet over IPv6 and the exit has an IPv6 address, as before otherwise.
const TransportAuto = "auto"

// ErrIPv6Unavailable: a link set to IPv6 alone has no IPv6 address of its exit to go to.
var ErrIPv6Unavailable = errors.New("ipv6_unavailable")

// ErrNoLink: the source node does not go out through that exit (no key of it there).
var ErrNoLink = errors.New("exit_not_found")

// NormalizeTransport checks a link's IP version: auto (stored as "") or one of the
// nodeapi.IPVersion* ways but dual, which auto stands for.
func NormalizeTransport(v string) (string, error) {
	v = strings.ToLower(strings.TrimSpace(v))
	switch v {
	case "", TransportAuto:
		return "", nil
	case nodeapi.IPVersion4, nodeapi.IPVersion6, nodeapi.IPVersion4Prefer, nodeapi.IPVersion6Prefer:
		return v, nil
	}
	return "", ErrIPVersion
}

// TransportView is a link's IP version as the API shows it: auto for none.
func TransportView(v string) string {
	if v == "" {
		return TransportAuto
	}
	return v
}

// NodeIPv6 is what the panel knows of a node's IPv6: the admin's address (nodes.ipv6_host),
// the one the node found on its interfaces and whether the internet answered it over IPv6.
type NodeIPv6 struct {
	Host     string
	Detected string
	OK       bool
}

// Addr is the node's IPv6 address for the other nodes: the admin's, else the one it found.
func (v NodeIPv6) Addr() string {
	if v.Host != "" {
		return v.Host
	}
	return v.Detected
}

// IPv6Ready says whether a link from src to exit may go over IPv6 by itself (auto): both
// reach the internet over IPv6 and the exit has an IPv6 address.
func IPv6Ready(src, exit NodeIPv6) bool {
	return src.OK && exit.OK && exit.Addr() != ""
}

// Transport is how a source node dials its exit's relay: the host and the ip-version of its
// outbound ("" leaves it to the core, both families).
type Transport struct {
	Host      string
	IPVersion string
}

// ExitTransport is how src reaches exit over a link set to version (NormalizeTransport's):
// host is where the exit is reached otherwise (NodeHost; the panel's address for its own
// node). Over IPv6 the link goes to the exit's own IPv6 address the admin gave, else to its
// name when host is one (the core takes the name's IPv6 record), else to the address the
// exit found. IPv6 alone with no IPv6 address known is ErrIPv6Unavailable; IPv6 first falls
// back to host.
func ExitTransport(version, host string, src, exit NodeIPv6) (Transport, error) {
	switch version {
	case nodeapi.IPVersion4, nodeapi.IPVersion4Prefer:
		return Transport{Host: host, IPVersion: version}, nil
	case nodeapi.IPVersion6:
		if exit.Addr() == "" {
			return Transport{}, ErrIPv6Unavailable
		}
		return Transport{Host: ipv6Way(exit, host), IPVersion: version}, nil
	case nodeapi.IPVersion6Prefer:
		if exit.Addr() == "" {
			return Transport{Host: host, IPVersion: version}, nil
		}
		return Transport{Host: ipv6Way(exit, host), IPVersion: version}, nil
	}
	if IPv6Ready(src, exit) {
		return Transport{Host: ipv6Way(exit, host), IPVersion: nodeapi.IPVersion6Prefer}, nil
	}
	return Transport{Host: host}, nil
}

// ipv6Way is where a link over IPv6 goes (see ExitTransport).
func ipv6Way(exit NodeIPv6, host string) string {
	if exit.Host != "" {
		return exit.Host
	}
	if _, err := netip.ParseAddr(strings.Trim(host, "[]")); err != nil && host != "" {
		return host
	}
	return exit.Detected
}

// SetLinkTransport sets how node src reaches exit's relay (NormalizeTransport's version). It
// is ErrNoLink when src does not go out through exit, ErrIPv6Unavailable for IPv6 alone
// to an exit with no IPv6 address (exitIPv6). It runs on the caller's transaction.
func SetLinkTransport(ctx context.Context, q *db.Queries, src, exit int64, version string, exitIPv6 NodeIPv6) error {
	v, err := NormalizeTransport(version)
	if err != nil {
		return err
	}
	if v == nodeapi.IPVersion6 && exitIPv6.Addr() == "" {
		return ErrIPv6Unavailable
	}
	n, err := q.SetRelayLinkIPVersion(ctx, db.SetRelayLinkIPVersionParams{IpVersion: v, ExitNodeID: exit, SrcNodeID: src})
	if err == nil && n == 0 {
		return ErrNoLink
	}
	return err
}
