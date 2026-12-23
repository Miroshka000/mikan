package v3auth_test

import (
	"errors"
	"maps"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
)

// editMore are the permissions of the addon of the tests below besides offerPermissions.
const editMore = `,
	{"scope": "catalog:read", "optional": true},
	{"scope": "catalog:write", "objects": "all", "optional": true, "limits": {"changes_per_day": 10}, "why": {"en": "Set the prices"}},
	{"scope": "traffic:read", "objects": "all", "optional": true, "why": {"en": "Count the traffic"}},
	{"scope": "bot:holder", "optional": true, "why": {"en": "Hold the bot"}}`

// editLink is a scope of official and verified addons, or of the admin's own in developer mode.
const editLink = `, {"scope": "users.link:read", "optional": true, "why": {"en": "Show the links"}}`

// editTariffs are the tariffs of the panel in the tests below.
var editTariffs = []int64{3, 5}

// editGrant is the grant the tests below edit, at rev 7: less than the manifest asks of each scope.
func editGrant() *v3auth.GrantRecord {
	return &v3auth.GrantRecord{Slot: v3auth.SlotCurrent, Rev: 7, State: v3auth.GrantActive, ContactsWindowDays: 20,
		Permissions: addonauth.Grant{
			"users:read":           {Objects: []addonauth.Selector{addonauth.SelectorSubject}},
			"users:moderate":       {Objects: []addonauth.Selector{addonauth.SelectorContacts}, Limits: map[string]int64{"actions_per_day": 10}},
			"users:create":         {Limits: map[string]int64{"users_per_day": 2}},
			"catalog:write":        {Objects: []addonauth.Selector{addonauth.SelectorOwn}, Limits: map[string]int64{"changes_per_day": 5}},
			"events.payments:read": {Objects: []addonauth.Selector{addonauth.SelectorContacts}},
		},
		Allowlists:     map[string]map[string][]int64{"users:create": {"tariffs": {3}}},
		Ranges:         map[string]map[string]v3auth.PriceRanges{"catalog:write": {"price_per_30d_bounds": {"RUB": {Min: 100, Max: 200}}}},
		Segments:       map[string]v3auth.Segment{},
		Events:         []string{"payment.paid", "payment.refunded"},
		DeniedOptional: []string{"bot:holder", "catalog:read", "traffic:read"}}
}

// editInstall is the installation of tier with grant.
func editInstall(tier addonauth.Tier, grant *v3auth.GrantRecord) v3auth.Install {
	return v3auth.Install{IID: "subs", Ref: "acme/subs", Tier: tier, Grant: grant}
}

