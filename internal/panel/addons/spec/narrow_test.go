package spec

import (
	"strings"
	"testing"
)

func perm(scope string, objects Selector) Permission {
	return Permission{Scope: scope, Objects: objects}
}

func withSegment(p Permission, s Segment) Permission {
	p.Segment = s
	return p
}

func withLimits(p Permission, limits map[string]int64) Permission {
	p.Limits = limits
	return p
}

func withTariffs(ids ...int64) Permission {
	return Permission{Scope: "users:create", Lists: map[string][]int64{"tariffs": ids}}
}

func withPrices(ranges ...PriceRange) Permission {
	return Permission{Scope: "catalog:write", Ranges: map[string][]PriceRange{"price_per_30d_bounds": ranges}}
}

func rub(lo, hi int64) PriceRange { return PriceRange{Currency: "RUB", Min: lo, Max: hi} }

// The narrowings the admin makes without a password (Р10, §4.9) and at consent (§4.8).
func TestNarrowAllows(t *testing.T) {
	vip := Segment{Tariffs: []int64{3, 5}}
	cases := []struct {
		name          string
		asked, chosen Permission
	}{
		{"the same", perm("users:read", SelectorContacts), perm("users:read", SelectorContacts)},
		{"the default selector is the scope's default", perm("users:read", ""), perm("users:read", SelectorSubject)},
		{"a scope without selectors", perm("catalog:read", ""), perm("catalog:read", "")},
		{"all to segment", perm("users:read", SelectorAll), withSegment(perm("users:read", SelectorSegment), vip)},
		{"all to own", perm("users:read", SelectorAll), perm("users:read", SelectorOwn)},
		{"all to subject", perm("users:read", SelectorAll), perm("users:read", SelectorSubject)},
		{"all to event", perm("users:grant", SelectorAll), perm("users:grant", SelectorEvent)},
		{"the admin sets the asked segment", perm("users:read", SelectorSegment), withSegment(perm("users:read", SelectorSegment), vip)},
		{"a segment with fewer values", withSegment(perm("users:read", SelectorSegment), vip),
			withSegment(perm("users:read", SelectorSegment), Segment{Tariffs: []int64{3}})},
		{"a segment with one more list", withSegment(perm("users:read", SelectorSegment), vip),
			withSegment(perm("users:read", SelectorSegment), Segment{Tariffs: []int64{5}, Tags: []string{"gold"}})},
		{"a segment keeps the annotation", withSegment(perm("users:read", SelectorSegment), Segment{Annotations: map[string]string{"x.acme.vip": "1"}}),
			withSegment(perm("users:read", SelectorSegment), Segment{Annotations: map[string]string{"x.acme.vip": "1", "x.acme.paid": "yes"}})},
		{"a field class dropped", Permission{Scope: "users:read", Objects: SelectorAll, Fields: []FieldClass{FieldPii}}, perm("users:read", SelectorAll)},
		{"fewer refs", Permission{Scope: "events.x:read", Refs: []string{"acme/a", "acme/b"}}, Permission{Scope: "events.x:read", Refs: []string{"acme/b"}}},
		{"a limit lower", withLimits(perm("users:grant", SelectorContacts), map[string]int64{"days_per_day": 300}),
			withLimits(perm("users:grant", SelectorContacts), map[string]int64{"days_per_day": 100})},
		{"a limit down to zero", withLimits(perm("users:grant", ""), map[string]int64{"days_per_day": 300}),
			withLimits(perm("users:grant", ""), map[string]int64{"days_per_day": 0})},
		{"a limit left out closes the operation", withLimits(perm("users:grant", ""), map[string]int64{"days_per_day": 300}), perm("users:grant", "")},
		{"a subset of the list", withTariffs(3, 5), withTariffs(5)},
		{"the list emptied", withTariffs(3, 5), withTariffs()},
		{"a range inside", withPrices(rub(100, 500)), withPrices(rub(200, 400))},
		{"a range of a point", withPrices(rub(100, 500)), withPrices(rub(500, 500))},
		{"a currency dropped", withPrices(rub(100, 500), PriceRange{Currency: "USD", Min: 1, Max: 9}), withPrices(rub(100, 500))},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := Narrow(tc.asked, tc.chosen); err != nil {
				t.Errorf("refused: %v", err)
			}
		})
	}
}

