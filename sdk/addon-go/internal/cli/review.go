package cli

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/contract"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// The rules of a registry for a scope (scopes.yaml, review.registry).
const (
	reviewManual = "manual"
	reviewNever  = "never"
)

// The selectors a review tells from the others (§4.1).
const (
	objectsAll     = "all"
	objectsSegment = "segment"
)

// reviewed is what of next a registry looks at by hand, less what the last release, prev, had
// already; prev is nil for the first one.
func reviewed(prev, next *manifest.Manifest) []string {
	var reasons []string
	if prev == nil {
		reasons = append(reasons, fmt.Sprintf("the addon itself: there is no last release with a manifest of %s of protocol 3, and every new addon is looked at", next.Ref))
		prev = &manifest.Manifest{}
	}
	for _, p := range next.Permissions {
		var had *asked
		if i := slices.IndexFunc(prev.Permissions, func(o manifest.Permission) bool { return o.Scope == p.Scope }); i >= 0 {
			had = askedOf(prev, prev.Permissions[i])
		}
		reasons = append(reasons, scopeReasons(had, askedOf(next, p))...)
	}
	had := hostReasons(prev)
	return append(reasons, slices.DeleteFunc(hostReasons(next), func(reason string) bool { return slices.Contains(had, reason) })...)
}

// hostReasons are the hosts the addon goes to and those the bot's messages link to.
func hostReasons(m *manifest.Manifest) []string {
	var reasons []string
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

// asked is a permission as it counts for a review: with the defaults of its scope.
type asked struct {
	manifest.Permission
	scope contract.Scope
	known bool
	// segmentAsAll is a segment by what the addon may change itself (combos.K2 of scopes.yaml). The
	// admin picks the segment later, so any scope that changes what one goes by is enough.
	segmentAsAll bool
}

func askedOf(m *manifest.Manifest, p manifest.Permission) *asked {
	a := &asked{Permission: p}
	a.scope, a.known = contract.Scopes[p.Scope]
	if a.Objects == "" {
		a.Objects = a.scope.Objects
	}
	a.segmentAsAll = a.Objects == objectsSegment &&
		slices.ContainsFunc(m.Permissions, func(o manifest.Permission) bool { return slices.Contains(contract.SelfWritable, o.Scope) })
	return a
}

// reach is the selector the objects count as.
func (a *asked) reach() string {
	if a.segmentAsAll {
		return objectsAll
	}
	return a.Objects
}

// covers says whether p has no objects beyond those of a: all covers every selector, and none of
// the rest covers another one (§4.1).
func (a *asked) covers(p *asked) bool {
	return a.Objects == objectsAll || a.Objects == p.Objects && (a.segmentAsAll || !p.segmentAsAll)
}

// objects names the objects for a reason.
func (a *asked) objects() string {
	if a.segmentAsAll {
		return "segment, which counts as all, as the addon may change what a segment goes by"
	}
	return a.Objects
}

// limit is what the permission asks of a limit, false for one it leaves to the panel.
func (a *asked) limit(name string) (float64, bool) {
	if l, ok := a.Limits[name]; ok {
		return limitValue(l), true
	}
	n, ok := a.scope.Limits[name]
	return float64(n), ok
}

// limitUnits are the units of a size (budgets.yaml), the longer names before B, which ends them all.
var limitUnits = []struct {
	name  string
	bytes float64
}{{"KiB", 1 << 10}, {"MiB", 1 << 20}, {"GiB", 1 << 30}, {"TiB", 1 << 40}, {"B", 1}}

// limitValue is a limit as a number, a size in bytes. The schema has checked the size.
func limitValue(l manifest.Limit) float64 {
	for _, unit := range limitUnits {
		if number, ok := strings.CutSuffix(l.Size, unit.name); ok {
			n, _ := strconv.ParseFloat(number, 64) // +Inf for one out of range
			return n * unit.bytes
		}
	}
	return float64(l.N)
}

// scopeReasons are what a registry looks at by hand in a permission of the new version; had is the
// same scope of the last release, nil for none.
func scopeReasons(had, p *asked) []string {
	name := "scope " + p.Scope
	switch {
	case !p.known && had == nil:
		return []string{name + ", which this mikan-addon does not know"}
	case p.scope.Review.Registry == reviewNever && had == nil:
		return []string{name + ", which the registry does not take"}
	case p.scope.Review.Registry == reviewManual && had == nil:
		if p.reach() == objectsAll {
			name += " with objects " + p.objects()
		}
		return []string{name}
	case p.scope.Review.Registry == reviewManual:
		return widened(name, had, p)
	}
	var reasons []string
	if slices.Contains(p.scope.Review.ManualObjects, p.reach()) && (had == nil || !had.covers(p)) {
		reasons = append(reasons, name+" with objects "+p.objects())
	}
	for _, class := range p.Fields {
		if slices.Contains(p.scope.Review.ManualFields, class) && (had == nil || !slices.Contains(had.Fields, class)) {
			reasons = append(reasons, name+" with fields "+class)
		}
	}
	return reasons
}

// widened is how p reaches beyond had, by the axes of an update's consent (§4.8).
func widened(name string, had, p *asked) []string {
	var reasons []string
	if !had.covers(p) {
		reasons = append(reasons, fmt.Sprintf("%s with objects %s instead of %s", name, p.objects(), had.Objects))
	}
	for _, class := range p.Fields {
		if !slices.Contains(had.Fields, class) {
			reasons = append(reasons, name+" with fields "+class)
		}
	}
	limits := slices.Concat(slices.Collect(maps.Keys(had.Limits)), slices.Collect(maps.Keys(p.Limits)))
	slices.Sort(limits)
	for _, limit := range slices.Compact(limits) {
		is, ok := p.limit(limit)
		if was, before := had.limit(limit); ok && (!before || is > was) {
			reasons = append(reasons, name+" with a higher limit "+limit)
		}
	}
	return reasons
}
