package singbox

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"mikan/internal/sub/model"
	"mikan/internal/sub/routing"
	"mikan/internal/sub/subtest"
	"mikan/internal/sub/subtest/corecheck"
)

// own is the own sing-box template src as the template it is.
func own(src string) model.Template { return model.Template{Core: model.CoreSingBox, Body: src} }

// The config made of the admin's own sing-box template on the two-node users.
func TestGoldenOwnTemplate(t *testing.T) {
	for _, v := range subtest.CoreVariants {
		if strings.HasPrefix(v.Name, "single") {
			continue // the template names the second node's group
		}
		t.Run(v.Name, func(t *testing.T) {
			raw, err := Render(context.Background(), goldenProfile(v), v.Groups, routing.All, own(subtest.OwnSingBoxTemplate))
			if err != nil {
				t.Fatal(err)
			}
			subtest.Golden(t, v.Name+".own.singbox.json", raw)
			t.Run("sing-box", func(t *testing.T) { corecheck.SingBox(t, raw) })
		})
	}
}

// An own template is the config as the admin wrote it, with the servers in it: the groups
// that ask get them after their own members, one left with none gets the outbound that
// refuses, the panel's hosts go direct after the sniff and the DNS hijack, and the panel's
// routing is not in it.
func TestOwnTemplate(t *testing.T) {
	prof := profileOf(subtest.Multi())
	c := renderSingBox(t, prof, routing.Blocked, own(subtest.OwnSingBoxTemplate))
	members := func(tag string) []string {
		t.Helper()
		o := outbound(c, tag)
		if o == nil {
			t.Fatalf("no %s: %v", tag, c.Outbounds)
		}
		var out []string
		for _, m := range o["outbounds"].([]any) {
			out = append(out, m.(string))
		}
		return out
	}
	servers := []string{}
	for _, x := range prof.Proxies {
		if outbound(c, x.Name) != nil {
			servers = append(servers, x.Name)
		}
	}
	if len(servers) == 0 || !slices.Equal(members("⚡ Авто"), servers) || outbound(c, "⚡ Авто")["mikan"] != nil {
		t.Fatalf("every server: %v of %v", members("⚡ Авто"), servers)
	}
	for _, m := range members("🇺🇸 США") {
		if !strings.HasPrefix(m, "🇺🇸") {
			t.Fatalf("the filter: %v", members("🇺🇸 США"))
		}
	}
	if got := members("🇯🇵 Япония"); !slices.Equal(got, []string{rejectTag}) || outbound(c, rejectTag)["type"] != "socks" {
		t.Fatalf("a group of no servers is open: %v %v", got, outbound(c, rejectTag))
	}
	if got := members("🌍 Сеть"); !slices.Equal(got, []string{"⚡ Авто", "🇺🇸 США", "🔒 VLESS", "🇯🇵 Япония", "direct"}) {
		t.Fatalf("a group of its own members: %v", got)
	}
	if len(c.Route.Rules) < 3 || c.Route.Rules[1]["action"] != "hijack-dns" || c.Route.Rules[2]["outbound"] != "direct" ||
		!slices.Contains(anyList(c.Route.Rules[2]["ip_cidr"]), any("203.0.113.7/32")) {
		t.Fatalf("the panel's hosts: %v", c.Route.Rules)
	}
	raw, _ := json.Marshal(c.Route.Rules)
	if strings.Contains(string(raw), "list-mikan-blocked") || c.Route.Final != "🌍 Сеть" || c.DNS.Final != "remote" {
		t.Fatalf("the panel's routing in an own template: %s", raw)
	}
	if Notes(prof, model.GroupNames{}, routing.All, own(subtest.OwnSingBoxTemplate)) != nil {
		t.Fatal("notes of groups the admin wrote for sing-box")
	}
}

// What a template has its own stays its own: an outbound of a server's name, a direct
// outbound of another tag, the REJECT it defines.
func TestOwnTemplateKeepsItsOwn(t *testing.T) {
	prof := profileOf(subtest.Multi())
	name := prof.Proxies[0].Name
	src := `{"outbounds": [
	  {"type": "selector", "tag": "VPN", "mikan": {"types": ["hysteria9"]}},
	  {"type": "direct", "tag": "out"},
	  {"type": "http", "tag": ` + quote(name) + `, "server": "10.0.0.1", "server_port": 8080},
	  {"type": "direct", "tag": "REJECT"}
	]}`
	c := renderSingBox(t, prof, routing.All, own(src))
	if o := outbound(c, name); o["type"] != "http" {
		t.Fatalf("the template's own outbound of a server's name: %v", o)
	}
	if outbound(c, "direct") != nil || c.Route.Rules[0]["outbound"] != "out" {
		t.Fatalf("a direct outbound of its own: %v %v", c.Outbounds, c.Route.Rules)
	}
	if o := outbound(c, rejectTag); o["type"] != "direct" {
		t.Fatalf("the template's own REJECT: %v", o)
	}
}

