package nodesync

import (
	"context"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/db"
)

// The server's routing on the nodes (WF-4): the panel sends a node the rules of its profiles,
// resolved for it, with the groups and external proxies they reach, the other nodes they leave
// through as exits, and the geo bases they need (geopush.go). The node writes its config from
// them itself and fails closed what it cannot run.

// GeoFiles are the panel's geo bases as the nodes get them (internal/panel/geo).
type GeoFiles interface {
	// Asset is the loaded base of kind (nodeapi.GeoSite, nodeapi.GeoIP); false without one.
	Asset(kind string) (nodeapi.GeoAsset, bool)
	// Open reads it, with its hash and size.
	Open(kind string) (io.ReadCloser, nodeapi.GeoAsset, error)
}

// SetGeo gives the nodes' sync the panel's geo bases; call it before Run. Without them a
// node's GEOSITE and GEOIP rules have no base and the node leaves them out.
func (m *Manager) SetGeo(g GeoFiles) { m.geo = g }

// ProbeExt checks the internet from node id through an external proxy given whole, which the
// node builds for the check alone and drops after it: an external proxy can be tried from
// any node, whether its rules use it or not.
func (m *Manager) ProbeExt(ctx context.Context, id int64, e nodeapi.ExtOutbound) (nodeapi.ProbeResult, error) {
	c, err := clientOf[interface {
		ProbeExt(context.Context, nodeapi.ExtOutbound) (nodeapi.ProbeResult, error)
	}](m, id)
	if err != nil {
		return nodeapi.ProbeResult{}, err
	}
	return c.ProbeExt(ctx, e)
}

// routeAudience is the clients a routing rule names, as the panel names them. The syncer keeps
// those of the last state it built: a policy change may move clients into or out of them.
type routeAudience struct {
	rule                   int64
	users, groups, tariffs []int64
}

// nodeRouting is the server's routing of one node as its state carries it.
type nodeRouting struct {
	rules     []nodeapi.RoutingRule
	groups    []nodeapi.ProxyGroup
	exts      []nodeapi.ExtOutbound
	exits     []int64 // the other nodes the rules and groups leave through, by id
	geo       *nodeapi.GeoAssets
	audiences []routeAudience
}

// routing puts node n's server routing into st (buildRouting) and keeps its rules' clients for
// applyPolicyChange. The other nodes it leaves through join st.Exits with no inbound of their
// own; one that cannot be reached is left out, and the node fails its rules closed. A disabled
// node runs no routing: it serves nothing.
func (s *Syncer) routing(ctx context.Context, n db.Node, snap *snapshot, st *nodeapi.DesiredState) error {
	var r nodeRouting
	if n.Enabled != 0 {
		nr, err := domain.LoadNodeRouting(ctx, s.m.st.Q, s.id)
		if err != nil {
			return err
		}
		r = buildRouting(s.id, nr, inboundNames(s.id, snap.inbounds, st.Inbounds), snap.audience, s.m.geo)
	}
	st.RoutingRules, st.ProxyGroups, st.ExtOutbounds, st.Geo = r.rules, r.groups, r.exts, r.geo
	for _, id := range r.exits {
		if slices.ContainsFunc(st.Exits, func(e nodeapi.Exit) bool { return e.Name == nodeapi.ExitName(id) }) {
			continue
		}
		e, err := s.exitTo(ctx, n, id)
		if err != nil {
			s.log.Warn("routing exit", "exit", id, "err", err)
			continue
		}
		st.Exits = append(st.Exits, e)
	}
	s.mu.Lock()
	s.routeAudiences = r.audiences
	s.mu.Unlock()
	return nil
}

// inboundNames are the names of node self's inbounds its state runs, by id.
func inboundNames(self int64, all []db.Inbound, running []nodeapi.Inbound) map[int64]string {
	out := map[int64]string{}
	for _, in := range all {
		if in.NodeID == self && slices.ContainsFunc(running, func(r nodeapi.Inbound) bool { return r.Name == in.Name }) {
			out[in.ID] = in.Name
		}
	}
	return out
}

// buildRouting writes node self's routing (nr) for its state: the rules, in order, with their
// inbounds resolved to the names of those the node runs (inbounds) and their clients to slots
// (aud), and left out when they name inbounds or clients none of which is here; the enabled
// groups and external proxies the rules reach, by id; the other nodes they leave through; the
// geo bases the node's rules need, those that match nobody here included (geoAssets). The
// node's own node is DIRECT: "leave here". Ways out are named as they are, a disabled one too:
// the node fails a rule closed for a way it was not sent.
func buildRouting(self int64, nr domain.NodeRouting, inbounds map[int64]string, aud func() *audience, geo GeoFiles) nodeRouting {
	var r nodeRouting
	reached := map[string]map[int64]bool{domain.TargetGroup: {}, domain.TargetExt: {}, domain.TargetNode: {}}
	for _, rule := range nr.Rules {
		out, ok := routedRule(rule, inbounds, aud, &r)
		if !ok {
			continue
		}
		out.Target = wayName(self, rule.TargetKind, rule.TargetID)
		if ids, ok := reached[rule.TargetKind]; ok {
			ids[rule.TargetID] = true
		}
		r.rules = append(r.rules, out)
	}
	for _, id := range sortedIDs(reached[domain.TargetGroup]) {
		if g, ok := nr.Groups[id]; ok && g.Enabled {
			r.groups = append(r.groups, proxyGroup(self, g, reached))
		}
	}
	for _, id := range sortedIDs(reached[domain.TargetExt]) {
		if o, ok := nr.Outbounds[id]; ok && o.Enabled {
			r.exts = append(r.exts, domain.ExtFor(o))
		}
	}
	delete(reached[domain.TargetNode], self)
	r.exits = sortedIDs(reached[domain.TargetNode])
	r.geo = geoAssets(nr.Rules, geo)
	return r
}

