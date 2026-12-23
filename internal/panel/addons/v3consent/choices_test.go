package v3consent

import (
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
)

// wide is an addon that asks for a good deal, so that there is what to narrow.
func wide(t *testing.T) doc {
	t.Helper()
	return asking(t,
		`"scope": "users:read", "objects": "all", "fields": ["pii"]`,
		`"scope": "users:grant", "objects": "contacts", "limits": {"days_per_day": 300, "bytes_per_day": "1.5GiB"}`,
		`"scope": "users:create", "limits": {"users_per_day": 10}`,
		`"scope": "catalog:write", "limits": {"changes_per_day": 20}`,
		`"scope": "users:moderate", "optional": true`,
	).with(t, `"contacts": {"window_days": 90}`)
}

func lookAtWide(t *testing.T) WindowInput {
	t.Helper()
	return lookAt(t, v3auth.SourceRegistry, wide(t))
}

// What the admin narrows is what the grant holds (§4.8).
func TestChoicesNarrowTheGrant(t *testing.T) {
	cases := []struct {
		name, choices string
		check         func(g v3auth.GrantRecord) bool
	}{
		{"nothing chosen: what is asked, with every number", "", func(g v3auth.GrantRecord) bool {
			return reflect.DeepEqual(g.Permissions["users:read"], addonauth.Permission{Objects: []addonauth.Selector{"all"}, Fields: []addonauth.FieldClass{"pii"}}) &&
				reflect.DeepEqual(g.Permissions["users:grant"].Limits, map[string]int64{"days_per_day": 300, "bytes_per_day": 3 << 29, "switches_per_day": 0}) &&
				reflect.DeepEqual(g.Permissions["users:moderate"].Limits, map[string]int64{"actions_per_day": 50}) &&
				g.ContactsWindowDays == 90 && len(g.DeniedOptional) == 0
		}},
		{"a narrower selector", `{"scopes": {"users:read": {"objects": "contacts"}}}`, func(g v3auth.GrantRecord) bool {
			return slices.Equal(g.Permissions["users:read"].Objects, []addonauth.Selector{"contacts"}) && len(g.Segments) == 0
		}},
		{"a segment", `{"scopes": {"users:read": {"objects": "segment", "segment": {"tariffs": [5, 1, 5], "tags": [" vip ", ""], "states": ["active"]}}}}`, func(g v3auth.GrantRecord) bool {
			return slices.Equal(g.Permissions["users:read"].Objects, []addonauth.Selector{"segment"}) &&
				reflect.DeepEqual(g.Segments, map[string]v3auth.Segment{"users:read": {Tariffs: []int64{1, 5}, Tags: []string{"vip"}, States: []string{"active"}}})
		}},
		{"a segment of annotations", `{"scopes": {"users:read": {"objects": "segment", "segment": {"annotations": {"x.other.vip": "1"}}}}}`, func(g v3auth.GrantRecord) bool {
			return reflect.DeepEqual(g.Segments, map[string]v3auth.Segment{"users:read": {Annotations: map[string]string{"x.other.vip": "1"}}})
		}},
		{"a field class dropped", `{"scopes": {"users:read": {"fields": []}}}`, func(g v3auth.GrantRecord) bool {
			return len(g.Permissions["users:read"].Fields) == 0
		}},
		{"a lower number", `{"scopes": {"users:grant": {"limits": {"days_per_day": 7}}}}`, func(g v3auth.GrantRecord) bool {
			return g.Permissions["users:grant"].Limits["days_per_day"] == 7 && g.Permissions["users:grant"].Limits["bytes_per_day"] == 3<<29
		}},
		{"tariffs", `{"scopes": {"users:create": {"lists": {"tariffs": [5, 2, 5]}}}}`, func(g v3auth.GrantRecord) bool {
			return reflect.DeepEqual(g.Allowlists, map[string]map[string][]int64{"users:create": {"tariffs": {2, 5}}})
		}},
		{"prices", `{"scopes": {"catalog:write": {"ranges": {"price_per_30d_bounds": {"RUB": {"min": 10000, "max": 50000}, "XTR": {"min": 1, "max": 1}}}}}}`, func(g v3auth.GrantRecord) bool {
			return reflect.DeepEqual(g.Ranges["catalog:write"], map[string]v3auth.PriceRanges{
				"price_per_30d_bounds": {"RUB": {Min: 10000, Max: 50000}, "XTR": {Min: 1, Max: 1}}, "package_price_per_gib_bounds": {}})
		}},
		{"a shorter window of contacts", `{"contacts_window_days": 7}`, func(g v3auth.GrantRecord) bool { return g.ContactsWindowDays == 7 }},
		{"an optional scope denied", `{"denied": ["users:moderate"]}`, func(g v3auth.GrantRecord) bool {
			_, held := g.Permissions["users:moderate"]
			return !held && slices.Equal(g.DeniedOptional, []string{"users:moderate"})
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g, _ := approve(t, choosing(t, lookAtWide(t), tc.choices))
			if !tc.check(g) {
				t.Errorf("the grant %+v", g)
			}
		})
	}
}

