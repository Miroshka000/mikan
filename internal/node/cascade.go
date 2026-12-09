package node

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/tunnel/statistic"

	"mikan/internal/nodeapi"
	"mikan/internal/proto"
)

// listenerNames are the listeners the state runs, the relay included: rules may name
// only these.
func listenerNames(st nodeapi.DesiredState) map[string]bool {
	present := map[string]bool{}
	for _, in := range st.Inbounds {
		present[in.Name] = true
	}
	if st.Relay != nil {
		present[nodeapi.RelayListener] = true
	}
	return present
}

// relayListener is the hidden VLESS REALITY door other nodes of the panel come in by, over
// IPv4 and IPv6 alike where the server has IPv6 (relayListen). It may show the node's own
// site, as the node's protocols may (selfSteal, the state's SelfStealPort).
func relayListener(r *nodeapi.Relay, cert proto.Cert, selfSteal int) (map[string]any, error) {
	t, err := proto.FromJSON(r.Config)
	if err != nil {
		return nil, err
	}
	if t.Type() != "vless" || !proto.Reality(t) {
		return nil, fmt.Errorf("the relay is VLESS REALITY")
	}
	return proto.Listener(t, nodeapi.RelayListener, relayListen(), r.Port, r.Users, cert, proto.Options{SelfStealPort: selfSteal})
}

// exitProxyConfig is the outbound to another node's relay. The panel builds it; the node
// only names it and keeps it to the protocol relays speak.
func exitProxyConfig(e nodeapi.Exit) (map[string]any, error) {
	if !strings.HasPrefix(e.Name, "NODE-") || !safeRuleValue(e.Name) {
		return nil, fmt.Errorf("exit name %q", e.Name)
	}
	var p map[string]any
	if err := json.Unmarshal(e.Proxy, &p); err != nil {
		return nil, fmt.Errorf("exit %s: %w", e.Name, err)
	}
	if p["type"] != "vless" {
		return nil, fmt.Errorf("exit %s: the relay is VLESS", e.Name)
	}
	p["name"] = e.Name
	return p, nil
}

// eachInboundExit visits each listener in st (inbounds and the relay) routed through an
// exit, in the order exitRules writes them. An inbound named by several exits goes to the
// first.
func eachInboundExit(st nodeapi.DesiredState, yield func(inbound, exit string)) {
	present := listenerNames(st)
	taken := map[string]bool{}
	for _, e := range st.Exits {
		if !strings.HasPrefix(e.Name, "NODE-") || !safeRuleValue(e.Name) {
			continue
		}
		for _, name := range e.Inbounds {
			if present[name] && !taken[name] && safeRuleValue(name) {
				taken[name] = true
				yield(name, e.Name)
			}
		}
	}
}

// exitRules send the inbounds of each exit to that node. An inbound named by several
// exits goes to the first.
func exitRules(st nodeapi.DesiredState) []string {
	var r []string
	eachInboundExit(st, func(inbound, exit string) {
		r = append(r, "IN-NAME,"+inbound+","+exit)
	})
	return r
}

// inboundExits maps each listener in st (inbounds and the relay) to the exit proxy
// (NODE-<id>) its exit rule sends it to.
func inboundExits(st nodeapi.DesiredState) map[string]string {
	out := map[string]string{}
	eachInboundExit(st, func(inbound, exit string) {
		out[inbound] = exit
	})
	return out
}

// cascadeCloseFilter describes active connections that belong to a cascade exit or
// relay grant removed or changed by a state transition.
type cascadeCloseFilter struct {
	// changedExits maps inbound name -> previous exit proxy (NODE-<old>) when the
	// inbound stopped using that exit (switched to another NODE-* or to direct/WARP).
	changedExits map[string]string
	// closeAllRelay closes every active connection on nodeapi.RelayListener.
	closeAllRelay bool
	// removedRelayUsers closes active connections on nodeapi.RelayListener whose
	// InUser was removed from Relay.Users.
	removedRelayUsers map[string]bool
	// rekeyedRelayUsers holds relay source names whose UUID changed while staying in
	// Relay.Users. Their pre-existing trackers are captured before patchListeners
	// publishes the replacement key, so connections using the new key stay alive.
	rekeyedRelayUsers map[string]bool
	// victims holds tracker references collected under e.mu (re-keyed relay users
	// before patchListeners; changed exits, removed relay users and removed relay
	// after patchListeners) to be closed after e.mu is unlocked.
	victims []statistic.Tracker
	seen    map[string]bool
}

func (f *cascadeCloseFilter) addVictim(c statistic.Tracker) {
	id := c.ID()
	if f.seen == nil {
		f.seen = map[string]bool{}
	}
	if !f.seen[id] {
		f.seen[id] = true
		f.victims = append(f.victims, c)
	}
}

// diffCascadeClose compares the previously applied state with the next state and returns
// the filter of active cascade/relay connections to close once the new rules, proxies
// and listeners are in place.
func diffCascadeClose(prev, next nodeapi.DesiredState) cascadeCloseFilter {
	var f cascadeCloseFilter
	f.diffExits(prev, next)
	f.diffRelay(prev.Relay, next.Relay)
	return f
}

func (f *cascadeCloseFilter) diffExits(prev, next nodeapi.DesiredState) {
	prevExits := inboundExits(prev)
	if len(prevExits) == 0 {
		return
	}
	nextExits := inboundExits(next)
	for inbound, oldExit := range prevExits {
		if nextExits[inbound] != oldExit {
			if f.changedExits == nil {
				f.changedExits = map[string]string{}
			}
			f.changedExits[inbound] = oldExit
		}
	}
}

