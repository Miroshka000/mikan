package routing

import (
	"errors"
	"maps"
	"strings"
	"testing"

	"mikan/internal/sub/model"
)

var testGroups = model.GroupNames{Main: "Мой VPN", Auto: "Быстрый"}

// clash is r as the Clash profile of testGroups writes it.
func clash(r Rule) string {
	name := map[TargetKind]string{ToMain: testGroups.Main, ToAlias: model.AliasGroup, ToAuto: testGroups.Auto, ToDirect: "DIRECT", ToReject: "REJECT", ToDrop: "REJECT-DROP"}
	return r.Clash(name[r.To.Kind])
}

func TestParseRules(t *testing.T) {
	text := strings.Join([]string{
		"# banks go direct",
		"domain-suffix , sber.ru , direct",
		"",
		"DOMAIN,api.example.com,Мой VPN",
		"DOMAIN-KEYWORD,youtube,PROXY",
		"DOMAIN-WILDCARD,*.cdn.example.com,Быстрый",
		`DOMAIN-REGEX,^ads\d+\.example\.com$,REJECT`,
		"GEOSITE,category-ads-all,REJECT-DROP",
		"GEOIP,telegram,PROXY,no-resolve",
		"IP-CIDR,10.0.0.0/8,DIRECT,no-resolve",
		"IP-CIDR6,2001:db8::/32,DIRECT",
		"IP-ASN,13335,PROXY",
		"DST-PORT,6881-6889/51413,REJECT",
		"NETWORK,udp,PROXY",
		"PROCESS-NAME,Telegram.exe,PROXY",
		"PROCESS-PATH,/usr/bin/curl,DIRECT",
	}, "\r\n")
	rules, err := ParseRules(text, testGroups)
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 14 || clash(rules[0]) != "DOMAIN-SUFFIX,sber.ru,DIRECT" || clash(rules[6]) != "GEOIP,telegram,PROXY,no-resolve" {
		t.Fatalf("rules: %v", rules)
	}
	// Each target is the kind of it, the groups by their names as they are.
	for i, want := range map[int]TargetKind{1: ToMain, 2: ToAlias, 3: ToAuto, 4: ToReject, 5: ToDrop} {
		if rules[i].To.Kind != want {
			t.Errorf("%s: target %v, want %v", clash(rules[i]), rules[i].To.Kind, want)
		}
	}

	for line, code := range map[string]string{
		"DOMAIN,example.com":                             "rule_format",
		"DOMAIN,example.com,DIRECT,no-resolve,x":         "rule_format",
		"RULE-SET,ads,REJECT":                            "rule_type",
		"AND,((DOMAIN,a.com)),DIRECT":                    "rule_logic",
		"MATCH,DIRECT":                                   "rule_format",
		"DOMAIN,exa mple.com,DIRECT":                     "rule_value",
		"DOMAIN,a..com,DIRECT":                           "rule_value",
		"DOMAIN-REGEX,(unclosed,DIRECT":                  "rule_value",
		"IP-CIDR,10.0.0.0/33,DIRECT":                     "rule_value",
		"IP-CIDR6,10.0.0.0/8,DIRECT":                     "rule_value",
		"IP-ASN,AS13335,DIRECT":                          "rule_value",
		"DST-PORT,0,DIRECT":                              "rule_value",
		"DST-PORT,9000-80,DIRECT":                        "rule_value",
		"NETWORK,icmp,DIRECT":                            "rule_value",
		"GEOSITE,youtube ru,DIRECT":                      "rule_value",
		`PROCESS-NAME,"evil",DIRECT`:                     "rule_value",
		"DOMAIN,example.com,Other":                       "rule_target",
		"DOMAIN,example.com,мой vpn":                     "rule_target",
		"DOMAIN,example.com,DIRECT,no-resolve":           "rule_option",
		"IP-CIDR,10.0.0.0/8,DIRECT,src":                  "rule_option",
		"DOMAIN," + strings.Repeat("a", 600) + ",DIRECT": "rule_too_long",
	} {
		_, err := ParseRules("# first\n"+line, testGroups)
		var re *RuleError
		if !errors.As(err, &re) || re.Code != code || re.Line != 2 {
			t.Errorf("%q: %v, want %s on line 2", line, err, code)
		}
	}
	many := strings.Repeat("DOMAIN,a.com,DIRECT\n", MaxRules+1)
	if _, err := ParseRules(many, testGroups); err == nil || !strings.Contains(err.Error(), "rules_too_many") {
		t.Fatalf("too many: %v", err)
	}
}

