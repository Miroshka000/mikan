package cli

import (
	"fmt"
	"slices"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/contract"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// The rules of a registry for a scope (scopes.yaml, review.registry).
const (
	reviewManual = "manual"
	reviewNever  = "never"
)

// reviewed is what of next a registry looks at by hand, less what the last release, prev, had
// already; prev is nil for the first one.
func reviewed(prev, next *manifest.Manifest) []string {
	reasons := reviewReasons(next)
	if prev == nil {
		return reasons
	}
	had := reviewReasons(prev)
	return slices.DeleteFunc(reasons, func(reason string) bool { return slices.Contains(had, reason) })
}

// reviewReasons are the parts of m a registry looks at by hand: the scopes by their rule in
// scopes.yaml, the hosts the addon goes to and those the bot's messages link to.
func reviewReasons(m *manifest.Manifest) []string {
	var reasons []string
	for _, p := range m.Permissions {
		reasons = append(reasons, scopeReasons(p)...)
	}
	for _, rule := range m.Egress {
		for _, port := range rule.Ports {
			reasons = append(reasons, fmt.Sprintf("egress to %s:%d", rule.Host, port))
		}
	}
	if m.Contributes.Bot != nil {
		for _, host := range m.Contributes.Bot.Links {
			reasons = append(reasons, "links of the bot to "+host)
		}
	}
	return reasons
}

func scopeReasons(p manifest.Permission) []string {
	scope, known := contract.Scopes[p.Scope]
	switch {
	case !known:
		return []string{fmt.Sprintf("scope %s, which this mikan-addon does not know", p.Scope)}
	case scope.Review.Registry == reviewNever:
		return []string{fmt.Sprintf("scope %s, which the registry does not take", p.Scope)}
	case scope.Review.Registry == reviewManual:
		return []string{"scope " + p.Scope}
	}
	var reasons []string
	if slices.Contains(scope.Review.ManualObjects, p.Objects) {
		reasons = append(reasons, fmt.Sprintf("scope %s with objects %s", p.Scope, p.Objects))
	}
	for _, class := range p.Fields {
		if slices.Contains(scope.Review.ManualFields, class) {
			reasons = append(reasons, fmt.Sprintf("scope %s with fields %s", p.Scope, class))
		}
	}
	return reasons
}
