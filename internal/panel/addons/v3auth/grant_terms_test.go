package v3auth_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
)

// scopesOf are the scopes of the terms by name, checked to stand in the order of scopes.yaml.
func scopesOf(t *testing.T, terms *v3auth.GrantTerms) map[string]v3auth.TermsScope {
	t.Helper()
	list, err := terms.Scopes()
	if err != nil {
		t.Fatal(err)
	}
	out, last := map[string]v3auth.TermsScope{}, -1
	for _, s := range list {
		at := slices.Index(spec.ScopeNames, s.Permission.Scope)
		if at <= last {
			t.Errorf("%s is out of order", s.Permission.Scope)
		}
		out[s.Permission.Scope], last = s, at
	}
	return out
}

// The card tells of every scope the manifest asks what the addon may do by it now, or would, with
// the level and the most the admin can give (§4.8, §4.9): in the words of the window of consent, by
// the numbers of the grant.
func TestTermsOfAGrant(t *testing.T) {
	got := editTerms(t)
	scopes := scopesOf(t, got)
	moderate := scopes["users:moderate"]
	if !moderate.Given || !moderate.Optional || moderate.Danger != spec.DangerCrit || moderate.Permission.Limits["actions_per_day"] != 10 ||
		moderate.Asked.Limits["actions_per_day"] != 20 || !strings.Contains(moderate.Text["en"], "10 actions") || moderate.Text["ru"] == "" ||
		moderate.Why["en"] != "Stop the abusers" || moderate.CountsAs != spec.SelectorContacts || moderate.Refused != nil {
		t.Errorf("users:moderate %+v", moderate)
	}
	if read := scopes["users:read"]; !read.Given || read.Optional || !slices.Equal(read.Selectors(), []spec.Selector{spec.SelectorSubject}) {
		t.Errorf("users:read %+v, selectors %v", read, read.Selectors())
	}
	catalog := scopes["catalog:write"]
	if !slices.Contains(catalog.Selectors(), spec.SelectorAll) || !slices.Contains(catalog.Selectors(), spec.SelectorOwn) || catalog.Permission.Objects != spec.SelectorOwn {
		t.Errorf("catalog:write %+v, selectors %v", catalog, catalog.Selectors())
	}
	// Of a scope he did not give it tells what it would be, and why a yes does not give it.
	traffic, holder := scopes["traffic:read"], scopes["bot:holder"]
	if traffic.Given || traffic.Permission.Objects != spec.SelectorAll || traffic.Danger == 0 || traffic.Text["en"] == "" || traffic.Refused != nil {
		t.Errorf("traffic:read %+v", traffic)
	}
	if holder.Given || !errors.Is(holder.Refused, v3auth.ErrExclusive) || holder.Text["en"] == "" {
		t.Errorf("bot:holder %+v", holder)
	}
	if _, asked := scopes["bot:send"]; asked {
		t.Error("a scope of a later phase is offered")
	}
	if got.Danger() != spec.DangerCrit || got.Refused() != nil || got.ContactsMax() != 30 || got.Texts().Name["en"] != "Subs" {
		t.Errorf("danger %v, refused %v, contacts %d, name %v", got.Danger(), got.Refused(), got.ContactsMax(), got.Texts().Name)
	}
}

// A budget the grant leaves out allows nothing (§4.6), and the card says so rather than show the
// default of the scope.
func TestTermsOfABudgetLeftOut(t *testing.T) {
	grant := editGrant()
	grant.Permissions["users:moderate"] = addonauth.Permission{Objects: []addonauth.Selector{addonauth.SelectorContacts}}
	got := scopesOf(t, terms(t, editInstall(addonauth.TierCommunity, grant), offerManifest(t, false, editMore), time.Time{}))["users:moderate"]
	if n, told := got.Permission.Limits["actions_per_day"]; !told || n != 0 || !strings.Contains(got.Text["en"], "0 actions") {
		t.Errorf("%+v", got)
	}
}

// A segment on what the addon writes itself counts as all (K2), and the card tells it.
func TestTermsCountASegmentOfTheAddonsOwnAsAll(t *testing.T) {
	grant := editGrant()
	grant.Permissions = addonauth.Grant{"traffic:read": {Objects: []addonauth.Selector{addonauth.SelectorSegment}},
		"users:write": {Objects: []addonauth.Selector{addonauth.SelectorOwn}}}
	grant.Segments = map[string]v3auth.Segment{"traffic:read": {Tags: []string{"vip"}}}
	const writes = `, {"scope": "users:write", "objects": "own", "optional": true, "why": {"en": "Tag its own"}}`
	got := scopesOf(t, terms(t, editInstall(addonauth.TierCommunity, grant), offerManifest(t, false, editMore+writes), time.Time{}))["traffic:read"]
	if got.CountsAs != spec.SelectorAll || got.Permission.Objects != spec.SelectorSegment {
		t.Errorf("%+v", got)
	}
}

