package v3consent

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/secure"
)

// before is the build in force, as the window holds a new version against it.
type before struct {
	version string // "" when the manifest cannot be read
	// held is what the installation has: the admin's permissions with everything else the manifest
	// asked, and asked what the manifest asked, less what waited for a later phase. manifest is that
	// one, nil when the panel no longer takes it: held is his permissions alone then, asked nothing.
	held, asked spec.Grant
	manifest    *manifest.Manifest
	// denied are the optional scopes he did not give.
	denied []string
}

// readBefore reads the build in force of an addon of ref. A manifest the panel took once may be
// refused by a later one, whose rules are stricter: what it asked is not known then.
func readBefore(in Installed, ref string, tier spec.Tier) (*before, error) {
	if secure.SHA256Hex(string(in.Manifest)) != in.Grant.ManifestSHA256 {
		return nil, errors.New("v3consent: the grant in force was approved with another manifest than the one given")
	}
	b := &before{denied: in.Grant.DeniedOptional}
	if m, err := manifest.Parse(in.Manifest); err == nil {
		if m.Ref != ref {
			return nil, fmt.Errorf("v3consent: the installation is of %s, the version of %s", m.Ref, ref)
		}
		b.version = m.Version
		// The build is installed, so neither the host nor the developer mode is asked of it anew.
		checked, refused := spec.CheckManifest(m, spec.CheckEnv{Tier: tier, DevMode: true, PanelFeatures: spec.PanelFeatures(),
			HostFeatures: slices.Collect(maps.Keys(spec.HostFeatures))})
		if refused == nil {
			b.manifest, b.asked = m, withoutInactive(checked.Grant, in.Grant.Inactive)
		}
	}
	b.held = b.asked
	b.held.ContactsWindowDays, b.held.Permissions = in.Grant.ContactsWindowDays, nil
	for _, scope := range slices.Sorted(maps.Keys(in.Grant.Permissions)) {
		b.held.Permissions = append(b.held.Permissions, b.heldPermission(in.Grant, scope, tier))
	}
	return b, nil
}

// withoutInactive is what a manifest asks less what waited in the grant the admin approved: opening
// its phase adds it, though the manifest asked it all along (§3.4).
func withoutInactive(g spec.Grant, waited []v3auth.Inactive) spec.Grant {
	is := func(scope, point string) bool {
		return slices.ContainsFunc(waited, func(in v3auth.Inactive) bool { return in.Scope == scope && in.Point == point })
	}
	g.Permissions = slices.DeleteFunc(slices.Clone(g.Permissions), func(p spec.Permission) bool { return is(p.Scope, "") })
	g.Contributes = slices.DeleteFunc(slices.Clone(g.Contributes), func(path string) bool { return is("", path) })
	g.Secrets = slices.DeleteFunc(slices.Clone(g.Secrets), func(s spec.Secret) bool { return is("", "secrets."+s.Name) })
	return g
}

// heldPermission is a scope of the grant as addons/spec reads one. A budget the grant leaves out
// allows nothing (§4.6), so it is a zero here and never the default spec.Diff would fill in. The
// refs are the manifest's: a grant does not keep them.
func (b *before) heldPermission(g v3auth.GrantRecord, scope string, tier spec.Tier) spec.Permission {
	p := g.Permissions[scope]
	out := spec.Permission{Scope: scope, Limits: map[string]int64{}, Lists: g.Allowlists[scope], Segment: spec.Segment(g.Segments[scope])}
	if len(p.Objects) > 0 {
		out.Objects = spec.Selector(p.Objects[0]) // a permission has one (§4.1)
	}
	for _, f := range p.Fields {
		out.Fields = append(out.Fields, spec.FieldClass(f))
	}
	for name := range spec.WithDefaults(spec.Permission{Scope: scope}, tier).Limits {
		out.Limits[name] = 0
	}
	maps.Copy(out.Limits, p.Limits)
	for budget, bounds := range g.Ranges[scope] {
		out.Ranges = put(out.Ranges, budget, rangesOf(bounds))
	}
	if asked := permissionOf(b.asked, scope); asked != nil {
		out.Refs = asked.Refs
	}
	return out
}

