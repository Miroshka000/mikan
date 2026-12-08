package domain

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"net"
	"slices"
	"strconv"
	"strings"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

// Who holds a port on a node's server. One map answers every "is this port free"
// question: inbounds added and moved in the admin, the CLI and by the automatic moves,
// the cascade relay's port and the subscription port.

// Kinds of PortHolder.
const (
	PortInbound = "inbound"  // an inbound of the node
	PortRelay   = "relay"    // the cascade relay other nodes leave through
	PortPanel   = "panel"    // the panel's own HTTPS, on the panel's node
	PortSub     = "sub"      // the subscription port, on the panel's node
	PortNodeAPI = "node_api" // the node API the panel connects to, on a remote node
	// PortSelfSteal is a remote node's own site on loopback (ClaimSelfStealPort): nothing
	// opens it outside, but no listener of the node may take its port.
	PortSelfSteal = "self_steal"
	// PortSNIRouter is the node's SNI router on TCP 443 (routerPort) while the node has it on,
	// before the node reports a listener there: an inbound behind it listens on a port of its
	// own on loopback, and one on 443 next to it would leave one of the two without the port.
	PortSNIRouter = "sni_router"
)

// HostLookup says what listens on a node's server now, as the node reported it; nil for a
// node that has not (a node before 0.5.0.2, one that does not answer).
type HostLookup func(node int64) *nodeapi.HostPorts

// of is l's answer for node; a nil l knows nothing.
func (l HostLookup) of(node int64) *nodeapi.HostPorts {
	if l == nil {
		return nil
	}
	return l(node)
}

// sshPort is never picked automatically: a relay or a moved inbound there would take
// the admin's way in. An admin may still choose it.
const sshPort = 22

// PortPool is where the panel puts what it places on its own: a blocked inbound's new
// port, a cascade relay. HTTPS runs on these ports too (the alternative ports of CDNs),
// so the traffic still looks like a web server's. The installer opens them in the
// firewall.
var PortPool = []int{2053, 2083, 2087, 2096, 2443, 3443, 4443, 5443, 6443, 7443, 8443, 9443, 10443, 11443, 12443}

// SpareLo and SpareHi bound the ports an automatic pick may take past PortPool when the
// admin allows any port (settings.AnyPort): high ones, and below Linux's ephemeral range,
// so a listener never meets the local port of an outgoing connection. The installer does
// not open them in the firewall.
const (
	SpareLo = 20000
	SpareHi = 32767
)

// maxSpare bounds the spare ports one pick lists: enough to choose from at random.
const maxSpare = 64

// PickPorts lists the ports an automatic pick may take over network, leaving out skip:
// the free ones of PortPool; when none is and anyPort is on, free ones of the spare range.
func (m PortMap) PickPorts(network string, anyPort bool, skip map[string]bool) []string {
	var out []string
	for _, p := range PortPool {
		if port := strconv.Itoa(p); !skip[port] && m.Free(p, network) {
			out = append(out, port)
		}
	}
	if len(out) > 0 || !anyPort {
		return out
	}
	for p := SpareLo; p <= SpareHi && len(out) < maxSpare; p++ {
		if port := strconv.Itoa(p); !skip[port] && m.Free(p, network) {
			out = append(out, port)
		}
	}
	return out
}

// SparePorts are the first n ports of the spare range free over network (Free): where an
// inbound behind the SNI router listens on loopback, which the firewall need not open.
func (m PortMap) SparePorts(network string, n int) []string {
	var out []string
	for p := SpareLo; p <= SpareHi && len(out) < n; p++ {
		if m.Free(p, network) {
			out = append(out, strconv.Itoa(p))
		}
	}
	return out
}

// PortHolder is what holds a port. Name and ID are an inbound's; the other kinds are one
// per node.
type PortHolder struct {
	Kind string
	Name string
	ID   int64
}

// InboundHolder is in as the holder of its port, to leave it out of its own check.
func InboundHolder(in db.Inbound) PortHolder {
	return PortHolder{Kind: PortInbound, Name: in.Name, ID: in.ID}
}

// is says whether h and o are one holder.
func (h PortHolder) is(o PortHolder) bool {
	return h.Kind == o.Kind && h.ID == o.ID
}

