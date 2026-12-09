package xray

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"

	"mikan/internal/sub/model"
	"mikan/internal/sub/routing"
	"mikan/internal/sub/subtest"
)

// sectionedRemarks are the names the configs of Sectioned's servers xray carries go by: those
// of a section with its prefix, after the servers of none.
var sectionedRemarks = []string{"🇳🇱 VLESS XHTTP", "🇳🇱 Trojan", "🇳🇱 VLESS gRPC", "🇺🇸 Hysteria2", "🇺🇸 VLESS Vision",
	"⚡ 🇳🇱 VLESS Vision", "⚡ Особый", "Резерв · 🇳🇱 Hysteria2"}

// The Xray JSON has no groups of the sections (#347): the config of a section's server goes
// by the server's name with the section's prefix, and the balancers are as they were without
// the sections.
func TestSectionsInTheList(t *testing.T) {
	p := profileOf(subtest.Sectioned())
	cs := render(t, p, routing.All, model.Template{})
	var remarks []string
	for _, c := range cs[3:] {
		remarks = append(remarks, c.Remarks)
	}
	if !slices.Equal(remarks, sectionedRemarks) {
		t.Fatalf("servers: %q", remarks)
	}
	p.Sections = nil
	raw, err := Render(p, model.GroupNames{}, routing.All, model.Template{})
	if err != nil {
		t.Fatal(err)
	}
	var plain []xrayConfig
	if err := json.Unmarshal(raw, &plain); err != nil {
		t.Fatal(err)
	}
	if len(plain) != len(cs) || !reflect.DeepEqual(plain[:3], cs[:3]) || plain[0].Remarks != "Авто" {
		t.Fatalf("the balancers changed with the sections:\n%+v\n%+v", plain[:3], cs[:3])
	}
	for i := 3; i < len(cs); i++ {
		plain[i].Remarks = cs[i].Remarks
		if !reflect.DeepEqual(plain[i], cs[i]) {
			t.Fatalf("the config of %s changed with the sections", cs[i].Remarks)
		}
	}
}

// A balancer of an own xray template asks for the servers of sections by their names or ids,
// and a filter of it reads a server's own name, without the prefix: the configs of the list go
// by the names with it.
func TestOwnTemplateAsksForSections(t *testing.T) {
	p := profileOf(subtest.Sectioned())
	src := `{
  "outbounds": [{"tag": "direct", "protocol": "freedom"}],
  "routing": {
    "rules": [
      {"domain": ["geosite:youtube"], "balancerTag": "Резерв"},
      {"domain": ["geosite:openai"], "balancerTag": "NL"},
      {"network": "tcp,udp", "outboundTag": "proxy"}
    ],
    "balancers": [
      {"tag": "Быстрые", "mikan": {"choice": true, "sections": ["Быстрые"]}, "strategy": {"type": "random"}},
      {"tag": "Резерв", "mikan": {"sections": [3]}, "strategy": {"type": "random"}},
      {"tag": "NL", "mikan": {"sections": "5", "filter": "^🇳🇱"}, "strategy": {"type": "random"}}
    ]
  }
}`
	cs := render(t, p, routing.All, own(src))
	var remarks []string
	for _, c := range cs[1:] {
		remarks = append(remarks, c.Remarks)
	}
	if cs[0].Remarks != "Быстрые" || !slices.Equal(remarks, sectionedRemarks) {
		t.Fatalf("the list: %q, %q", cs[0].Remarks, remarks)
	}
	outs, _ := outboundsOf(p)
	tag := func(name string) string {
		i := slices.IndexFunc(outs, func(o tagged) bool { return o.name == name })
		if i < 0 {
			t.Fatalf("no outbound of %s", name)
		}
		return outs[i].tag
	}
	selector := func(c xrayConfig, balancer string) []string {
		for _, b := range c.Routing.Balancers {
			if b.Tag == balancer {
				return b.Selector
			}
		}
		return nil
	}
	for balancer, want := range map[string][]string{
		"Быстрые": {tag("🇳🇱 VLESS Vision"), tag("Особый")},
		"Резерв":  {tag("🇳🇱 Hysteria2")},
		"NL":      {tag("🇳🇱 VLESS Vision")},
	} {
		c := cs[1]
		if balancer == "Быстрые" {
			c = cs[0]
		}
		if got := selector(c, balancer); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", balancer, got, want)
		}
	}
}