// Served rules skip what no longer parses (a group renamed since) instead of failing
// every profile, and the text is parsed once.
func TestServedRules(t *testing.T) {
	text := "DOMAIN-SUFFIX,sber.ru,DIRECT\nDOMAIN,old.example.com,Старая группа\nGEOSITE,youtube,PROXY"
	rules := ServedRules(text, testGroups)
	if len(rules) != 2 || clash(rules[1]) != "GEOSITE,youtube,PROXY" {
		t.Fatalf("served: %v", rules)
	}
	if again := ServedRules(text, testGroups); &again[0] != &rules[0] {
		t.Fatal("the same text is parsed again instead of cached")
	}
	// The settings' rules and a simple template's are served by turns, each config made.
	other := ServedRules("DOMAIN-SUFFIX,vk.com,DIRECT", testGroups)
	if again := ServedRules(text, testGroups); &again[0] != &rules[0] {
		t.Fatal("a text is parsed again after another one was served")
	}
	if again := ServedRules("DOMAIN-SUFFIX,vk.com,DIRECT", testGroups); &again[0] != &other[0] {
		t.Fatal("the other text is parsed again")
	}
	if ServedRules(" \n", testGroups) != nil {
		t.Fatal("no text, no rules")
	}
}

func TestRuleTargets(t *testing.T) {
	if got := strings.Join(RuleTargets(testGroups), ","); got != "DIRECT,REJECT,REJECT-DROP,PROXY,Мой VPN,Быстрый" {
		t.Fatalf("targets: %s", got)
	}
}

// On save a rule to a node or an inbound the panel has not is refused by its line, a protocol
// the routing checks itself; ParseRules, of the served rules, takes them all. The targets the
// saved routing names are what a save does not check again.
func TestCheckRules(t *testing.T) {
	have := func(t Target) bool { return t == Target{Kind: ToNode, Node: 2} }
	text := "DOMAIN,a.com,node:2\nOR,((DOMAIN,b.com),(DOMAIN,c.com)),proto:vless\n# c\nDOMAIN,d.com,inbound:7"
	for in, want := range map[string]RuleError{text: {Line: 4, Code: "rule_inbound"}, "DOMAIN,a.com,DIRECT\nDOMAIN,a.com,node:3": {Line: 2, Code: "rule_node"}} {
		_, err := CheckRules(in, testGroups, have)
		var re *RuleError
		if !errors.As(err, &re) || *re != want {
			t.Errorf("%q: %v, want %+v", in, err, want)
		}
	}
	if _, err := ParseRules(text, testGroups); err != nil {
		t.Fatal(err)
	}
	if _, err := CheckRules(text, testGroups, nil); err != nil {
		t.Fatalf("no have, no check: %v", err)
	}
	named := ServersNamed(Routes{Services: map[string]string{"youtube": "node:5", "ai": TargetVPN},
		Lists: []RouteList{{Name: "wl", Target: "inbound:4"}, {Name: "bl", Target: TargetBlock}}}, text+"\nDOMAIN,e.com,node:bad")
	want := map[Target]bool{{Kind: ToNode, Node: 5}: true, {Kind: ToInbound, Inbound: 4}: true, {Kind: ToNode, Node: 2}: true,
		{Kind: ToProto, Proto: "vless"}: true, {Kind: ToInbound, Inbound: 7}: true}
	if !maps.Equal(named, want) {
		t.Fatalf("named: %v", named)
	}
}
