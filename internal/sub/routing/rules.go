package routing

import (
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"mikan/internal/sub/memo"
	"mikan/internal/sub/model"
)

// The admin's own Clash rules: one per line, TYPE,VALUE,TARGET with no-resolve where mihomo
// takes it, or a logic rule of such conditions (AND, OR, NOT: logic.go), "#" comments and
// blank lines allowed. A target is a policy, the main or the automatic group, PROXY, or
// servers of the client's (ServerTarget: a node, an inbound, a protocol). They go before the
// built-in routing in every profile, read into Rule: each core writes them its own way, and
// leaves out what it has no counterpart for. One rule mihomo cannot parse fails the whole
// profile in every app, so each line is checked when saved and again before it is served.

const (
	MaxRules    = 500
	MaxRuleLine = 512
)

// RuleError is the first bad line, numbered from 1.
type RuleError struct {
	Line int
	Code string
}

func (e *RuleError) Error() string { return e.Code + " on line " + strconv.Itoa(e.Line) }

type ruleKind int

const (
	kindDomain ruleKind = iota
	kindWildcard
	kindKeyword
	kindRegex
	kindGeo
	kindCIDR
	kindCIDR6
	kindASN
	kindPort
	kindNetwork
	kindProcess
)

var ruleKinds = map[string]ruleKind{
	"DOMAIN": kindDomain, "DOMAIN-SUFFIX": kindDomain, "DOMAIN-KEYWORD": kindKeyword, "DOMAIN-WILDCARD": kindWildcard, "DOMAIN-REGEX": kindRegex,
	"GEOSITE": kindGeo, "GEOIP": kindGeo, "SRC-GEOIP": kindGeo,
	"IP-CIDR": kindCIDR, "IP-CIDR6": kindCIDR6, "IP-SUFFIX": kindCIDR, "SRC-IP-CIDR": kindCIDR, "IP-ASN": kindASN,
	"DST-PORT": kindPort, "SRC-PORT": kindPort, "NETWORK": kindNetwork, "PROCESS-NAME": kindProcess, "PROCESS-PATH": kindProcess,
}

// noResolve: the types that resolve a domain to match unless told not to.
var noResolve = map[string]bool{"GEOIP": true, "IP-CIDR": true, "IP-CIDR6": true, "IP-SUFFIX": true, "IP-ASN": true}

var builtinTargets = []string{"DIRECT", "REJECT", "REJECT-DROP"}

var (
	domainChars = regexp.MustCompile(`^[A-Za-z0-9.\-_]+$`)
	wildChars   = regexp.MustCompile(`^[A-Za-z0-9.\-_*?]+$`)
	geoCode     = regexp.MustCompile(`^!?[A-Za-z0-9_.\-]+(@[A-Za-z0-9_.\-!]+)?$`)
)

// RuleTargets are where a rule may send traffic: the built-in policies, the main and the
// automatic groups, and PROXY, the alias of the main group that never changes its name.
func RuleTargets(g model.GroupNames) []string {
	return append(append([]string{}, builtinTargets...), model.AliasGroup, g.Main, g.Auto)
}

// ParseRules checks the admin's text line by line and returns the rules: types in upper
// case, spaces around commas gone, the target as one of RuleTargets or of ServerTarget. A
// node or an inbound a target names need not be there (CheckRules checks that on save): one
// deleted since goes to the main group in the profiles.
func ParseRules(text string, g model.GroupNames) ([]Rule, error) {
	return parseRules(text, g, nil)
}

// CheckRules is ParseRules with each target of a node or an inbound checked by have as well:
// one have does not take is refused by its line (rule_node, rule_inbound).
func CheckRules(text string, g model.GroupNames, have func(Target) bool) ([]Rule, error) {
	return parseRules(text, g, have)
}

// refCode is the refusal of a target of a node or an inbound have does not take; "" for any
// other target, and for any with no have.
func refCode(t Target, have func(Target) bool) string {
	if have == nil || t.Kind != ToNode && t.Kind != ToInbound || have(t) {
		return ""
	}
	if t.Kind == ToNode {
		return "rule_node"
	}
	return "rule_inbound"
}

func parseRules(text string, g model.GroupNames, have func(Target) bool) ([]Rule, error) {
	var out []Rule
	for i, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if len(line) > MaxRuleLine {
			return nil, &RuleError{Line: i + 1, Code: "rule_too_long"}
		}
		if len(out) == MaxRules {
			return nil, &RuleError{Line: i + 1, Code: "rules_too_many"}
		}
		rule, code := parseRule(line, g)
		if code == "" {
			code = refCode(rule.To, have)
		}
		if code != "" {
			return nil, &RuleError{Line: i + 1, Code: code}
		}
		out = append(out, rule)
	}
	return out, nil
}

// ServersNamed are the targets of servers the routes (their services and lists) and the rules
// of text name, a line that does not parse left out: what a save does not check again once
// they are saved.
func ServersNamed(r Routes, text string) map[Target]bool {
	out := map[Target]bool{}
	for _, t := range r.Services {
		if st := ServiceTarget(t); st.Servers() {
			out[st] = true
		}
	}
	for _, l := range r.Lists {
		if st := ServiceTarget(l.Target); st.Servers() {
			out[st] = true
		}
	}
	for _, line := range strings.Split(text, "\n") {
		// The groups' names are of no target of servers.
		if rule, code := parseRule(strings.TrimSpace(line), model.GroupNames{}); code == "" && rule.To.Servers() {
			out[rule.To] = true
		}
	}
	return out
}