// portCodes are the API's codes for what holds a port, by kind. inbound is what an inbound
// that asks for the port is told: port_in_use for another inbound, whose name goes with it.
// sub is what the subscription port is told. It lives on the panel's own node, where no node
// API, node's own site or second subscription port listens: those keep the inbound's words.
// Every kind has both (TestEveryPortKindHasCodes).
var portCodes = map[string]struct{ inbound, sub string }{
	PortInbound:   {"port_in_use", "sub_port_inbound"},
	PortRelay:     {"port_relay", "sub_port_relay"},
	PortPanel:     {"port_panel", "sub_port_panel"},
	PortSub:       {"port_sub", "port_sub"},
	PortNodeAPI:   {"port_node_api", "port_node_api"},
	PortSelfSteal: {"port_self_steal", "port_self_steal"},
	PortSNIRouter: {"port_sni_router", "sub_port_sni_router"},
}

// PortKinds are the kinds of PortHolder, sorted.
func PortKinds() []string { return slices.Sorted(maps.Keys(portCodes)) }

// Code is the API's code for the port h holds, as an inbound that asks for it is told.
func (h PortHolder) Code() string { return portCodes[h.Kind].inbound }

// SubCode is the API's code for the port h holds, as the subscription port is told.
func (h PortHolder) SubCode() string { return portCodes[h.Kind].sub }

// PortInUseError names what already listens on the port.
type PortInUseError struct{ PortHolder }

func (e *PortInUseError) Error() string {
	if e.Kind == PortInbound {
		return "port_in_use: " + e.Name
	}
	return "port_in_use: " + e.Kind
}

type portUse struct {
	holder  PortHolder
	lo, hi  int
	network string
	off     bool         // a disabled inbound: holds nothing now, but automatic picks keep off its port
	yield   []PortHolder // the holders this one leaves the port to in Busy (reserveRouter)
}

// PortMap is every port taken on one node's server, over TCP and UDP. A Hysteria2
// hopping range takes every port in it.
type PortMap struct {
	uses []portUse
	host *nodeapi.HostPorts // what listens on the server, see WithHost
}

// NodePorts maps the ports of node: its inbounds, its cascade relay, the panel's port and the
// subscription port on the panel's own node or the node API's port and the node's own site on
// a remote one, and TCP 443 for the node's SNI router while it is on. A read error is
// returned: a port is never free because the map is short.
func NodePorts(ctx context.Context, q *db.Queries, node db.Node) (PortMap, error) {
	var m PortMap
	if node.Address == "" {
		set := settings.New(q)
		for _, s := range []struct{ kind, key string }{{PortPanel, settings.KeyPanelPort}, {PortSub, settings.KeySubPort}} {
			p, _, err := settings.Get[int](ctx, set, s.key)
			if err != nil {
				return PortMap{}, err
			}
			if p > 0 {
				m.add(PortHolder{Kind: s.kind}, strconv.Itoa(p), "tcp", false)
			}
		}
	} else if _, p, err := net.SplitHostPort(node.Address); err == nil {
		m.add(PortHolder{Kind: PortNodeAPI}, p, "tcp", false)
	}
	if node.Address != "" && node.SelfStealPort > 0 {
		m.add(PortHolder{Kind: PortSelfSteal}, strconv.Itoa(int(node.SelfStealPort)), "tcp", false)
	}
	r, err := q.GetNodeRelay(ctx, node.ID)
	switch {
	case err == nil:
		m.add(PortHolder{Kind: PortRelay}, r.Port, "tcp", false)
	case !errors.Is(err, sql.ErrNoRows):
		return PortMap{}, err
	}
	inbounds, err := q.ListNodeInbounds(ctx, node.ID)
	if err != nil {
		return PortMap{}, err
	}
	for _, in := range inbounds {
		m.add(InboundHolder(in), in.Port, InboundNetwork(in), in.Enabled == 0)
	}
	if node.SniRouter != 0 {
		m.reserveRouter()
	}
	return m, nil
}

// reserveRouter holds TCP 443 for the node's SNI router, after everything else, so Busy names
// what else holds the port first. What is on 443 already keeps it through its own checks: an
// inbound there from before the router came on, one behind the router left there by an older
// panel (sni443Port), the relay or the subscription port. The router takes the port from no
// one; it keeps new holders off it.
func (m *PortMap) reserveRouter() {
	p := FirstPort(routerPort)
	r := portUse{holder: PortHolder{Kind: PortSNIRouter}, lo: p, hi: p, network: "tcp"}
	for _, u := range m.uses {
		if u.network == r.network && u.lo <= p && p <= u.hi {
			r.yield = append(r.yield, u.holder)
		}
	}
	m.uses = append(m.uses, r)
}