// A choice only narrows, and what the window does not have is not chosen (§4.8): the window is
// not even shown with it.
func TestChoicesNeverWiden(t *testing.T) {
	cases := []struct{ name, choices, field, code string }{
		{"a scope not asked", `{"scopes": {"users:delete": {}}}`, "scopes.users:delete", CodeNotOffered},
		{"an unknown scope", `{"scopes": {"users:own": {}}}`, "scopes.users:own", CodeNotOffered},
		{"contacts to own", `{"scopes": {"users:grant": {"objects": "own"}}}`, "scopes.users:grant", CodeNotOffered},
		{"contacts to all", `{"scopes": {"users:grant": {"objects": "all"}}}`, "scopes.users:grant", CodeNotOffered},
		{"a selector there is none of", `{"scopes": {"users:read": {"objects": "everyone"}}}`, "scopes.users:read", CodeNotOffered},
		{"a selector of a scope without objects", `{"scopes": {"users:create": {"objects": "all"}}}`, "scopes.users:create", CodeNotOffered},
		{"a field class not asked", `{"scopes": {"users:read": {"fields": ["pii", "credential"]}}}`, "scopes.users:read", CodeNotOffered},
		{"a higher number", `{"scopes": {"users:grant": {"limits": {"days_per_day": 301}}}}`, "scopes.users:grant", CodeNotOffered},
		{"a number above the default", `{"scopes": {"users:moderate": {"limits": {"actions_per_day": 51}}}}`, "scopes.users:moderate", CodeNotOffered},
		{"a negative number", `{"scopes": {"users:grant": {"limits": {"days_per_day": -1}}}}`, "scopes.users:grant", CodeNotOffered},
		{"another scope's budget", `{"scopes": {"users:grant": {"limits": {"actions_per_day": 1}}}}`, "scopes.users:grant", CodeNotOffered},
		{"a number for a list", `{"scopes": {"users:create": {"limits": {"tariffs": 1}}}}`, "scopes.users:create", CodeNotOffered},
		{"a tariff the panel does not have", `{"scopes": {"users:create": {"lists": {"tariffs": [1, 3]}}}}`, "scopes.users:create", CodeNotOffered},
		{"another list", `{"scopes": {"users:create": {"lists": {"groups": []}}}}`, "scopes.users:create", CodeNotOffered},
		{"a currency without prices", `{"scopes": {"catalog:write": {"ranges": {"price_per_30d_bounds": {"USD": {"min": 1, "max": 2}}}}}}`, "scopes.catalog:write", CodeNotOffered},
		{"an inverted range", `{"scopes": {"catalog:write": {"ranges": {"price_per_30d_bounds": {"RUB": {"min": 2, "max": 1}}}}}}`, "scopes.catalog:write", CodeNotOffered},
		{"a negative price", `{"scopes": {"catalog:write": {"ranges": {"price_per_30d_bounds": {"RUB": {"min": -1, "max": 1}}}}}}`, "scopes.catalog:write", CodeNotOffered},
		{"another range", `{"scopes": {"catalog:write": {"ranges": {"prices": {}}}}}`, "scopes.catalog:write", CodeNotOffered},
		{"a longer window of contacts", `{"contacts_window_days": 91}`, "contacts_window_days", CodeNotOffered},
		{"a window below a day", `{"contacts_window_days": -1}`, "contacts_window_days", CodeNotOffered},
		{"a required scope denied", `{"denied": ["users:grant"]}`, "denied", CodeScopeRequired},
		{"a scope not asked denied", `{"denied": ["users:delete"]}`, "denied", CodeNotOffered},
		{"conditions without a segment", `{"scopes": {"users:read": {"segment": {"tariffs": [1]}}}}`, "scopes.users:read.segment", CodeInvalid},
		{"a state there is none of", `{"scopes": {"users:read": {"objects": "segment", "segment": {"states": ["off"]}}}}`, "scopes.users:read.segment", CodeInvalid},
		{"a tariff no database gives", `{"scopes": {"users:read": {"objects": "segment", "segment": {"tariffs": [0]}}}}`, "scopes.users:read.segment", CodeInvalid},
		{"an annotation of no namespace", `{"scopes": {"users:read": {"objects": "segment", "segment": {"tariffs": [1], "annotations": {"vip": "1"}}}}}`, "scopes.users:read.segment", CodeInvalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Build(choosing(t, lookAtWide(t), tc.choices), spec.LangRu)
			if refused := refusedChoice(t, err); refused.Field != tc.field || refused.Code != tc.code {
				t.Errorf("%v, want %s at %s", refused, tc.code, tc.field)
			}
		})
	}
}

