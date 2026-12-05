package api

import (
	"context"
	"net"
	"net/netip"
	"strconv"
	"time"

	"mikan/internal/netaddr"
	"mikan/internal/nodeapi"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/nodesync"
	"mikan/internal/panel/store/db"
)

// relayIPv6Wait bounds the dial of a node's relay over IPv6.
const relayIPv6Wait = 4 * time.Second

// panelHasIPv6 says whether the panel's own server has a public IPv6 address: without one the
// panel cannot tell a port closed over IPv6 from its own missing way there. Tests put their
// answer here.
var panelHasIPv6 = func() bool {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, a := range addrs {
		p, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		if ip, ok := netip.AddrFromSlice(p.IP); ok && ip.Is6() && !ip.Is4In6() && netaddr.IsPublic(ip) {
			return true
		}
	}
	return false
}

// dialIPv6 connects to addr over IPv6; tests put their own here.
var dialIPv6 = func(ctx context.Context, addr string) error {
	c, err := (&net.Dialer{}).DialContext(ctx, "tcp6", addr)
	if err != nil {
		return err
	}
	return c.Close()
}

// relaysOverIPv6 says whether node id's relay listens over IPv6 as well, by the version it
// last reported (nodesync.RelaysOverIPv6); one that has not reported is not counted on.
func (h *handlers) relaysOverIPv6(id int64) bool {
	if h.d.Nodes == nil {
		return false
	}
	hv, ok := h.d.Nodes.Health(id)
	return ok && nodesync.RelaysOverIPv6(hv.Health.Version)
}

// relayIPv6Items dial a remote node's relay over IPv6, at the address other nodes' cascades
// go to over IPv6, while other nodes leave through it and it has such an address: a firewall
// that opens the port for IPv4 alone (ufw with IPV6=no, a hoster's rules) closes those
// cascades and nothing else.
func (h *handlers) relayIPv6Items(ctx context.Context, n db.Node) []CheckItem {
	r, live := h.liveRelay(ctx, n.ID)
	addr, port := h.nodeIPv6(n).Addr(), domain.FirstPort(r.Port)
	if !live || addr == "" || port == 0 {
		return nil
	}
	it := CheckItem{ID: "relay_ipv6", Status: nodeapi.CheckOK, Params: map[string]string{"port": strconv.Itoa(port), "addr": addr}}
	if !panelHasIPv6() {
		it.Status, it.Code = nodeapi.CheckSkip, "no_route"
		return []CheckItem{it}
	}
	c, cancel := context.WithTimeout(ctx, relayIPv6Wait)
	defer cancel()
	err := dialIPv6(c, net.JoinHostPort(addr, strconv.Itoa(port)))
	switch code := nodeapi.Classify(err); code {
	case "":
	case nodeapi.LinkRefused:
		// Something answers at the address, but nothing takes the port over IPv6: a node older
		// than its relay on both families, or for a newer one a firewall that refuses rather
		// than drops.
		it.Status, it.Code, it.Fix, it.Detail = nodeapi.CheckWarn, "refused", "update_node", err.Error()
		if h.relaysOverIPv6(n.ID) {
			it.Code, it.Fix = "closed", "open_port"
		}
	case nodeapi.LinkUnreachable:
		it.Status, it.Code, it.Detail = nodeapi.CheckSkip, "no_route", err.Error()
	default:
		it.Status, it.Code, it.Fix, it.Detail = nodeapi.CheckWarn, "closed", "open_port", err.Error()
	}
	return []CheckItem{it}
}
