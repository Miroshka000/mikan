package domain

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"mikan/internal/netaddr"
	"mikan/internal/nodeapi"
	"mikan/internal/textutil"
)

// The refusals of the routing's input (errors.api.<code> in the web's texts).
const (
	codeName             = "routing_name"
	codeNameTaken        = "routing_name_taken"
	codeNote             = "routing_note"
	codeTooMany          = "routing_too_many"
	codeExtServer        = "routing_ext_server"
	codeExtSecret        = "routing_ext_secret"
	codeExtInvalid       = "routing_ext_invalid"
	codeGroupMember      = "routing_group_member"
	codeGroupEmpty       = "routing_group_empty"
	codeGroupTestURL     = "routing_group_test_url"
	codeMatchDomain      = "routing_match_domain"
	codeMatchKeyword     = "routing_match_keyword"
	codeMatchGeosite     = "routing_match_geosite"
	codeMatchGeoIP       = "routing_match_geoip"
	codeMatchCIDR        = "routing_match_cidr"
	codeMatchPort        = "routing_match_port"
	codeMatchNetwork     = "routing_match_network"
	codeMatchInbound     = "routing_match_inbound"
	codeMatchUser        = "routing_match_user"
	codeMatchGroup       = "routing_match_group"
	codeMatchTariff      = "routing_match_tariff"
	codeMatchEntries     = "routing_match_entries"
	codeMatchInvert      = "routing_match_invert"
	codeGeoMissing       = "routing_geo_missing"
	codeGeoUnknown       = "routing_geo_unknown"
	codeTarget           = "routing_target"
	codeTargetMissing    = "routing_target_missing"
	codeExitSelf         = "routing_exit_self"
	codeExitCycle        = "routing_exit_cycle"
	codeExitLong         = "routing_exit_long"
	codeExitOff          = "routing_exit_off"
	codeRelayNoPort      = "routing_relay_no_port"
	codeProfileMissing   = "routing_profile_missing"
	codeProfileDuplicate = "routing_profile_duplicate"
	codeTestHost         = "routing_test_host"
	codeTestTransit      = "routing_test_transit"
	codeTestNoRelay      = "routing_test_no_relay"
)

// The settings of a group the API leaves out: what the nodes take for them.
const (
	defaultGroupInterval  = 300
	minGroupInterval      = 30
	maxGroupInterval      = 86400
	defaultGroupTolerance = 50
	maxGroupTolerance     = 10000
)

// resolveTimeout bounds a lookup of a name the admin gives.
const resolveTimeout = 5 * time.Second

// maxRefusedValue bounds what a refusal shows of a bad entry: a pasted page is not sent back
// whole.
const maxRefusedValue = 64

func routingErr(field, code string, value any) *RoutingError {
	return &RoutingError{Field: field, Code: code, Value: value}
}

// refusedValue is a bad entry as a refusal names it.
func refusedValue(s string) string { return textutil.ClipRunes(s, maxRefusedValue) }

// routingName trims a name and checks it: 1 to MaxRoutingName characters of one printable
// line. optional lets it be empty (a rule's).
func routingName(field, s string, optional bool) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" && optional {
		return "", nil
	}
	if s == "" || !utf8.ValidString(s) || utf8.RuneCountInString(s) > MaxRoutingName || !printableLine(s) {
		return "", routingErr(field, codeName, nil)
	}
	return s, nil
}

// routingNote trims a note or a description: at most MaxRoutingNote characters, no control
// characters.
func routingNote(field, s string) (string, error) {
	s = strings.TrimSpace(s)
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > MaxRoutingNote || strings.ContainsFunc(s, unicode.IsControl) {
		return "", routingErr(field, codeNote, nil)
	}
	return s, nil
}

