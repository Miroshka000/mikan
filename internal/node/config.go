package node

import (
	"encoding/json"
	"maps"
	"slices"

	"github.com/metacubex/mihomo/listener"

	"mikan/internal/nodeapi"
	"mikan/internal/proto"
)

// Traffic to the node's own networks is refused: without these rules any VPN user could
// reach the host's loopback services or the cloud metadata endpoint (169.254.169.254).
// IP rules without no-resolve also catch domains that resolve to private addresses.
var privateRules = []string{
	"IP-CIDR,0.0.0.0/8,REJECT",
	"IP-CIDR,10.0.0.0/8,REJECT",
	"IP-CIDR,100.64.0.0/10,REJECT",
	"IP-CIDR,127.0.0.0/8,REJECT",
	"IP-CIDR,169.254.0.0/16,REJECT",
	"IP-CIDR,172.16.0.0/12,REJECT",
	"IP-CIDR,192.168.0.0/16,REJECT",
	"IP-CIDR,224.0.0.0/3,REJECT",
	"IP-CIDR6,::/128,REJECT", // "any address": a connection to it reaches the host itself
	"IP-CIDR6,::1/128,REJECT",
	// IPv4 written as IPv6 (::ffff:127.0.0.1) does not match the IPv4 ranges above.
	"IP-CIDR6,::ffff:0:0/96,REJECT",
	"IP-CIDR6,fc00::/7,REJECT",
	"IP-CIDR6,fe80::/10,REJECT",
}

// routingRules are the node's rules in their order: its own REJECT rules (private networks,
// port 25, the egress filters), the server's routing (routed, planRouting's), the inbounds'
// cascades, WARP, straight out. Nothing of the routing comes before a REJECT rule: it cannot
// open what they close, an inverted rule or one for every connection included.
func routingRules(st nodeapi.DesiredState, allowPrivate bool, routed []string) ([]string, map[string][]string) {
	var r []string
	if !allowPrivate {
		r = append(r, privateRules...)
	}
	// Outbound SMTP from a shared VPN IP gets the address blacklisted within hours.
	r = append(r, "DST-PORT,25,REJECT")
	global, scoped := egressRules(st)
	r = append(r, scoped...)
	r = append(r, global...)
	r = append(r, routed...)
	r = append(r, exitRules(st)...)
	r = append(r, warpRules(st)...)
	return append(r, "MATCH,"+directWay(st)), paymentRules(st, global)
}

// egressProxy is the way straight out to the internet when the state names an IP version for
// it (DesiredState.EgressIPVersion): a direct outbound of the core with that ip-version. The
// core's own DIRECT keeps its defaults, and its name is the core's: a proxy of the config
// may not take it.
const egressProxy = "EGRESS"

// egressVersion is the state's IP version for the way straight out; "" when the state leaves
// it to the system: none, dual, or a word the node does not know (a newer panel's), which
// must not take the node's config down.
func egressVersion(st nodeapi.DesiredState) string {
	if v := st.EgressIPVersion; v != nodeapi.IPVersionDual && nodeapi.ValidIPVersion(v) {
		return v
	}
	return ""
}

// directWay names the way straight out in the rules.
func directWay(st nodeapi.DesiredState) string {
	if egressVersion(st) != "" {
		return egressProxy
	}
	return "DIRECT"
}