// WithHost adds what the node's server reports as listening, mikan's own listeners among
// it. Only Free looks at it: a port another program holds is not one to pick, but
// Busy, which refuses the admin's choice, names holders by what mikan knows of them, so
// an inbound keeps its own port while it is listening on it.
func (m PortMap) WithHost(h *nodeapi.HostPorts) PortMap {
	m.host = h
	return m
}

// PortSpec identifies a port or port range (e.g. "20000-20100") together with its transport network.
type PortSpec struct {
	Port    string
	Network string
}

// Reserve marks spec on network as busy for pending allocations in memory.
func (m *PortMap) Reserve(spec, network string) {
	if strings.TrimSpace(spec) == "" {
		return
	}
	m.add(PortHolder{Kind: PortInbound, Name: "pending"}, spec, network, false)
}

// WithoutInbounds returns a copy of m with inbounds in ids omitted (for port picking
// before an atomic replace transaction removes them).
func (m PortMap) WithoutInbounds(ids map[int64]bool) PortMap {
	if len(ids) == 0 {
		return m
	}
	filtered := make([]portUse, 0, len(m.uses))
	for _, u := range m.uses {
		if u.holder.Kind == PortInbound && ids[u.holder.ID] {
			continue
		}
		filtered = append(filtered, u)
	}
	m.uses = filtered
	return m
}

func (m *PortMap) add(h PortHolder, spec, network string, off bool) {
	if lo, hi, ok := ParsePort(spec); ok {
		m.uses = append(m.uses, portUse{holder: h, lo: lo, hi: hi, network: network, off: off})
	}
}

// Busy returns what other than self listens on spec, a port or a range, over network.
// A disabled inbound holds nothing: it is checked when it comes back on.
func (m PortMap) Busy(spec, network string, self PortHolder) (PortHolder, bool) {
	lo, hi, ok := ParsePort(spec)
	if !ok {
		return PortHolder{}, false
	}
	for _, u := range m.uses {
		if !u.off && u.network == network && !u.holder.is(self) && !slices.ContainsFunc(u.yield, self.is) && lo <= u.hi && u.lo <= hi {
			return u.holder, true
		}
	}
	return PortHolder{}, false
}

// Free says whether an automatic pick may take port over network: nothing holds it, not
// even a disabled inbound that may come back on, no other program listens on it (as far
// as the node said), and it is not SSH's.
func (m PortMap) Free(port int, network string) bool {
	if port == sshPort || m.host.Listens(network, port) {
		return false
	}
	for _, u := range m.uses {
		if u.network == network && u.lo <= port && port <= u.hi {
			return false
		}
	}
	return true
}

// CheckPort refuses spec over network on node with a *PortInUseError when something
// other than self holds it.
func CheckPort(ctx context.Context, q *db.Queries, node db.Node, spec, network string, self PortHolder) error {
	m, err := NodePorts(ctx, q, node)
	if err != nil {
		return err
	}
	if h, busy := m.Busy(spec, network, self); busy {
		return &PortInUseError{h}
	}
	return nil
}

// ParsePort reads a port ("443") or a Hysteria2 hopping range ("20000-30000"): the one
// grammar of an inbound's port, for the panel, its checks and the subscription alike.
func ParsePort(spec string) (lo, hi int, ok bool) {
	a, b, isRange := strings.Cut(spec, "-")
	lo, err := strconv.Atoi(a)
	if err != nil || lo < 1 || lo > 65535 {
		return 0, 0, false
	}
	if !isRange {
		return lo, lo, true
	}
	hi, err = strconv.Atoi(b)
	if err != nil || hi <= lo || hi > 65535 {
		return 0, 0, false
	}
	return lo, hi, true
}

// FirstPort is the port a client first dials for spec: the port itself, or the start of a
// hopping range. 0 when spec is neither.
func FirstPort(spec string) int {
	lo, _, ok := ParsePort(spec)
	if !ok {
		return 0
	}
	return lo
}