// claim checks a save of a row named name against the rows there are: it replaces row id
// (ErrNotFound when none of them is), or, id 0, adds one while they are fewer than limit; a
// name another row has is refused. cur is the row replaced, nil for a new one.
func claim[T any](rows []T, id int64, name string, limit int, of func(T) (int64, string)) (cur *T, err error) {
	taken := false
	for i, row := range rows {
		switch rid, n := of(row); {
		case rid == id:
			cur = &rows[i]
		case n == name:
			taken = true
		}
	}
	switch {
	case id != 0 && cur == nil:
		return nil, ErrNotFound
	case id == 0 && len(rows) >= limit:
		return nil, routingErr("name", codeTooMany, limit)
	case taken:
		return nil, routingErr("name", codeNameTaken, nil)
	}
	return cur, nil
}

// lookup is r.Resolve, the system's resolver without one.
func (r *Routing) lookup(ctx context.Context, host string) ([]netip.Addr, error) {
	ctx, cancel := context.WithTimeout(ctx, resolveTimeout)
	defer cancel()
	if r.Resolve != nil {
		return r.Resolve(ctx, host)
	}
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

// leadsPublic says whether host, which the syntax checks passed, leads to public addresses
// alone as the panel looks it up: a name that answers with an address of a node's own network
// is refused before any node dials it. A name that does not resolve passes: the node looks it
// up again before it dials.
func (r *Routing) leadsPublic(ctx context.Context, host string) bool {
	if _, err := netip.ParseAddr(host); err == nil {
		return true
	}
	addrs, err := r.lookup(ctx, host)
	if err != nil {
		return true
	}
	return !slices.ContainsFunc(addrs, func(a netip.Addr) bool { return !netaddr.IsPublic(a) })
}

// extFieldErr is the refusal of the field nodeapi.CheckExt names.
func extFieldErr(field, server string) error {
	switch field {
	case "server":
		return routingErr("server", codeExtServer, refusedValue(server))
	case "secret":
		return routingErr("secret", codeExtSecret, nil)
	}
	return routingErr(field, codeExtInvalid, nil)
}

// member is a group's member: a node or an external proxy by id, WARP or the way straight out.
type member struct {
	kind string // TargetNode, TargetExt, MemberWarp, MemberDirect
	id   int64
}

func (m member) String() string {
	if m.id == 0 {
		return m.kind
	}
	return m.kind + ":" + strconv.FormatInt(m.id, 10)
}

// parseMember reads "node:<id>", "ext:<id>", "warp" or "direct", the id written as strconv
// writes it.
func parseMember(s string) (member, bool) {
	if s == MemberWarp || s == MemberDirect {
		return member{kind: s}, true
	}
	kind, rest, ok := strings.Cut(s, ":")
	if !ok || kind != TargetNode && kind != TargetExt {
		return member{}, false
	}
	id, err := strconv.ParseInt(rest, 10, 64)
	if err != nil || id < 1 || strconv.FormatInt(id, 10) != rest {
		return member{}, false
	}
	return member{kind: kind, id: id}, true
}

// ParseMember reads a group's member as the store keeps it: its kind (TargetNode, TargetExt,
// MemberWarp or MemberDirect) and the id of a node or an external proxy.
func ParseMember(s string) (kind string, id int64, ok bool) {
	m, ok := parseMember(s)
	return m.kind, m.id, ok
}

// parseMembers reads a group's members in their order: one at least, MaxGroupMembers at
// most, each once.
func parseMembers(raw []string) ([]member, error) {
	if len(raw) == 0 {
		return nil, routingErr("members", codeGroupEmpty, nil)
	}
	if len(raw) > MaxGroupMembers {
		return nil, routingErr("members", codeTooMany, MaxGroupMembers)
	}
	out := make([]member, 0, len(raw))
	for _, s := range raw {
		m, ok := parseMember(strings.TrimSpace(s))
		if !ok || slices.Contains(out, m) {
			return nil, routingErr("members", codeGroupMember, refusedValue(s))
		}
		out = append(out, m)
	}
	return out, nil
}

func memberStrings(ms []member) []string {
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = m.String()
	}
	return out
}

