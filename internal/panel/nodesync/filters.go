package nodesync

import (
	"reflect"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/filters"
)

// nodeFilters resolves the scoped rules' audiences to the names of the authenticated slots,
// which are all the node needs (snapshot.audience).
func nodeFilters(snap *snapshot) *nodeapi.Filters {
	cfg := snap.filters
	f := cfg.State()
	if !cfg.Egress.HasScoped() {
		return f
	}
	aud := snap.audience()
	var rules []filters.AudienceRule
	if cfg.Egress.Enabled {
		rules = cfg.Egress.Rules
	}
	for _, rule := range rules {
		f.Egress.Scoped = append(f.Egress.Scoped, nodeapi.ScopedEgress{Kind: rule.Kind, Value: rule.Value, Scope: rule.Scope,
			Slots: aud.slotsOf(rule.Users, rule.Folders, rule.Tariffs, rule.Groups)})
	}
	for _, site := range cfg.Egress.Sites {
		names := aud.slotsOf([]int64{site.UserID}, nil, nil, nil)
		if len(names) == 0 {
			continue
		}
		scope := "only"
		if site.Allow {
			scope = "allow"
		}
		f.Egress.Scoped = append(f.Egress.Scoped, nodeapi.ScopedEgress{
			Kind: "domain", Value: site.Domain, Scope: scope, Slots: names,
		})
	}
	return f
}

// ruleSlots are the slots a routing rule that names clients runs for on the node.
type ruleSlots struct {
	Rule  int64
	Slots []string
}

// routedSlots are the slots of the state's routing rules that name clients.
func routedSlots(rules []nodeapi.RoutingRule) []ruleSlots {
	var out []ruleSlots
	for _, r := range rules {
		if r.Audience {
			out = append(out, ruleSlots{r.ID, r.Slots})
		}
	}
	return out
}

// audienceKey is whom the node's rules decide for: the scoped egress rules' slots and the
// routing's rules' (keys.go); 0 when no rule names clients. A policy change that moves a
// client into or out of one sends the state again (applyPolicyChange).
func audienceKey(f *nodeapi.Filters, routes []ruleSlots) uint64 {
	var scoped []nodeapi.ScopedEgress
	if f != nil {
		scoped = f.Egress.Scoped
	}
	if len(scoped) == 0 && len(routes) == 0 {
		return 0
	}
	k := newKeyHash()
	k.value(reflect.ValueOf(scoped))
	k.value(reflect.ValueOf(routes))
	return k.sum()
}
