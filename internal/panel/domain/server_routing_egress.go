package domain

import (
	"slices"
	"strings"

	"mikan/internal/panel/filters"
)

// The egress filters as the route test meets them, ahead of the routing: the rules of the
// clients (scoped) and the lists closed for everyone (global), every one of them REJECT, as
// internal/node/filters.go renders them from what nodesync's nodeFilters sends. The relay
// meets the global ones alone: the clients' are the entry node's, which knows the client.

// egressRejects says whether an egress filter refuses the connection.
func (t *routeTest) egressRejects() bool {
	e := t.filters.Egress
	if t.relay == nil && e.Enabled && slices.ContainsFunc(e.Rules, t.scopedRejects) {
		return true
	}
	if slices.ContainsFunc(e.Sites, func(s filters.SiteFilterOverride) bool { return !s.Allow && t.ownSite(s) }) {
		return true
	}
	if !e.Enabled {
		return false
	}
	ports := slices.Clone(e.Ports)
	if e.Mail {
		ports = append(ports, filters.MailPorts...)
	}
	return slices.ContainsFunc(ports, t.portIn) || slices.ContainsFunc(e.Networks, t.inNetwork) ||
		slices.ContainsFunc(e.Domains, func(d string) bool { return t.suffixOf(d) && !t.allowedUnder(d) })
}

// scopedRejects says whether a rule of the clients refuses the connection: one for its
// clients alone (only), or for everyone but them (except).
func (t *routeTest) scopedRejects(rule filters.AudienceRule) bool {
	if !t.egressDest(rule.Kind, rule.Value) {
		return false
	}
	member := t.user != nil && t.user.inAudience(rule)
	return rule.Scope == "only" && member || rule.Scope == "except" && !member
}

// egressDest says whether the connection goes to an egress filter's destination.
func (t *routeTest) egressDest(kind, value string) bool {
	switch kind {
	case "port":
		return t.portIn(value)
	case "network":
		return t.inNetwork(value)
	case "domain":
		return t.suffixOf(value)
	}
	return false
}

// ownSite says whether s is the client's own override of a domain the connection goes to.
func (t *routeTest) ownSite(s filters.SiteFilterOverride) bool {
	return t.user != nil && s.UserID == t.user.id && t.suffixOf(s.Domain)
}

// allowedUnder says whether the connection may reach its host past a global block of domain d:
// an override that allows d or a name under it, and the host under that. A client has its own;
// the relay passes by any client's (relayPasses).
func (t *routeTest) allowedUnder(d string) bool {
	return slices.ContainsFunc(t.filters.Egress.Sites, func(s filters.SiteFilterOverride) bool {
		return s.Allow && (t.ownSite(s) || t.relayPasses(s)) && (s.Domain == d || strings.HasSuffix(s.Domain, "."+d))
	})
}

// inAudience says whether c is one of an egress rule's clients: by itself, its folder, its
// tariff or its server group.
func (c routeClient) inAudience(rule filters.AudienceRule) bool {
	return slices.Contains(rule.Users, c.id) || c.folder != 0 && slices.Contains(rule.Folders, c.folder) ||
		c.tariff != 0 && slices.Contains(rule.Tariffs, c.tariff) || c.group != 0 && slices.Contains(rule.Groups, c.group)
}
