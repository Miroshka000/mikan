package xray

import (
	"fmt"
	"slices"
	"testing"

	"mikan/internal/sub/model"
	"mikan/internal/sub/routing"
	"mikan/internal/sub/subtest"
)

// xray has no logic rules: an AND is one rule of the fields of its conditions, of an AND in it
// too; an OR, a NOT, a process and two conditions on one field have no form there and go, the
// preview told of each. A rule to a node goes to its group's first server xray carries, one to
// a protocol xray carries none of to the main group, which the preview is told of; the
// configs load in xray.
func TestLogicRules(t *testing.T) {
	u := subtest.Multi()
	u.Rules = subtest.ParseRules(
		"AND,((DOMAIN-SUFFIX,a.com),(AND,((NETWORK,TCP),(DST-PORT,443)))),DIRECT",
		"OR,((DOMAIN,b.com),(DOMAIN,c.com)),REJECT",
		"NOT,((NETWORK,UDP)),REJECT",
		"AND,((PROCESS-NAME,Telegram.exe),(NETWORK,TCP)),DIRECT",
		"AND,((DOMAIN,d.com),(DOMAIN-SUFFIX,e.com)),DIRECT",
		"AND,((DOMAIN-SUFFIX,f.com),(NETWORK,UDP)),node:2",
		"DOMAIN-SUFFIX,g.com,proto:tuic",
	)
	prof := profileOf(u)
	configs := render(t, prof, routing.All, model.Template{})
	outs, _ := outboundsOf(prof.Proxies, prof.App)
	us := ""
	for _, o := range outs {
		if i := slices.IndexFunc(prof.Proxies, func(x model.Proxy) bool { return x.Name == o.name }); us == "" && prof.Proxies[i].Node == 2 {
			us = o.tag
		}
	}
	byDomain := map[string]map[string]any{}
	for _, r := range configs[len(configs)-1].Routing.Rules {
		if d, ok := r["domain"].([]any); ok && len(d) == 1 {
			byDomain[fmt.Sprint(d[0])] = r
		}
	}
	if r := byDomain["domain:a.com"]; r["network"] != "tcp" || r["port"] != "443" || r["outboundTag"] != directTag {
		t.Errorf("a flat AND: %v", r)
	}
	if r := byDomain["domain:f.com"]; r["network"] != "udp" || r["outboundTag"] != us || us == "" {
		t.Errorf("a rule to node 2 (%s): %v", us, r)
	}
	for _, gone := range []string{"full:b.com", "full:d.com"} {
		if r, ok := byDomain[gone]; ok {
			t.Errorf("%s has a rule: %v", gone, r)
		}
	}
	if _, ok := byDomain["domain:g.com"]; !ok {
		t.Error("the rule to a protocol of no server goes to the main group, not away")
	}
	_, rest := split(Dropped(prof, model.GroupNames{}, routing.All, model.Template{}))
	want := []model.Note{
		{Core: "xray", Subject: "OR,((DOMAIN,b.com),(DOMAIN,c.com))", Code: "rule_unsupported"},
		{Core: "xray", Subject: "NOT,((NETWORK,UDP))", Code: "rule_unsupported"},
		{Core: "xray", Subject: "PROCESS-NAME,Telegram.exe", Code: "rule_unsupported"},
		{Core: "xray", Subject: "AND,((DOMAIN,d.com),(DOMAIN-SUFFIX,e.com))", Code: "rule_unsupported"},
	}
	if !slices.Equal(rest, want) {
		t.Fatalf("dropped: %+v", rest)
	}
	notes := Notes(prof, model.GroupNames{}, routing.All, model.Template{})
	if !slices.Contains(notes, model.Note{Core: "xray", Subject: "proto:tuic", Code: routing.NoteTargetEmpty}) || slices.ContainsFunc(notes, func(n model.Note) bool { return n.Subject == "node:2" }) {
		t.Fatalf("notes: %+v", notes)
	}
}
