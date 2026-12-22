package spec

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
)

// written is a permission in one line: whom it is over, its classes, refs and segment in braces,
// then its numbers.
func written(p Permission) string {
	in := []string{string(p.Objects)}
	for _, f := range p.Fields {
		in = append(in, string(f))
	}
	in = append(in, p.Refs...)
	if !p.Segment.Empty() {
		in = append(in, fmt.Sprint(p.Segment.Tariffs))
	}
	out := p.Scope + "{" + strings.TrimSpace(strings.Join(in, " ")) + "}"
	for _, name := range slices.Sorted(maps.Keys(p.Limits)) {
		out += fmt.Sprintf(" %s=%d", name, p.Limits[name])
	}
	if len(p.Lists)+len(p.Ranges) > 0 {
		out += fmt.Sprint(" picked ", p.Lists, p.Ranges)
	}
	return out
}

func withFields(p Permission, fields ...FieldClass) Permission {
	p.Fields = fields
	return p
}

// What is given without the admin is no wider than what is asked, nor than the ceiling (§16.7),
// and it names its selector and its numbers, as a grant has to. A scope not given just as asked is
// told apart.
func TestCap(t *testing.T) {
	subject, contacts, all := perm("users:read", SelectorSubject), perm("users:read", SelectorContacts), perm("users:read", SelectorAll)
	segment := func(tariffs ...int64) Permission {
		return withSegment(perm("users:read", SelectorSegment), Segment{Tariffs: tariffs})
	}
	holder := func(limit int64) Permission {
		return withLimits(perm("bot:holder", ""), map[string]int64{"messages_per_day": limit})
	}
	refs := func(refs ...string) Permission { return Permission{Scope: "events.x:read", Refs: refs} }
	cases := []struct {
		name    string
		asked   Permission
		ceiling []Permission
		want    string // "" for nothing
		short   bool   // the scope is not given as it is asked
	}{
		{"as wide as the ceiling", withFields(subject, FieldPii), []Permission{withFields(subject, FieldPii)}, "users:read{subject pii}", false},
		{"below the ceiling", subject, []Permission{withFields(all, FieldPii)}, "users:read{subject}", false},
		{"the default selector is written out", perm("users:read", ""), []Permission{subject}, "users:read{subject}", false},
		{"a scope without objects", perm("service:read", ""), []Permission{perm("service:read", "")}, "service:read{}", false},

		{"all asked, the subject allowed", all, []Permission{subject}, "users:read{subject}", true},
		{"contacts are no subject", contacts, []Permission{subject}, "", true},
		{"the subject is no contact", subject, []Permission{contacts}, "", true},
		{"a class the ceiling does not have", withFields(subject, FieldPii), []Permission{subject}, "users:read{subject}", true},
		{"a class nobody asks", subject, []Permission{withFields(subject, FieldPii)}, "users:read{subject}", false},
		{"another scope", subject, []Permission{perm("devices:read", SelectorAll)}, "", true},
		{"no ceiling", subject, nil, "", true},
		{"an unknown scope", perm("users:rule", ""), []Permission{perm("users:rule", "")}, "", true},
		{"a selector the scope does not have", perm("accounts:read", SelectorAll), []Permission{perm("accounts:read", SelectorAll)}, "", true},

		{"no number asked, none allowed: the default", perm("bot:holder", ""), []Permission{perm("bot:holder", "")},
			"bot:holder{bot_contacts} messages_per_day=1000", false},
		{"a number below the default", holder(10), []Permission{perm("bot:holder", "")}, "bot:holder{bot_contacts} messages_per_day=10", false},
		{"a number above the default", holder(5000), []Permission{perm("bot:holder", "")}, "bot:holder{bot_contacts} messages_per_day=1000", true},
		{"a ceiling with a number", perm("bot:holder", ""), []Permission{holder(50)}, "bot:holder{bot_contacts} messages_per_day=50", true},
		{"a number both name", holder(5000), []Permission{holder(5000)}, "bot:holder{bot_contacts} messages_per_day=5000", false},
		{"a budget that does not bind the tier", withLimits(perm("accounts:link", ""), map[string]int64{"transfers_per_day": 5}),
			[]Permission{perm("accounts:link", "")}, "accounts:link{subject}", false},

		// The admin sets the conditions of a segment, and without them it is every subscription (Р7).
		{"a segment without conditions", segment(), []Permission{all}, "", true},
		{"a segment with conditions", segment(3), []Permission{all}, "users:read{segment [3]}", false},
		{"all asked, a segment allowed", all, []Permission{segment(3)}, "users:read{segment [3]}", true},
		{"the narrower of two segments", segment(3, 5), []Permission{segment(3)}, "users:read{segment [3]}", true},
		{"a segment of the allowed one", segment(3), []Permission{segment(3, 5)}, "users:read{segment [3]}", false},
		{"segments apart", segment(3), []Permission{segment(5)}, "", true},

		{"refs of both", refs("acme/a", "acme/b"), []Permission{refs("acme/b", "acme/c")}, "events.x:read{refs acme/b}", true},
		{"no ref of both", refs("acme/a"), []Permission{refs("acme/c")}, "", true},

		// The admin picks tariffs and prices, so no one gives them for him.
		{"a list", withTariffs(3), []Permission{withTariffs(3, 5)}, "users:create{} users_per_day=0", true},
		{"a range", withPrices(rub(1, 2)), []Permission{withPrices(rub(1, 2))}, "catalog:write{own} changes_per_day=0", true},
		{"a scope the admin has yet to pick for", perm("users:create", ""), []Permission{perm("users:create", "")},
			"users:create{} users_per_day=0", false},

		// A scope the ceiling names twice may be held one way or the other: the two together would open
		// personal data of every subscriber, which neither does (§4.1).
		{"never two ceilings at once", withFields(all, FieldPii), []Permission{withFields(subject, FieldPii), all}, "users:read{subject pii}", true},
		{"the ceiling that covers", all, []Permission{withFields(subject, FieldPii), all}, "users:read{all}", false},
		{"the wider of two", withFields(all, FieldPii), []Permission{subject, all}, "users:read{all}", true},
		{"the wider of two, whatever the order", withFields(all, FieldPii), []Permission{all, subject}, "users:read{all}", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			granted, short := Cap([]Permission{tc.asked}, tc.ceiling, TierOfficial)
			got := ""
			if len(granted) > 0 {
				got = written(granted[0])
			}
			if got != tc.want || len(granted) > 1 {
				t.Errorf("given %q, want %q", got, tc.want)
			}
			if tc.short != slices.Equal(short, []string{tc.asked.Scope}) || !tc.short && len(short) > 0 {
				t.Errorf("not as asked: %q, want it told: %t", short, tc.short)
			}
		})
	}
}