func terms(t *testing.T, inst v3auth.Install, body []byte, devUntil time.Time) *v3auth.GrantTerms {
	t.Helper()
	got, err := v3auth.TermsOf(inst, body, devUntil)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// editTerms are the terms of editGrant by the manifest of editMore.
func editTerms(t *testing.T) *v3auth.GrantTerms {
	t.Helper()
	return terms(t, editInstall(addonauth.TierCommunity, editGrant()), offerManifest(t, false, editMore), time.Time{})
}

func scopeEdit(scope string, e v3auth.ScopeEdit) v3auth.GrantEdit {
	return v3auth.GrantEdit{Scopes: map[string]v3auth.ScopeEdit{scope: e}}
}

// Whatever gives less than the grant holds is a narrowing, which asks for no password (§4.9, Р10),
// and leaves the scopes it does not name as they were, to the letter: an approved update narrows
// along by their form.
func TestEditNarrows(t *testing.T) {
	limit := func(n int64) map[string]int64 { return map[string]int64{"actions_per_day": n} }
	for name, c := range map[string]struct {
		edit  v3auth.GrantEdit
		scope string
		check func(c v3auth.Change) bool
	}{
		"a lower limit": {scopeEdit("users:moderate", v3auth.ScopeEdit{Limits: limit(4)}), "users:moderate",
			func(c v3auth.Change) bool { return c.Permissions["users:moderate"].Limits["actions_per_day"] == 4 }},
		"no actions at all": {scopeEdit("users:moderate", v3auth.ScopeEdit{Limits: limit(0)}), "users:moderate",
			func(c v3auth.Change) bool { return c.Permissions["users:moderate"].Limits["actions_per_day"] == 0 }},
		"no tariff": {scopeEdit("users:create", v3auth.ScopeEdit{Lists: map[string][]int64{"tariffs": {}}}), "users:create",
			func(c v3auth.Change) bool { return len(c.Allowlists["users:create"]["tariffs"]) == 0 }},
		"a range inside": {scopeEdit("catalog:write", v3auth.ScopeEdit{Ranges: map[string]v3auth.PriceRanges{"price_per_30d_bounds": {"RUB": {Min: 150, Max: 200}}}}),
			"catalog:write", func(c v3auth.Change) bool { return c.Ranges["catalog:write"]["price_per_30d_bounds"]["RUB"].Min == 150 }},
		"no price": {scopeEdit("catalog:write", v3auth.ScopeEdit{Ranges: map[string]v3auth.PriceRanges{"price_per_30d_bounds": {}}}),
			"catalog:write", func(c v3auth.Change) bool { return len(c.Ranges["catalog:write"]["price_per_30d_bounds"]) == 0 }},
		"a shorter window": {v3auth.GrantEdit{ContactsWindowDays: 7}, "", func(c v3auth.Change) bool { return c.ContactsWindowDays == 7 }},
	} {
		got, err := editTerms(t).Edit(c.edit, nil)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if got.Widens || got.Danger != 0 || len(got.Change.Told) != 1 || !c.check(got.Change) || got.Change.BaseRev != 7 {
			t.Errorf("%s: %+v", name, got)
		}
		was := editGrant()
		for scope, p := range got.Change.Permissions {
			if scope != c.scope && !reflect.DeepEqual(p, was.Permissions[scope]) {
				t.Errorf("%s: %s became %+v", name, scope, p)
			}
		}
		if len(got.Change.Permissions) != len(was.Permissions) {
			t.Errorf("%s: %d scopes", name, len(got.Change.Permissions))
		}
	}
}

// A scope taken away goes with its budgets and the events it reads (§4.9, §7.1). The admin may take
// any away, those the addon says it does not work without as well.
func TestEditTakesAway(t *testing.T) {
	got, err := editTerms(t).Edit(v3auth.GrantEdit{Take: []string{"events.payments:read", "users:create", "catalog:write", "users:read"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	c := got.Change
	if got.Widens || got.Danger != 0 || !slices.Equal(slices.Collect(maps.Keys(c.Permissions)), []string{"users:moderate"}) || len(c.Allowlists) != 0 || len(c.Ranges) != 0 {
		t.Errorf("edited %+v", got)
	}
	if c.Events == nil || len(c.Events) != 0 {
		t.Errorf("events %#v, want none", c.Events)
	}
	narrowed, _, err := v3auth.Narrowed(*editGrant(), nil, c)
	if err != nil || len(narrowed.Events) != 0 || !slices.Contains(narrowed.DeniedOptional, "users:read") {
		t.Errorf("narrowed %+v, %v", narrowed, err)
	}
	if len(c.Told) != 4 {
		t.Errorf("told %q", c.Told)
	}
	if kept, err := editTerms(t).Edit(v3auth.GrantEdit{Take: []string{"users:create"}}, nil); err != nil || kept.Change.Events != nil {
		t.Errorf("events %q of a grant that reads them as before, %v", kept.Change.Events, err)
	}
}

// What gives more takes the level of the scope as it becomes (Р10), and is held to what the
// manifest asks (§4.8): a tariff is one the panel has, a price any in its currencies.
func TestEditRaises(t *testing.T) {
	for name, c := range map[string]struct {
		edit   v3auth.GrantEdit
		danger spec.Danger
		check  func(c v3auth.Change) bool
	}{
		"a limit the manifest asks": {scopeEdit("users:moderate", v3auth.ScopeEdit{Limits: map[string]int64{"actions_per_day": 20}}), spec.DangerCrit,
			func(c v3auth.Change) bool { return c.Permissions["users:moderate"].Limits["actions_per_day"] == 20 }},
		"another tariff": {scopeEdit("users:create", v3auth.ScopeEdit{Lists: map[string][]int64{"tariffs": {5, 3, 5}}}), spec.DangerCrit,
			func(c v3auth.Change) bool {
				return slices.Equal(c.Allowlists["users:create"]["tariffs"], []int64{3, 5})
			}},
		"a wider range": {scopeEdit("catalog:write", v3auth.ScopeEdit{Ranges: map[string]v3auth.PriceRanges{"price_per_30d_bounds": {"RUB": {Min: 100, Max: 900}, "XTR": {Min: 1, Max: 9}}}}),
			spec.DangerCrit, func(c v3auth.Change) bool { return c.Ranges["catalog:write"]["price_per_30d_bounds"]["XTR"].Max == 9 }},
		"a scope he denied": {scopeEdit("catalog:read", v3auth.ScopeEdit{}), spec.DangerLow,
			func(c v3auth.Change) bool { _, given := c.Permissions["catalog:read"]; return given }},
		"a scope he denied, narrower": {scopeEdit("traffic:read", v3auth.ScopeEdit{Objects: spec.SelectorSegment, Segment: &spec.Segment{Tariffs: []int64{5, 3}}}), spec.DangerSens,
			func(c v3auth.Change) bool { return slices.Equal(c.Segments["traffic:read"].Tariffs, []int64{3, 5}) }},
		"a longer window": {v3auth.GrantEdit{ContactsWindowDays: 30}, spec.DangerCrit,
			func(c v3auth.Change) bool { return c.ContactsWindowDays == 30 }},
	} {
		got, err := editTerms(t).Edit(c.edit, editTariffs)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if !got.Widens || got.Danger != c.danger || got.Nothing() || !c.check(got.Change) {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

// Of an edit that gives and takes at once the admin confirms what it gives: less of a crit scope
// is no reason for his password (Р10).
func TestEditConfirmsWhatItGives(t *testing.T) {
	edit := v3auth.GrantEdit{Take: []string{"users:create"}, Scopes: map[string]v3auth.ScopeEdit{
		"users:moderate": {Limits: map[string]int64{"actions_per_day": 1}}, "catalog:read": {}}}
	got, err := editTerms(t).Edit(edit, editTariffs)
	if err != nil || !got.Widens || got.Danger != spec.DangerLow {
		t.Fatalf("%+v, %v", got, err)
	}
	if got.Change.Permissions["users:moderate"].Limits["actions_per_day"] != 1 {
		t.Errorf("change %+v", got.Change)
	}
}

// A scope given makes another one count as wider when it lets the addon write what that one's
// segment goes by (K2, §4.2), and the admin confirms that one's level as well.
func TestEditConfirmsAScopeItWidens(t *testing.T) {
	const writes = `, {"scope": "users:write", "objects": "own", "optional": true, "why": {"en": "Tag its own"}}`
	grant := editGrant()
	grant.Permissions = addonauth.Grant{"users:read": {Objects: []addonauth.Selector{addonauth.SelectorSegment}}}
	grant.Segments = map[string]v3auth.Segment{"users:read": {Tags: []string{"vip"}}}
	inst := editInstall(addonauth.TierCommunity, grant)
	got, err := terms(t, inst, offerManifest(t, false, writes), time.Time{}).Edit(scopeEdit("users:write", v3auth.ScopeEdit{}), nil)
	if err != nil {
		t.Fatal(err)
	}
	alone, err := spec.Assess(spec.Grant{Permissions: []spec.Permission{{Scope: "users:read", Objects: spec.SelectorAll}}}, spec.TierCommunity, false)
	if err != nil {
		t.Fatal(err)
	}
	if got.Danger < alone.Danger || got.Danger == 0 {
		t.Errorf("danger %v, users:read counts as all: %v", got.Danger, alone.Danger)
	}
}

// The events of the subscription come with the scope that reads them.
func TestEditGivesTheEventsOfAScope(t *testing.T) {
	grant := editGrant()
	delete(grant.Permissions, "events.payments:read")
	grant.Events = []string{}
	got, err := terms(t, editInstall(addonauth.TierCommunity, grant), offerManifest(t, false, editMore), time.Time{}).
		Edit(scopeEdit("events.payments:read", v3auth.ScopeEdit{}), nil)
	if err != nil || !slices.Equal(got.Change.Events, []string{"payment.paid", "payment.refunded"}) {
		t.Fatalf("%+v, %v", got.Change.Events, err)
	}
}

// A type of events the installation does not get, though a scope it holds reads it, comes with no edit
// of another scope: it was not approved.
func TestEditGivesNoEventsOfAScopeHeld(t *testing.T) {
	grant := editGrant()
	grant.Events = []string{"payment.paid"}
	got, err := terms(t, editInstall(addonauth.TierCommunity, grant), offerManifest(t, false, editMore), time.Time{}).
		Edit(scopeEdit("catalog:read", v3auth.ScopeEdit{}), nil)
	if err != nil || got.Change.Events != nil {
		t.Fatalf("events %q, %v", got.Change.Events, err)
	}
}

// Another selector drops the conditions of the segment before: everybody in place of a segment is a
// raise, and back it takes conditions anew.
func TestEditOfTheSelectorDropsTheSegment(t *testing.T) {
	grant := editGrant()
	grant.Permissions["traffic:read"] = addonauth.Permission{Objects: []addonauth.Selector{addonauth.SelectorSegment}}
	grant.Segments["traffic:read"] = v3auth.Segment{Tariffs: []int64{3}}
	inst, body := editInstall(addonauth.TierCommunity, grant), offerManifest(t, false, editMore)
	all, err := terms(t, inst, body, time.Time{}).Edit(scopeEdit("traffic:read", v3auth.ScopeEdit{Objects: spec.SelectorAll}), nil)
	if err != nil || !all.Widens || !slices.Equal(all.Change.Permissions["traffic:read"].Objects, []addonauth.Selector{addonauth.SelectorAll}) {
		t.Fatalf("everybody: %+v, %v", all, err)
	}
	if _, kept := all.Change.Segments["traffic:read"]; kept {
		t.Error("the conditions stayed")
	}
	same, err := terms(t, inst, body, time.Time{}).Edit(scopeEdit("traffic:read", v3auth.ScopeEdit{Objects: spec.SelectorSegment}), nil)
	if err != nil || !same.Nothing() {
		t.Errorf("the selector it has: %+v, %v", same, err)
	}
}

// An edit that leaves the grant as it is changes nothing, and is not written.
func TestEditOfNothing(t *testing.T) {
	for name, edit := range map[string]v3auth.GrantEdit{
		"empty":           {},
		"the same limit":  scopeEdit("users:moderate", v3auth.ScopeEdit{Limits: map[string]int64{"actions_per_day": 10}}),
		"the same tariff": scopeEdit("users:create", v3auth.ScopeEdit{Lists: map[string][]int64{"tariffs": {3, 3}}}),
		"the same window": {ContactsWindowDays: 20},
	} {
		if got, err := editTerms(t).Edit(edit, editTariffs); err != nil || got.Widens || !got.Nothing() || got.Danger != 0 {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
}

// What the admin cannot choose is refused at its field, as the window of consent does it (§4.8):
// beyond what the manifest asks, a segment that would open every subscription (Р7), one nothing can
// meet, and what the scope has none of.
func TestEditRefused(t *testing.T) {
	segment := func(s spec.Segment) v3auth.ScopeEdit {
		return v3auth.ScopeEdit{Objects: spec.SelectorSegment, Segment: &s}
	}
	bounds := func(b v3auth.PriceRanges) v3auth.ScopeEdit {
		return v3auth.ScopeEdit{Ranges: map[string]v3auth.PriceRanges{"price_per_30d_bounds": b}}
	}
	for name, c := range map[string]struct {
		edit        v3auth.GrantEdit
		field, code string
	}{
		"a limit over the manifest's":   {scopeEdit("users:moderate", v3auth.ScopeEdit{Limits: map[string]int64{"actions_per_day": 21}}), "scopes.users:moderate", v3auth.EditNotOffered},
		"a limit below zero":            {scopeEdit("users:moderate", v3auth.ScopeEdit{Limits: map[string]int64{"actions_per_day": -1}}), "scopes.users:moderate", v3auth.EditNotOffered},
		"a budget of another scope":     {scopeEdit("users:moderate", v3auth.ScopeEdit{Limits: map[string]int64{"users_per_day": 1}}), "scopes.users:moderate", v3auth.EditNotOffered},
		"a list given as a number":      {scopeEdit("users:create", v3auth.ScopeEdit{Limits: map[string]int64{"tariffs": 1}}), "scopes.users:create", v3auth.EditNotOffered},
		"a number given as a list":      {scopeEdit("users:create", v3auth.ScopeEdit{Lists: map[string][]int64{"users_per_day": {1}}}), "scopes.users:create", v3auth.EditNotOffered},
		"an empty list of no name":      {scopeEdit("users:create", v3auth.ScopeEdit{Lists: map[string][]int64{"users_per_day": {}}}), "scopes.users:create", v3auth.EditNotOffered},
		"empty bounds of no name":       {scopeEdit("catalog:write", v3auth.ScopeEdit{Ranges: map[string]v3auth.PriceRanges{"tariffs": {}}}), "scopes.catalog:write", v3auth.EditNotOffered},
		"a tariff there is not":         {scopeEdit("users:create", v3auth.ScopeEdit{Lists: map[string][]int64{"tariffs": {3, 9}}}), "scopes.users:create", v3auth.EditNotOffered},
		"a wider selector":              {scopeEdit("users:moderate", v3auth.ScopeEdit{Objects: spec.SelectorAll}), "scopes.users:moderate", v3auth.EditNotOffered},
		"a selector there is not":       {scopeEdit("users:moderate", v3auth.ScopeEdit{Objects: "everyone"}), "scopes.users:moderate", v3auth.EditNotOffered},
		"fields the manifest asks not":  {scopeEdit("users:read", v3auth.ScopeEdit{Fields: []spec.FieldClass{spec.FieldPii}}), "scopes.users:read", v3auth.EditNotOffered},
		"a price below zero":            {scopeEdit("catalog:write", bounds(v3auth.PriceRanges{"RUB": {Min: -1, Max: 5}})), "scopes.catalog:write", v3auth.EditNotOffered},
		"bounds the wrong way round":    {scopeEdit("catalog:write", bounds(v3auth.PriceRanges{"RUB": {Min: 9, Max: 5}})), "scopes.catalog:write", v3auth.EditNotOffered},
		"a currency the panel has not":  {scopeEdit("catalog:write", bounds(v3auth.PriceRanges{"EUR": {Min: 1, Max: 5}})), "scopes.catalog:write", v3auth.EditNotOffered},
		"a longer window than asked":    {v3auth.GrantEdit{ContactsWindowDays: 31}, "contacts_window_days", v3auth.EditNotOffered},
		"a window below zero":           {v3auth.GrantEdit{ContactsWindowDays: -1}, "contacts_window_days", v3auth.EditNotOffered},
		"a scope the manifest asks not": {scopeEdit("users:delete", v3auth.ScopeEdit{}), "scopes.users:delete", v3auth.EditNotOffered},
		"a scope of a later phase":      {scopeEdit("bot:send", v3auth.ScopeEdit{}), "scopes.bot:send", v3auth.EditNotOffered},
		"a scope taken he holds not":    {v3auth.GrantEdit{Take: []string{"catalog:read"}}, "take", v3auth.EditNotOffered},
		"a scope taken twice":           {v3auth.GrantEdit{Take: []string{"users:read", "users:read"}}, "take", v3auth.EditNotOffered},
		"a scope taken and changed": {v3auth.GrantEdit{Take: []string{"users:moderate"}, Scopes: map[string]v3auth.ScopeEdit{"users:moderate": {}}},
			"scopes.users:moderate", v3auth.EditInvalid},
		"an empty segment":             {scopeEdit("traffic:read", segment(spec.Segment{Tariffs: []int64{}})), "scopes.traffic:read.segment", v3auth.EditSegmentRequired},
		"a segment without conditions": {scopeEdit("traffic:read", v3auth.ScopeEdit{Objects: spec.SelectorSegment}), "scopes.traffic:read.segment", v3auth.EditSegmentRequired},
		"a segment of blank tags":      {scopeEdit("traffic:read", segment(spec.Segment{Tags: []string{" "}})), "scopes.traffic:read.segment", v3auth.EditSegmentRequired},
		"conditions of no segment": {scopeEdit("users:moderate", v3auth.ScopeEdit{Segment: &spec.Segment{Tariffs: []int64{3}}}), "scopes.users:moderate.segment",
			v3auth.EditInvalid},
		"a state there is not":          {scopeEdit("traffic:read", segment(spec.Segment{States: []string{"asleep"}})), "scopes.traffic:read.segment", v3auth.EditInvalid},
		"an id below one":               {scopeEdit("traffic:read", segment(spec.Segment{Groups: []int64{0}})), "scopes.traffic:read.segment", v3auth.EditInvalid},
		"an annotation of no namespace": {scopeEdit("traffic:read", segment(spec.Segment{Annotations: map[string]string{"vip": "1"}})), "scopes.traffic:read.segment", v3auth.EditInvalid},
	} {
		var refused *v3auth.EditError
		if got, err := editTerms(t).Edit(c.edit, editTariffs); !errors.As(err, &refused) || refused.Field != c.field || refused.Code != c.code || refused.Error() == "" {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
}

// The bot's holder changes hands apart (Р37), and a scope of the developer mode he gives while his
// mode is on (§2.8). Less of a grant of the mode he may make at any time.
func TestEditOfWhatIsNotHisToGive(t *testing.T) {
	if _, err := editTerms(t).Edit(scopeEdit("bot:holder", v3auth.ScopeEdit{}), nil); !errors.Is(err, v3auth.ErrExclusive) {
		t.Errorf("the bot's holder: %v", err)
	}
	notices := offerManifest(t, false, editMore+`, {"scope": "bot:notices", "optional": true, "why": {"en": "Tell of payments"}}`)
	if _, err := terms(t, editInstall(addonauth.TierCommunity, editGrant()), notices, time.Time{}).Edit(scopeEdit("bot:notices", v3auth.ScopeEdit{}), nil); !errors.Is(err, v3auth.ErrNeedsScope) {
		t.Errorf("the notices of a bot it does not hold: %v", err)
	}
	until := time.Unix(1_900_000_000, 0)
	inst := editInstall(addonauth.TierLocal, editGrant())
	body := offerManifest(t, true, editMore+editLink)
	edit := scopeEdit("users.link:read", v3auth.ScopeEdit{})
	if _, err := terms(t, inst, body, time.Time{}).Edit(edit, nil); !errors.Is(err, v3auth.ErrDevModeOff) {
		t.Errorf("while the mode is off: %v", err)
	}
	got, err := terms(t, inst, body, until).Edit(edit, nil)
	if err != nil || got.Danger != spec.DangerCrit || !got.Change.DevUntil.Equal(until) {
		t.Errorf("in the mode: %+v, %v", got, err)
	}
	inst.Grant.DevUntil = until
	narrow := scopeEdit("users:moderate", v3auth.ScopeEdit{Limits: map[string]int64{"actions_per_day": 1}})
	if got, err := terms(t, inst, body, time.Time{}).Edit(narrow, nil); err != nil || got.Widens || !got.Change.DevUntil.IsZero() {
		t.Errorf("less of a grant of the mode while it is off: %+v, %v", got, err)
	}
	raise := scopeEdit("users:moderate", v3auth.ScopeEdit{Limits: map[string]int64{"actions_per_day": 20}})
	if _, err := terms(t, inst, body, time.Time{}).Edit(raise, nil); !errors.Is(err, v3auth.ErrDevModeOff) {
		t.Errorf("more of a grant of the mode while it is off: %v", err)
	}
}

// Of a build whose manifest a later panel refuses the admin takes away all he likes, and gives
// nothing: what it asks is not known (§4.8).
func TestEditOfAManifestThePanelRefuses(t *testing.T) {
	got := terms(t, editInstall(addonauth.TierCommunity, editGrant()), []byte(`{"ref": "acme/subs"}`), time.Time{})
	if got.Refused() == nil || got.Danger() != spec.DangerCrit {
		t.Fatalf("refused %v, danger %v", got.Refused(), got.Danger())
	}
	less, err := got.Edit(v3auth.GrantEdit{Take: []string{"users:create"}, ContactsWindowDays: 5}, nil)
	if err != nil || less.Widens || len(less.Change.Permissions) != 4 {
		t.Errorf("less: %+v, %v", less, err)
	}
	// Its events go by their scopes all the same.
	if quiet, err := got.Edit(v3auth.GrantEdit{Take: []string{"events.payments:read"}}, nil); err != nil || len(quiet.Change.Events) != 0 {
		t.Errorf("without its events: %+v, %v", quiet.Change.Events, err)
	}
	var refused *spec.InstallError
	for _, edit := range []v3auth.GrantEdit{scopeEdit("users:moderate", v3auth.ScopeEdit{Limits: map[string]int64{"actions_per_day": 11}}),
		scopeEdit("catalog:read", v3auth.ScopeEdit{}), {ContactsWindowDays: 21}} {
		if more, err := got.Edit(edit, editTariffs); !errors.As(err, &refused) {
			t.Errorf("more: %+v, %v", more, err)
		}
	}
}

// A tariff the grant holds and the panel no longer has stays, while another one joins it; so does a
// price in a currency the panel has dropped.
func TestEditKeepsWhatThePanelNoLongerHas(t *testing.T) {
	grant := editGrant()
	grant.Allowlists["users:create"]["tariffs"] = []int64{1, 3}
	grant.Ranges["catalog:write"]["price_per_30d_bounds"]["USD"] = v3auth.PriceBounds{Min: 1, Max: 2}
	got := terms(t, editInstall(addonauth.TierCommunity, grant), offerManifest(t, false, editMore), time.Time{})
	edit := v3auth.GrantEdit{Scopes: map[string]v3auth.ScopeEdit{
		"users:create":  {Lists: map[string][]int64{"tariffs": {1, 3, 5}}},
		"catalog:write": {Ranges: map[string]v3auth.PriceRanges{"price_per_30d_bounds": {"USD": {Min: 1, Max: 2}, "RUB": {Min: 1, Max: 200}}}},
	}}
	if edited, err := got.Edit(edit, editTariffs); err != nil || !slices.Equal(edited.Change.Allowlists["users:create"]["tariffs"], []int64{1, 3, 5}) {
		t.Errorf("%+v, %v", edited, err)
	}
	if _, err := got.Edit(scopeEdit("catalog:write", v3auth.ScopeEdit{Ranges: map[string]v3auth.PriceRanges{"price_per_30d_bounds": {"USD": {Min: 1, Max: 3}}}}), editTariffs); err == nil {
		t.Error("a price in a currency the panel has dropped was raised")
	}
}

// The edits read the grant and change nothing of it, so the terms of one read serve any number.
func TestEditLeavesTheGrantAlone(t *testing.T) {
	grant := editGrant()
	got := terms(t, editInstall(addonauth.TierCommunity, grant), offerManifest(t, false, editMore), time.Time{})
	edit := v3auth.GrantEdit{Take: []string{"users:read"}, ContactsWindowDays: 3, Scopes: map[string]v3auth.ScopeEdit{
		"users:moderate": {Limits: map[string]int64{"actions_per_day": 1}},
		"users:create":   {Lists: map[string][]int64{"tariffs": {5}}},
		"catalog:write":  {Ranges: map[string]v3auth.PriceRanges{"price_per_30d_bounds": {}}},
		"traffic:read":   {Objects: spec.SelectorSegment, Segment: &spec.Segment{Tariffs: []int64{3}}},
	}}
	if _, err := got.Edit(edit, editTariffs); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(grant, editGrant()) {
		t.Errorf("the grant became %+v", grant)
	}
	edited, err := got.Edit(v3auth.GrantEdit{}, editTariffs)
	if err != nil || !edited.Nothing() {
		t.Errorf("a second edit sees the first: %q, %v", edited.Change.Told, err)
	}
}

// Every number of a scope has a default, by which an edit and the card know it for one of the scope's
// (spec.WithDefaults): a budget without one could be neither read nor changed.
func TestEveryNumberOfAScopeHasADefault(t *testing.T) {
	for name, scope := range spec.Scopes {
		for _, tier := range scope.Tiers {
			numbers := spec.WithDefaults(spec.Permission{Scope: name}, tier).Limits
			for _, l := range scope.Limits {
				kind, binds := spec.Budgets[l.Name].Kind, len(l.Tiers) == 0 || slices.Contains(l.Tiers, tier)
				if _, ok := numbers[l.Name]; !ok && binds && kind != v3auth.BudgetList && kind != v3auth.BudgetRange {
					t.Errorf("%s of %s has no default for %s", l.Name, name, tier)
				}
			}
		}
	}
}