func quote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// The check refuses what would break the config, by a code and what it is about; a user
// with nothing sing-box carries has no config at all.
func TestCheckOwnTemplate(t *testing.T) {
	prof := profileOf(subtest.Multi())
	for _, c := range []struct {
		name, src, code, detail string
	}{
		{"not JSON", "{\n\"outbounds\": [}", "template_json", "2"},
		{"a list", "[]", "template_object", ""},
		{"outbounds of another kind", `{"outbounds": {}}`, "template_shape", "outbounds"},
		{"no tag", `{"outbounds": [{"type": "direct"}]}`, "template_tag", "1"},
		{"a tag twice", `{"outbounds": [{"type": "direct", "tag": "a"}, {"type": "block", "tag": "a"}]}`, "template_tag_dup", "a"},
		{"an ask on no group", `{"outbounds": [{"type": "direct", "tag": "a", "mikan": {}}]}`, "template_ask", "a"},
		{"a typo in the ask", `{"outbounds": [{"type": "selector", "tag": "a", "mikan": {"node": ["1"]}}]}`, "template_ask", "a"},
		{"a filter that is no pattern", `{"outbounds": [{"type": "urltest", "tag": "a", "mikan": {"filter": "("}}]}`, "template_ask", "a"},
		{"a member nobody defines", `{"outbounds": [{"type": "selector", "tag": "a", "outbounds": ["b"]}]}`, "template_group_member", "a → b"},
		{"a group of nothing", `{"outbounds": [{"type": "selector", "tag": "a"}]}`, "template_group_empty", "a"},
		{"a rule to nowhere", `{"route": {"rules": [{"domain": ["x.com"], "outbound": "b"}]}}`, "template_rule_target", "1 (b)"},
		{"a rule set nobody defines", `{"route": {"rules": [{"rule_set": ["b"], "outbound": "direct"}]}}`, "template_rule_set", "1 (b)"},
		{"in a logical rule too", `{"route": {"rules": [{"type": "logical", "mode": "and", "rules": [{"rule_set": "c"}], "outbound": "direct"}]}}`, "template_rule_set", "1 (c)"},
		{"a final to nowhere", `{"route": {"final": "b"}}`, "template_final", "b"},
		{"a detour to nowhere", `{"dns": {"servers": [{"type": "https", "tag": "r", "server": "1.1.1.1", "detour": "b"}]}}`, "template_detour", "r → b"},
		{"rules of another kind", `{"route": {"rules": {}}}`, "template_shape", "route.rules"},
	} {
		err := CheckTemplate(prof, c.src)
		var te *model.TemplateError
		if !errors.As(err, &te) || te.Code != c.code || te.Detail != c.detail {
			t.Errorf("%s: %v, want %s %s", c.name, err, c.code, c.detail)
		}
	}
	if err := CheckTemplate(prof, subtest.OwnSingBoxTemplate); err != nil {
		t.Fatal(err)
	}
	// A panel without inbounds has nothing to check the outbounds and rules with, as with
	// mihomo and xray: the template is read, and saved without the rest of the check.
	prof.Proxies = nil
	if err := CheckTemplate(prof, subtest.OwnSingBoxTemplate); !errors.Is(err, model.ErrNoProxies) {
		t.Fatalf("no servers: %v", err)
	}
	var te *model.TemplateError
	if err := CheckTemplate(prof, "{\n\"outbounds\": [}"); !errors.As(err, &te) || te.Code != "template_json" {
		t.Fatalf("no servers, broken JSON: %v, want template_json", err)
	}
}

