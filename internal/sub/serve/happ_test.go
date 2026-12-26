package serve

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"mikan/internal/proto"
	"mikan/internal/sub/apps"
	"mikan/internal/sub/model"
	"mikan/internal/sub/profile"
	"mikan/internal/sub/routing"
	"mikan/internal/sub/subtest"
	"mikan/internal/sub/xray"
)

// happRouting reads the lists of a Happ routing link.
type happRouting struct {
	Name        string   `json:"Name"`
	GlobalProxy string   `json:"GlobalProxy"`
	DirectIP    []string `json:"DirectIp"`
	DirectSites []string `json:"DirectSites"`
	ProxySites  []string `json:"ProxySites"`
	BlockSites  []string `json:"BlockSites"`
}

func decodeHapp(t *testing.T, link string) happRouting {
	t.Helper()
	payload, ok := strings.CutPrefix(link, "happ://routing/onadd/")
	if !ok {
		t.Fatalf("not a routing link: %s", link)
	}
	raw, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		t.Fatal(err)
	}
	var p happRouting
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

// The rules come from the profile the settings make: the simple ones, or an own profile.
func TestHappAutoRouting(t *testing.T) {
	cfg := Config{Brand: "Mikan", Direct: []string{"203.0.113.7"}, Mode: routing.Blocked,
		Routes: routing.Routes{Services: map[string]string{"youtube": routing.TargetVPN, "ads": routing.TargetBlock, "ai": "node:2"}},
		Nodes:  []model.Node{{ID: 1, Name: "🇳🇱 Нидерланды"}, {ID: 2, Name: "🇺🇸 США"}}}
	p := decodeHapp(t, happAutoRouting(cfg, ""))
	if p.Name != "Mikan" || p.GlobalProxy != "false" || !slices.Contains(p.ProxySites, "geosite:youtube") || !slices.Contains(p.ProxySites, "geosite:category-ai-!cn") ||
		!slices.Contains(p.ProxySites, "geosite:ru-blocked") || !slices.Contains(p.BlockSites, "geosite:category-ads-all") || !slices.Contains(p.DirectIP, "203.0.113.7/32") {
		t.Fatalf("simple: %+v", p)
	}
	own := "proxy-groups:\n  - {name: Net, type: select, include-all-proxies: true}\nrules:\n  - DOMAIN-SUFFIX,mine.example,DIRECT\n  - MATCH,Net\n"
	p = decodeHapp(t, happAutoRouting(cfg, own))
	if p.GlobalProxy != "true" || !slices.Contains(p.DirectSites, "domain:mine.example") || slices.Contains(p.ProxySites, "geosite:youtube") {
		t.Fatalf("own profile: %+v", p)
	}
	if p := decodeHapp(t, happAutoRouting(Config{}, "")); p.Name != "VPN" {
		t.Fatalf("no brand: %+v", p)
	}
}

// A routing link is made once for the same settings: the same name, mode, own Clash profile,
// rules, routes and hosts give the link made before, and a change of any of them a new one.
func TestAutoRoutingIsMadeOnce(t *testing.T) {
	made := 0
	of := func(name string, p profile.Profile, m routing.Mode, clash string) string {
		made++
		return xray.HappRoutingOf(name, p, m, clash)
	}
	cfg := Config{Brand: "Mikan", Mode: routing.All, Direct: []string{"203.0.113.7"}}
	first := autoRoutingLink("test", cfg, ownClash, of)
	if again := autoRoutingLink("test", cfg, ownClash, of); again != first || made != 1 {
		t.Fatalf("made %d times", made)
	}
	for i, change := range []func(*Config, *string){
		func(c *Config, _ *string) { c.Mode = routing.Blocked },
		func(c *Config, _ *string) { c.Routes.Services = map[string]string{"youtube": routing.TargetVPN} },
		func(c *Config, _ *string) { c.Rules = subtest.ParseRules("DOMAIN-SUFFIX,sber.ru,DIRECT") },
		func(c *Config, _ *string) { c.Direct = []string{"203.0.113.8"} },
		func(c *Config, _ *string) { c.Brand = "Other" },
		func(_ *Config, clash *string) { *clash = "" },
	} {
		c, clash := cfg, ownClash
		change(&c, &clash)
		if autoRoutingLink("test", c, clash, of); made != i+2 {
			t.Fatalf("change %d: made %d times", i, made)
		}
	}
	if link := autoRoutingLink("test", cfg, ownClash, of); link != first || made != 7 {
		t.Fatalf("the first settings again: made %d times", made)
	}
}