// routedRule is rule as node's state carries it but for its way out; false when it names
// inbounds or clients none of which is on the node. Its clients are noted in r.audiences.
func routedRule(rule domain.NodeRule, inbounds map[int64]string, aud func() *audience, r *nodeRouting) (nodeapi.RoutingRule, bool) {
	m := rule.Match
	out := nodeapi.RoutingRule{ID: rule.ID, Domains: m.Domains, DomainSuffixes: m.DomainSuffixes, DomainKeywords: m.DomainKeywords,
		Geosites: m.Geosites, IPCIDRs: m.IPCIDRs, GeoIPs: m.GeoIPs, DstPorts: m.DstPorts, Network: m.Network, Invert: m.Invert}
	if len(m.InboundIDs) > 0 {
		for _, id := range m.InboundIDs {
			if name, ok := inbounds[id]; ok && !slices.Contains(out.Inbounds, name) {
				out.Inbounds = append(out.Inbounds, name)
			}
		}
		if len(out.Inbounds) == 0 {
			return out, false
		}
		slices.Sort(out.Inbounds)
	}
	if len(m.UserIDs) == 0 && len(m.GroupIDs) == 0 && len(m.TariffIDs) == 0 {
		return out, true
	}
	r.audiences = append(r.audiences, routeAudience{rule: rule.ID, users: m.UserIDs, groups: m.GroupIDs, tariffs: m.TariffIDs})
	out.Audience, out.Slots = true, aud().slotsOf(m.UserIDs, nil, m.TariffIDs, m.GroupIDs)
	return out, len(out.Slots) > 0
}

// proxyGroup is group g as node self's state carries it; the nodes and external proxies among
// its members join reached.
func proxyGroup(self int64, g domain.EgressGroup, reached map[string]map[int64]bool) nodeapi.ProxyGroup {
	out := nodeapi.ProxyGroup{Name: nodeapi.GroupName(g.ID), Strategy: g.Strategy, TestURL: g.TestURL, IntervalSec: g.IntervalSec,
		ToleranceMs: g.ToleranceMs, LBStrategy: g.LBStrategy, Members: []string{}}
	for _, member := range g.Members {
		kind, id, ok := parseMember(member)
		if !ok {
			continue
		}
		if kind == domain.TargetNode || kind == domain.TargetExt {
			reached[kind][id] = true
		}
		if name := wayName(self, kind, id); !slices.Contains(out.Members, name) {
			out.Members = append(out.Members, name)
		}
	}
	return out
}

// parseMember reads a group's member: node:<id>, ext:<id>, warp or direct.
func parseMember(m string) (kind string, id int64, ok bool) {
	switch m {
	case domain.MemberWarp:
		return domain.TargetWarp, 0, true
	case domain.MemberDirect:
		return domain.TargetDirect, 0, true
	}
	kind, rest, found := strings.Cut(m, ":")
	n, err := strconv.ParseInt(rest, 10, 64)
	if !found || err != nil || n <= 0 || strconv.FormatInt(n, 10) != rest || kind != domain.TargetNode && kind != domain.TargetExt {
		return "", 0, false
	}
	return kind, n, true
}

// wayName is a way out by kind and id as node self's config names it. A kind this panel does
// not know fails closed.
func wayName(self int64, kind string, id int64) string {
	switch kind {
	case domain.TargetDirect:
		return nodeapi.RouteDirect
	case domain.TargetWarp:
		return nodeapi.RouteWarp
	case domain.TargetNode:
		if id == self {
			return nodeapi.RouteDirect
		}
		return nodeapi.ExitName(id)
	case domain.TargetExt:
		return nodeapi.ExtName(id)
	case domain.TargetGroup:
		return nodeapi.GroupName(id)
	}
	return nodeapi.RouteReject
}

func sortedIDs(set map[int64]bool) []int64 {
	return slices.Sorted(maps.Keys(set))
}

// geoAssets are the panel's bases the node's rules need, as the state names them: every rule
// of the node's, those that match nobody here too, as the API counts a base the node waits for
// (geo_pending); nil when none is needed. A base the panel does not hold is not named: the
// node leaves those rules out.
func geoAssets(rules []domain.NodeRule, geo GeoFiles) *nodeapi.GeoAssets {
	if geo == nil {
		return nil
	}
	var out nodeapi.GeoAssets
	for _, r := range rules {
		if len(r.Match.Geosites) > 0 && out.Geosite == nil {
			if a, ok := geo.Asset(nodeapi.GeoSite); ok {
				out.Geosite = &a
			}
		}
		if len(r.Match.GeoIPs) > 0 && out.GeoIP == nil {
			if a, ok := geo.Asset(nodeapi.GeoIP); ok {
				out.GeoIP = &a
			}
		}
	}
	if out.Geosite == nil && out.GeoIP == nil {
		return nil
	}
	return &out
}

// routedAudience is whom the routing's rules of the last state built decide for, with the
// clients as snap has them (audienceKey).
func (s *Syncer) routedAudience(snap *snapshot) []ruleSlots {
	s.mu.Lock()
	audiences := s.routeAudiences
	s.mu.Unlock()
	var out []ruleSlots
	for _, a := range audiences {
		if slots := snap.audience().slotsOf(a.users, nil, a.tariffs, a.groups); len(slots) > 0 {
			out = append(out, ruleSlots{a.rule, slots})
		}
	}
	return out
}
