package node

import (
	"net/url"
	"slices"

	"mikan/internal/nodeapi"
)

// The server's routing (nodeapi.RoutingRule, ProxyGroup, ExtOutbound): the panel sends it as
// fields, and the node writes the core's config for it from the values that pass the nodeapi
// checks. Its rules run after the node's REJECT rules (private networks, port 25, the egress
// filters) and before the inbounds' cascades and WARP. They are the node's own users', but for
// the transit rules (ruleMatch), which take the traffic other nodes relay through it as well:
// what none of them takes goes the relay's way. What the node cannot write is left out and
// reported (RoutingStatus.Skipped); a rule whose way out is not here fails closed, as REJECT,
// never straight out.

// routeEnv is what the routing's config depends on besides the state.
type routeEnv struct {
	allowPrivate bool
	geo          *geoHeld        // the geo bases the node holds; nil: none
	private      map[string]bool // the names that led to a private address when looked up (lookupRouting)
}

// routing is the server's routing of one state as the node writes it.
type routing struct {
	env     routeEnv
	proxies []map[string]any // the external proxies, and the guarded ways out they and the groups dial
	groups  []map[string]any // the groups, as proxy-groups
	rules   []string         // the rules in force, in the state's order
	names   map[string]bool  // the external proxies and groups in the config: what Probe may ask about
	sniff   bool             // a rule in force matches by the names of sites
	// The clients of the rules in force that decide a UDP packet by its destination: everyone
	// (udpAll) or the slots by name and UUID, and the relay for a transit rule (udpRelay). They
	// get a UDP session per destination.
	udpAll   bool
	udpSlots []string
	udpRelay bool
	status   nodeapi.RoutingStatus
}

// pendingRule is a rule that runs on this node, before its way out is known.
type pendingRule struct {
	rule nodeapi.RoutingRule
	cond ruleCond
}

// planRouting writes the routing of st: the rules first, as they say which external proxies
// and groups are needed at all (a group nobody's rule names runs no health checks), then those
// outbounds, then the rules' ways out.
func planRouting(st nodeapi.DesiredState, env routeEnv) routing {
	rt := routing{env: env, names: map[string]bool{}}
	var pending []pendingRule
	for _, r := range st.RoutingRules {
		c, here, reason := ruleMatch(st, r, env.geo)
		switch {
		case reason != "":
			rt.skip(nodeapi.RoutingSkip{Rule: r.ID, Reason: reason})
		case here:
			pending = append(pending, pendingRule{r, c})
		}
	}
	used := usedNames(st, pending)
	ways := map[string]bool{} // the guarded ways out the config needs, by name
	for _, x := range st.ExtOutbounds {
		rt.addExt(x, used, ways)
	}
	for _, g := range st.ProxyGroups {
		rt.addGroup(st, g, used, ways)
	}
	for _, p := range pending {
		rt.addRule(st, p)
	}
	rt.proxies = append(guardedWays(ways), rt.proxies...)
	rt.status.Sniffing = rt.sniff && (st.DNS == nil || !st.DNS.Sniff)
	return rt
}

// usedNames are the ways out the rules that run here name, and the members of their groups.
func usedNames(st nodeapi.DesiredState, rules []pendingRule) map[string]bool {
	used := map[string]bool{}
	for _, p := range rules {
		used[p.rule.Target] = true
	}
	for _, g := range st.ProxyGroups {
		if used[g.Name] {
			for _, m := range g.Members {
				used[m] = true
			}
		}
	}
	return used
}

func (rt *routing) skip(s nodeapi.RoutingSkip) {
	rt.status.Skipped = append(rt.status.Skipped, s)
}

// addExt writes external proxy x when a rule or a group needs it: only after the checks the
// panel ran as well, and not when its server's name led to a private address (the node's
// own network). It dials its server through a guarded way out, which refuses such an address
// at every connection too.
func (rt *routing) addExt(x nodeapi.ExtOutbound, used, ways map[string]bool) {
	if !used[x.Name] || rt.names[x.Name] {
		return
	}
	e := nodeapi.NormalizeExt(x)
	prefix, _, ok := nodeapi.RouteName(e.Name)
	switch {
	case !ok || prefix != nodeapi.PrefixExt || nodeapi.CheckExt(e, rt.env.allowPrivate) != "":
		rt.skip(nodeapi.RoutingSkip{Name: x.Name, Reason: nodeapi.SkipInvalid})
		return
	case rt.env.private[e.Server]:
		rt.skip(nodeapi.RoutingSkip{Name: x.Name, Reason: nodeapi.SkipExtPrivate})
		return
	}
	way := guardedWay(e.IPVersion)
	ways[way] = true
	rt.proxies = append(rt.proxies, extProxy(e, way))
	rt.names[e.Name] = true
}

