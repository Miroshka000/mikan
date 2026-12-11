package node

import (
	"slices"
	"strings"

	"mikan/internal/nodeapi"
)

// ruleCond is what a routing rule matches, written as one expression of the core's rules.
type ruleCond struct {
	expr    string   // "" matches every connection
	users   []string // the slots it names, by name and UUID; nil: every client
	transit bool     // it takes the traffic other nodes relay through this one as well
}

// maxPortRanges is how many ports and ranges the core takes in one DST-PORT.
const maxPortRanges = 28

// ruleMatch writes what r matches. reason is why the rule is left out and reported ("" when
// it is not); here is false when it names clients or inbounds and none of them is on this
// node: it matches nobody here, which is no fault.
//
// Any value that does not pass its check leaves the whole rule out: a rule with an entry
// less would match less, and one with its only entry gone would match everything.
//
// The rule takes the relay's traffic when the panel marks it Transit and the node agrees: it
// names no inbound and no client, which the relay has not, and it decides by the connection.
// A rule of no condition of the connection would take all of the relay's traffic and leave
// none to the relay's own way.
func ruleMatch(st nodeapi.DesiredState, r nodeapi.RoutingRule, geo *geoHeld) (c ruleCond, here bool, reason string) {
	dest, okDest := destination(r)
	ports, okPorts := portsCond(r.DstPorts)
	network, okNet := networkCond(r.Network)
	inbounds, hereIn, okIn := inboundCond(st, r.Inbounds)
	if !okDest || !okPorts || !okNet || !okIn {
		return c, false, nodeapi.SkipInvalid
	}
	users, ids, hereUsers := clientsCond(st, r)
	if !hereIn || !hereUsers {
		return c, false, ""
	}
	if reason := geoReady(st, r, geo); reason != "" {
		return c, false, reason
	}
	// Invert turns the connection's own conditions around; the inbounds and the clients narrow
	// the rule either way, so an inverted rule for some clients stays theirs.
	traffic := allOf(nonEmpty(dest, ports, network))
	if r.Invert {
		if traffic == "" {
			return c, false, nodeapi.SkipInvalid
		}
		traffic = "NOT,((" + traffic + "))"
	}
	transit := r.Transit && traffic != "" && inbounds == "" && users == ""
	// IN-USER is a linear scan: last, so it runs only for connections the rest let through.
	return ruleCond{expr: allOf(nonEmpty(traffic, inbounds, users)), users: ids, transit: transit}, true, ""
}

// ruleLine is a routing rule as the core runs it. A transit rule takes the traffic other nodes
// relay through the node as well; any other is the node's own users': the relay goes its way
// past it, whatever the rule says and whether or not it is inverted.
func ruleLine(c ruleCond, target string) string {
	switch {
	case c.transit:
		return c.expr + "," + target
	case c.expr == "":
		return localRule + "," + target
	}
	return "AND,((" + localRule + "),(" + c.expr + "))," + target
}

// destList is one list of a rule's destinations and the core's rule for one of its entries.
type destList struct {
	of   func(nodeapi.RoutingRule) []string
	rule func(string) (string, bool)
}

// destLists are a rule's destinations, the names first: a connection that matches one of
// them is not resolved for the addresses. The IP rules resolve a name (no no-resolve), as the
// node's own REJECT rules do.
var destLists = []destList{
	{func(r nodeapi.RoutingRule) []string { return r.Domains }, prefixed("DOMAIN,", nodeapi.CanonExactDomain)},
	{func(r nodeapi.RoutingRule) []string { return r.DomainSuffixes }, prefixed("DOMAIN-SUFFIX,", nodeapi.CanonDomain)},
	{func(r nodeapi.RoutingRule) []string { return r.DomainKeywords }, prefixed("DOMAIN-KEYWORD,", nodeapi.CanonKeyword)},
	{func(r nodeapi.RoutingRule) []string { return r.Geosites }, prefixed("GEOSITE,", nodeapi.CanonGeosite)},
	{func(r nodeapi.RoutingRule) []string { return r.IPCIDRs }, cidrRule},
	{func(r nodeapi.RoutingRule) []string { return r.GeoIPs }, prefixed("GEOIP,", nodeapi.CanonGeoIP)},
}

func prefixed(kind string, canon func(string) (string, bool)) func(string) (string, bool) {
	return func(s string) (string, bool) {
		c, ok := canon(s)
		return kind + c, ok
	}
}

func cidrRule(s string) (string, bool) {
	p, ok := nodeapi.CanonNetwork(s)
	if !ok {
		return "", false
	}
	if p.Addr().Is6() {
		return "IP-CIDR6," + p.String(), true
	}
	return "IP-CIDR," + p.String(), true
}