// A segment as long as a request can carry would be read on every call of the addon.
func TestSegmentIsBounded(t *testing.T) {
	ids := make([]int64, segmentMax+1)
	for i := range ids {
		ids[i] = int64(i + 1)
	}
	in := lookAtWide(t)
	in.Choices.Scopes = map[string]ScopeChoice{"users:read": {Objects: "segment", Segment: &spec.Segment{Folders: ids}}}
	_, err := Build(in, spec.LangEn)
	if refused := refusedChoice(t, err); refused.Code != CodeInvalid {
		t.Errorf("%v", refused)
	}
	in.Choices.Scopes = map[string]ScopeChoice{"users:read": {Objects: "segment", Segment: &spec.Segment{Folders: ids[:segmentMax]}}}
	if _, err := Build(in, spec.LangEn); err != nil {
		t.Errorf("%d folders: %v", segmentMax, err)
	}
	tags := make([]string, segmentMax+1)
	for i := range tags {
		tags[i] = strconv.Itoa(i)
	}
	in.Choices.Scopes = map[string]ScopeChoice{"users:read": {Objects: "segment", Segment: &spec.Segment{Tags: tags}}}
	_, err = Build(in, spec.LangEn)
	if refused := refusedChoice(t, err); refused.Code != CodeInvalid {
		t.Errorf("tags: %v", refused)
	}
}

// A segment without a condition opens every subscription, so it is refused in each of its forms
// (Р7).
func TestEmptySegmentIsRefused(t *testing.T) {
	for _, segment := range []string{`{}`, `{"tariffs": []}`, `{"tags": ["", " "]}`, `{"tariffs": [], "groups": [], "folders": [], "tags": [], "states": [], "annotations": {}}`} {
		_, err := Build(choosing(t, lookAtWide(t), `{"scopes": {"users:read": {"objects": "segment", "segment": `+segment+`}}}`), spec.LangRu)
		if refused := refusedChoice(t, err); refused.Code != CodeSegmentRequired || refused.Field != "scopes.users:read.segment" {
			t.Errorf("%s: %v", segment, refused)
		}
	}
}

