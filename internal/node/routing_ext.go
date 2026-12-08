package node

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/metacubex/mihomo/adapter"
	"github.com/metacubex/mihomo/component/proxydialer"
	C "github.com/metacubex/mihomo/constant"

	"mikan/internal/nodeapi"
)

// extProxy is external proxy e as the core's outbound, with the fields its type takes and no
// other: e passed nodeapi.NormalizeExt and CheckExt. way, when set, is the outbound it dials
// its server through (guardedWay); the proxy keeps its IP version for the UDP it relays.
func extProxy(e nodeapi.ExtOutbound, way string) map[string]any {
	p := map[string]any{"name": e.Name, "server": e.Server, "port": e.Port}
	if e.UDP {
		// Not for an HTTP proxy (NormalizeExt), whose options have no such key.
		p["udp"] = true
	}
	if way != "" {
		p["dialer-proxy"] = way
	}
	if e.IPVersion != "" {
		p["ip-version"] = e.IPVersion
	}
	s := e.ExtSettings
	switch e.Type {
	case nodeapi.ExtSOCKS5, nodeapi.ExtHTTP:
		p["type"] = e.Type
		if s.Username != "" {
			p["username"], p["password"] = s.Username, e.Secret
		}
		if s.TLS {
			p["tls"] = true
			if s.SNI != "" {
				p["sni"] = s.SNI
			}
		}
	case nodeapi.ExtShadowsocks:
		p["type"], p["cipher"], p["password"] = "ss", s.Cipher, e.Secret
	case nodeapi.ExtVLESS:
		vlessFields(p, e)
	}
	return p
}

func vlessFields(p map[string]any, e nodeapi.ExtOutbound) {
	s := e.ExtSettings
	p["type"], p["uuid"] = "vless", e.Secret
	if s.Flow != "" {
		p["flow"] = s.Flow
	}
	if s.TLS {
		p["tls"] = true
		if s.SNI != "" {
			p["servername"] = s.SNI
		}
		if len(s.ALPN) > 0 {
			p["alpn"] = s.ALPN
		}
		fp := s.Fingerprint
		if s.RealityPublicKey != "" {
			p["reality-opts"] = map[string]any{"public-key": s.RealityPublicKey, "short-id": s.RealityShortID}
			// REALITY speaks as a browser does: one is needed.
			fp = cmp.Or(fp, "chrome")
		}
		if fp != "" {
			p["client-fingerprint"] = fp
		}
	}
	switch s.Network {
	case "ws":
		ws := map[string]any{"path": cmp.Or(s.Path, "/")}
		if s.Host != "" {
			ws["headers"] = map[string]any{"Host": s.Host}
		}
		p["network"], p["ws-opts"] = "ws", ws
	case "grpc":
		p["network"], p["grpc-opts"] = "grpc", map[string]any{"grpc-service-name": s.ServiceName}
	}
}

// The groups' intervals, as the panel's API bounds them.
const (
	groupInterval     = 300
	minGroupInterval  = 30
	maxGroupInterval  = 86400
	groupTolerance    = 50
	maxGroupTolerance = 10000
)

// groupConfig is group g as the core's proxy-group but for its name, members and test URL;
// false when its strategy is none the node knows.
func groupConfig(g nodeapi.ProxyGroup) (map[string]any, bool) {
	interval := g.IntervalSec
	if interval == 0 {
		interval = groupInterval
	}
	cfg := map[string]any{"type": g.Strategy, "interval": min(max(interval, minGroupInterval), maxGroupInterval)}
	switch g.Strategy {
	case nodeapi.GroupFallback:
	case nodeapi.GroupURLTest:
		tolerance := g.ToleranceMs
		if tolerance == 0 {
			tolerance = groupTolerance
		}
		cfg["tolerance"] = min(max(tolerance, 0), maxGroupTolerance)
	case nodeapi.GroupLoadBalance:
		lb := cmp.Or(g.LBStrategy, nodeapi.BalanceHashing)
		if lb != nodeapi.BalanceHashing && lb != nodeapi.BalanceRoundRobin && lb != nodeapi.BalanceSticky {
			return nil, false
		}
		cfg["strategy"] = lb
	default:
		return nil, false
	}
	return cfg, true
}