// What would widen a grant without a password if Narrow let it through (§11 of the plan).
func TestNarrowRefuses(t *testing.T) {
	tariff3 := Segment{Tariffs: []int64{3}}
	cases := []struct {
		name          string
		asked, chosen Permission
		want          string
	}{
		{"segment to all", withSegment(perm("users:read", SelectorSegment), tariff3), perm("users:read", SelectorAll), "beyond"},
		{"contacts to own", perm("users:read", SelectorContacts), perm("users:read", SelectorOwn), "beyond"},
		{"subject to contacts", perm("users:read", SelectorSubject), perm("users:read", SelectorContacts), "beyond"},
		// A notice of the subscriber's own act and the admin's slot open the subject without
		// making a contact (§4.7, §7.5): a payer who wrote 200 days ago is no contact of a 30-day
		// window, but is the subject for 10 minutes after paying.
		{"contacts to subject", perm("users:read", SelectorContacts), perm("users:read", SelectorSubject), "beyond"},
		{"own to subject", perm("users:read", SelectorOwn), perm("users:read", SelectorSubject), "beyond"},
		{"segment to subject", withSegment(perm("users:read", SelectorSegment), tariff3), perm("users:read", SelectorSubject), "beyond"},
		{"event to subject", perm("users:grant", SelectorEvent), perm("users:grant", SelectorSubject), "beyond"},
		{"a selector the scope does not allow", perm("users:write", SelectorAll), perm("users:write", SelectorContacts), "not allowed"},
		{"another scope", perm("users:read", SelectorAll), perm("devices:read", SelectorAll), "scope"},
		{"an empty segment {}", perm("users:read", SelectorAll), withSegment(perm("users:read", SelectorSegment), Segment{}), "empty"},
		{`an empty segment {"tariffs": []}`, perm("users:read", SelectorAll),
			withSegment(perm("users:read", SelectorSegment), Segment{Tariffs: []int64{}}), "empty"},
		{"a segment with more values", withSegment(perm("users:read", SelectorSegment), tariff3),
			withSegment(perm("users:read", SelectorSegment), Segment{Tariffs: []int64{3, 5}}), "beyond"},
		{"a segment without one of the lists", withSegment(perm("users:read", SelectorSegment), Segment{Tariffs: []int64{3}, Tags: []string{"vip"}}),
			withSegment(perm("users:read", SelectorSegment), tariff3), "beyond"},
		{"a segment with another annotation value", withSegment(perm("users:read", SelectorSegment), Segment{Annotations: map[string]string{"x.acme.vip": "1"}}),
			withSegment(perm("users:read", SelectorSegment), Segment{Annotations: map[string]string{"x.acme.vip": "2"}}), "beyond"},
		{"a predicate without objects segment", perm("users:read", SelectorAll), withSegment(perm("users:read", SelectorAll), tariff3), "segment"},
		{"a field class added", perm("users:read", SelectorAll), Permission{Scope: "users:read", Objects: SelectorAll, Fields: []FieldClass{FieldPii}}, "pii"},
		{"a ref added", Permission{Scope: "events.x:read", Refs: []string{"acme/a"}}, Permission{Scope: "events.x:read", Refs: []string{"acme/a", "acme/b"}}, "acme/b"},
		{"no ref left", Permission{Scope: "events.x:read", Refs: []string{"acme/a"}}, Permission{Scope: "events.x:read"}, "refs"},
		{"a limit higher", withLimits(perm("users:grant", ""), map[string]int64{"days_per_day": 300}),
			withLimits(perm("users:grant", ""), map[string]int64{"days_per_day": 301}), "days_per_day"},
		{"a limit the ceiling has no number for", perm("users:grant", ""), withLimits(perm("users:grant", ""), map[string]int64{"days_per_day": 1}), "days_per_day"},
		{"a negative limit", withLimits(perm("users:grant", ""), map[string]int64{"days_per_day": 300}),
			withLimits(perm("users:grant", ""), map[string]int64{"days_per_day": -1}), "days_per_day"},
		{"a new tariff in the list", withTariffs(3, 5), withTariffs(3, 7), "7"},
		{"a list the ceiling does not have", perm("users:create", ""), withTariffs(3), "3"},
		{"a range wider below", withPrices(rub(100, 500)), withPrices(rub(50, 500)), "RUB"},
		{"a range wider above", withPrices(rub(100, 500)), withPrices(rub(100, 600)), "RUB"},
		{"a new currency", withPrices(rub(100, 500)), withPrices(PriceRange{Currency: "USD", Min: 1, Max: 2}), "USD"},
		{"an inverted range", withPrices(rub(100, 500)), withPrices(rub(400, 200)), "RUB"},
		{"a currency twice", withPrices(rub(100, 500)), withPrices(rub(100, 200), rub(300, 400)), "RUB"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := Narrow(tc.asked, tc.chosen)
			if err == nil {
				t.Fatal("allowed")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not name %q", err, tc.want)
			}
		})
	}
}