func (f *cascadeCloseFilter) diffRelay(prev, next *nodeapi.Relay) {
	if prev == nil {
		return
	}
	if next == nil {
		f.closeAllRelay = true
		return
	}
	keep := make(map[string]string, len(next.Users))
	for _, u := range next.Users {
		keep[u.Name] = u.UUID
	}
	for _, u := range prev.Users {
		if u.Name == "" {
			continue
		}
		uuid, ok := keep[u.Name]
		switch {
		case !ok:
			if f.removedRelayUsers == nil {
				f.removedRelayUsers = map[string]bool{}
			}
			f.removedRelayUsers[u.Name] = true
		case uuid != u.UUID:
			if f.rekeyedRelayUsers == nil {
				f.rekeyedRelayUsers = map[string]bool{}
			}
			f.rekeyedRelayUsers[u.Name] = true
		}
	}
}

// captureRekeyed snapshots active trackers of re-keyed relay users before
// patchListeners publishes their replacement credentials. It only collects tracker
// references and does not close them under e.mu.
func (f *cascadeCloseFilter) captureRekeyed() {
	if len(f.rekeyedRelayUsers) == 0 {
		return
	}
	statistic.DefaultManager.Range(func(c statistic.Tracker) bool {
		if info := c.Info(); info != nil && info.Metadata != nil &&
			info.Metadata.InName == nodeapi.RelayListener && f.rekeyedRelayUsers[info.Metadata.InUser] {
			f.addVictim(c)
		}
		return true
	})
}

func (f cascadeCloseFilter) matches(info *statistic.TrackerInfo) bool {
	if info == nil || info.Metadata == nil {
		return false
	}
	md := info.Metadata
	if md.InName == nodeapi.RelayListener {
		if f.closeAllRelay || f.removedRelayUsers[md.InUser] {
			return true
		}
	}
	if oldExit, ok := f.changedExits[md.InName]; ok {
		return slices.Contains(info.Chain, oldExit)
	}
	return false
}

// collect snapshots active trackers matching changed exits, removed relay users, or
// a removed relay while e.mu is still held (after the new rules, proxies and listeners
// are installed), so a subsequent Apply cannot race with the scan. It does not close
// connections; close runs after e.mu is unlocked.
func (f *cascadeCloseFilter) collect() {
	if len(f.changedExits) == 0 && !f.closeAllRelay && len(f.removedRelayUsers) == 0 {
		return
	}
	statistic.DefaultManager.Range(func(c statistic.Tracker) bool {
		if f.matches(c.Info()) {
			f.addVictim(c)
		}
		return true
	})
}

// close terminates all tracker references previously collected under e.mu.
func (f cascadeCloseFilter) close() {
	for _, c := range f.victims {
		_ = c.Close()
	}
}

// installDestinationChecks pins the destinations of the clients a scoped network rule
// decides for (pin); without such a rule, or with no rules to pin, it leaves the rules as
// they are.
func installDestinationChecks(rules []C.Rule, pin *subjects) {
	if pin == nil || len(rules) == 0 {
		return
	}
	// Preserve literal destinations from the relay before checking the exit's rules.
	// Its sniffer may recover a hostname for domain rules, even on a pinned flow.
	rules[0] = relayAddressRule{rules[0]}
	for i, r := range rules {
		if leavesNode(r.Adapter()) {
			rules[i] = checkedAddressRule{r, pin}
		}
	}
}

// leavesNode says whether a rule's way out takes the connection off the node: straight out,
// through WARP, another node, an external proxy or a group of those. Each may resolve the
// name again where it leaves, past the networks the scoped rules checked.
func leavesNode(adapter string) bool {
	switch adapter {
	case "DIRECT", egressProxy, warpProxy:
		return true
	}
	for _, p := range []string{nodeapi.PrefixNode, nodeapi.PrefixExt, nodeapi.PrefixGroup} {
		if strings.HasPrefix(adapter, p) {
			return true
		}
	}
	return false
}

type relayAddressRule struct{ C.Rule }

func (r relayAddressRule) Match(m *C.Metadata, helper C.RuleMatchHelper) (bool, string) {
	if m.InName == nodeapi.RelayListener {
		// Citrus sets RawDstAddr only when the VLESS request supplied an IP.
		if raw, ok := m.RawDstAddr.(interface{ AddrPort() netip.AddrPort }); ok {
			if ip := raw.AddrPort().Addr().Unmap(); ip.IsValid() {
				m.DstIP, m.DstIPChecked = ip, true
				m.Host = ""
			}
		}
	}
	return r.Rule.Match(m, helper)
}

type checkedAddressRule struct {
	C.Rule
	pin *subjects
}

func (r checkedAddressRule) Match(m *C.Metadata, helper C.RuleMatchHelper) (bool, string) {
	matched, target := r.Rule.Match(m, helper)
	// Everyone else keeps the exit's own DNS: resolving at the entry would give a
	// cascade the entry's answers, and refuse what only the exit can resolve.
	if !matched || m.Host == "" || !r.pin.has(m) {
		return matched, target
	}
	// CIDR rules have already run. Send the checked IP so DNS at a VLESS
	// exit or inside WARP cannot change the destination.
	if !m.DstIP.IsValid() {
		if helper.ResolveIP != nil {
			helper.ResolveIP() // the core remembers any lookup the CIDR rules attempted
		}
		if !m.DstIP.IsValid() {
			return true, "REJECT"
		}
	}
	m.SniffHost, m.Host = m.RuleHost(), ""
	return true, target
}
