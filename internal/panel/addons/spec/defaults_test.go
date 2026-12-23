package spec

import (
	"maps"
	"testing"
)

// The grant keeps the final number of every budget the tier is bound by, or decideBudget
// closes the operation; a number left out is the default, never the scope's max (§4.6).
func TestWithDefaults(t *testing.T) {
	cases := []struct {
		name string
		p    Permission
		tier Tier
		want map[string]int64
	}{
		{"defaults of scopes.yaml", Permission{Scope: "users:grant"}, TierCommunity,
			map[string]int64{"days_per_day": 30, "bytes_per_day": 0, "switches_per_day": 0}},
		{"what the manifest asks stays", Permission{Scope: "users:grant", Limits: map[string]int64{"days_per_day": 300}}, TierCommunity,
			map[string]int64{"days_per_day": 300, "bytes_per_day": 0, "switches_per_day": 0}},
		{"a budget that binds the tier", Permission{Scope: "accounts:link"}, TierCommunity, map[string]int64{"transfers_per_day": 0}},
		{"a budget that does not bind the tier", Permission{Scope: "accounts:link"}, TierOfficial, map[string]int64{}},
		{"a scope without budgets", Permission{Scope: "users:read"}, TierCommunity, map[string]int64{}},
		{"lists and ranges have no number", Permission{Scope: "catalog:write"}, TierOfficial, map[string]int64{"changes_per_day": 0}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := WithDefaults(tc.p, tc.tier)
			if !maps.Equal(got.Limits, tc.want) {
				t.Errorf("limits %v, want %v", got.Limits, tc.want)
			}
		})
	}
}

// Lists and ranges have no defaults: the admin picks them in the window, and without a pick
// they are empty, which allows nothing (§4.8).
func TestWithDefaultsLeavesListsAndRangesToTheAdmin(t *testing.T) {
	for _, scope := range []string{"users:create", "catalog:write"} {
		got := WithDefaults(Permission{Scope: scope}, TierCommunity)
		if len(got.Lists) != 0 || len(got.Ranges) != 0 {
			t.Errorf("%s: lists %v, ranges %v", scope, got.Lists, got.Ranges)
		}
	}
	chosen := Permission{Scope: "users:create", Lists: map[string][]int64{"tariffs": {3}}}
	if got := WithDefaults(chosen, TierCommunity); len(got.Lists["tariffs"]) != 1 {
		t.Errorf("the admin's tariffs lost: %v", got.Lists)
	}
}

// No scope's max reaches a grant without the admin's choice (§11 of the plan).
func TestWithDefaultsNeverTakesTheMax(t *testing.T) {
	tiers := []Tier{TierCore, TierOfficial, TierVerified, TierCommunity, TierLocal}
	for _, name := range ScopeNames {
		for _, tier := range tiers {
			got := WithDefaults(Permission{Scope: name}, tier)
			for _, l := range Scopes[name].Limits {
				n, ok := got.Limits[l.Name]
				if ok && l.Max.Set && n == l.Max.N && (!l.Default.Set || l.Default.N != n) {
					t.Errorf("%s %s: %s = max %d", name, tier, l.Name, n)
				}
			}
		}
	}
}

func TestWithDefaultsDoesNotChangeItsInput(t *testing.T) {
	p := Permission{Scope: "users:grant", Limits: map[string]int64{"days_per_day": 300}}
	WithDefaults(p, TierCommunity)
	if len(p.Limits) != 1 {
		t.Errorf("the input's limits became %v", p.Limits)
	}
}

// budgets.yaml gives some defaults by tier: egress_mib_per_day is 256 for community and local
// and 1024 for ov.
func TestBudgetDefault(t *testing.T) {
	cases := []struct {
		budget string
		tier   Tier
		want   int64
		ok     bool
	}{
		{"egress_mib_per_day", TierCommunity, 256, true},
		{"egress_mib_per_day", TierLocal, 256, true},
		{"egress_mib_per_day", TierOfficial, 1024, true},
		{"egress_mib_per_day", TierVerified, 1024, true},
		{"kv_mib", TierCommunity, 256, true},
		{"rps", TierOfficial, 20, true},
		{"tariffs", TierCommunity, 0, false},
		{"price_per_30d_bounds", TierOfficial, 0, false},
		{"no_such_budget", TierOfficial, 0, false},
	}
	for _, tc := range cases {
		if got, ok := BudgetDefault(tc.budget, tc.tier); got != tc.want || ok != tc.ok {
			t.Errorf("%s %s: %d %t, want %d %t", tc.budget, tc.tier, got, ok, tc.want, tc.ok)
		}
	}
}

// The budgets of the whole installation: the rates always, egress with an egress host, and
// those of the points its contributions run (§4.6). KV is not one: its quota is the panel's
// setting addons.kv_limit_mib for every addon.
func TestInstallBudgets(t *testing.T) {
	cases := []struct {
		name string
		g    Grant
		tier Tier
		want map[string]int64
	}{
		{"no egress", Grant{}, TierCommunity, map[string]int64{"rps": 20, "mutations": 5}},
		{"egress of community", Grant{Egress: []EgressRule{{Host: "api.acme.dev", Ports: []int{443}}}}, TierCommunity,
			map[string]int64{"rps": 20, "mutations": 5, "egress_mib_per_day": 256}},
		{"a payment adapter's hosts", Grant{Payment: PaymentAdapter{API: []string{"api.yookassa.ru"}}}, TierOfficial,
			map[string]int64{"rps": 20, "mutations": 5, "egress_mib_per_day": 10240}},
		{"egress of official", Grant{Egress: []EgressRule{{Host: "api.telegram.example", Ports: []int{443}}}}, TierOfficial,
			map[string]int64{"rps": 20, "mutations": 5, "egress_mib_per_day": 1024}},
		{"a settings host", Grant{SettingsExtensions: []string{ExtensionEgress}}, TierLocal,
			map[string]int64{"rps": 20, "mutations": 5, "egress_mib_per_day": 256}},
		{"jobs and own events", Grant{Contributes: []string{"jobs", "events.publish"}}, TierCommunity,
			map[string]int64{"rps": 20, "mutations": 5, "job_runs_per_day": 1440, "publish_per_min": 60}},
		{"a scope's budget is the scope's", Grant{Contributes: []string{"bot.holder"}}, TierCommunity,
			map[string]int64{"rps": 20, "mutations": 5}},
		// intents has no path of contributes and works with the pages it requires (§8.9).
		{"pages bring intents", Grant{Contributes: []string{"ui.pages", "ui.bundle"}}, TierCommunity,
			map[string]int64{"rps": 20, "mutations": 5, "intents_per_hour": 10}},
		{"no pages, no intents", Grant{Contributes: []string{"events.subscribe", "bot.links"}}, TierCommunity,
			map[string]int64{"rps": 20, "mutations": 5}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := InstallBudgets(tc.g, tc.tier); !maps.Equal(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}