func parseRule(line string, g model.GroupNames) (Rule, string) {
	if typ, _, _ := strings.Cut(line, ","); isLogic(strings.ToUpper(strings.TrimSpace(typ))) {
		return parseLogicRule(line, g)
	}
	f := strings.Split(line, ",")
	for i := range f {
		f[i] = strings.TrimSpace(f[i])
	}
	if len(f) < 3 || len(f) > 4 {
		return Rule{}, "rule_format"
	}
	m, code := plain(f[0], f[1])
	if code != "" {
		return Rule{}, code
	}
	to, ok := ruleTarget(f[2], g)
	if !ok {
		return Rule{}, "rule_target"
	}
	if len(f) == 4 {
		if m, code = option(m, f[3]); code != "" {
			return Rule{}, code
		}
	}
	return Rule{When: []Match{m}, To: to}, ""
}

// plain is the plain condition of the type and the value: the type in upper case, one of
// ruleKinds, and a value it takes.
func plain(typ, value string) (Match, string) {
	typ = strings.ToUpper(typ)
	kind, ok := ruleKinds[typ]
	if !ok {
		return Match{}, "rule_type"
	}
	if !validValue(kind, value) {
		return Match{}, "rule_value"
	}
	return Match{Type: typ, Value: value}, ""
}

// option is m with the option after its value: no-resolve, of a type that resolves.
func option(m Match, opt string) (Match, string) {
	if !strings.EqualFold(opt, "no-resolve") || !noResolve[m.Type] {
		return Match{}, "rule_option"
	}
	m.NoResolve = true
	return m, ""
}

// ruleTarget is the target the admin typed: a built-in policy in any case, a group by its
// name as it is, PROXY ahead of the main group so that a rule to PROXY stays to PROXY, or
// servers of the client's (ServerTarget).
func ruleTarget(s string, g model.GroupNames) (Target, bool) {
	switch {
	case strings.EqualFold(s, "DIRECT"):
		return Target{Kind: ToDirect}, true
	case strings.EqualFold(s, "REJECT"):
		return Target{Kind: ToReject}, true
	case strings.EqualFold(s, "REJECT-DROP"):
		return Target{Kind: ToDrop}, true
	case s == model.AliasGroup:
		return Target{Kind: ToAlias}, true
	case s == g.Main:
		return Target{Kind: ToMain}, true
	case s == g.Auto:
		return Target{Kind: ToAuto}, true
	}
	return ServerTarget(s)
}

func validValue(kind ruleKind, v string) bool {
	if v == "" {
		return false
	}
	switch kind {
	case kindDomain:
		return domainChars.MatchString(v) && !strings.Contains(v, "..")
	case kindWildcard:
		return wildChars.MatchString(v)
	case kindKeyword:
		return printable(v)
	case kindRegex:
		// mihomo's engine takes more than Go's; what Go compiles it compiles too.
		_, err := regexp.Compile(v)
		return err == nil && printable(v)
	case kindGeo:
		return geoCode.MatchString(v)
	case kindCIDR, kindCIDR6:
		p, err := netip.ParsePrefix(v)
		return err == nil && (kind == kindCIDR || p.Addr().Is6())
	case kindASN:
		n, err := strconv.ParseUint(v, 10, 32)
		return err == nil && n > 0
	case kindPort:
		return validPorts(v)
	case kindNetwork:
		return strings.EqualFold(v, "tcp") || strings.EqualFold(v, "udp")
	case kindProcess:
		return printable(v)
	}
	return false
}

// validPorts: "443", "8000-9000" or several joined with "/".
func validPorts(v string) bool {
	for _, part := range strings.Split(v, "/") {
		lo, hi, isRange := strings.Cut(part, "-")
		a, err := strconv.Atoi(lo)
		if err != nil || a < 1 || a > 65535 {
			return false
		}
		if isRange {
			b, err := strconv.Atoi(hi)
			if err != nil || b < a || b > 65535 {
				return false
			}
		}
	}
	return true
}

func printable(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) || r == '"' || r == '\'' {
			return false
		}
	}
	return true
}

// servedRules keeps the rules of the texts served lately, by the group names and the text:
// the subscriptions' config is made again every few seconds with the settings' rules and those
// of each simple template, and a text changes only when the admin saves it. Room for the
// settings', a template's of each of 20 and the admin panel's previews.
var servedRules = memo.New[string, []Rule](64)

// ServedRules are the saved rules as profiles carry them. Lines that no longer parse (a
// group renamed since) are left out rather than failing every profile. The rules are shared
// by every caller of the same text: none changes them.
func ServedRules(text string, g model.GroupNames) []Rule {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	key := g.Main + "\x00" + g.Auto + "\x00" + text
	if rules, ok := servedRules.Get(key); ok {
		return rules
	}
	var out []Rule
	for _, line := range strings.Split(text, "\n") {
		if rules, err := ParseRules(line, g); err == nil && len(out)+len(rules) <= MaxRules {
			out = append(out, rules...)
		}
	}
	servedRules.Add(key, out)
	return out
}