// carry puts what the admin chose for the build in force into the window of a new version (§4.8):
// a scope he did not give, and of one he gave whatever he narrowed. What he gave in full, as it was
// asked, follows what is asked now. Without it an update would lift his choices.
func (o *offer) carry() {
	was := o.was
	for i := range o.scopes {
		s := &o.scopes[i]
		if held := permissionOf(was.held, s.asked.Scope); held != nil {
			s.carry(*held, was.askedOf(s.asked.Scope, o.tier))
			continue
		}
		s.denied = s.optional && slices.Contains(was.denied, s.asked.Scope)
	}
	if held := was.held.ContactsWindowDays; was.manifest == nil || held < was.asked.ContactsWindowDays {
		o.contacts = min(o.contacts, held)
	}
}

// askedOf is what the manifest of the build in force asked of a scope, nil when that is not known.
func (b *before) askedOf(scope string, tier spec.Tier) *spec.Permission {
	p := permissionOf(b.asked, scope)
	if p == nil {
		return nil
	}
	asked := withNumbers(*p, tier)
	return &asked
}

// carry keeps of held what the admin chose, as far as the version asks as much: asked is what the
// build in force asked, and nil makes every part of held a choice. A selector of his that the
// version does not cover, a segment when it asks contacts, gives way to what is asked: the diff
// tells it.
func (s *scopeOffer) carry(held spec.Permission, asked *spec.Permission) {
	chosen := asked == nil || held.Objects != asked.Objects || held.Objects == spec.SelectorSegment
	if chosen && s.covers(held.Objects, held.Segment) {
		s.given.Objects, s.given.Segment = held.Objects, held.Segment
	}
	s.given.Fields = fieldsOf(slices.DeleteFunc(slices.Clone(s.given.Fields), func(f spec.FieldClass) bool {
		return (asked == nil || slices.Contains(asked.Fields, f)) && !slices.Contains(held.Fields, f)
	}))
	for name, most := range s.asked.Limits {
		n := held.Limits[name]
		if asked != nil && n >= asked.Limits[name] {
			n = most // given in full
		}
		s.given.Limits = put(s.given.Limits, name, min(n, most))
	}
	for name, options := range s.asked.Lists {
		kept := slices.DeleteFunc(slices.Clone(held.Lists[name]), func(id int64) bool { return !slices.Contains(options, id) })
		s.given.Lists = put(s.given.Lists, name, listOf(kept))
	}
	for name, options := range s.asked.Ranges {
		kept := slices.DeleteFunc(slices.Clone(held.Ranges[name]), func(r spec.PriceRange) bool {
			return !slices.ContainsFunc(options, func(o spec.PriceRange) bool { return o.Currency == r.Currency })
		})
		s.given.Ranges = put(s.given.Ranges, name, append([]spec.PriceRange{}, kept...))
	}
}

// covers says whether the admin can give the scope with these objects.
func (s *scopeOffer) covers(objects spec.Selector, segment spec.Segment) bool {
	return spec.Narrow(s.asked, spec.Permission{Scope: s.asked.Scope, Objects: objects, Segment: segment, Refs: s.asked.Refs}) == nil
}

// What is given has one form however it came to be, chosen or carried, or the same grant would have
// two hashes: a list sorted with each member once, the lists and ranges of budgets never nil, and
// no fields as nil.

func fieldsOf(classes []spec.FieldClass) []spec.FieldClass { return sortedSet(classes, nil) }

func listOf(ids []int64) []int64 { return sortedSet(ids, []int64{}) }

func rangesOf(bounds v3auth.PriceRanges) []spec.PriceRange {
	out := make([]spec.PriceRange, 0, len(bounds))
	for _, currency := range slices.Sorted(maps.Keys(bounds)) {
		out = append(out, spec.PriceRange{Currency: currency, Min: bounds[currency].Min, Max: bounds[currency].Max})
	}
	return out
}

// sortedSet is list sorted with each member once, and none for an empty one.
func sortedSet[T cmp.Ordered](list, none []T) []T {
	if len(list) == 0 {
		return none
	}
	return slices.Compact(slices.Sorted(slices.Values(list)))
}