// A window with a segment nobody has set yet is shown, for the admin to set it, and not approved.
func TestSegmentToSetHoldsTheWindowBack(t *testing.T) {
	asked := lookAt(t, v3auth.SourceRegistry, asking(t, `"scope": "users:read", "objects": "segment"`))
	picked := choosing(t, lookAtWide(t), `{"scopes": {"users:read": {"objects": "segment"}}}`)
	for name, in := range map[string]WindowInput{"asked by the manifest": asked, "picked by the admin": picked} {
		w := build(t, in)
		s := scopeOf(t, w, "users:read")
		if w.Ready || !slices.Equal(s.Needs, []string{"segment"}) || s.Note == "" || s.Segment != nil {
			t.Errorf("%s: ready %t, needs %q, note %q, segment %+v", name, w.Ready, s.Needs, s.Note, s.Segment)
		}
		_, _, err := Apply(w)
		if refused := refusedChoice(t, err); refused.Code != CodeSegmentRequired || refused.Field != "scopes.users:read.segment" {
			t.Errorf("%s: %v", name, refused)
		}
	}
	w := build(t, choosing(t, asked, `{"scopes": {"users:read": {"segment": {"tariffs": [1]}}}}`))
	if _, _, err := Apply(w); err != nil || !w.Ready || len(scopeOf(t, w, "users:read").Needs) != 0 {
		t.Errorf("a segment set: ready %t, %v", w.Ready, err)
	}
	optional := lookAt(t, v3auth.SourceRegistry, asking(t, `"scope": "users:read", "objects": "segment", "optional": true`))
	w = build(t, choosing(t, optional, `{"denied": ["users:read"]}`))
	if _, _, err := Apply(w); err != nil || !w.Ready {
		t.Errorf("the scope is denied: ready %t, %v", w.Ready, err)
	}
}

// Without tariffs users:create does nothing and the window says so (§4.8). The grant holds an empty
// list, and by one every call is 403 budget_exhausted{tariffs} (TestAddonV3CreateUserTariffs in api).
func TestScopeWithoutItsListDoesNothing(t *testing.T) {
	in := lookAtWide(t)
	for _, lang := range []spec.Lang{spec.LangRu, spec.LangEn} {
		w, err := Build(in, lang)
		if err != nil {
			t.Fatal(err)
		}
		create, catalog := scopeOf(t, w, "users:create"), scopeOf(t, w, "catalog:write")
		if !slices.Equal(create.Needs, []string{"tariffs"}) || create.Note != noteNoChoice.In(lang) || !w.Ready {
			t.Errorf("%s: users:create needs %q, note %q, ready %t", lang, create.Needs, create.Note, w.Ready)
		}
		if !slices.Equal(catalog.Needs, []string{"price_per_30d_bounds", "package_price_per_gib_bounds"}) || catalog.Note != noteNoChoice.In(lang) {
			t.Errorf("%s: catalog:write needs %q, note %q", lang, catalog.Needs, catalog.Note)
		}
	}
	g, _ := approve(t, in)
	if list, kept := g.Allowlists["users:create"]["tariffs"]; !kept || len(list) != 0 {
		t.Errorf("allowlists %v, want an empty list of tariffs", g.Allowlists)
	}
	for _, budget := range []string{"price_per_30d_bounds", "package_price_per_gib_bounds"} {
		if bounds, kept := g.Ranges["catalog:write"][budget]; !kept || len(bounds) != 0 {
			t.Errorf("ranges %v, want no currency of %s", g.Ranges, budget)
		}
	}
	w := build(t, choosing(t, in, `{"scopes": {"users:create": {"lists": {"tariffs": [2]}}, "catalog:write": {"ranges": {"price_per_30d_bounds": {"RUB": {"min": 0, "max": 1}}}}}}`))
	if s := scopeOf(t, w, "users:create"); len(s.Needs) != 0 || s.Note != "" {
		t.Errorf("users:create with a tariff: needs %q, note %q", s.Needs, s.Note)
	}
	if s := scopeOf(t, w, "catalog:write"); !slices.Equal(s.Needs, []string{"package_price_per_gib_bounds"}) || s.Note != "" {
		t.Errorf("catalog:write with a price of tariffs: needs %q, note %q", s.Needs, s.Note)
	}
}

// Money is chosen in minor units and shown in whole ones: the digits after the point the window
// gives with a currency are those its texts are written by.
func TestWindowShowsMoneyAsTheAdminEntersIt(t *testing.T) {
	in := lookAt(t, v3auth.SourceRegistry, asking(t, `"scope": "catalog:write", "limits": {"changes_per_day": 20}`, `"scope": "balance:credit", "limits": {"credit_minor_per_day": 50000}`))
	for _, c := range priceCurrencies {
		one := int64(math.Pow10(c.Exp))
		in.Choices = ConsentChoices{Scopes: map[string]ScopeChoice{"catalog:write": {Ranges: map[string]v3auth.PriceRanges{"price_per_30d_bounds": {c.Code: {Min: 100 * one, Max: 500 * one}}}}}}
		if text := scopeOf(t, build(t, in), "catalog:write").Text; !strings.Contains(text, "per 30 days "+c.Code+" 100–500,") {
			t.Errorf("%s: %q", c.Code, text)
		}
	}
	credit := scopeOf(t, build(t, in), "balance:credit")
	if !strings.Contains(credit.Text, "up to 500 a day") || credit.Limits[0].Value != 50000 || credit.Limits[0].Unit != "minor_currency" {
		t.Errorf("text %q, limits %+v", credit.Text, credit.Limits)
	}
}