// guardedPrefix names the node's guarded ways straight out, a direct outbound per IP version:
// the external proxies dial their servers through them (dialer-proxy) and the groups' DIRECT
// is one. After the config is parsed the node puts the egress guard on them (guardDials), so
// every connection they open, a group's health check too, is refused the private networks and
// the server's own addresses: a name that passed the look before the apply and leads there
// now (DNS rebinding) gets nowhere.
const guardedPrefix = "mikan~direct"

func guardedWay(version string) string {
	if version == "" {
		return guardedPrefix
	}
	return guardedPrefix + "~" + version
}

func isGuardedWay(name string) bool {
	return name == guardedPrefix || strings.HasPrefix(name, guardedPrefix+"~")
}

// guardedWayConfig is the direct outbound named by way (guardedWay).
func guardedWayConfig(way string) map[string]any {
	p := map[string]any{"name": way, "type": "direct"}
	if version, ok := strings.CutPrefix(way, guardedPrefix+"~"); ok {
		p["ip-version"] = version
	}
	return p
}

// guardedWays are the outbounds of the ways in use, by name.
func guardedWays(ways map[string]bool) []map[string]any {
	names := make([]string, 0, len(ways))
	for w := range ways {
		names = append(names, w)
	}
	slices.Sort(names)
	out := make([]map[string]any, 0, len(names))
	for _, w := range names {
		out = append(out, guardedWayConfig(w))
	}
	return out
}

// guardDials puts the egress guard on the guarded ways of a parsed config, in place: the
// groups hold the very proxies the config has. A test bench's node (allowPrivate) leaves
// them as they are.
func guardDials(proxies map[string]C.Proxy, allowPrivate bool) error {
	if allowPrivate {
		return nil
	}
	for name, p := range proxies {
		if !isGuardedWay(name) {
			continue
		}
		ap, ok := p.(*adapter.Proxy)
		if !ok {
			return fmt.Errorf("the guarded way %s is a %T", name, p)
		}
		ap.ProxyAdapter = guardedDirect{ap.ProxyAdapter}
	}
	return nil
}

// guardedDirect is a direct outbound with the egress guard on whatever the connection is:
// the core guards the connections of its server inbounds by itself, not the ones it opens
// for a proxy's server or a health check.
type guardedDirect struct{ C.ProxyAdapter }

func (d guardedDirect) DialContext(ctx context.Context, m *C.Metadata) (C.Conn, error) {
	m.EgressGuard = C.EgressGuardOn
	return d.ProxyAdapter.DialContext(ctx, m)
}

func (d guardedDirect) ListenPacketContext(ctx context.Context, m *C.Metadata) (C.PacketConn, error) {
	m.EgressGuard = C.EgressGuardOn
	return d.ProxyAdapter.ListenPacketContext(ctx, m)
}

// ProbeExt checks the internet through external proxy x, built for the check alone and closed
// after it: the panel tries a proxy from any node, whether its rules use it or not. A proxy
// that does not pass nodeapi.CheckExt is a *nodeapi.Error.
func (e *Engine) ProbeExt(ctx context.Context, x nodeapi.ExtOutbound) (nodeapi.ProbeResult, error) {
	x = nodeapi.NormalizeExt(x)
	x.Name = "mikan~probe"
	if f := nodeapi.CheckExt(x, e.allowPrivate); f != "" {
		return nodeapi.ProbeResult{}, &nodeapi.Error{Code: nodeapi.CodeInvalidExt, Message: f}
	}
	p, err := extOutbound(x, e.allowPrivate)
	if err != nil {
		// The core's words may hold the secret: they stay out of the answer.
		return nodeapi.ProbeResult{}, &nodeapi.Error{Code: nodeapi.CodeInvalidExt, Message: "the core does not take the proxy"}
	}
	defer p.Close()
	e.probeMu.Lock()
	defer e.probeMu.Unlock()
	return probeThrough(ctx, p, ""), nil
}

// extOutbound builds external proxy e on its own, for one check, dialing its server through
// a guarded way of its own. The caller closes it.
func extOutbound(e nodeapi.ExtOutbound, allowPrivate bool) (C.Proxy, error) {
	way, err := adapter.ParseProxy(guardedWayConfig(guardedWay(e.IPVersion)))
	if err != nil {
		return nil, err
	}
	var dial C.ProxyAdapter = way.Adapter()
	if !allowPrivate {
		dial = guardedDirect{dial}
	}
	return adapter.ParseProxy(extProxy(e, ""), adapter.WithDialerForAPI(proxydialer.New(dial, false)))
}