// addGroup writes group g when a rule needs it, with the members the node has a way out for;
// a group left with none is left out, and its rules fail closed.
func (rt *routing) addGroup(st nodeapi.DesiredState, g nodeapi.ProxyGroup, used, ways map[string]bool) {
	if !used[g.Name] || rt.names[g.Name] {
		return
	}
	prefix, _, ok := nodeapi.RouteName(g.Name)
	cfg, valid := groupConfig(g)
	if !ok || prefix != nodeapi.PrefixGroup || !valid {
		rt.skip(nodeapi.RoutingSkip{Name: g.Name, Reason: nodeapi.SkipInvalid})
		return
	}
	members := rt.members(st, g.Members, ways)
	if len(members) == 0 {
		rt.skip(nodeapi.RoutingSkip{Name: g.Name, Reason: nodeapi.SkipTargetMissing})
		return
	}
	cfg["name"], cfg["proxies"], cfg["url"] = g.Name, members, rt.testURL(g)
	rt.groups = append(rt.groups, cfg)
	rt.names[g.Name] = true
}

// members are the outbounds of a group's members on this node, in their order. DIRECT is
// the guarded way straight out, so a health check cannot reach the node's own network
// either; a group is no member of another.
func (rt *routing) members(st nodeapi.DesiredState, names []string, ways map[string]bool) []string {
	var out []string
	for _, m := range names {
		name, ok := "", false
		switch prefix, _, named := nodeapi.RouteName(m); {
		case m == nodeapi.RouteDirect:
			name, ok = guardedWay(egressVersion(st)), true
			ways[name] = true
		case m == nodeapi.RouteWarp:
			name, ok = warpProxy, st.Warp != nil
		case named && prefix == nodeapi.PrefixNode:
			name, ok = m, hasExit(st, m)
		case named && prefix == nodeapi.PrefixExt:
			name, ok = m, rt.names[m]
		}
		if ok && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

// testURL is what group g checks its members with: the panel's, unless it does not pass the
// check or its host led to a private address (it would be asked through the way straight
// out), and then the default one.
func (rt *routing) testURL(g nodeapi.ProxyGroup) string {
	if g.TestURL == "" {
		return nodeapi.DefaultTestURL
	}
	u, ok := nodeapi.CanonTestURL(g.TestURL)
	if !ok {
		rt.skip(nodeapi.RoutingSkip{Name: g.Name, Reason: nodeapi.SkipInvalid})
		return nodeapi.DefaultTestURL
	}
	if rt.env.private[testHost(u)] {
		rt.skip(nodeapi.RoutingSkip{Name: g.Name, Reason: nodeapi.SkipTestURLPrivate})
		return nodeapi.DefaultTestURL
	}
	return u
}

// testHost is the host a test URL that passed nodeapi.CanonTestURL names.
func testHost(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return ""
	}
	return p.Hostname()
}

// addRule writes rule p with its way out; one the node does not have fails closed.
func (rt *routing) addRule(st nodeapi.DesiredState, p pendingRule) {
	target, ok := rt.target(st, p.rule.Target)
	if !ok {
		rt.skip(nodeapi.RoutingSkip{Rule: p.rule.ID, Reason: nodeapi.SkipTargetMissing})
		target = "REJECT"
	}
	rt.rules = append(rt.rules, ruleLine(p.cond, target))
	rt.status.Rules++
	rt.sniff = rt.sniff || p.rule.HasDomains()
	// A rule of TCP alone decides no UDP packet by where it goes: it takes none of them, or
	// inverted, every one alike.
	if !p.rule.HasDestination() || p.rule.Network == "tcp" {
		return
	}
	if p.cond.users == nil {
		rt.udpAll = true
	}
	rt.udpSlots = append(rt.udpSlots, p.cond.users...)
	rt.udpRelay = rt.udpRelay || p.cond.transit
}

// target is the outbound of a rule's way out on this node; false when the node has none.
func (rt *routing) target(st nodeapi.DesiredState, t string) (string, bool) {
	switch t {
	case nodeapi.RouteDirect:
		return directWay(st), true
	case nodeapi.RouteReject:
		return "REJECT", true
	case nodeapi.RouteWarp:
		return warpProxy, st.Warp != nil
	}
	prefix, _, ok := nodeapi.RouteName(t)
	switch {
	case !ok:
		return "", false
	case prefix == nodeapi.PrefixNode:
		return t, hasExit(st, t)
	default:
		return t, rt.names[t]
	}
}

func hasExit(st nodeapi.DesiredState, name string) bool {
	return slices.ContainsFunc(st.Exits, func(e nodeapi.Exit) bool { return e.Name == name })
}

// udpSubjects are the clients that get a UDP session per destination: those of the scoped
// egress rules and those of the routing's rules that decide a UDP packet by its destination,
// and the relay for a transit rule. A transit rule names no client, so it sets udpAll as
// well: the relay never gets such sessions without everyone.
func udpSubjects(st nodeapi.DesiredState, rt routing) *subjects {
	s := scopedSubjects(st)
	if !rt.udpAll && len(rt.udpSlots) == 0 {
		return s
	}
	if s == nil {
		s = &subjects{named: map[string]bool{}}
	}
	for _, id := range rt.udpSlots {
		s.named[id] = true
	}
	if rt.udpAll {
		s.exempt = append(s.exempt, map[string]bool{}) // an "except" that exempts no one
	}
	s.relay = rt.udpRelay
	return s
}