// outbounds are the proxies besides DIRECT: the way straight out with an IP version of its
// own, WARP, the other nodes used as exits and the routing's external proxies.
func outbounds(st nodeapi.DesiredState, rt routing) ([]any, error) {
	out := []any{}
	if v := egressVersion(st); v != "" {
		out = append(out, map[string]any{"name": egressProxy, "type": "direct", "ip-version": v})
	}
	if st.Warp != nil {
		p, err := warpProxyConfig(st.Warp)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	for _, e := range st.Exits {
		p, err := exitProxyConfig(e)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	for _, p := range rt.proxies {
		out = append(out, p)
	}
	return out, nil
}

// speaksHTTP says whether listener l is VLESS or Trojan on an HTTP transport (WebSocket, gRPC,
// XHTTP): the ones that answer any request of a browser (Citrus' fallback-page).
func speaksHTTP(l map[string]any) bool {
	if l["type"] != "vless" && l["type"] != "trojan" {
		return false
	}
	ws, _ := l["ws-path"].(string)
	grpc, _ := l["grpc-service-name"].(string)
	_, xhttp := l["xhttp-config"]
	return ws != "" || grpc != "" || xhttp && l["type"] == "vless"
}

// buildConfig renders the core's config for st as JSON, which the core's YAML parser
// accepts, with cert, the node's certificate, and front, the file of the node's front page
// ("" none) that its inbounds on an HTTP transport give strangers. log-level warning keeps
// per-connection lines out of the core's own output; the ones that still come through are
// dropped by pumpLogs.
//
// A listener that does not pass the checks is left out and reported in rejected (not OK,
// with the reason): one broken inbound must not stop the node from taking every other
// change of the state, new users and policies included. What the whole state needs, the
// outbounds, is an error as before.
func buildConfig(st nodeapi.DesiredState, cert proto.Cert, allowPrivate bool, front string) (raw []byte, rejected []nodeapi.ListenerStatus, err error) {
	return buildConfigCerts(st, cert, nil, front, planRouting(st, routeEnv{allowPrivate: allowPrivate}))
}

// buildConfigCerts is buildConfig with the inbounds' own certificates and the state's routing
// as the node writes it (planRouting).
func buildConfigCerts(st nodeapi.DesiredState, cert proto.Cert, customCerts map[string]proto.Cert, front string, rt routing) (raw []byte, rejected []nodeapi.ListenerStatus, err error) {
	listeners := make([]map[string]any, 0, len(st.Inbounds)+1)
	keep := func(name string, l map[string]any, err error) {
		if err == nil {
			// The parser mihomo applies the config with; it opens nothing.
			_, err = listener.ParseListener(l)
		}
		if err != nil {
			rejected = append(rejected, nodeapi.ListenerStatus{Name: name, Error: err.Error(), Code: nodeapi.ListenerRejected})
			return
		}
		listeners = append(listeners, l)
	}
	for _, in := range st.Inbounds {
		slots := st.Slots
		if st.PaymentAccess != nil && in.Name == st.PaymentAccess.Inbound && in.Pool == "" {
			if t, err := template(in); err == nil && t.Type() == "vless" {
				slots = slices.Concat(slots, st.PaymentAccess.Slots)
			}
		}
		inCert := cert
		if c, ok := customCerts[in.Name]; ok && c.CertPath != "" {
			inCert = c
		}
		l, err := listenerFor(in, slots, inCert, proto.Options{SelfStealPort: st.SelfStealPort})
		if err == nil {
			strictNames(l, in.ServerNames, inCert)
		}
		// Behind the SNI router an inbound takes connections from it alone, each with the
		// client's address in a PROXY header.
		if err == nil && st.Router.Routed(in.Name) {
			l["listen"], l["proxy-protocol"], l["proxy-protocol-trusted"] = "127.0.0.1", true, []string{"loopback"}
		}
		// A stranger's request on an HTTP transport gets the front page, not a bare 404.
		if err == nil && front != "" && speaksHTTP(l) {
			l["fallback-page"] = front
		}
		keep(in.Name, l, err)
	}
	if st.Relay != nil {
		l, err := relayListener(st.Relay, cert, st.SelfStealPort)
		keep(nodeapi.RelayListener, l, err)
	}
	proxies, err := outbounds(st, rt)
	if err != nil {
		return nil, nil, err
	}
	groups := make([]any, 0, len(rt.groups))
	for _, g := range rt.groups {
		groups = append(groups, g)
	}
	rules, sub := routingRules(st, rt.env.allowPrivate, rt.rules)
	cfg := map[string]any{
		"mode":              "rule",
		"log-level":         "warning",
		"ipv6":              true,
		"allow-lan":         false,
		"mixed-port":        0,
		"find-process-mode": "off",
		"profile":           map[string]any{"store-selected": false, "store-fake-ip": false},
		"dns":               dnsConfig(st.DNS),
		"sniffer":           snifferConfig(st.DNS, rt.sniff),
		"proxies":           proxies,
		"proxy-groups":      groups,
		"rules":             rules,
		"sub-rules":         sub,
		"listeners":         listeners,
	}
	maps.Copy(cfg, geoConfig())
	raw, err = json.Marshal(cfg)
	return raw, rejected, err
}

func listenerFor(in nodeapi.Inbound, slots []nodeapi.Slot, cert proto.Cert, o proto.Options) (map[string]any, error) {
	t, err := template(in)
	if err != nil {
		return nil, err
	}
	return proto.Listener(t, in.Name, in.Listen, in.Port, slots, cert, o)
}

// sharedListeners are the inbounds with one key for everyone.
func sharedListeners(st nodeapi.DesiredState) []string {
	var out []string
	for _, in := range st.Inbounds {
		if t, err := template(in); err == nil && proto.Shared(t) {
			out = append(out, in.Name)
		}
	}
	return out
}

// userListeners are the inbounds whose users are slots, each with whether the core knows
// them by UUID (TUIC) rather than by name; the ones with one key for everyone are not.
func userListeners(st nodeapi.DesiredState) map[string]bool {
	out := map[string]bool{}
	for _, in := range st.Inbounds {
		if t, err := template(in); err == nil && !proto.Shared(t) {
			out[in.Name] = t.Type() == "tuic"
		}
	}
	return out
}

// template reads the inbound's listener template.
func template(in nodeapi.Inbound) (proto.Template, error) {
	return proto.FromJSON(in.Config)
}
