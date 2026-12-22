package v3consent

import (
	"maps"
	"math/rand/v2"
	"slices"
	"testing"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
)

// randomScopes are the scopes of the random manifests: every kind of choice there is.
var randomScopes = []string{"users:read", "users:grant", "users:create", "users:moderate", "users:write", "catalog:write", "billing.payments:read",
	"events.payments:read", "events.users:read", "promo:write", "balance:credit", "org:write", "nodes.check:run"}

func pick[T any](r *rand.Rand, list []T) T { return list[r.IntN(len(list))] }

// randomDoc asks some of randomScopes, each as it may be asked.
func randomDoc(r *rand.Rand) doc {
	var permissions []doc
	for _, name := range randomScopes {
		if r.IntN(3) == 0 {
			continue
		}
		s, p := spec.Scopes[name], doc{"scope": name, "why": doc{"en": "It needs it"}, "optional": r.IntN(2) == 0}
		if len(s.Objects) > 0 && r.IntN(4) > 0 {
			p["objects"] = pick(r, s.Objects)
		}
		if len(s.OptionalFields) > 0 && r.IntN(2) == 0 {
			p["fields"] = []string{"pii"}
		}
		limits := doc{}
		for _, l := range s.Limits {
			if l.Max.Set && r.IntN(2) == 0 {
				limits[l.Name] = r.Int64N(min(l.Max.N, 100) + 1)
			}
		}
		if len(limits) > 0 {
			p["limits"] = limits
		}
		permissions = append(permissions, p)
	}
	d := tool(v3auth.SourceRegistry)
	if len(permissions) > 0 {
		d["permissions"] = permissions
	}
	d["contacts"] = doc{"window_days": 1 + r.IntN(365)}
	return d
}

// randomNext is a version after d: another one altogether, or d with a scope or two changed.
func randomNext(r *rand.Rand, d doc) doc {
	other := randomDoc(r)
	if r.IntN(3) == 0 {
		return other
	}
	was, _ := d["permissions"].([]doc)
	fresh, _ := other["permissions"].([]doc)
	var permissions []doc
	for _, p := range was {
		i := slices.IndexFunc(fresh, func(f doc) bool { return f["scope"] == p["scope"] })
		switch {
		case r.IntN(4) > 0:
			permissions = append(permissions, p)
		case i >= 0:
			permissions = append(permissions, fresh[i])
		}
	}
	out := maps.Clone(d)
	delete(out, "permissions")
	if len(permissions) > 0 {
		out["permissions"] = permissions
	}
	return out
}

// randomChoices are choices the window takes: what each control of it can be set to.
func randomChoices(r *rand.Rand, w ConsentWindow) ConsentChoices {
	c := ConsentChoices{Scopes: map[string]ScopeChoice{}}
	if r.IntN(2) == 0 {
		c.Denied = []string{}
	}
	for _, s := range w.Scopes {
		if c.Denied != nil && s.Optional && r.IntN(2) == 0 {
			c.Denied = append(c.Denied, s.Scope)
		}
		if r.IntN(3) == 0 {
			continue
		}
		var choice ScopeChoice
		objects := s.Objects
		if len(s.Selectors) > 0 && r.IntN(2) == 0 {
			objects = pick(r, s.Selectors).Objects
			choice.Objects = objects
		}
		if objects == "segment" && (s.Segment == nil || r.IntN(2) == 0) {
			choice.Segment = &spec.Segment{Tariffs: []int64{1 + r.Int64N(4)}, Tags: slices.Repeat([]string{"vip"}, r.IntN(2))}
		}
		if len(s.Fields) > 0 && r.IntN(2) == 0 {
			choice.Fields = []string{}
		}
		for _, l := range s.Limits {
			if r.IntN(2) == 0 {
				choice.Limits = put(choice.Limits, l.Name, r.Int64N(l.Max+1))
			}
		}
		for _, l := range s.Lists {
			choice.Lists = map[string][]int64{l.Name: {pick(r, l.Options).ID}}
		}
		for _, b := range s.Ranges {
			choice.Ranges = put(choice.Ranges, b.Name, v3auth.PriceRanges{pick(r, b.Currencies).Code: {Min: r.Int64N(50), Max: 50 + r.Int64N(50)}})
		}
		c.Scopes[s.Scope] = choice
	}
	// A segment the manifest asks has to be set wherever it is given.
	for _, s := range w.Scopes {
		if choice := c.Scopes[s.Scope]; s.Objects == "segment" && s.Segment == nil && choice.Objects == "" && choice.Segment == nil {
			choice.Segment = &spec.Segment{Tariffs: []int64{1}}
			c.Scopes[s.Scope] = choice
		}
	}
	return c
}

