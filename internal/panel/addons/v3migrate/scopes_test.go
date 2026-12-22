package v3migrate

import (
	"maps"
	"path"
	"slices"
	"testing"

	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/spec"
	addonspec "mikan/spec/addons"
)

func contract(t *testing.T) *addonspec.Contract {
	t.Helper()
	c, err := addonspec.Load()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// The table of §16.9.1, line by line: whom each scope is over and what it opens beside its own fields.
func TestTheTableIsTheSpecs(t *testing.T) {
	want := map[string][]string{
		"bot":             {"bot:holder{bot_contacts}", "bot:notices{bot_contacts}", "service:read", "catalog:read", "accounts:read{subject}", "alerts:send"},
		"users:read":      {"users:read{subject pii}", "accounts:read{subject}", "devices:read{subject pii}"},
		"users:write":     {"accounts:act{subject}", "accounts:link{subject}"},
		"users:all":       {"users:read{all}"},
		"users:grant":     {"users:grant{all}"},
		"nodes:read":      {"nodes:read"},
		"inbounds:read":   {"inbounds:read"},
		"inbounds:write":  {"inbounds:write"},
		"billing:invoice": {"billing:invoice{subject}", "catalog:read"},
		"events":          {"events.payments:read{all}", "events.users:read{all}", "events.devices:read{all}", "events.nodes:read{all}"},
		"kv":              {},
		"ui":              {},
	}
	for _, r := range rights {
		if got := lines(r.opens); !slices.Equal(got, want[r.name]) {
			t.Errorf("%s opens %q, want %q", r.name, got, want[r.name])
		}
	}
	if len(rights) != len(want) {
		t.Errorf("%d rights, want %d", len(rights), len(want))
	}
}

// The rights are those v2 has, each once.
func TestTheTableHasEveryRightOfV2(t *testing.T) {
	names := make([]string, 0, len(rights))
	for _, r := range rights {
		names = append(names, r.name)
	}
	if want := addons.Permissions; !slices.Equal(slices.Sorted(slices.Values(names)), slices.Sorted(slices.Values(want))) {
		t.Errorf("the table has %q, v2 %q", names, want)
	}
}

// The field v2 of scopes.yaml names the same pairs of a right and a scope, no more and no fewer.
func TestTheTableAgreesWithTheCatalogue(t *testing.T) {
	type pair struct{ right, scope string }
	have := map[pair]bool{}
	for _, r := range rights {
		for _, p := range r.opens {
			have[pair{r.name, p.Scope}] = true
		}
	}
	want := map[pair]bool{}
	scopes := contract(t).Scopes.Scopes
	for _, name := range scopes.Keys {
		for _, right := range scopes.Items[name].V2 {
			want[pair{right, name}] = true
		}
	}
	for p := range have {
		if !want[p] {
			t.Errorf("%s opens %s, scopes.yaml does not say so", p.right, p.scope)
		}
	}
	for p := range want {
		if !have[p] {
			t.Errorf("scopes.yaml gives %s for %s, the table does not", p.scope, p.right)
		}
	}
	if len(want) == 0 {
		t.Error("scopes.yaml names no right of v2")
	}
}

// official/telegram.yaml maps the rights of the official bot to the same permissions, their selectors
// and classes among them, less what it keeps from the bot.
func TestTheTableAgreesWithTheOfficialBot(t *testing.T) {
	c := contract(t)
	excluded := func(scope string) bool {
		return slices.ContainsFunc(c.Telegram.Excluded.Keys, func(pattern string) bool {
			ok, err := path.Match(pattern, scope)
			if err != nil {
				t.Fatal(err)
			}
			return ok
		})
	}
	if !slices.Equal(slices.Sorted(maps.Keys(c.Telegram.V2.Map.Items)), slices.Sorted(slices.Values(c.Telegram.V2.Grant))) {
		t.Errorf("v2.map has %q, v2.grant %q", c.Telegram.V2.Map.Keys, c.Telegram.V2.Grant)
	}
	for right, targets := range c.Telegram.V2.Map.Items {
		var want []string
		for _, to := range targets {
			if _, point := c.Points.Points.Get(to.Scope); point {
				continue // the storage of an addon's own needs no scope
			}
			p := spec.Permission{Scope: to.Scope}
			if len(to.Objects) > 0 {
				p.Objects = spec.Selector(to.Objects[0])
			}
			for _, f := range to.Fields {
				p.Fields = append(p.Fields, spec.FieldClass(f))
			}
			want = append(want, written(spec.Settled(p, spec.TierOfficial)))
		}
		var got []string
		for _, p := range rightsOf(t, right).opens {
			if !excluded(p.Scope) {
				got = append(got, written(spec.Settled(p, spec.TierOfficial)))
			}
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s opens %q for the bot, official/telegram.yaml says %q", right, got, want)
		}
	}
}

func rightsOf(t *testing.T, name string) right {
	t.Helper()
	i := slices.IndexFunc(rights, func(r right) bool { return r.name == name })
	if i < 0 {
		t.Fatalf("the table has no right %s", name)
	}
	return rights[i]
}

// Every permission of the table is one a grant may hold, over whom it names itself: a default would
// follow the catalogue, and no list, range or number is given for the admin.
func TestTheTableHoldsPermissions(t *testing.T) {
	for _, r := range rights {
		if _, err := spec.Assess(spec.Grant{Permissions: r.opens}, spec.TierOfficial, false); err != nil {
			t.Errorf("%s: %v", r.name, err)
		}
		for _, p := range r.opens {
			if p.Objects == "" && len(spec.Scopes[p.Scope].Objects) > 0 {
				t.Errorf("%s: %s leaves its selector to the default", r.name, p.Scope)
			}
			if len(p.Limits)+len(p.Lists)+len(p.Ranges)+len(p.Refs) > 0 || !p.Segment.Empty() {
				t.Errorf("%s: %+v sets what the admin sets", r.name, p)
			}
		}
	}
}