// groupSettings are a group's strategy and checks as the database keeps them: what the API
// leaves out at its default, an interval below the least one raised to it.
func groupSettings(in EgressGroupInput) (strategy, lb string, interval, tolerance int, ok bool) {
	switch in.Strategy {
	case nodeapi.GroupFallback, nodeapi.GroupURLTest, nodeapi.GroupLoadBalance:
	default:
		return "", "", 0, 0, false
	}
	switch lb = in.LBStrategy; lb {
	case "":
		lb = nodeapi.BalanceHashing
	case nodeapi.BalanceRoundRobin, nodeapi.BalanceHashing, nodeapi.BalanceSticky:
	default:
		return "", "", 0, 0, false
	}
	interval = in.IntervalSec
	if interval == 0 {
		interval = defaultGroupInterval
	}
	tolerance = in.ToleranceMs
	if tolerance == 0 {
		tolerance = defaultGroupTolerance
	}
	if interval < 0 || interval > maxGroupInterval || tolerance < 0 || tolerance > maxGroupTolerance {
		return "", "", 0, 0, false
	}
	return in.Strategy, lb, max(interval, minGroupInterval), tolerance, true
}

// testURL checks a group's test URL: empty (the default), or http(s) to a host that is no
// local one and does not resolve to one.
func (r *Routing) testURL(ctx context.Context, raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	u, ok := nodeapi.CanonTestURL(raw)
	if !ok || !r.leadsPublic(ctx, testURLHost(u)) {
		return "", routingErr("test_url", codeGroupTestURL, refusedValue(raw))
	}
	return u, nil
}

// testURLHost is the host of a URL CanonTestURL returned.
func testURLHost(u string) string {
	_, rest, _ := strings.Cut(u, "://")
	authority, _, _ := strings.Cut(rest, "/")
	if host, _, err := net.SplitHostPort(authority); err == nil {
		return host
	}
	return strings.Trim(authority, "[]")
}

// matchList is one list of a rule's destination or port: where its refusal points, its code
// and how an entry is read.
type matchList struct {
	field string
	code  string
	list  *[]string
	canon func(string) (string, bool)
}

func matchLists(m *RuleMatch) []matchList {
	return []matchList{
		{"match.domains", codeMatchDomain, &m.Domains, nodeapi.CanonExactDomain},
		{"match.domain_suffixes", codeMatchDomain, &m.DomainSuffixes, nodeapi.CanonDomain},
		{"match.domain_keywords", codeMatchKeyword, &m.DomainKeywords, nodeapi.CanonKeyword},
		{"match.geosites", codeMatchGeosite, &m.Geosites, nodeapi.CanonGeosite},
		{"match.ip_cidrs", codeMatchCIDR, &m.IPCIDRs, nodeapi.CanonCIDR},
		{"match.geoips", codeMatchGeoIP, &m.GeoIPs, nodeapi.CanonGeoIP},
		{"match.dst_ports", codeMatchPort, &m.DstPorts, nodeapi.CanonPorts},
	}
}

// matchIDs is one list of ids of a rule's clients or inbounds.
type matchIDs struct {
	field string
	code  string
	ids   *[]int64
}

func matchIDLists(m *RuleMatch) []matchIDs {
	return []matchIDs{
		{"match.inbound_ids", codeMatchInbound, &m.InboundIDs},
		{"match.user_ids", codeMatchUser, &m.UserIDs},
		{"match.group_ids", codeMatchGroup, &m.GroupIDs},
		{"match.tariff_ids", codeMatchTariff, &m.TariffIDs},
	}
}

// entries counts the entries of all of m's lists.
func (m RuleMatch) entries() int {
	n := 0
	for _, l := range matchLists(&m) {
		n += len(*l.list)
	}
	for _, l := range matchIDLists(&m) {
		n += len(*l.ids)
	}
	return n
}

