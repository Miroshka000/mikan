package spec

import (
	"maps"
	"slices"
)

// Cap is what of the permissions asked may be given without the admin (§16.7): of each no more than
// it asks, nor than the ceiling allows. The two are read as a manifest is, a number left out being
// the tier's default, and what is given names its selector and its numbers, as a grant has to.
//
// A selector that neither covers the other gives nothing, and so does a segment without conditions
// (Р7). A list or a range is never given: the admin alone picks one (§4.8). A scope the ceiling has
// more than once is held to one of the entries, the widest that serves what is asked, and never to
// two at once: {subject, pii} beside {all} opens no personal data of all.
//
// short are the scopes not given just as they are asked, in part or at all. Which of them the addon
// does not work without is the manifest's to say.
func Cap(asked, ceiling []Permission, tier Tier) (granted []Permission, short []string) {
	for _, p := range asked {
		want := Settled(p, tier)
		given, ok := widestBelow(want, ceiling, tier)
		if ok {
			granted = append(granted, given)
		}
		if !ok || Narrow(given, want) != nil {
			short = append(short, p.Scope)
		}
	}
	return granted, short
}

// widestBelow is the most of want an entry of the ceiling allows, the first such where two allow
// what neither covers of the other; false when none allows anything.
func widestBelow(want Permission, ceiling []Permission, tier Tier) (Permission, bool) {
	var widest Permission
	found := false
	for _, c := range ceiling {
		if c.Scope != want.Scope {
			continue
		}
		given, ok := common(want, Settled(c, tier))
		if ok && (!found || Narrow(given, widest) == nil) {
			widest, found = given, true
		}
	}
	return widest, found
}

// common is the most that a and b both allow of their scope, as Narrow compares; false when that is
// nothing. The objects are those of one of the two, as no selector but all covers another.
func common(a, b Permission) (Permission, bool) {
	out := Permission{Scope: a.Scope, Fields: shared(a.Fields, b.Fields), Refs: shared(a.Refs, b.Refs), Limits: lowerLimits(a.Limits, b.Limits)}
	for _, of := range []Permission{a, b} {
		out.Objects, out.Segment = of.Objects, of.Segment
		if Narrow(a, out) == nil && Narrow(b, out) == nil {
			return out, true
		}
	}
	return Permission{}, false
}

// Settled is p with nothing left to a default, as a grant names it: its selector, and the number of
// each budget that binds the tier and of no other (WithDefaults).
func Settled(p Permission, tier Tier) Permission {
	p = WithDefaults(p, tier)
	scope := Scopes[p.Scope]
	p.Objects = objectsOf(scope, p)
	maps.DeleteFunc(p.Limits, func(name string, _ int64) bool {
		return !slices.ContainsFunc(scope.Limits, func(l ScopeLimit) bool { return l.Name == name && limitBinds(l, tier) })
	})
	return p
}

// shared are the values of a that b has as well, nil for none.
func shared[T comparable](a, b []T) []T {
	var out []T
	for _, v := range a {
		if slices.Contains(b, v) {
			out = append(out, v)
		}
	}
	return out
}

// lowerLimits are the numbers of the budgets both name, the lower of each.
func lowerLimits(a, b map[string]int64) map[string]int64 {
	out := maps.Clone(a)
	for name, n := range out {
		most, ok := b[name]
		if !ok {
			delete(out, name)
			continue
		}
		out[name] = min(n, most)
	}
	return out
}