// A contribution that needs a scope the admin took away does nothing, so it lifts no level (§8.0):
// the bot's holder is one of a crit point.
func TestTermsLeaveOutWhatDoesNotWork(t *testing.T) {
	body := []byte(strings.Replace(string(offerManifest(t, false, editMore)), `"contributes":{`, `"contributes":{"bot":{"holder":true},`, 1))
	grant := editGrant()
	grant.Permissions = addonauth.Grant{"users:read": {Objects: []addonauth.Selector{addonauth.SelectorSubject}}}
	without := terms(t, editInstall(addonauth.TierCommunity, grant), body, time.Time{})
	if without.Refused() != nil {
		t.Fatal(without.Refused())
	}
	if without.Contributes("bot.holder") || without.Contributes("events.subscribe") || without.Danger() == spec.DangerCrit {
		t.Errorf("without its scopes: holder %v, events %v, danger %v", without.Contributes("bot.holder"), without.Contributes("events.subscribe"), without.Danger())
	}
	grant.Permissions["bot:holder"] = addonauth.Permission{}
	grant.Permissions["events.payments:read"] = addonauth.Permission{Objects: []addonauth.Selector{addonauth.SelectorContacts}}
	with := terms(t, editInstall(addonauth.TierCommunity, grant), body, time.Time{})
	if !with.Contributes("bot.holder") || !with.Contributes("events.subscribe") || with.Danger() != spec.DangerCrit {
		t.Errorf("with its scopes: holder %v, events %v, danger %v", with.Contributes("bot.holder"), with.Contributes("events.subscribe"), with.Danger())
	}
}

// What an approved update changes goes from what the installation holds to what it will (§4.8): the
// numbers the admin gave, not those the manifests ask.
func TestTermsDiffOfAnUpdate(t *testing.T) {
	now := editTerms(t)
	grant := editGrant()
	grant.Slot, grant.Rev = v3auth.SlotNext, 8
	grant.Permissions["users:moderate"].Limits["actions_per_day"] = 4
	grant.Permissions["catalog:read"] = addonauth.Permission{}
	delete(grant.Permissions, "users:create")
	next := terms(t, editInstall(addonauth.TierCommunity, grant), offerManifest(t, false, editMore), time.Time{})
	d := now.DiffTo(next)
	if len(d.Added) != 1 || d.Added[0].Scope != "catalog:read" || len(d.Removed) != 1 || d.Removed[0].Scope != "users:create" || len(d.Widened) != 0 ||
		len(d.Narrowed) != 1 || d.Narrowed[0].Old != "10" || d.Narrowed[0].New != "4" {
		t.Errorf("diff %+v", d)
	}
	if back := now.DiffTo(now); back.Widens() || len(back.Removed)+len(back.Narrowed) != 0 {
		t.Errorf("a grant differs from itself: %+v", back)
	}
}

// Of a build whose manifest this panel refuses the card tells what the grant holds, in the
// contract's words, and nothing of what the build asks; its level is unknown, so it counts as crit.
func TestTermsOfAManifestThePanelRefuses(t *testing.T) {
	got := terms(t, editInstall(addonauth.TierCommunity, editGrant()), []byte(`{"ref": "acme/subs"}`), time.Time{})
	if got.Refused() == nil || got.Danger() != spec.DangerCrit || got.ContactsMax() != 0 {
		t.Fatalf("refused %v, danger %v", got.Refused(), got.Danger())
	}
	scopes := scopesOf(t, got)
	moderate := scopes["users:moderate"]
	if len(scopes) != 5 || !moderate.Given || moderate.Asked != nil || moderate.Selectors() != nil || moderate.Text["ru"] == "" || moderate.Danger != spec.DangerCrit {
		t.Errorf("%d scopes, users:moderate %+v", len(scopes), moderate)
	}
}

// The level of a build whose manifest is not known is crit, however little its grant holds: a resume of
// it takes the password (Р10).
func TestUnknownLevelCountsAsCrit(t *testing.T) {
	grant := editGrant()
	grant.Permissions, grant.Allowlists, grant.Ranges, grant.Events = addonauth.Grant{"catalog:read": {}}, nil, nil, nil
	inst := editInstall(addonauth.TierCommunity, grant)
	if got := terms(t, inst, offerManifest(t, false, editMore), time.Time{}); got.Danger() == spec.DangerCrit {
		t.Fatalf("danger %v of a known one", got.Danger())
	}
	if got := terms(t, inst, []byte(`{}`), time.Time{}); got.Danger() != spec.DangerCrit {
		t.Errorf("danger %v", got.Danger())
	}
}

// A grant of a scope a later panel no longer lets the tier hold is still told and taken away from.
func TestTermsOfAScopeNoLongerOfTheTier(t *testing.T) {
	grant := editGrant()
	grant.Permissions["no:such"] = addonauth.Permission{}
	got := terms(t, editInstall(addonauth.TierCommunity, grant), offerManifest(t, false, editMore), time.Time{})
	if got.Refused() == nil || got.Refused().Code != spec.CodeTierDenied {
		t.Fatalf("refused %v", got.Refused())
	}
	list, err := got.Scopes()
	if err != nil || len(list) != 9 || list[8].Permission.Scope != "no:such" || !list[0].Given || list[0].Danger != 0 {
		t.Errorf("scopes %+v, %v", list, err)
	}
	if edited, err := got.Edit(v3auth.GrantEdit{Take: []string{"no:such"}}, nil); err != nil || edited.Widens || len(edited.Change.Permissions) != 5 {
		t.Errorf("%+v, %v", edited, err)
	}
}