// The routing link goes with the servers: a HEAD and a stub get none, and Happ's provider
// headers with every answer. A renewal answer carries the routing of the renewal profile
// alone, made once.
func TestRoutingGoesWithTheServers(t *testing.T) {
	sub := newSub(t, apps.Policy{NoBuiltin: true, Rules: []apps.Rule{rule("stub", "turned-away", apps.Action{Respond: apps.RespondStub})}})
	sub.cfg.Happ = Happ{Routing: xray.HappRoutingAuto, ProviderID: "p1"}
	sub.cfg.Routes = routing.Routes{Services: map[string]string{"youtube": routing.TargetVPN}}
	for name, w := range map[string]*httptest.ResponseRecorder{
		"HEAD": fetchAs(t, sub, http.MethodHead, "/"+testToken, "Happ/3.4.1"),
		"stub": fetch(t, sub, "Happ/3.4.1 turned-away"),
	} {
		if w.Header().Get("routing") != "" || w.Header().Get("providerid") != "p1" {
			t.Errorf("%s: %v", name, w.Header())
		}
	}
	sub.keysErr = ErrDeviceLimit
	if w := fetch(t, sub, "Happ/3.4.1"); w.Header().Get("routing") != "" || w.Header().Get("providerid") != "p1" {
		t.Errorf("device limit: %v", w.Header())
	}
	sub.keysErr = nil
	if p := decodeHapp(t, fetch(t, sub, "Happ/3.4.1").Header().Get("routing")); !slices.Contains(p.ProxySites, "geosite:youtube") {
		t.Fatalf("the servers' routing: %+v", p)
	}

	sub.user.State = StateExpired
	autoRoutings.Purge()
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/"+testToken, nil)
	r.Header.Set("User-Agent", "Happ/3.4.1")
	New(renewalSource{renewalSub{sub}}, func() time.Time { return testNow }, func(*http.Request) string { return "192.0.2.7" }).Serve(w, r, testToken)
	p := decodeHapp(t, w.Header().Get("routing"))
	if w.Code != http.StatusOK || slices.Contains(p.ProxySites, "geosite:youtube") || autoRoutings.Len() != 1 {
		t.Fatalf("renewal: %d, %+v, %d links made", w.Code, p, autoRoutings.Len())
	}
}

// A renewal profile served as Xray JSON emits a single clean config without automatic or
// country balancers, without an observatory probe and without the inbound's section prefix.
func TestRenewalXrayJSON(t *testing.T) {
	u := subtest.TwoNodes()
	sub := newSub(t, apps.Policy{NoBuiltin: true})
	sub.cfg.Lang = "ru"
	sub.cfg.XrayJSON = true
	sub.cfg.Mode = routing.RUDirect
	sub.cfg.Nodes = u.Build.Nodes
	sub.cfg.Sections = []model.Section{{ID: 5, Name: "Запасные", Prefix: "🌙 "}}
	sub.cfg.Templates = []model.Template{{ID: 9, Core: model.CoreXray, Default: true, Body: subtest.OwnXrayTemplate}}
	sub.cfg.Routes = routing.Routes{Services: map[string]string{"youtube": routing.TargetVPN}}
	sub.inbounds = u.Build.Inbounds
	sub.inbounds[0].Name, sub.inbounds[0].Named = "Продлить подписку", true
	sub.hosts = []model.Host{{ID: 10, Name: "Продлить подписку", Section: 5}}
	sub.user.State = StateExpired

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/"+testToken, nil)
	r.Header.Set("User-Agent", "Happ/3.4.1")
	r.Header.Set(apps.FeaturesHeader, "sections")
	New(renewalSource{renewalSub{sub}}, func() time.Time { return testNow }, func(*http.Request) string { return "192.0.2.7" }).Serve(w, r, testToken)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if sec := w.Header().Get(SectionsHeader); sec != "" {
		t.Fatalf("renewal carries sections header: %q", sec)
	}
	var cs []struct {
		Remarks string `json:"remarks"`
		Routing struct {
			Balancers []xray.Balancer `json:"balancers"`
		} `json:"routing"`
		Observatory      any `json:"observatory"`
		BurstObservatory any `json:"burstObservatory"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &cs); err != nil {
		t.Fatalf("unmarshal xray json: %v\n%s", err, w.Body.String())
	}
	if len(cs) != 1 || cs[0].Remarks != "Продлить подписку" || len(cs[0].Routing.Balancers) != 0 || cs[0].Observatory != nil || cs[0].BurstObservatory != nil {
		t.Fatalf("renewal xray configs: %+v", cs)
	}
}

// renewalSub is an expired subscription with a renewal profile of the first server.
type renewalSub struct{ *fakeSub }

func (s renewalSub) PaymentProfile(ctx context.Context) (proto.Slot, []model.Inbound, error) {
	ins, err := s.Inbounds(ctx)
	return proto.Slot{}, ins[:1], err
}

type renewalSource struct{ sub renewalSub }

func (s renewalSource) Subscription(_ context.Context, token string) (Subscription, error) {
	if token != testToken {
		return nil, ErrNotFound
	}
	return s.sub, nil
}
