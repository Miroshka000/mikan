package singbox

import (
	"context"
	"net/netip"
	"slices"
	"strings"

	"mikan/internal/sub/model"
	"mikan/internal/sub/routing"
)

// ruleSets collects the rule sets the rules use: the geodata as MetaCubeX's .srs
// (routing.MetaCubeXRuleSet), and the profile's Clash lists converted (list).
type ruleSets struct {
	ctx    context.Context
	detour string // the lists download through the tunnel: GitHub is slow or cut off where it is needed
	lists  map[string]routing.Provider
	used   map[string]map[string]any
	order  []string
	// preview is the admin panel's (Dropped): no list is downloaded, one sing-box can read is
	// taken as read, and dropped tells what is left out.
	preview bool
	dropped []model.Note
}

// drop tells the preview what sing-box leaves out, once.
func (s *ruleSets) drop(code, subject string) {
	if n := note(subject, code); s.preview && !slices.Contains(s.dropped, n) {
		s.dropped = append(s.dropped, n)
	}
}

func (s *ruleSets) geo(kind, name string) string {
	name = strings.ToLower(name)
	tag := kind + "-" + name
	if _, ok := s.used[tag]; !ok {
		s.add(tag, map[string]any{"type": "remote", "tag": tag, "format": "binary", "url": routing.MetaCubeXRuleSet(kind, name), "download_detour": s.detour})
	}
	return tag
}

func (s *ruleSets) add(tag string, set map[string]any) {
	s.used[tag] = set
	s.order = append(s.order, tag)
}

// sets are the rule sets in the order the rules first use them.
func (s *ruleSets) sets() []map[string]any {
	out := make([]map[string]any, 0, len(s.order))
	for _, tag := range s.order {
		out = append(out, s.used[tag])
	}
	return out
}

// list is a Clash rule list as an inline rule set: the classical, domain and IP lists in
// YAML or text a sing-box rule can hold; false for the rest (.mrs) and for a list of
// nothing sing-box reads. An entry sing-box would refuse is left out: one fails the config.
func (s *ruleSets) list(name string) (string, bool) {
	tag := "list-" + name
	if _, ok := s.used[tag]; ok {
		return tag, true
	}
	p, ok := s.lists[name]
	if !ok || p.Format == "mrs" || p.URL == "" {
		return "", false
	}
	if s.preview {
		return tag, true
	}
	payload, err := singboxList(s.ctx, p.URL, listTTLOf(s.lists, p.URL))
	if err != nil {
		return "", false
	}
	var rules []map[string]any
	switch p.Behavior {
	case "domain":
		var plain, suffix []string
		for _, d := range payload {
			switch rest, ok := strings.CutPrefix(d, "+."); {
			case ok:
				suffix = append(suffix, rest)
			case strings.HasPrefix(d, "."):
				suffix = append(suffix, d)
			case !strings.ContainsAny(d, "*?, "):
				plain = append(plain, d)
			}
		}
		rules = headless(map[string][]any{"domain": anys(plain), "domain_suffix": anys(suffix)})
	case "ipcidr":
		var cidrs []string
		for _, c := range payload {
			if _, err := netip.ParsePrefix(c); err == nil {
				cidrs = append(cidrs, c)
			}
		}
		rules = headless(map[string][]any{"ip_cidr": anys(cidrs)})
	default:
		rules = s.classical(payload)
	}
	if len(rules) == 0 {
		return "", false
	}
	s.add(tag, map[string]any{"type": "inline", "tag": tag, "rules": rules})
	return tag, true
}

// listTypes are the conditions of a classical list that a rule of an inline rule set can
// hold: none that reads a rule set (RULE-SET, the geodata) or the private ranges (GEOIP,LAN).
var listTypes = map[string]bool{"DOMAIN": true, "DOMAIN-SUFFIX": true, "DOMAIN-KEYWORD": true, "DOMAIN-REGEX": true, "IP-CIDR": true,
	"IP-CIDR6": true, "SRC-IP-CIDR": true, "PROCESS-NAME": true, "PROCESS-PATH": true, "PROCESS-NAME-REGEX": true, "DST-PORT": true,
	"SRC-PORT": true, "NETWORK": true}

// listKinds are the fields of the plain lines of a classical list by kind. Fields of one kind
// are OR'ed in a rule; kinds are AND'ed, so each kind is a rule of its own.
var listKinds = [][]string{{"domain", "domain_suffix", "domain_keyword", "domain_regex"}, {"ip_cidr"}, {"source_ip_cidr"},
	{"process_name"}, {"package_name"}, {"process_path"}, {"process_path_regex"}, {"port", "port_range"},
	{"source_port", "source_port_range"}, {"network"}}

// classical are the rules of an inline rule set of a classical list's lines: the plain
// conditions merged by kind (listKinds), and a logical rule for each line of several
// conditions or a logic one (AND, OR, NOT). A line of a condition outside listTypes is left
// out, whole.
func (s *ruleSets) classical(payload []string) []map[string]any {
	byField := map[string][]any{}
	var logic []map[string]any
	for _, line := range payload {
		m, ok := routing.ReadMatch(line)
		if !ok || slices.ContainsFunc(routing.Leaves(m), func(x routing.Match) bool { return !listTypes[x.Type] }) {
			continue
		}
		cs, ok := s.conditions(m)
		switch {
		case !ok:
		case len(m) == 1 && !m[0].Logic():
			mergeFields(byField, cs[0])
		case len(cs) == 1:
			logic = append(logic, cs[0])
		default:
			logic = append(logic, logical(routing.LogicAnd, cs))
		}
	}
	var rules []map[string]any
	for _, kinds := range listKinds {
		r := map[string][]any{}
		for _, k := range kinds {
			r[k] = byField[k]
		}
		rules = append(rules, headless(r)...)
	}
	return append(rules, logic...)
}

// mergeFields adds the values of the condition c to byField, field by field.
func mergeFields(byField map[string][]any, c map[string]any) {
	for k, v := range c {
		switch l := v.(type) {
		case []string:
			byField[k] = append(byField[k], anys(l)...)
		case []int:
			for _, n := range l {
				byField[k] = append(byField[k], n)
			}
		}
	}
}

// headless is a rule of the fields that hold something; none when none does.
func headless(fields map[string][]any) []map[string]any {
	r := map[string]any{}
	for k, l := range fields {
		if len(l) > 0 {
			r[k] = l
		}
	}
	if len(r) == 0 {
		return nil
	}
	return []map[string]any{r}
}

func anys(l []string) []any {
	out := make([]any, len(l))
	for i, s := range l {
		out[i] = s
	}
	return out
}
