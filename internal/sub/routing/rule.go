package routing

import (
	"net/netip"
	"strings"
)

// Rule is one rule apart from any core: what it takes (all of When; one condition for most
// rules, a logic one for an OR or a NOT, none for MATCH) and where it sends it.
type Rule struct {
	When []Match
	To   Target
}

// Direct is a rule that sends what m takes past the tunnel.
func Direct(m Match) Rule { return Rule{When: []Match{m}, To: Target{Kind: ToDirect}} }

// Clash is r as a Clash profile writes it, sending to target: "TYPE,VALUE,target" with
// no-resolve where the condition has it, "AND,((T1,V1),(T2,V2)),target" for several, a logic
// condition as mihomo writes it (Match.Cond).
func (r Rule) Clash(target string) string {
	if len(r.When) == 1 {
		return r.When[0].Rule(target)
	}
	return LogicAnd + ",(" + conds(r.When) + ")," + target
}

// HostRules keep traffic to the server itself (the panel, SSH, subscription updates) out of
// the tunnel: in TUN mode it would otherwise loop through the node and die with it. hosts
// are domains and IPs; a host given twice makes one rule.
func HostRules(hosts []string) []Rule {
	var out []Rule
	seen := map[string]bool{}
	for _, h := range hosts {
		if h == "" || seen[h] {
			continue
		}
		seen[h] = true
		switch ip, err := netip.ParseAddr(h); {
		case err != nil:
			out = append(out, Direct(Match{Type: "DOMAIN", Value: h}))
		case ip.Is4():
			out = append(out, Direct(Match{Type: "IP-CIDR", Value: ip.String() + "/32", NoResolve: true}))
		default:
			out = append(out, Direct(Match{Type: "IP-CIDR6", Value: ip.String() + "/128", NoResolve: true}))
		}
	}
	return out
}

// SplitRule splits a Clash rule on the commas outside brackets.
func SplitRule(r string) []string {
	var out []string
	depth, start := 0, 0
	for i, c := range r {
		switch c {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, r[start:i])
				start = i + 1
			}
		}
	}
	return append(out, r[start:])
}

// RuleParts reads a Clash rule's type, its target and the rule list it uses ("" when
// none). Logic rules (AND, OR, NOT) hold commas in brackets; the target is the last field
// but a trailing no-resolve or src.
func RuleParts(r string) (typ, target, set string) {
	fields := SplitRule(r)
	for len(fields) > 2 && (fields[len(fields)-1] == "no-resolve" || fields[len(fields)-1] == "src") {
		fields = fields[:len(fields)-1]
	}
	if len(fields) < 2 {
		return "", "", ""
	}
	typ, target = strings.TrimSpace(fields[0]), strings.TrimSpace(fields[len(fields)-1])
	if typ == "RULE-SET" && len(fields) == 3 {
		set = strings.TrimSpace(fields[1])
	}
	if typ == "MATCH" && len(fields) != 2 || typ != "MATCH" && len(fields) < 3 {
		return "", "", ""
	}
	return typ, target, set
}

// ReadMatch reads the condition of a Clash rule without its target, as a rule list holds
// them ("DOMAIN-SUFFIX,example.com", "IP-CIDR,10.0.0.0/8,no-resolve"), and a logic one of
// such conditions as mihomo reads it, logic ones inside it too: an AND as its conditions, an
// OR or a NOT as one logic condition (Match.Of), within MaxLogicDepth and
// MaxLogicConditions. Any type and value is taken: each core leaves out what it has no
// counterpart for. False for MATCH and what does not read as a condition.
func ReadMatch(s string) ([]Match, bool) {
	if typ, _, _ := strings.Cut(s, ","); !isLogic(strings.ToUpper(strings.TrimSpace(typ))) {
		m, ok := readPlain(s)
		if !ok {
			return nil, false
		}
		return []Match{m}, true
	}
	p := logicParser{loose: true}
	m, code := p.cond(strings.TrimSpace(s), 1)
	switch {
	case code != "":
		return nil, false
	case m.Type == LogicAnd:
		return m.Of, true
	}
	return []Match{m}, true
}

// readPlain reads a plain condition of a rule list or an own profile: TYPE,VALUE and the
// options after it, no-resolve among them; false for MATCH, a logic type, and a type or a
// value left empty.
func readPlain(s string) (Match, bool) {
	f := SplitRule(s)
	m := Match{Type: strings.ToUpper(strings.TrimSpace(f[0]))}
	if len(f) < 2 || m.Type == "" || m.Type == "MATCH" || isLogic(m.Type) {
		return Match{}, false
	}
	if m.Value = strings.TrimSpace(f[1]); m.Value == "" {
		return Match{}, false
	}
	for _, opt := range f[2:] {
		if strings.EqualFold(strings.TrimSpace(opt), "no-resolve") {
			m.NoResolve = true
		}
	}
	return m, true
}

// ReadRule reads a rule of an own Clash profile: its conditions and where it sends, the
// built-in policies as targets and any other name as a group of the profile. MATCH reads
// with no conditions. False for a rule ReadMatch cannot read.
func ReadRule(s string) (Rule, bool) {
	typ, target, _ := RuleParts(s)
	if typ == "" {
		return Rule{}, false
	}
	to := Target{Kind: ToGroup, Group: target}
	switch strings.ToUpper(target) {
	case "DIRECT":
		to = Target{Kind: ToDirect}
	case "REJECT":
		to = Target{Kind: ToReject}
	case "REJECT-DROP":
		to = Target{Kind: ToDrop}
	}
	if strings.EqualFold(typ, "MATCH") {
		return Rule{To: to}, true
	}
	// The condition is the rule without its target.
	f := SplitRule(s)
	cut := len(f) - 1
	for cut > 2 && strings.TrimSpace(f[cut]) != target {
		cut--
	}
	when, ok := ReadMatch(strings.Join(append(append([]string{}, f[:cut]...), f[cut+1:]...), ","))
	if !ok {
		return Rule{}, false
	}
	return Rule{When: when, To: to}, true
}