// The check also looks at a group's default, an outbound's detour, a rule set's tag and
// download detour, and the shapes of the route, its rule sets and the DNS; of several faults
// it tells the first in the config's order: the outbounds (a group's members, its default,
// the detour), the route (its rule sets, its rules, its final), the DNS.
func TestCheckOwnTemplateInOrder(t *testing.T) {
	prof := profileOf(subtest.Multi())
	for _, c := range []struct {
		name, src, code, detail string
	}{
		{"a default nobody defines", `{"outbounds": [{"type": "selector", "tag": "a", "mikan": {}, "default": "b"}]}`, "template_group_member", "a → b"},
		{"a member that is no name", `{"outbounds": [{"type": "selector", "tag": "a", "outbounds": [1]}]}`, "template_group_member", "a → 1"},
		{"members of another kind", `{"outbounds": [{"type": "urltest", "tag": "a", "outbounds": "b"}]}`, "template_group_empty", "a"},
		{"a detour to nowhere", `{"outbounds": [{"type": "socks", "tag": "a", "server": "10.0.0.1", "server_port": 1080, "detour": "b"}]}`, "template_detour", "a → b"},
		{"a route of another kind", `{"route": []}`, "template_shape", "route"},
		{"rule sets of another kind", `{"route": {"rule_set": {}}}`, "template_shape", "route.rule_set"},
		{"a rule set without a tag", `{"route": {"rule_set": [{"type": "inline", "tag": "s", "rules": []}, {"type": "remote", "url": "https://example.com/r.srs"}]}}`, "template_rule_set_tag", "2"},
		{"a rule set downloaded through nowhere", `{"route": {"rule_set": [{"type": "remote", "tag": "s", "url": "https://example.com/s.srs", "download_detour": "b"}]}}`, "template_detour", "s → b"},
		{"DNS of another kind", `{"dns": []}`, "template_shape", "dns"},
		{"DNS servers of another kind", `{"dns": {"servers": {}}}`, "template_shape", "dns.servers"},
		{"a group's members before its default", `{"outbounds": [{"type": "selector", "tag": "a", "outbounds": ["b"], "default": "c"}]}`, "template_group_member", "a → b"},
		{"a group's default before its detour", `{"outbounds": [{"type": "selector", "tag": "a", "mikan": {}, "default": "c", "detour": "d"}]}`, "template_group_member", "a → c"},
		{"the outbounds in their order", `{"outbounds": [{"type": "socks", "tag": "a", "server": "10.0.0.1", "server_port": 1080, "detour": "b"}, {"type": "selector", "tag": "c", "outbounds": ["d"]}]}`, "template_detour", "a → b"},
		{"the outbounds before the route", `{"outbounds": [{"type": "socks", "tag": "a", "server": "10.0.0.1", "server_port": 1080, "detour": "b"}], "route": []}`, "template_detour", "a → b"},
		{"the rule sets before the rules", `{"route": {"rule_set": [{"type": "remote", "url": "https://example.com/r.srs"}], "rules": {}}}`, "template_rule_set_tag", "1"},
		{"the rules before the final", `{"route": {"rules": [{"outbound": "b"}], "final": "c"}}`, "template_rule_target", "1 (b)"},
		{"the route before the DNS", `{"route": {"final": "c"}, "dns": []}`, "template_final", "c"},
	} {
		err := CheckTemplate(prof, c.src)
		var te *model.TemplateError
		if !errors.As(err, &te) || te.Code != c.code || te.Detail != c.detail {
			t.Errorf("%s: %v, want %s %s", c.name, err, c.code, c.detail)
		}
	}
	// Each of those places naming what is there passes.
	src := `{
	  "dns": {"servers": [{"type": "https", "tag": "remote", "server": "1.1.1.1", "detour": "a"}]},
	  "outbounds": [
	    {"type": "selector", "tag": "a", "outbounds": ["out"], "mikan": {}, "default": "out"},
	    {"type": "socks", "tag": "s", "server": "10.0.0.1", "server_port": 1080, "detour": "out"},
	    {"type": "direct", "tag": "out"}
	  ],
	  "route": {
	    "rule_set": [{"type": "remote", "tag": "r", "url": "https://example.com/r.srs", "download_detour": "a"}],
	    "rules": [{"rule_set": "r", "outbound": "s"}],
	    "final": "a"
	  }
	}`
	if err := CheckTemplate(prof, src); err != nil {
		t.Fatal(err)
	}
}

// The example to start from is a template that renders, with the panel's group names.
func TestExample(t *testing.T) {
	g := model.GroupNames{Main: `Прокси "мой"`, Auto: "Fast"}
	src := string(Example(g))
	c := renderSingBox(t, profileOf(subtest.TwoNodes()), routing.All, own(src))
	if c.Route.Final != g.Main || outbound(c, g.Auto) == nil || len(anyList(outbound(c, g.Main)["outbounds"])) < 2 {
		t.Fatalf("%s", src)
	}
	// "DNS through the tunnel": the remote server goes out through the main group.
	var ex struct {
		DNS struct {
			Servers []struct{ Tag, Detour string } `json:"servers"`
		} `json:"dns"`
	}
	if err := json.Unmarshal([]byte(src), &ex); err != nil {
		t.Fatal(err)
	}
	for _, s := range ex.DNS.Servers {
		if s.Tag == "remote" && s.Detour != g.Main {
			t.Fatalf("remote DNS detour %q, want %q", s.Detour, g.Main)
		}
	}
	raw, err := Render(context.Background(), profileOf(subtest.TwoNodes()), g, routing.All, own(src))
	if err != nil {
		t.Fatal(err)
	}
	t.Run("sing-box", func(t *testing.T) { corecheck.SingBox(t, raw) })

	// The example is written apart from the built-in config, but the skeleton an app needs
	// is the same in both.
	lists(t)
	builtin, err := Render(context.Background(), profileOf(subtest.TwoNodes()), g, routing.All, model.Template{})
	if err != nil {
		t.Fatal(err)
	}
	var want, got map[string]any
	if err := json.Unmarshal(builtin, &want); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(src), &got); err != nil {
		t.Fatal(err)
	}
	shared := func(c map[string]any) map[string]any {
		route := c["route"].(map[string]any)
		return map[string]any{"log": c["log"], "inbounds": c["inbounds"], "experimental": c["experimental"],
			"route.rules": route["rules"].([]any)[:2], "route.auto_detect_interface": route["auto_detect_interface"]}
	}
	if w, s := shared(want), shared(got); !reflect.DeepEqual(w, s) {
		t.Fatalf("the example's skeleton:\n%v\nthe built-in config's:\n%v", s, w)
	}
}