// Each permission is taken by itself, in the order asked, and the numbers are those of the tier.
func TestCapTakesEachPermissionByItself(t *testing.T) {
	asked := []Permission{perm("accounts:link", ""), perm("users:write", SelectorAll), perm("bot:holder", "")}
	ceiling := []Permission{perm("bot:holder", ""), perm("accounts:link", "")}
	for tier, want := range map[Tier]string{
		TierOfficial:  "accounts:link{subject}, bot:holder{bot_contacts} messages_per_day=1000",
		TierCommunity: "accounts:link{subject} transfers_per_day=0, bot:holder{bot_contacts} messages_per_day=1000",
	} {
		granted, short := Cap(asked, ceiling, tier)
		lines := make([]string, len(granted))
		for i, p := range granted {
			lines[i] = written(p)
		}
		if got := strings.Join(lines, ", "); got != want {
			t.Errorf("%s: given %s, want %s", tier, got, want)
		}
		if !slices.Equal(short, []string{"users:write"}) {
			t.Errorf("%s: not as asked: %q", tier, short)
		}
	}
}

// What is given shares no memory a caller may write to with the ceiling, which is one for all.
func TestCapDoesNotGiveTheCeilingItself(t *testing.T) {
	ceiling := []Permission{withFields(perm("users:read", SelectorAll), FieldPii), withLimits(perm("bot:holder", ""), map[string]int64{"messages_per_day": 7})}
	asked := slices.Clone(ceiling)
	granted, _ := Cap(asked, ceiling, TierOfficial)
	if len(granted) != 2 {
		t.Fatalf("given %d", len(granted))
	}
	granted[0].Fields[0] = FieldCredential
	granted[1].Limits["messages_per_day"] = 100000
	if ceiling[0].Fields[0] != FieldPii || ceiling[1].Limits["messages_per_day"] != 7 {
		t.Errorf("the ceiling became %s, %s", written(ceiling[0]), written(ceiling[1]))
	}
}

// ways are permissions of a scope apart in everything one may ask: each selector, a segment of
// tariffs at each of them, with and without the classes, with no number, zero and the most.
func ways(s Scope) []Permission {
	objects := []Permission{{Scope: s.Name}}
	for _, o := range s.Objects {
		switch o {
		case SelectorSegment:
			for _, tariffs := range [][]int64{nil, {3}, {5}, {3, 5}} {
				objects = append(objects, Permission{Scope: s.Name, Objects: o, Segment: Segment{Tariffs: tariffs}})
			}
		case SelectorRefs:
			objects = append(objects, Permission{Scope: s.Name, Refs: []string{"acme/a"}}, Permission{Scope: s.Name, Refs: []string{"acme/a", "acme/b"}})
		default:
			objects = append(objects, Permission{Scope: s.Name, Objects: o})
		}
	}
	var out []Permission
	for _, p := range objects {
		for _, fields := range [][]FieldClass{nil, s.OptionalFields} {
			for _, numbers := range []string{"none", "zero", "most"} {
				p := p
				p.Fields, p.Limits = fields, nil
				for _, l := range s.Limits {
					if numbers == "none" || !l.Max.Set {
						continue
					}
					n := l.Max.N
					if numbers == "zero" {
						n = 0
					}
					if p.Limits == nil {
						p.Limits = map[string]int64{}
					}
					p.Limits[l.Name] = n
				}
				out = append(out, p)
				if len(s.Limits) == 0 {
					break
				}
			}
			if len(s.OptionalFields) == 0 {
				break
			}
		}
	}
	return out
}