// hasTraffic says whether m sets a condition on the connection itself: its destination, a
// port or the network. Invert turns these around; the inbounds and the clients narrow a rule
// either way, so a rule for some clients stays theirs when it is inverted.
func (m RuleMatch) hasTraffic() bool {
	return m.hasDestination() || len(m.DstPorts) > 0 || m.Network != ""
}

// canonMatch puts m's entries in the form the nodes read (the Canon* checks of nodeapi), in
// the order the admin gave them, each once, and refuses the first entry that is not one.
func canonMatch(m RuleMatch) (RuleMatch, error) {
	if m.entries() > MaxRuleEntries {
		return m, routingErr("match", codeMatchEntries, MaxRuleEntries)
	}
	for _, l := range matchLists(&m) {
		out, bad, ok := canonList(*l.list, l.canon)
		if !ok {
			return m, routingErr(l.field, l.code, refusedValue(bad))
		}
		*l.list = out
	}
	if !nodeapi.ValidRuleNetwork(m.Network) {
		return m, routingErr("match.network", codeMatchNetwork, nil)
	}
	for _, l := range matchIDLists(&m) {
		if i := slices.IndexFunc(*l.ids, func(id int64) bool { return id < 1 }); i >= 0 {
			return m, routingErr(l.field, l.code, (*l.ids)[i])
		}
		*l.ids = uniqueInOrder(*l.ids)
	}
	if m.Invert && !m.hasTraffic() {
		return m, routingErr("match.invert", codeMatchInvert, nil)
	}
	return m, nil
}

// canonList reads every entry of in; bad is the first that does not pass.
func canonList(in []string, canon func(string) (string, bool)) (out []string, bad string, ok bool) {
	for _, v := range in {
		c, ok := canon(v)
		if !ok {
			return nil, v, false
		}
		out = append(out, c)
	}
	return uniqueInOrder(out), "", true
}

// uniqueInOrder drops the repeats of in, keeping the first of each where it stands; nil for
// an empty list, so that the stored match leaves it out.
func uniqueInOrder[T comparable](in []T) []T {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[T]bool, len(in))
	out := make([]T, 0, len(in))
	for _, v := range in {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// checkTarget checks a rule's target as written: a way out of the node itself has no id, a
// node, an external proxy or a group has one.
func checkTarget(kind string, id int64) error {
	switch kind {
	case TargetDirect, TargetWarp, TargetReject:
		if id != 0 {
			return routingErr("target_id", codeTarget, nil)
		}
	case TargetNode, TargetExt, TargetGroup:
		if id < 1 {
			return routingErr("target_id", codeTarget, nil)
		}
	default:
		return routingErr("target_kind", codeTarget, nil)
	}
	return nil
}

// checkGeo refuses a rule that names GEOSITE or GEOIP while the panel has no such base, or
// a category or code the base does not have.
func (r *Routing) checkGeo(m RuleMatch) error {
	for _, g := range []struct {
		kind, field string
		names       []string
	}{{nodeapi.GeoSite, "match.geosites", m.Geosites}, {nodeapi.GeoIP, "match.geoips", m.GeoIPs}} {
		if len(g.names) == 0 {
			continue
		}
		if r.Geo == nil || !r.Geo.Loaded(g.kind) {
			return routingErr(g.field, codeGeoMissing, g.kind)
		}
		for _, name := range g.names {
			if !r.Geo.Known(g.kind, name) {
				return routingErr(g.field, codeGeoUnknown, name)
			}
		}
	}
	return nil
}

// firstMissing is the first of want that got does not have.
func firstMissing(want, got []int64) (int64, bool) {
	have := make(map[int64]bool, len(got))
	for _, id := range got {
		have[id] = true
	}
	for _, id := range want {
		if !have[id] {
			return id, true
		}
	}
	return 0, false
}