// Whatever the manifests of two versions and the choices between them are:
//   - the grant is never more than the version asks;
//   - whatever the installation gains by an update the window tells, and one that says it widens
//     nothing gives nothing new, as the admin takes such an update without the window (В12);
//   - the same version approved again changes nothing.
func TestRandomUpdatesNeverWidenUnseen(t *testing.T) {
	const rounds = 200
	r := rand.New(rand.NewPCG(3, 10))
	quiet, carried := 0, 0
	for i := range rounds {
		d := randomDoc(r)
		in := lookAt(t, v3auth.SourceRegistry, d)
		in.Choices = randomChoices(r, build(t, in))
		grant, _ := approve(t, in)
		grant.Rev = 1
		was := &Installed{Version: in.Version.Version, Grant: grant, Manifest: in.Version.Body}

		again := in
		again.Choices, again.Installed = ConsentChoices{}, was
		if d := build(t, again).Diff; d.Widens || len(d.Added)+len(d.Widened)+len(d.Removed)+len(d.Narrowed)+len(d.Withheld) > 0 {
			t.Fatalf("round %d: the same version changes %+v", i, d)
		}

		next := update(t, v3auth.SourceRegistry, was, randomNext(r, d))
		if r.IntN(2) == 0 {
			next.Choices = randomChoices(r, build(t, next))
		}
		w := build(t, next)
		o, err := newOffer(next)
		if err != nil {
			t.Fatal(err)
		}
		if err := o.choose(next.Choices); err != nil {
			t.Fatal(err)
		}
		if err := spec.NarrowGrant(o.ceilings(), settled(o.given())); err != nil {
			t.Fatalf("round %d: beyond what is asked: %v", i, err)
		}
		told := map[string]bool{}
		for _, c := range slices.Concat(w.Diff.Added, w.Diff.Widened) {
			told[c.Scope] = true
		}
		for _, p := range settled(o.given()).Permissions {
			held := permissionOf(o.was.held, p.Scope)
			gained := held == nil || spec.Narrow(*held, p) != nil
			if gained != told[p.Scope] {
				t.Fatalf("round %d: %s: gained %t, told %t\nheld  %+v\ngiven %+v\ndiff  %+v", i, p.Scope, gained, told[p.Scope], held, p, w.Diff)
			}
			if held != nil {
				carried++
			}
		}
		if !w.Diff.Widens {
			quiet++
			if err := spec.NarrowGrant(o.was.held, settled(o.given())); err != nil {
				t.Fatalf("round %d: the window says nothing widens: %v", i, err)
			}
		}
	}
	if quiet < rounds/20 || carried < rounds {
		t.Errorf("%d updates that widen nothing and %d scopes carried of %d rounds: the test tries too little", quiet, carried, rounds)
	}
}

// settled is g without the scopes whose segment waits for its conditions: they are not given.
func settled(g spec.Grant) spec.Grant {
	g.Permissions = slices.DeleteFunc(slices.Clone(g.Permissions), func(p spec.Permission) bool {
		return p.Objects == spec.SelectorSegment && p.Segment.Empty()
	})
	return g
}