// A panel without a tariff to create on shows the same: there is nothing to choose yet.
func TestScopeWithoutTariffsToChoose(t *testing.T) {
	in := lookAtWide(t)
	in.Tariffs = nil
	s := scopeOf(t, build(t, in), "users:create")
	if !slices.Equal(s.Needs, []string{"tariffs"}) || len(s.Lists) != 1 || s.Lists[0].Chosen == nil || s.Lists[0].Options == nil {
		t.Errorf("needs %q, lists %+v", s.Needs, s.Lists)
	}
	if g, _ := approve(t, in); g.Allowlists["users:create"]["tariffs"] == nil {
		t.Errorf("allowlists %v", g.Allowlists)
	}
}

// The control of each choice comes with what it can be set to.
func TestWindowOffersTheChoices(t *testing.T) {
	w := build(t, lookAtWide(t))
	read, grant := scopeOf(t, w, "users:read"), scopeOf(t, w, "users:grant")
	var selectors []string
	for _, s := range read.Selectors {
		if s.Title == "" {
			t.Errorf("the selector %s has no title", s.Objects)
		}
		selectors = append(selectors, s.Objects)
	}
	if !slices.Equal(selectors, []string{"subject", "contacts", "own", "segment", "all"}) {
		t.Errorf("selectors of users:read %q", selectors)
	}
	if len(grant.Selectors) != 0 {
		t.Errorf("contacts have nothing narrower, the window offers %+v", grant.Selectors)
	}
	if !slices.Equal(read.Fields, []ConsentField{{Class: "pii", Title: "personal data", Given: true}}) {
		t.Errorf("fields %+v", read.Fields)
	}
	if want := (ConsentLimit{Name: "bytes_per_day", Title: "Traffic a day", Value: 3 << 29, Max: 3 << 29, Unit: "bytes", Window: "1d"}); len(grant.Limits) != 3 || grant.Limits[1] != want {
		t.Errorf("limits %+v", grant.Limits)
	}
	if l := scopeOf(t, w, "users:create").Lists; len(l) != 1 || l[0].Name != "tariffs" || len(l[0].Options) != 3 || l[0].Options[1] != (ConsentOption{ID: 2, Name: "Год"}) || l[0].Chosen == nil {
		t.Errorf("lists %+v", l)
	}
	if r := scopeOf(t, w, "catalog:write").Ranges; len(r) != 2 || !slices.Equal(r[0].Currencies, []ConsentCurrency{{Code: "RUB", Exp: 2}, {Code: "XTR", Exp: 0}}) {
		t.Errorf("ranges %+v", r)
	}
	if w.Contacts == nil || *w.Contacts != (ConsentContacts{WindowDays: 90, MaxDays: 90}) {
		t.Errorf("contacts %+v", w.Contacts)
	}
	reads := lookAt(t, v3auth.SourceRegistry, asking(t, `"scope": "users:read", "objects": "all"`))
	if w := build(t, reads); w.Contacts != nil {
		t.Errorf("all are not contacts: %+v", w.Contacts)
	}
	if w := build(t, choosing(t, reads, `{"scopes": {"users:read": {"objects": "contacts"}}}`)); w.Contacts == nil {
		t.Error("contacts picked, and the window has no window of theirs")
	}
	read = scopeOf(t, build(t, choosing(t, lookAtWide(t), `{"scopes": {"users:read": {"objects": "own", "fields": []}}}`)), "users:read")
	if read.Objects != "own" || len(read.Selectors) != 5 || read.Fields[0].Given {
		t.Errorf("a choice shows with what it can still be: %+v", read)
	}
}

