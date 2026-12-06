package singbox

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"mikan/internal/sub/model"
	"mikan/internal/sub/routing"
	"mikan/internal/sub/subtest"
	"mikan/internal/sub/subtest/corecheck"
)

// The admin's logic rules are sing-box's logical rules: AND and OR of their conditions, NOT an
// inverted AND of its one, one in another as written. A rule of a condition sing-box has none
// of goes whole, and the preview is told of that condition.
func TestLogicRules(t *testing.T) {
	rules := subtest.ParseRules(
		"OR,((DOMAIN-SUFFIX,a.com),(AND,((NETWORK,UDP),(DST-PORT,443)))),DIRECT",
		"NOT,((DOMAIN-KEYWORD,ru)),REJECT",
		"AND,((DOMAIN,b.com),(NOT,((NETWORK,TCP)))),DIRECT",
		"OR,((DOMAIN,c.com),(NOT,((IP-ASN,13335)))),DIRECT",
	)
	s := ruleSets{used: map[string]map[string]any{}, preview: true}
	for i, want := range []string{
		`{"mode":"or","rules":[{"domain_suffix":["a.com"]},{"mode":"and","rules":[{"network":["udp"]},{"port":[443]}],"type":"logical"}],"type":"logical"}`,
		`{"invert":true,"mode":"and","rules":[{"domain_keyword":["ru"]}],"type":"logical"}`,
		`{"mode":"and","rules":[{"domain":["b.com"]},{"invert":true,"mode":"and","rules":[{"network":["tcp"]}],"type":"logical"}],"type":"logical"}`,
	} {
		got, ok := s.rule(rules[i])
		raw, _ := json.Marshal(got)
		if !ok || string(raw) != want {
			t.Errorf("rule %d:\n got %s %v\nwant %s", i, raw, ok, want)
		}
	}
	if _, ok := s.rule(rules[3]); ok || !slices.Equal(s.dropped, []model.Note{{Core: "singbox", Subject: "IP-ASN,13335", Code: "rule_unsupported"}}) {
		t.Fatalf("a condition sing-box has none of: %v %+v", ok, s.dropped)
	}
}

// A config of the logic rules and of the rules to servers loads in sing-box: the logical
// rules to the groups of a node, an inbound and a protocol, of the own rules and of the
// services. The preview is told of the targets of no server sing-box carries: a node Multi
// has not, and the inbounds and protocols of XHTTP and of the nodes' pinned certificates,
// whose groups keep only the main group.
func TestLogicRulesConfig(t *testing.T) {
	u := subtest.Multi()
	u.Rules = subtest.LogicRules
	u.Routes = routing.Routes{Services: map[string]string{"youtube": "inbound:101", "twitch": "proto:tuic"}}
	prof := profileOf(u)
	raw, err := Render(context.Background(), prof, model.GroupNames{}, routing.RUDirect, model.Template{})
	if err != nil {
		t.Fatal(err)
	}
	t.Run("sing-box", func(t *testing.T) { corecheck.SingBox(t, raw) })
	var c sbConfig
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	to := map[string]int{}
	for _, r := range c.Route.Rules {
		if r["type"] == "logical" {
			if o, ok := r["outbound"].(string); ok {
				to[o]++
			}
		}
	}
	if to["📌 🇺🇸 США"] != 1 || to["VPN"] != 1 || outbound(c, "📌 🇺🇸 США") == nil || outbound(c, "📺 YouTube") == nil {
		t.Fatalf("logical rules to %v", to)
	}
	var empty []string
	for _, n := range Notes(prof, model.GroupNames{}, routing.RUDirect, model.Template{}) {
		if n.Code == routing.NoteTargetEmpty {
			empty = append(empty, n.Subject)
		}
	}
	if !slices.Equal(empty, []string{"node:9", "inbound:101", "proto:tuic", "proto:hysteria2", "inbound:100"}) {
		t.Fatalf("targets of no server: %q", empty)
	}
}