// A grant narrows by its permissions and its contacts window; the admin can leave a scope
// out, but not add one or widen the window (§4.8, §4.9).
func TestNarrowGrant(t *testing.T) {
	asked := Grant{ContactsWindowDays: 365, Permissions: []Permission{
		perm("users:read", SelectorAll),
		withLimits(perm("users:grant", SelectorContacts), map[string]int64{"days_per_day": 300})}}
	allowed := map[string]Grant{
		"the same":           asked,
		"a smaller window":   {ContactsWindowDays: 30, Permissions: asked.Permissions},
		"a scope left out":   {ContactsWindowDays: 365, Permissions: asked.Permissions[:1]},
		"a narrower objects": {ContactsWindowDays: 365, Permissions: []Permission{perm("users:read", SelectorContacts)}},
	}
	for name, chosen := range allowed {
		if err := NarrowGrant(asked, chosen); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	refused := map[string]Grant{
		"a larger window":      {ContactsWindowDays: 366, Permissions: asked.Permissions},
		"no window":            {ContactsWindowDays: 0, Permissions: asked.Permissions},
		"a scope not asked":    {ContactsWindowDays: 365, Permissions: append(asked.Permissions[:1:1], perm("devices:read", SelectorSubject))},
		"a scope twice":        {ContactsWindowDays: 365, Permissions: []Permission{perm("users:read", SelectorSubject), perm("users:read", SelectorSubject)}},
		"a permission widened": {ContactsWindowDays: 365, Permissions: []Permission{perm("users:grant", SelectorAll)}},
	}
	for name, chosen := range refused {
		if err := NarrowGrant(asked, chosen); err == nil {
			t.Errorf("%s: allowed", name)
		}
	}
}

// NarrowGrant holds chosen to the numbers asked carries. At consent the manifest's permissions
// go through WithDefaults first, or a number the admin keeps at its default has none asked; on
// a change the grant is asked as it is, so a limit it closed is not opened again to its default
// without a password (§4.6, Р10).
func TestNarrowGrantTakesFinalNumbers(t *testing.T) {
	manifest := Grant{ContactsWindowDays: 30, Permissions: []Permission{{Scope: "users:moderate"}}}
	atDefault := Grant{ContactsWindowDays: 30, Permissions: []Permission{WithDefaults(manifest.Permissions[0], TierCommunity)}}
	if err := NarrowGrant(manifest, atDefault); err == nil {
		t.Error("the manifest as it asks: allowed")
	}
	if err := NarrowGrant(atDefault, atDefault); err != nil {
		t.Errorf("the manifest through WithDefaults: %v", err)
	}
	closed := Grant{ContactsWindowDays: 30, Permissions: []Permission{withLimits(perm("users:moderate", ""), map[string]int64{})}}
	if err := NarrowGrant(closed, atDefault); err == nil {
		t.Error("a closed limit opened to its default: allowed")
	}
}

// What the admin does not choose stays as asked: a grant with a host, a secret, a
// contribution or another runtime the manifest does not have is no narrowing.
func TestNarrowGrantKeepsWhatTheAdminDoesNotChoose(t *testing.T) {
	asked := referralsGrant()
	refused := map[string]func(*Grant){
		"an egress host":       func(g *Grant) { g.Egress = append(g.Egress, EgressRule{Host: "evil.example", Ports: []int{443}}) },
		"a secret by value":    func(g *Grant) { g.Secrets[0].Delivery = DeliveryValue },
		"a secret by hmac":     func(g *Grant) { g.Secrets[0].Delivery = "hmac" },
		"a contribution":       func(g *Grant) { g.Contributes = append(g.Contributes, "bot.holder") },
		"a link host":          func(g *Grant) { g.LinkHosts = append(g.LinkHosts, "evil.example") },
		"another image":        func(g *Grant) { g.Runtime.Image = "ghcr.io/evil/bot" },
		"another publisher":    func(g *Grant) { g.PublisherFP = "SHA256:Zz9" },
		"a payment host":       func(g *Grant) { g.Payment.API = []string{"evil.example"} },
		"a payment capability": func(g *Grant) { g.Payment.Capabilities = []string{"telegram_buyer"} },
		"a settings host":      func(g *Grant) { g.SettingsExtensions = []string{ExtensionEgress} },
	}
	for name, change := range refused {
		chosen := referralsGrant()
		change(&chosen)
		if err := NarrowGrant(asked, chosen); err == nil {
			t.Errorf("%s: allowed", name)
		}
	}
	narrower := referralsGrant()
	narrower.Egress, narrower.Contributes = nil, narrower.Contributes[:1]
	if err := NarrowGrant(asked, narrower); err != nil {
		t.Errorf("less of what the manifest asks: %v", err)
	}
}