// A scope the admin does not give takes its events, its pairs and its level along (§4.8).
func TestDeniedScopeGoesWithAllOfIt(t *testing.T) {
	d := asking(t, "catalog:read", `"scope": "users:moderate", "optional": true`, `"scope": "events.payments:read", "objects": "contacts", "optional": true`).
		with(t, `"egress": [{"host": "api.acme.dev"}], "contributes": {"events": {"subscribe": ["payment.paid", "payment.failed"]}}`)
	in := lookAt(t, v3auth.SourceRegistry, d)
	w := build(t, in)
	g, danger := approve(t, in)
	if danger != spec.DangerCrit || !slices.Equal(g.Events, []string{"payment.paid", "payment.failed"}) {
		t.Errorf("all given: danger %s, events %q", danger, g.Events)
	}
	if len(w.Contributions) != 1 || !slices.Equal(w.Contributions[0].Items, []string{"payment.paid", "payment.failed"}) {
		t.Errorf("contributions %+v", w.Contributions)
	}
	in = choosing(t, in, `{"denied": ["users:moderate", "events.payments:read"]}`)
	w = build(t, in)
	g, danger = approve(t, in)
	if danger != spec.DangerLow || w.RequiresReauth || len(g.Events) != 0 || !slices.Equal(g.DeniedOptional, []string{"events.payments:read", "users:moderate"}) {
		t.Errorf("denied: danger %s, events %q, denied %q", danger, g.Events, g.DeniedOptional)
	}
	if len(w.Contributions) != 0 || len(w.Pairs) != 1 || w.Contacts != nil {
		t.Errorf("denied: contributions %+v, pairs %+v, contacts %+v", w.Contributions, w.Pairs, w.Contacts)
	}
	if s := scopeOf(t, w, "users:moderate"); s.Given || s.Danger != "crit" || s.Text == "" || len(s.Needs) != 0 {
		t.Errorf("the scope denied tells what it would be: %+v", s)
	}
}

// A scope denied shows as the admin would give it, by his choice, and asks for nothing: it waits
// for no list while it is not given.
func TestDeniedScopeShowsTheChoice(t *testing.T) {
	in := lookAt(t, v3auth.SourceRegistry, asking(t, `"scope": "users:moderate", "optional": true`, `"scope": "users:create", "optional": true`))
	w := build(t, choosing(t, in, `{"denied": ["users:moderate", "users:create"], "scopes": {"users:moderate": {"limits": {"actions_per_day": 7}}}}`))
	if s := scopeOf(t, w, "users:moderate"); s.Limits[0].Value != 7 || !strings.Contains(s.Text, "up to 7 actions") {
		t.Errorf("limits %+v, text %q", s.Limits, s.Text)
	}
	if s := scopeOf(t, w, "users:create"); len(s.Needs) != 0 || s.Note != "" || len(s.Lists) != 1 {
		t.Errorf("needs %q, note %q, lists %+v", s.Needs, s.Note, s.Lists)
	}
}

// The holder of the bot is one by its scope: without it the contribution does nothing.
func TestDeniedHolderIsNoContribution(t *testing.T) {
	in := lookAt(t, v3auth.SourceRegistry, asking(t, `"scope": "bot:holder", "optional": true`).with(t, `"contributes": {"bot": {"holder": true}}`))
	if w := build(t, in); w.Danger != "crit" || len(w.Contributions) != 1 {
		t.Errorf("danger %s, contributions %+v", w.Danger, w.Contributions)
	}
	if w := build(t, choosing(t, in, `{"denied": ["bot:holder"]}`)); w.Danger != "low" || len(w.Contributions) != 0 {
		t.Errorf("denied: danger %s, contributions %+v", w.Danger, w.Contributions)
	}
}

