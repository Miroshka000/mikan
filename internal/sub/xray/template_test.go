package xray

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"mikan/internal/sub/model"
	"mikan/internal/sub/profile"
	"mikan/internal/sub/ready"
	"mikan/internal/sub/routing"
	"mikan/internal/sub/subtest"
)

// own is the own xray template src as the template it is.
func own(src string) model.Template { return model.Template{Core: model.CoreXray, Body: src} }

// The list made of the admin's own xray template on the two-node users, each config
// checked by xray. The base user is enough: the template takes none of the panel's rules,
// routing or language, and all the inbounds go in, as in the links, since the variants'
// apps are mihomo's.
func TestGoldenOwnXrayTemplate(t *testing.T) {
	for _, v := range subtest.CoreVariants {
		if strings.HasPrefix(v.Name, "single") {
			continue // the template names the second node's group
		}
		t.Run(v.Name, func(t *testing.T) {
			t.Parallel()
			goldenXray(t, v.Base(), v.Groups, routing.All, own(subtest.OwnXrayTemplate), v.Name+".own.xray.json")
		})
	}
}

// The list of an own template: the balancer of the choice first, standing for proxy, then
// a config per server with the server as proxy. A config carries the servers of the
// balancers its rules name, a balancer of no servers selects the blackhole, and the
// panel's hosts go direct ahead of the admin's rules.
func TestOwnXrayTemplate(t *testing.T) {
	p := profileOf(subtest.Multi())
	cs := render(t, p, routing.Blocked, own(subtest.OwnXrayTemplate))
	outs, _ := outboundsOf(p)
	if len(cs) != 1+len(outs) || cs[0].Remarks != "⚡ Авто" || cs[1].Remarks != outs[0].name {
		t.Fatalf("the list: %d configs, %q %q", len(cs), cs[0].Remarks, cs[1].Remarks)
	}
	tags := func(c xrayConfig) []string {
		var out []string
		for _, o := range c.Outbounds {
			out = append(out, o["tag"].(string))
		}
		return out
	}
	balancer := func(c xrayConfig, tag string) *Balancer {
		for i := range c.Routing.Balancers {
			if c.Routing.Balancers[i].Tag == tag {
				return &c.Routing.Balancers[i]
			}
		}
		return nil
	}
	server := cs[1]
	if got := tags(server); got[0] != proxyTag || !slices.Contains(got, "block") || !slices.Contains(got, "dns-out") {
		t.Fatalf("a server's config: %v", got)
	}
	if b := balancer(server, "⚡ Авто"); b != nil {
		t.Fatalf("a balancer no rule names is carried: %+v", b)
	}
	vless := balancer(server, "🔒 VLESS")
	if vless == nil || len(vless.Selector) == 0 {
		t.Fatalf("the VLESS balancer: %+v", server.Routing.Balancers)
	}
	for _, tag := range vless.Selector {
		i := slices.IndexFunc(outs, func(o tagged) bool { return o.tag == tag })
		if i < 0 || !strings.HasPrefix(outs[i].name, "🇳🇱") || !slices.Contains(tags(server), tag) {
			t.Fatalf("the VLESS balancer selects %s, of %v", tag, tags(server))
		}
	}
	if b := balancer(server, "🇯🇵 Япония"); b == nil || !slices.Equal(b.Selector, []string{"block"}) {
		t.Fatalf("a balancer of no servers is open: %+v", b)
	}
	if r := server.Routing.Rules[0]; r["outboundTag"] != "direct" {
		t.Fatalf("the panel's hosts: %v", server.Routing.Rules)
	}
	auto := cs[0]
	last := auto.Routing.Rules[len(auto.Routing.Rules)-1]
	raw, _ := json.Marshal(auto.Routing.Rules)
	if slices.Contains(tags(auto), proxyTag) || last["balancerTag"] != "⚡ Авто" || strings.Contains(string(raw), `"outboundTag":"proxy"`) ||
		strings.Count(string(raw), `"network":"tcp,udp"`) != 1 {
		t.Fatalf("the choice's config: %v %s", tags(auto), raw)
	}
	if b := balancer(auto, "⚡ Авто"); b == nil || len(b.Selector) != len(outs) {
		t.Fatalf("the choice takes every server: %+v", b)
	}
	if Notes(p, model.GroupNames{}, routing.All, own(subtest.OwnXrayTemplate)) != nil {
		t.Fatal("notes of balancers the admin wrote for xray")
	}
}

