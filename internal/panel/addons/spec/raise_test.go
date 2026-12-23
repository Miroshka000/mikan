package spec

import "testing"

// assessed is the assessment of permissions for community.
func assessed(t *testing.T, g Grant) Assessment {
	t.Helper()
	a, err := Assess(g, TierCommunity, false)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// The admin confirms the level of what a change adds or makes another, with the rules of
// combinations over it (Р10): not of a scope left as it was, which he confirmed when he gave it.
func TestRaiseDanger(t *testing.T) {
	low := Permission{Scope: "catalog:read"}
	sens := Permission{Scope: "users:read", Objects: SelectorContacts}
	crit := Permission{Scope: "users:moderate", Objects: SelectorContacts, Limits: map[string]int64{"actions_per_day": 10}}
	critMore := Permission{Scope: "users:moderate", Objects: SelectorContacts, Limits: map[string]int64{"actions_per_day": 20}}
	pii := Permission{Scope: "users:read", Fields: []FieldClass{FieldPii}}
	holder := Permission{Scope: "bot:holder"}
	for _, c := range []struct {
		name          string
		before, after []Permission
		want          Danger
	}{
		{"nothing changes", []Permission{crit}, []Permission{crit}, 0},
		{"a low scope beside a crit one", []Permission{crit}, []Permission{crit, low}, DangerLow},
		{"a sens scope", []Permission{low}, []Permission{low, sens}, DangerSens},
		{"a crit scope", []Permission{low}, []Permission{low, crit}, DangerCrit},
		{"a higher limit of a crit scope", []Permission{crit}, []Permission{critMore}, DangerCrit},
		{"pii of every contact, by K1", []Permission{sens}, []Permission{{Scope: "users:read", Objects: SelectorContacts, Fields: []FieldClass{FieldPii}}}, DangerCrit},
		{"pii beside the bot's holder, by K5", []Permission{holder}, []Permission{holder, pii}, DangerCrit},
	} {
		if got := RaiseDanger(assessed(t, Grant{Permissions: c.before}), assessed(t, Grant{Permissions: c.after})); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// A change of one scope may count another as wider (K2: a segment on a field the addon writes
// itself is all), and the admin confirms that one's level too, in a grant crit already as well.
func TestRaiseDangerOfAScopeTheChangeWidens(t *testing.T) {
	was := AssessedPermission{Permission: Permission{Scope: "users:read"}, Objects: SelectorSegment, Danger: DangerSens}
	now := was
	now.Objects, now.Danger = SelectorAll, DangerCrit
	other := AssessedPermission{Permission: Permission{Scope: "users:create"}, Danger: DangerCrit}
	added := AssessedPermission{Permission: Permission{Scope: "users:write"}, Danger: DangerSens}
	before := Assessment{Danger: DangerCrit, Permissions: []AssessedPermission{was, other}}
	after := Assessment{Danger: DangerCrit, Permissions: []AssessedPermission{now, other, added}}
	if got := RaiseDanger(before, after); got != DangerCrit {
		t.Fatalf("got %v", got)
	}
	// The level of the whole grant counts when the change lifts it by a rule over no permission.
	if got := RaiseDanger(Assessment{Danger: DangerLow}, Assessment{Danger: DangerSens}); got != DangerSens {
		t.Fatalf("the grant lifted: %v", got)
	}
}

// The scope that reads an event of a subscription: by the event's group, or one for the events of
// every other addon.
func TestEventScope(t *testing.T) {
	for name, want := range map[string]string{
		"payment.paid": "events.payments:read", "node.down": "events.nodes:read", "x.acme.crm.deal": "events.x:read", "x.acme.crm.*": "events.x:read",
		"gap": "", "no.such": "",
	} {
		if got := EventScope(name); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}