// What only the holder of the bot can use goes with that scope, and a window that offers one without the
// other would be refused at the approval.
func TestScopeThatNeedsADeniedOneGoesWithIt(t *testing.T) {
	in := lookAt(t, v3auth.SourceRegistry, asking(t, `"scope": "bot:holder", "optional": true`, `"scope": "bot:notices", "optional": true`).
		with(t, `"contributes": {"bot": {"holder": true}}`))
	if s := scopeOf(t, build(t, in), "bot:notices"); !s.Given || len(s.Needs) != 0 {
		t.Errorf("beside the holder: %+v", s)
	}
	in = choosing(t, in, `{"denied": ["bot:holder"]}`)
	if s := scopeOf(t, build(t, in), "bot:notices"); s.Given || !slices.Equal(s.Needs, []string{"bot:holder"}) || s.Note == "" {
		t.Errorf("without the holder: %+v", s)
	}
	if g, _ := approve(t, in); len(g.Permissions) != 0 || !slices.Equal(g.DeniedOptional, []string{"bot:holder", "bot:notices"}) {
		t.Errorf("approved %+v, denied %q", g.Permissions, g.DeniedOptional)
	}
}

// A part of a point may have scopes of its own, and then those of the point say nothing of it: the
// one such contribution, transform.servers, waits for its phase.
func TestAContributionGoesByTheScopesOfItsPart(t *testing.T) {
	o := &offer{scopes: []scopeOffer{{asked: spec.Permission{Scope: "transform:servers"}, denied: true}}}
	if o.works("transform.servers") {
		t.Error("the servers of a profile change without their scope")
	}
	if !o.works("transform.policy") {
		t.Error("the policy of a profile waits for the scope of its servers")
	}
}

// Apply takes a window Build made in this process: one read from a request carries no decision.
func TestApplyWantsAWindowOfBuild(t *testing.T) {
	b, err := json.Marshal(build(t, lookAtWide(t)))
	if err != nil {
		t.Fatal(err)
	}
	var read ConsentWindow
	if err := json.Unmarshal(b, &read); err != nil {
		t.Fatal(err)
	}
	var refused *ChoiceError
	if _, _, err := Apply(read); err == nil || errors.As(err, &refused) {
		t.Errorf("a window read from JSON: %v", err)
	}
}

// The grant takes what the store and the handshake need of it (§12.2).
func TestApplyGivesTheWholeGrant(t *testing.T) {
	in := lookAt(t, v3auth.SourceRegistry, fixture(t, "referrals"))
	w := build(t, in)
	g, danger, err := Apply(w)
	if err != nil {
		t.Fatal(err)
	}
	if g.Digest != in.Version.Digest || g.ManifestSHA256 != in.Version.ManifestSHA256 || g.ConsentSHA256 != w.ConsentSHA256 || danger != spec.DangerCrit {
		t.Errorf("digest %s, manifest %s, consent %s, danger %s", g.Digest, g.ManifestSHA256, g.ConsentSHA256, danger)
	}
	if !strings.HasPrefix(g.UIBundle, "sha256:9a0c") || g.ContactsWindowDays != 365 || !slices.Equal(g.Events, []string{"payment.paid"}) || !g.DevUntil.IsZero() {
		t.Errorf("ui_bundle %s, contacts %d, events %q, dev_until %v", g.UIBundle, g.ContactsWindowDays, g.Events, g.DevUntil)
	}
	if !slices.Contains(g.Inactive, v3auth.Inactive{Point: "bot.commands", Reason: "phase"}) || !slices.Contains(g.Inactive, v3auth.Inactive{Scope: "bot:send", Reason: "phase"}) {
		t.Errorf("inactive %+v", g.Inactive)
	}
	if _, given := g.Permissions["bot:send"]; given || len(g.Permissions) != 4 {
		t.Errorf("permissions %v", g.Permissions)
	}
	if err := (v3auth.Approval{Slot: v3auth.SlotCurrent, Grant: g}).Check(); err != nil {
		t.Error(err)
	}
}

// The default selector of a scope is written out: an empty list in a grant opens nothing.
func TestApplyWritesTheDefaultSelector(t *testing.T) {
	g, _ := approve(t, lookAt(t, v3auth.SourceRegistry, asking(t, "events.nodes:read", "users:read", "nodes:read")))
	want := map[string][]addonauth.Selector{"events.nodes:read": {"all"}, "users:read": {"subject"}, "nodes:read": nil}
	for scope, objects := range want {
		if got := g.Permissions[scope].Objects; !slices.Equal(got, objects) {
			t.Errorf("%s: objects %q, want %q", scope, got, objects)
		}
	}
}
