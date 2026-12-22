package v3consent

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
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
	b := &before{held: spec.Grant{ContactsWindowDays: in.Grant.ContactsWindowDays}, denied: in.Grant.DeniedOptional}
	m, err := manifest.Parse(in.Manifest)
	if err == nil {
		if m.Ref != ref {
			return nil, fmt.Errorf("v3consent: the installation is of %s, the version of %s", m.Ref, ref)
		}
		b.version = m.Version
		// The build is installed, so neither the host nor the developer mode is asked of it anew.
		checked, refused := spec.CheckManifest(m, spec.CheckEnv{Tier: tier, DevMode: true, PanelFeatures: spec.PanelFeatures(),
			HostFeatures: slices.Collect(maps.Keys(spec.HostFeatures))})
		if refused == nil {
			b.manifest, b.asked = m, withoutInactive(checked.Grant, in.Grant.Inactive)
			b.held = b.asked
			b.held.ContactsWindowDays = in.Grant.ContactsWindowDays
		}
	}
	b.held.Permissions = nil
	for _, scope := range slices.Sorted(maps.Keys(in.Grant.Permissions)) {
		b.held.Permissions = append(b.held.Permissions, b.heldPermission(in.Grant, scope, tier))
	}
	return b, nil
}

// withoutInactive is a grant less what waited in the one the admin approved: opening its phase
// adds it, though the manifest asked it all along (§3.4).
func withoutInactive(g spec.Grant, waited []v3auth.Inactive) spec.Grant {
	is := func(match func(v3auth.Inactive) bool) bool { return slices.ContainsFunc(waited, match) }
	g.Permissions = slices.DeleteFunc(slices.Clone(g.Permissions), func(p spec.Permission) bool {
		return is(func(in v3auth.Inactive) bool { return in.Scope == p.Scope })
	})
	g.Contributes = slices.DeleteFunc(slices.Clone(g.Contributes), func(path string) bool {
		return is(func(in v3auth.Inactive) bool { return in.Point == path })
	})
	g.Secrets = slices.DeleteFunc(slices.Clone(g.Secrets), func(s spec.Secret) bool {
		return is(func(in v3auth.Inactive) bool { return in.Point == "secrets."+s.Name })
	})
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
		for _, currency := range slices.Sorted(maps.Keys(bounds)) {
			if out.Ranges == nil {
				out.Ranges = map[string][]spec.PriceRange{}
			}
			out.Ranges[budget] = append(out.Ranges[budget], spec.PriceRange{Currency: currency, Min: bounds[currency].Min, Max: bounds[currency].Max})
		}
	}
	if asked := permissionOf(b.asked, scope); asked != nil {
		out.Refs = asked.Refs
	}
	return out
}

// permissionOf is the permission of a scope in g, nil without one.
func permissionOf(g spec.Grant, scope string) *spec.Permission {
	i := slices.IndexFunc(g.Permissions, func(p spec.Permission) bool { return p.Scope == scope })
	if i < 0 {
		return nil
	}
	return &g.Permissions[i]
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
// build in force asked, and nil makes every part of held a choice. A choice the version does not
// cover, contacts in place of the segment he set, gives way to what it asks: the diff tells it.
func (s *scopeOffer) carry(held spec.Permission, asked *spec.Permission) {
	chosen := asked == nil || held.Objects != asked.Objects || held.Objects == spec.SelectorSegment
	if chosen && s.covers(held.Objects, held.Segment) {
		s.given.Objects, s.given.Segment = held.Objects, held.Segment
	}
	s.given.Fields = slices.DeleteFunc(slices.Clone(s.given.Fields), func(f spec.FieldClass) bool {
		return (asked == nil || slices.Contains(asked.Fields, f)) && !slices.Contains(held.Fields, f)
	})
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
		s.given.Ranges = put(s.given.Ranges, name, rangesOf(options, held.Ranges[name]))
	}
}

// covers says whether the admin can give the scope with these objects.
func (s *scopeOffer) covers(objects spec.Selector, segment spec.Segment) bool {
	return spec.Narrow(s.asked, spec.Permission{Scope: s.asked.Scope, Objects: objects, Segment: segment, Refs: s.asked.Refs}) == nil
}

// listOf is a list of a budget in its one form: sorted, each id once, never nil.
func listOf(ids []int64) []int64 {
	out := append([]int64{}, ids...)
	slices.Sort(out)
	return slices.Compact(out)
}

// rangesOf are the ranges of a budget in their one form: in the order of the currencies offered,
// never nil. A range of another currency, which the panel has no prices in, is not there.
func rangesOf(offered, ranges []spec.PriceRange) []spec.PriceRange {
	out := []spec.PriceRange{}
	for _, o := range offered {
		if i := slices.IndexFunc(ranges, func(r spec.PriceRange) bool { return r.Currency == o.Currency }); i >= 0 {
			out = append(out, ranges[i])
		}
	}
	return out
}

// wordsOf are the texts of a list in its one form: trimmed, sorted, each once and none empty.
func wordsOf(list []string) []string {
	var out []string
	for _, s := range list {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