// A rule whose mikan names the configs it goes in (#474) is in those alone: the choices',
// one choice's or the servers'. A server picked by hand then takes what such a rule would
// have sent to a balancer, and no config names a balancer or an outbound it does not have.
func TestOwnXrayTemplateRuleScope(t *testing.T) {
	const src = `{
  "outbounds": [{"tag": "direct", "protocol": "freedom"}],
  "routing": {
    "rules": [
      {"domain": ["domain:ru"], "balancerTag": "NL AUTO", "mikan": {"in": "choices"}},
      {"domain": ["domain:openai.com"], "balancerTag": "US AUTO", "mikan": {"in": ["NL AUTO"]}},
      {"domain": ["domain:example.org"], "outboundTag": "direct", "mikan": {"in": "servers"}},
      {"network": "tcp,udp", "outboundTag": "proxy"}
    ],
    "balancers": [
      {"tag": "NL AUTO", "mikan": {"choice": true, "nodes": ["🇳🇱 Нидерланды"]}, "strategy": {"type": "leastPing"}},
      {"tag": "US AUTO", "mikan": {"choice": true, "nodes": ["🇺🇸 США"]}, "strategy": {"type": "leastPing"}}
    ]
  },
  "observatory": {"subjectSelector": ["proxy"], "probeUrl": "https://www.gstatic.com/generate_204"}
}`
	p := profileOf(subtest.Multi())
	raw, err := Template(p, src)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"mikan"`) {
		t.Fatalf("the panel's word left for xray:\n%s", raw)
	}
	cs := render(t, p, routing.All, own(src))
	outs, _ := outboundsOf(p)
	if len(cs) != 2+len(outs) || cs[0].Remarks != "NL AUTO" || cs[1].Remarks != "US AUTO" {
		t.Fatalf("the list: %d configs, %q %q", len(cs), cs[0].Remarks, cs[1].Remarks)
	}
	// to is where the template's rules of a domain send it, by the domain.
	to := func(c xrayConfig) map[string]string {
		out := map[string]string{}
		for _, r := range c.Routing.Rules {
			if d, ok := r["domain"].([]any); ok && len(d) == 1 && strings.Contains(src, `"`+d[0].(string)+`"`) {
				if b, ok := r["balancerTag"].(string); ok {
					out[d[0].(string)] = "balancer:" + b
				} else {
					out[d[0].(string)] = r["outboundTag"].(string)
				}
			}
		}
		return out
	}
	want := []map[string]string{
		{"domain:ru": "balancer:NL AUTO", "domain:openai.com": "balancer:US AUTO"},
		{"domain:ru": "balancer:NL AUTO"},
	}
	for i, c := range cs {
		w, last := map[string]string{"domain:example.org": "direct"}, proxyTag
		if i < len(want) {
			w, last = want[i], "balancer:"+c.Remarks
		}
		if got := to(c); !reflect.DeepEqual(got, w) || c.last() != last {
			t.Errorf("%s: %v, then %s; want %v, then %s", c.Remarks, got, c.last(), w, last)
		}
		// Every tag a rule or a balancer names is in the config.
		outbounds, balancers := map[string]bool{}, map[string]bool{}
		for _, o := range c.Outbounds {
			outbounds[o["tag"].(string)] = true
		}
		for _, b := range c.Routing.Balancers {
			balancers[b.Tag] = true
			for _, s := range b.Selector {
				if !outbounds[s] {
					t.Errorf("%s: balancer %s selects %s, not in the config", c.Remarks, b.Tag, s)
				}
			}
		}
		for _, r := range c.Routing.Rules {
			if b, ok := r["balancerTag"].(string); ok && !balancers[b] {
				t.Errorf("%s: a rule to balancer %s, not in the config", c.Remarks, b)
			}
			if o, ok := r["outboundTag"].(string); ok && !outbounds[o] {
				t.Errorf("%s: a rule to %s, not in the config", c.Remarks, o)
			}
		}
		if i >= len(want) && len(c.Routing.Balancers) != 0 {
			t.Errorf("%s: a server's config carries balancers no rule of it names: %+v", c.Remarks, c.Routing.Balancers)
		}
	}
}

// The check refuses what would break the configs, by a code and what it is about.
func TestCheckOwnXrayTemplate(t *testing.T) {
	p := profileOf(subtest.Multi())
	for _, c := range []struct {
		name, src, code, detail string
	}{
		{"not JSON", "{\n\n\"routing\": [}", "template_json", "3"},
		{"no tag", `{"outbounds": [{"protocol": "freedom"}]}`, "template_tag", "1"},
		{"the panel's tag", `{"outbounds": [{"tag": "proxy-eu", "protocol": "freedom"}]}`, "template_proxy_tag", "proxy-eu"},
		{"a tag twice", `{"outbounds": [{"tag": "a", "protocol": "freedom"}, {"tag": "a", "protocol": "blackhole"}]}`, "template_tag_dup", "a"},
		{"a balancer without a tag", `{"routing": {"balancers": [{"selector": ["proxy"]}]}}`, "template_balancer_tag", "1"},
		{"a typo in the ask", `{"routing": {"balancers": [{"tag": "b", "mikan": {"choise": true}}]}}`, "template_ask", "b"},
		{"a fallback to nowhere", `{"routing": {"balancers": [{"tag": "b", "selector": ["proxy"], "fallbackTag": "x"}]}}`, "template_detour", "b → x"},
		{"a rule to nothing", `{"routing": {"rules": [{"domain": ["x.com"]}]}}`, "template_rule_to", "1"},
		{"a rule to nowhere", `{"routing": {"rules": [{"domain": ["x.com"], "outboundTag": "x"}]}}`, "template_rule_target", "1 (x)"},
		{"a rule to no balancer", `{"routing": {"rules": [{"domain": ["x.com"], "balancerTag": "x"}]}}`, "template_rule_target", "1 (x)"},
		{"rules of another kind", `{"routing": {"rules": {}}}`, "template_shape", "routing.rules"},
		{"a rule's mikan of another kind", `{"routing": {"rules": [{"network": "tcp", "outboundTag": "proxy", "mikan": "choices"}]}}`, "template_rule_in", "1"},
		{"a rule's mikan without in", `{"routing": {"rules": [{"network": "tcp", "outboundTag": "proxy", "mikan": {}}]}}`, "template_rule_in", "1"},
		{"a rule in no config", `{"routing": {"rules": [{"network": "tcp", "outboundTag": "proxy", "mikan": {"in": []}}]}}`, "template_rule_in", "1"},
		{"a typo next to in", `{"routing": {"rules": [{"network": "tcp", "outboundTag": "proxy", "mikan": {"in": "servers", "only": true}}]}}`, "template_rule_in", "1"},
		{"a rule in a config there is not", `{"routing": {"rules": [{"network": "tcp", "outboundTag": "proxy", "mikan": {"in": "choice"}}]}}`, "template_rule_in", "1 (choice)"},
		{"a rule in a balancer with no config", `{"routing": {"rules": [{"network": "tcp", "outboundTag": "proxy", "mikan": {"in": ["servers", "b"]}}],
			"balancers": [{"tag": "b", "mikan": {}}]}}`, "template_rule_in", "1 (b)"},
		{"a choice tagged servers", `{"routing": {"rules": [{"network": "tcp", "outboundTag": "proxy", "mikan": {"in": "servers"}}],
			"balancers": [{"tag": "servers", "mikan": {"choice": true}}]}}`, "template_rule_in_tag", "1 (servers)"},
		{"a choice tagged choices", `{"routing": {"rules": [{"network": "tcp", "outboundTag": "proxy", "mikan": {"in": ["servers", "choices"]}}],
			"balancers": [{"tag": "choices", "mikan": {"choice": true}}]}}`, "template_rule_in_tag", "1 (choices)"},
	} {
		err := CheckTemplate(p, c.src)
		var te *model.TemplateError
		if !errors.As(err, &te) || te.Code != c.code || te.Detail != c.detail {
			t.Errorf("%s: %v, want %s %s", c.name, err, c.code, c.detail)
		}
	}
	if err := CheckTemplate(p, subtest.OwnXrayTemplate); err != nil {
		t.Fatal(err)
	}
	// Such a tag is the template's own as long as no rule's in reads the word.
	tagged := `{"routing": {"rules": [{"network": "tcp", "balancerTag": "servers"}, {"network": "udp", "balancerTag": "servers", "mikan": {"in": "choices"}}],
		"balancers": [{"tag": "servers", "mikan": {"choice": true}}]}}`
	if err := CheckTemplate(p, tagged); err != nil {
		t.Fatalf("a choice tagged servers: %v", err)
	}
	p.Proxies = nil
	if err := CheckTemplate(p, subtest.OwnXrayTemplate); !errors.Is(err, model.ErrNoProxies) {
		t.Fatalf("no servers: %v", err)
	}
	// With no server to try it on, what is wrong in the template is refused all the same.
	err := CheckTemplate(p, `{"routing": {"rules": [{"network": "tcp", "outboundTag": "proxy", "mikan": {"in": "choice"}}]}}`)
	var te *model.TemplateError
	if !errors.As(err, &te) || te.Code != "template_rule_in" || te.Detail != "1 (choice)" {
		t.Fatalf("no servers, a rule in a config there is not: %v", err)
	}
}

// The example to start from renders, the automatic choice ahead of the servers, and xray
// takes every config of it.
func TestXrayExample(t *testing.T) {
	g := model.GroupNames{Auto: `Быстрый "мой"`}
	cs := render(t, profileOf(subtest.Multi()), routing.All, own(string(Example(g))))
	if cs[0].Remarks != g.Auto || cs[0].Observatory == nil {
		raw, _ := json.Marshal(cs[0])
		t.Fatalf("%s", raw)
	}

	// The example is written apart from the built-in configs, but the skeleton an app needs
	// is the same in both: the local proxies and the outbounds that go direct, block and
	// answer DNS.
	builtin, err := Render(profileOf(subtest.Multi()), g, routing.All, model.Template{})
	if err != nil {
		t.Fatal(err)
	}
	var want []map[string]any
	var got map[string]any
	if err := json.Unmarshal(builtin, &want); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(Example(g), &got); err != nil {
		t.Fatal(err)
	}
	shared := func(c map[string]any) map[string]any {
		outs := c["outbounds"].([]any)
		return map[string]any{"log": c["log"], "inbounds": c["inbounds"], "outbounds": outs[len(outs)-3:],
			"dns.tag": c["dns"].(map[string]any)["tag"]}
	}
	if w, s := shared(want[0]), shared(got); !reflect.DeepEqual(w, s) {
		t.Fatalf("the example's skeleton:\n%v\nthe built-in config's:\n%v", s, w)
	}
}

func TestTopLevelAskAndIOSLightPreset(t *testing.T) {
	p := profileOf(subtest.Multi())
	tpl, ok := ready.Get("ios-light")
	if !ok {
		t.Fatal("ios-light ready template missing")
	}
	if gs, gi := UsesGeodata(tpl.Body); gs || gi {
		t.Fatalf("ios-light must not reference geodata: geosite=%v geoip=%v", gs, gi)
	}
	if err := CheckTemplate(p, tpl.Body); err != nil {
		t.Fatalf("CheckTemplate(ios-light): %v", err)
	}
	body, carried, err := TemplateServed(p, tpl.Body)
	if err != nil {
		t.Fatalf("TemplateServed(ios-light): %v", err)
	}
	if len(carried) == 0 {
		t.Fatal("expected carried proxies")
	}
	for _, x := range carried {
		if x.Type != "vless" && x.Type != "trojan" {
			t.Errorf("ios-light carried unexpected protocol %q (%s)", x.Type, x.Name)
		}
	}
	if strings.Contains(string(body), `"mikan"`) {
		t.Fatalf("output still contains top-level mikan key:\n%s", body)
	}
	if gs, gi := ConfigUsesGeodata(body); gs || gi {
		t.Fatalf("rendered ios-light references geodata: geosite=%v geoip=%v", gs, gi)
	}
	if err := CheckTemplate(p, `{"mikan": {"typo": true}, "outbounds": []}`); err == nil {
		t.Error("expected error for invalid top-level mikan ask")
	}
	if err := CheckTemplate(p, `{"mikan": {"types": ["nonexistent"]}, "outbounds": []}`); !errors.Is(err, model.ErrNoProxies) {
		t.Errorf("empty filter: got %v, want ErrNoProxies", err)
	}
}

func TestTopLevelAskKeepsShownNames(t *testing.T) {
	p := profile.Profile{
		Sections: []model.Section{{ID: 1, Name: "S", Prefix: "X"}},
		Proxies: []model.Proxy{
			{Name: "A", Type: "vless", Server: "a.example", Port: 443, UUID: "11111111-1111-1111-1111-111111111111", Section: 1},
			{Name: "XA", Type: "shadowsocks", Server: "b.example", Port: 8388, Cipher: "aes-256-gcm", Password: "pw"},
		},
	}
	src := `{"mikan": {"types": ["vless", "trojan"]}, "outbounds": [{"tag": "direct", "protocol": "freedom"}], "routing": {"rules": [{"network": "tcp,udp", "outboundTag": "proxy"}]}}`
	body, carried, err := TemplateServed(p, src)
	if err != nil {
		t.Fatalf("TemplateServed: %v", err)
	}
	var cfgs []map[string]any
	if err := json.Unmarshal(body, &cfgs); err != nil {
		t.Fatal(err)
	}
	if len(cfgs) != 1 || len(carried) != 1 {
		t.Fatalf("got %d configs, %d carried", len(cfgs), len(carried))
	}
	if remark, _ := cfgs[0]["remarks"].(string); carried[0].Name != remark {
		t.Fatalf("carried name %q != rendered remarks %q", carried[0].Name, remark)
	}
}

func TestUsesGeodataVariants(t *testing.T) {
	for _, tc := range []struct {
		name     string
		src      string
		wantSite bool
		wantIP   bool
	}{
		{"string ip", `{"routing":{"rules":[{"ip":"geoip:ru","outboundTag":"direct"}]}}`, false, true},
		{"comma string ip", `{"routing":{"rules":[{"ip":"10.0.0.0/8, geoip:ru","outboundTag":"direct"}]}}`, false, true},
		{"sourceIP", `{"routing":{"rules":[{"sourceIP":["geoip:private"],"outboundTag":"direct"}]}}`, false, true},
		{"source string", `{"routing":{"rules":[{"source":"geoip:ru","outboundTag":"direct"}]}}`, false, true},
		{"dns hosts geosite", `{"dns":{"hosts":{"geosite:ru":"127.0.0.1"}}}`, true, false},
		{"dns expectedIPs wins", `{"dns":{"servers":[{"expectedIPs":["1.1.1.1"],"expectIPs":["geoip:ru"]}]}}`, false, false},
		{"dns expectIPs fallback", `{"dns":{"servers":[{"expectIPs":["geoip:ru"]}]}}`, false, true},
		{"dns unexpectedIPs", `{"dns":{"servers":[{"unexpectedIPs":["geoip:ru"]}]}}`, false, true},
		{"clean", `{"routing":{"rules":[{"domain":["domain:ru"],"ip":["10.0.0.0/8"],"outboundTag":"direct"}]}}`, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gs, gi := UsesGeodata(tc.src)
			if gs != tc.wantSite || gi != tc.wantIP {
				t.Fatalf("UsesGeodata = (%v, %v), want (%v, %v)", gs, gi, tc.wantSite, tc.wantIP)
			}
		})
	}
}
