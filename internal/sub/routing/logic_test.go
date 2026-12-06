package routing

import (
	"errors"
	"strings"
	"testing"
)

// The logic rules read as mihomo's, and write back as Clash profiles have them: spaces gone,
// types in upper case, no-resolve inside the brackets; an AND of the rule's own is its
// conditions, an OR or a NOT one logic condition.
func TestParseLogicRules(t *testing.T) {
	for in, want := range map[string]string{
		"AND,((NETWORK,UDP),(DST-PORT,443)),REJECT":                                    "AND,((NETWORK,UDP),(DST-PORT,443)),REJECT",
		"and, ( (network,udp) , (dst-port,443) ) , PROXY":                              "AND,((NETWORK,udp),(DST-PORT,443)),PROXY",
		"OR,((DOMAIN-SUFFIX,a.com),(DOMAIN-SUFFIX,b.com)),DIRECT":                      "OR,((DOMAIN-SUFFIX,a.com),(DOMAIN-SUFFIX,b.com)),DIRECT",
		"NOT,((DOMAIN-SUFFIX,ru)),Мой VPN":                                             "NOT,((DOMAIN-SUFFIX,ru)),Мой VPN",
		"NOT,((IP-CIDR,10.0.0.0/8,no-resolve)),REJECT-DROP":                            "NOT,((IP-CIDR,10.0.0.0/8,no-resolve)),REJECT-DROP",
		"AND,((PROCESS-NAME,Telegram.exe),(NOT,((NETWORK,UDP)))),proto:tuic":           "AND,((PROCESS-NAME,Telegram.exe),(NOT,((NETWORK,UDP)))),proto:tuic",
		`OR,((DOMAIN-REGEX,^(a|b)\.example\.com$),(GEOSITE,youtube)),Быстрый`:          `OR,((DOMAIN-REGEX,^(a|b)\.example\.com$),(GEOSITE,youtube)),Быстрый`,
		"OR,((AND,((NETWORK,TCP),(DST-PORT,443))),(GEOIP,telegram,no-resolve)),node:3": "OR,((AND,((NETWORK,TCP),(DST-PORT,443))),(GEOIP,telegram,no-resolve)),node:3",
	} {
		rules, err := ParseRules(in, testGroups)
		if err != nil || len(rules) != 1 {
			t.Errorf("%s: %v", in, err)
			continue
		}
		target := strings.TrimSpace(in[strings.LastIndexByte(in, ',')+1:])
		if got := rules[0].Clash(target); got != want {
			t.Errorf("%s:\n got %s\nwant %s", in, got, want)
		}
	}
	rules, err := ParseRules("AND,((DOMAIN,a.com),(OR,((NETWORK,TCP),(NETWORK,UDP)))),DIRECT\nNOT,((DOMAIN,b.com)),inbound:4", testGroups)
	if err != nil {
		t.Fatal(err)
	}
	if and := rules[0].When; len(and) != 2 || and[0].Logic() || and[1].Type != LogicOr || len(and[1].Of) != 2 || rules[0].To.Kind != ToDirect {
		t.Fatalf("an AND of the rule's own is its conditions: %+v", rules[0])
	}
	if not := rules[1].When; len(not) != 1 || not[0].Type != LogicNot || not[0].Of[0].Value != "b.com" || rules[1].To != (Target{Kind: ToInbound, Inbound: 4}) {
		t.Fatalf("a NOT is one logic condition: %+v", rules[1])
	}
	if leaves := Leaves(rules[0].When); len(leaves) != 3 || leaves[2].Value != "UDP" {
		t.Fatalf("leaves: %+v", leaves)
	}
}