// destination is where r sends connections to, any entry of any list; "" when it names none.
func destination(r nodeapi.RoutingRule) (string, bool) {
	var parts []string
	for _, l := range destLists {
		for _, s := range l.of(r) {
			rule, ok := l.rule(s)
			if !ok {
				return "", false
			}
			parts = append(parts, rule)
		}
	}
	return anyOf(parts), true
}

// portsCond is the destination ports, in DST-PORT rules of at most maxPortRanges each.
func portsCond(ports []string) (string, bool) {
	canon := make([]string, 0, len(ports))
	for _, p := range ports {
		c, ok := nodeapi.CanonPorts(p)
		if !ok {
			return "", false
		}
		canon = append(canon, c)
	}
	var parts []string
	for chunk := range slices.Chunk(canon, maxPortRanges) {
		parts = append(parts, "DST-PORT,"+strings.Join(chunk, "/"))
	}
	return anyOf(parts), true
}

func networkCond(n string) (string, bool) {
	switch n {
	case "":
		return "", true
	case "tcp", "udp":
		return "NETWORK," + strings.ToUpper(n), true
	}
	return "", false
}

// inboundCond names the inbounds of the list the node runs; here is false when the list
// names some and the node runs none of them. The relay is no inbound of the node's users.
func inboundCond(st nodeapi.DesiredState, names []string) (cond string, here, ok bool) {
	if len(names) == 0 {
		return "", true, true
	}
	var keep []string
	for _, n := range names {
		if !ruleUser(n) {
			return "", false, false
		}
		if slices.ContainsFunc(st.Inbounds, func(in nodeapi.Inbound) bool { return in.Name == n }) && !slices.Contains(keep, n) {
			keep = append(keep, n)
		}
	}
	if len(keep) == 0 {
		return "", false, true
	}
	return "IN-NAME," + strings.Join(keep, "/"), true, true
}

// clientsCond names the rule's slots this node serves, by name and by the UUID TUIC reports
// for them; here is false when the rule names clients and none is here.
func clientsCond(st nodeapi.DesiredState, r nodeapi.RoutingRule) (cond string, ids []string, here bool) {
	if !r.Audience && len(r.Slots) == 0 {
		return "", nil, true
	}
	ids = ruleUsers(r.Slots, slotUUIDs(st.Slots))
	if len(ids) == 0 {
		return "", nil, false
	}
	return "IN-USER," + strings.Join(ids, "/"), ids, true
}

// geoReady says why r cannot run for its geo bases: geo_missing while the node does not hold
// the base the state names, or that base has not a category or a code the rule names. A base
// downloaded anew may have dropped one the panel checked the rule by: the core would refuse
// the whole config over a category it cannot load, and a code it has not matches nothing.
func geoReady(st nodeapi.DesiredState, r nodeapi.RoutingRule, geo *geoHeld) string {
	if !geoNamed(st, geo, nodeapi.GeoSite, r.Geosites, geositeList) || !geoNamed(st, geo, nodeapi.GeoIP, r.GeoIPs, geoipCode) {
		return nodeapi.SkipGeoMissing
	}
	return ""
}

// geoNamed says whether the node holds the base of kind the state names with every entry of
// list in it, as name reads an entry for the base ("" for one it needs not hold); true for an
// empty list.
func geoNamed(st nodeapi.DesiredState, geo *geoHeld, kind string, list []string, name func(string) string) bool {
	if len(list) == 0 {
		return true
	}
	if !geo.holds(kind, wantedGeo(st, kind)) {
		return false
	}
	return !slices.ContainsFunc(list, func(s string) bool {
		n := name(s)
		return n != "" && !geo.knows(kind, n)
	})
}

// geositeList is the list a geosite category names, its @attributes aside.
func geositeList(s string) string {
	c, _ := nodeapi.CanonGeosite(s)
	list, _, _ := strings.Cut(c, "@")
	return list
}

// geoipCode is the code a GEOIP rule names; "" for lan, which the core knows without a base.
func geoipCode(s string) string {
	if c, _ := nodeapi.CanonGeoIP(s); c != "lan" {
		return c
	}
	return ""
}

// wantedGeo is the base of kind the state's rules need; nil when they need none.
func wantedGeo(st nodeapi.DesiredState, kind string) *nodeapi.GeoAsset {
	if st.Geo == nil {
		return nil
	}
	if kind == nodeapi.GeoSite {
		return st.Geo.Geosite
	}
	return st.Geo.GeoIP
}

func nonEmpty(parts ...string) []string {
	return slices.DeleteFunc(parts, func(s string) bool { return s == "" })
}

// anyOf and allOf join conditions of the core's rules; "" for none.
func anyOf(parts []string) string { return logic("OR", parts) }
func allOf(parts []string) string { return logic("AND", parts) }

func logic(op string, parts []string) string {
	switch len(parts) {
	case 0:
		return ""
	case 1:
		return parts[0]
	}
	return op + ",((" + strings.Join(parts, "),(") + "))"
}