// below says whether a is b or narrower for the tier, worked out apart from Narrow, which Cap goes by.
func below(a, b Permission, tier Tier) bool {
	s := Scopes[a.Scope]
	objects := func(p Permission) Selector {
		if p.Objects == "" {
			return s.DefaultObjects
		}
		return p.Objects
	}
	number := func(p Permission, l ScopeLimit) int64 {
		if n, ok := p.Limits[l.Name]; ok {
			return n
		}
		return l.Default.N // every budget with a number has its default in scopes.yaml
	}
	if objects(a) == SelectorSegment && len(a.Segment.Tariffs) == 0 {
		return false // it is every subscription
	}
	within := objects(a) == objects(b) || objects(b) == SelectorAll
	if objects(a) == SelectorSegment && objects(b) == SelectorSegment && len(b.Segment.Tariffs) > 0 {
		within = subset(a.Segment.Tariffs, b.Segment.Tariffs)
	}
	for _, l := range s.Limits {
		// A budget of other tiers holds nothing back here, whatever its number.
		if len(l.Tiers) == 0 || slices.Contains(l.Tiers, tier) {
			within = within && number(a, l) <= number(b, l)
		}
	}
	return within && a.Scope == b.Scope && subset(a.Fields, b.Fields) && subset(a.Refs, b.Refs) && (len(a.Refs) > 0) == (len(b.Refs) > 0)
}

func subset[T comparable](a, b []T) bool {
	for _, v := range a {
		if !slices.Contains(b, v) {
			return false
		}
	}
	return true
}

// Over every scope and every way to ask it and to bound it: what is given is below both, it is what
// is asked whenever the ceiling covers that, and nothing wider was to be had.
func TestCapIsTheWidestBelowBoth(t *testing.T) {
	seen := map[string]bool{}
	for _, name := range ScopeNames {
		s := Scopes[name]
		// Scopes alike in what may be asked behave alike.
		shape := fmt.Sprint(s.Objects, s.DefaultObjects, s.OptionalFields, s.Limits)
		if seen[shape] {
			continue
		}
		seen[shape] = true
		all := ways(s)
		for _, asked := range all {
			for _, ceiling := range all {
				for _, tier := range []Tier{TierOfficial, TierCommunity} {
					checkCap(t, asked, ceiling, tier, all)
				}
			}
		}
	}
	if len(seen) < 10 {
		t.Errorf("%d kinds of scopes", len(seen))
	}
}

func checkCap(t *testing.T, asked, ceiling Permission, tier Tier, all []Permission) {
	t.Helper()
	at := fmt.Sprintf("%s: %s under %s", tier, written(asked), written(ceiling))
	granted, short := Cap([]Permission{asked}, []Permission{ceiling}, tier)
	covered := below(asked, ceiling, tier)
	if covered == (len(short) > 0) {
		t.Fatalf("%s: covered %t, told short %q", at, covered, short)
	}
	// had is what could be given: the conditions of a segment are those asked or allowed, as nobody
	// else has any to set.
	had := func(p Permission) bool {
		set := p.Segment.Empty() || slices.Equal(p.Segment.Tariffs, asked.Segment.Tariffs) || slices.Equal(p.Segment.Tariffs, ceiling.Segment.Tariffs)
		return set && below(p, asked, tier) && below(p, ceiling, tier)
	}
	if len(granted) == 0 {
		if i := slices.IndexFunc(all, had); i >= 0 {
			t.Fatalf("%s: nothing given, %s was to be had", at, written(all[i]))
		}
		return
	}
	given := granted[0]
	if !below(given, asked, tier) || !below(given, ceiling, tier) {
		t.Fatalf("%s: given %s", at, written(given))
	}
	if covered && !below(asked, given, tier) {
		t.Fatalf("%s: given less, %s", at, written(given))
	}
	for _, p := range all {
		if had(p) && !below(p, given, tier) {
			t.Fatalf("%s: given %s, %s was to be had", at, written(given), written(p))
		}
	}
	if given.Objects == "" && len(Scopes[given.Scope].Objects) > 0 {
		t.Fatalf("%s: the selector is left to the default", at)
	}
	for _, l := range Scopes[given.Scope].Limits {
		if _, named := given.Limits[l.Name]; named != (l.Default.Set && limitBinds(l, tier)) {
			t.Fatalf("%s: a number of %s: %t", at, l.Name, named)
		}
	}
}