// A logic rule mihomo would refuse, or one the panel bounds, is refused with the line, and
// each plain condition in it as a rule of its own would be.
func TestLogicRuleErrors(t *testing.T) {
	deep := "DOMAIN,a.com"
	for range MaxLogicDepth {
		deep = "NOT,((" + deep + "))"
	}
	plains := make([]string, MaxLogicConditions)
	for i := range plains {
		plains[i] = "(DST-PORT," + strings.Repeat("1", 1+i%4) + ")"
	}
	many := "OR,(" + strings.Join(plains, ",") + ")"
	if _, err := ParseRules(deep+",DIRECT\n"+many+",DIRECT", testGroups); err != nil {
		t.Fatalf("at the bounds: %v", err)
	}
	for line, code := range map[string]string{
		"AND,((DOMAIN,a.com)),DIRECT":                           "rule_logic",
		"OR,((DOMAIN,a.com)),DIRECT":                            "rule_logic",
		"NOT,((DOMAIN,a.com),(DOMAIN,b.com)),DIRECT":            "rule_logic",
		"NOT,(DOMAIN,a.com),DIRECT":                             "rule_logic",
		"AND,(),DIRECT":                                         "rule_logic",
		"AND,((DOMAIN,a.com),()),DIRECT":                        "rule_logic",
		"AND,((DOMAIN,a.com),(DOMAIN,b.com),),DIRECT":           "rule_logic",
		"AND,((DOMAIN,a.com)(DOMAIN,b.com)),DIRECT":             "rule_logic",
		"AND,((DOMAIN,a.com),junk,(DOMAIN,b.com)),DIRECT":       "rule_logic",
		"AND,((DOMAIN,a.com),(DOMAIN,b.com)),no-resolve,DIRECT": "rule_logic",
		"AND,((DOMAIN,a.com),(DOMAIN,b.com)":                    "rule_logic",
		"AND,((DOMAIN-KEYWORD,a)b),(DOMAIN,b.com)),DIRECT":      "rule_logic",
		`AND,((DOMAIN-REGEX,^a\(b$),(DOMAIN,b.com)),DIRECT`:     "rule_logic",
		"AND":                                                          "rule_format",
		"AND,((DOMAIN),(DOMAIN,b.com)),DIRECT":                         "rule_format",
		"AND,((MATCH,x),(DOMAIN,b.com)),DIRECT":                        "rule_type",
		"AND,((RULE-SET,ads),(DOMAIN,b.com)),DIRECT":                   "rule_type",
		"AND,((SUB-RULE,x),(DOMAIN,b.com)),DIRECT":                     "rule_type",
		"AND,((DOMAIN,a..com),(DOMAIN,b.com)),DIRECT":                  "rule_value",
		`AND,((DOMAIN-REGEX,^a{1,3}$),(DOMAIN,b.com)),DIRECT`:          "rule_option",
		"AND,((DOMAIN,a.com,no-resolve),(DOMAIN,b.com)),DIRECT":        "rule_option",
		"AND,((DOMAIN,a.com),(DOMAIN,b.com)),Other":                    "rule_target",
		"AND,((DOMAIN,a.com),(DOMAIN,b.com)),proto:wireguard":          "rule_target",
		"NOT,((" + deep + ")),DIRECT":                                  "rule_logic_limit",
		"OR,(" + strings.Join(plains, ",") + ",(DOMAIN,b.com)),DIRECT": "rule_logic_limit",
	} {
		_, err := ParseRules("# first\n"+line, testGroups)
		var re *RuleError
		if !errors.As(err, &re) || re.Code != code || re.Line != 2 {
			t.Errorf("%q: %v, want %s on line 2", line, err, code)
		}
	}
}

// The rules to servers: a node, an inbound, a protocol, as a service's targets are written.
func TestParseServerTargets(t *testing.T) {
	rules, err := ParseRules("PROCESS-NAME,Telegram.exe,node:2\nDOMAIN-SUFFIX,a.com,inbound:9\nGEOSITE,youtube,proto:hysteria2", testGroups)
	if err != nil {
		t.Fatal(err)
	}
	want := []Target{{Kind: ToNode, Node: 2}, {Kind: ToInbound, Inbound: 9}, {Kind: ToProto, Proto: "hysteria2"}}
	for i, r := range rules {
		if r.To != want[i] {
			t.Errorf("rule %d: %+v, want %+v", i, r.To, want[i])
		}
	}
	for _, bad := range []string{"DOMAIN,a.com,node:0", "DOMAIN,a.com,node:x", "DOMAIN,a.com,proto:wireguard", "DOMAIN,a.com,inbound:"} {
		if _, err := ParseRules(bad, testGroups); err == nil || !strings.Contains(err.Error(), "rule_target") {
			t.Errorf("%s: %v", bad, err)
		}
	}
}
