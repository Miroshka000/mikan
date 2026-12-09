package routing

import (
	"strings"

	"mikan/internal/sub/model"
)

// The admin's logic rules are mihomo's: OP,((C1),(C2)…),TARGET, OP being AND or OR of two
// conditions or more, or NOT of one. A condition is a plain one the panel takes
// (TYPE,VALUE[,no-resolve], checked as a rule of its own) or a logic one in its turn. mihomo
// finds the conditions by their brackets, counting every bracket of the rule: the brackets in
// a value (a DOMAIN-REGEX of groups) must pair up, or the rule is refused here as it would be
// there. A comma in a value is refused, as in a rule of its own.

// The bounds of a logic rule: logic conditions one in another at most MaxLogicDepth deep (the
// rule's own the first), plain conditions in all at most MaxLogicConditions. A rule of a list
// or an own Clash profile is held to the depth alone (logicParser.loose).
const (
	MaxLogicDepth      = 4
	MaxLogicConditions = 16
)

// parseLogicRule reads a logic rule: the target after its last comma (a logic rule takes no
// option after it), the condition before it. An AND of the rule's own is its conditions
// (Rule.When), as every core takes several; an OR or a NOT is one logic condition.
func parseLogicRule(line string, g model.GroupNames) (Rule, string) {
	i := strings.LastIndexByte(line, ',')
	if i < 0 {
		return Rule{}, "rule_format"
	}
	var p logicParser
	m, code := p.cond(strings.TrimSpace(line[:i]), 1)
	if code != "" {
		return Rule{}, code
	}
	to, ok := ruleTarget(strings.TrimSpace(line[i+1:]), g)
	if !ok {
		return Rule{}, "rule_target"
	}
	if m.Type == LogicAnd {
		return Rule{When: m.Of, To: to}, ""
	}
	return Rule{When: []Match{m}, To: to}, ""
}

// logicParser reads a logic rule as the admin's own rules are checked, its plain conditions
// counted. loose reads it as a rule list or an own Clash profile holds it, as mihomo does: any
// type and value (readPlain, the cores leave out what they have no counterpart for), any
// number of conditions, and an AND or an OR of one condition as that condition.
type logicParser struct {
	plain int
	loose bool
}

// cond reads the condition s, a logic one at depth (1: the rule's own).
func (p *logicParser) cond(s string, depth int) (Match, string) {
	typ, rest, _ := strings.Cut(s, ",")
	typ = strings.ToUpper(strings.TrimSpace(typ))
	if !isLogic(typ) {
		return p.leaf(s)
	}
	if depth > MaxLogicDepth {
		return Match{}, "rule_logic_limit"
	}
	of, code := p.list(strings.TrimSpace(rest), depth)
	switch {
	case code != "":
		return Match{}, code
	case typ != LogicNot && len(of) == 1 && p.loose:
		return of[0], ""
	case typ == LogicNot && len(of) != 1 || typ != LogicNot && len(of) < 2:
		return Match{}, "rule_logic"
	}
	return Match{Type: typ, Of: of}, ""
}

// list reads the conditions of a logic one at depth: "((C1),(C2)…)", each in brackets of its
// own, nothing but commas between them.
func (p *logicParser) list(s string, depth int) ([]Match, string) {
	if end := closing(s); end < 0 || end != len(s)-1 {
		return nil, "rule_logic"
	}
	rest := strings.TrimSpace(s[1 : len(s)-1])
	var out []Match
	for rest != "" {
		end := closing(rest)
		inner := ""
		if end > 0 {
			inner = strings.TrimSpace(rest[1:end])
		}
		if inner == "" {
			return nil, "rule_logic"
		}
		m, code := p.cond(inner, depth+1)
		if code != "" {
			return nil, code
		}
		out = append(out, m)
		after := strings.TrimSpace(rest[end+1:])
		if after == "" {
			break
		}
		next, ok := strings.CutPrefix(after, ",")
		if rest = strings.TrimSpace(next); !ok || rest == "" {
			return nil, "rule_logic"
		}
	}
	return out, ""
}

// leaf reads a plain condition of a logic one: TYPE,VALUE[,no-resolve].
func (p *logicParser) leaf(s string) (Match, string) {
	if p.loose {
		if m, ok := readPlain(s); ok {
			return m, ""
		}
		return Match{}, "rule_format"
	}
	if p.plain++; p.plain > MaxLogicConditions {
		return Match{}, "rule_logic_limit"
	}
	f := strings.Split(s, ",")
	for i := range f {
		f[i] = strings.TrimSpace(f[i])
	}
	if len(f) < 2 || len(f) > 3 {
		return Match{}, "rule_format"
	}
	m, code := plain(f[0], f[1])
	if code != "" || len(f) == 2 {
		return m, code
	}
	return option(m, f[2])
}

// closing is where the bracket s starts with is closed, counting the brackets between as
// mihomo does; -1 when s starts with none or it is not closed.
func closing(s string) int {
	if !strings.HasPrefix(s, "(") {
		return -1
	}
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return -1
}
