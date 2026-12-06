package app

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/settings"
)

// The rules to servers over the API: a node or a connection the panel has not is refused by
// its line, a logic rule is saved and served as mihomo reads it. A target the saved routing
// names already is not checked again: a node deleted since holds up neither a save of
// something else nor a rename of a group, and the profiles send its rules to the main group.
func TestRuleTargetsOverHTTP(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	if err := domain.Seed(ctx, h.st, h.now); err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]any{settings.KeyPublicHost: "203.0.113.10", settings.KeyPanelPort: 21355} {
		if err := settings.Set(ctx, settings.New(h.st.Q), k, v); err != nil {
			t.Fatal(err)
		}
	}
	if resp, _ := h.login(password, ""); resp.StatusCode != http.StatusOK {
		t.Fatal("login")
	}
	api := "/" + adminPath + "/api/v1/settings"
	csrf := map[string]string{"X-CSRF-Token": h.csrf}
	inbounds, err := h.st.Q.ListInbounds(ctx)
	if err != nil || len(inbounds) == 0 {
		t.Fatalf("inbounds: %v %v", inbounds, err)
	}
	node, inbound := inbounds[0].NodeID, inbounds[0].ID

	for rules, want := range map[string][]string{
		"# x\nDOMAIN,a.com,node:999":                     {`"rule_node"`, `"value":2`},
		"OR,((DOMAIN,a.com),(DOMAIN,b.com)),inbound:999": {`"rule_inbound"`, `"value":1`},
		"DOMAIN,a.com,proto:wireguard":                   {`"rule_target"`, `"value":1`},
		"AND,((DOMAIN,a.com)),DIRECT":                    {`"rule_logic"`, `"value":1`},
	} {
		resp, body := h.do(http.MethodPatch, api, map[string]any{"sub_rules": rules}, csrf)
		if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(string(body), want[0]) || !strings.Contains(string(body), want[1]) {
			t.Errorf("%q: %d %s", rules, resp.StatusCode, body)
		}
	}
	rules := fmt.Sprintf("OR,((DOMAIN-SUFFIX,a.com),(NOT,((NETWORK,UDP)))),node:%d\nDOMAIN,b.com,inbound:%d\nDOMAIN,c.com,proto:vless", node, inbound)
	if resp, body := h.do(http.MethodPatch, api, map[string]any{"sub_rules": rules}, csrf); resp.StatusCode != http.StatusOK {
		t.Fatalf("rules: %d %s", resp.StatusCode, body)
	}

	// A rule to a node deleted since, as a deletion leaves the saved rules.
	gone := rules + "\nDOMAIN,d.com,node:999"
	if err := settings.Set(ctx, settings.New(h.st.Q), settings.KeyRules, gone); err != nil {
		t.Fatal(err)
	}
	for _, change := range []map[string]any{
		{"sub_rules": gone + "\nDOMAIN,e.com,DIRECT"},
		{"sub_routes": map[string]any{"services": map[string]string{"youtube": "node:999"}}},
		{"sub_group_main": "Другой"},
	} {
		if resp, body := h.do(http.MethodPatch, api, change, csrf); resp.StatusCode != http.StatusOK {
			t.Fatalf("%v: %d %s", change, resp.StatusCode, body)
		}
	}

	clock := func() time.Time { return h.now }
	tariffs, _ := h.st.Q.ListTariffs(ctx)
	u, err := domain.NewUsers(h.st, domain.NewPool(h.st, clock), noChanges{}, clock).Create(ctx, domain.CreateInput{Name: "a", TariffID: tariffs[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	resp, body := h.do(http.MethodGet, "/"+subPath+"/"+u.SubToken, nil, map[string]string{"User-Agent": "mihomo/1.19.31"})
	var cfg struct {
		Rules []string `json:"rules"`
	}
	if resp.StatusCode != http.StatusOK || unmarshalProfile(body, &cfg) != nil {
		t.Fatalf("profile: %d %s", resp.StatusCode, body)
	}
	pinned := slices.ContainsFunc(cfg.Rules, func(r string) bool {
		return strings.HasPrefix(r, "OR,((DOMAIN-SUFFIX,a.com),(NOT,((NETWORK,UDP)))),📌 ")
	})
	if !pinned || !slices.Contains(cfg.Rules, "DOMAIN,d.com,Другой") || !slices.Contains(cfg.Rules, "GEOSITE,youtube,Другой") {
		t.Fatalf("rules: %q", cfg.Rules)
	}
}
