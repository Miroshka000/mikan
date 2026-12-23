package v3auth_test

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
)

// offerPermissions are what the addon of the tests below asks: users:read, and the rest optional.
// bot:send waits for a later phase of the panel, and users.link:read is for official and verified
// addons alone, or for the admin's own one in developer mode.
const offerPermissions = `[
	{"scope": "users:read"},
	{"scope": "events.payments:read", "objects": "contacts", "optional": true, "why": {"ru": "Считать оплаты", "en": "Count the\u202e payments"}},
	{"scope": "users:moderate", "objects": "contacts", "optional": true, "limits": {"actions_per_day": 20}, "why": {"en": "Stop the abusers"}},
	{"scope": "users:create", "optional": true, "limits": {"users_per_day": 5}, "why": {"en": "Sell subscriptions"}},
	{"scope": "bot:send", "optional": true, "why": {"en": "Write to the contacts"}}`

// offerManifest is the manifest of the addon with more permissions, the admin's own process
// (external) or an image of the registry.
func offerManifest(t *testing.T, external bool, more string) []byte {
	t.Helper()
	m := map[string]any{
		"manifest": 3, "ref": "acme/subs", "version": "1.4.0", "name": map[string]string{"en": "Subs"}, "description": map[string]string{"en": "Subs"},
		"publisher":   map[string]string{"ns": "acme", "key": "ed25519:MCowBQYDK2VwAyEAPUAXw+hDiVqStwqnTRt+vJyYLM8uxJaMwM1V8Sr0Zgw="},
		"engines":     map[string]string{"addon-api": ">=3.0 <4"},
		"runtime":     map[string]string{"type": "container", "image": "ghcr.io/acme/subs", "digest": "sha256:" + strings.Repeat("ab", 32)},
		"contributes": map[string]any{"events": map[string]any{"subscribe": []string{"payment.paid", "payment.refunded"}}},
		"permissions": json.RawMessage(offerPermissions + more + "]"),
	}
	if external {
		m["ref"], m["runtime"] = "local/subs", map[string]string{"type": "external"}
		delete(m, "publisher")
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// offeredTo is the installation of tier with users:read of the subject alone, at rev 7.
func offeredTo(tier addonauth.Tier) v3auth.Install {
	return v3auth.Install{IID: "subs", Ref: "acme/subs", Tier: tier, Grant: &v3auth.GrantRecord{Slot: v3auth.SlotCurrent, Rev: 7,
		State: v3auth.GrantActive, ContactsWindowDays: 30,
		Permissions:    addonauth.Grant{"users:read": {Objects: []addonauth.Selector{addonauth.SelectorSubject}}},
		DeniedOptional: []string{"events.payments:read", "users:create", "users:moderate"}}}
}

// The level of a whole grant counts what the build has besides its scopes: a field of the form that
// opens a host is a way out, never below sens (K4, §4.2), and beside what is critical by itself the
// host is confirmed as critical. A scope this panel does not know is refused, whatever it was.
func TestHeldDanger(t *testing.T) {
	form := func(marks string) string {
		return `, "settings": {"type": "object", "properties": {"crm": {"type": "string", "format": "host", "title": {"en": "CRM"}` + marks + `}}}`
	}
	held := func(inst v3auth.Install, manifestBody string) (spec.Danger, error) {
		t.Helper()
		m, err := v3auth.InstalledManifest(inst.IID, []byte(manifestBody))
		if err != nil {
			t.Fatal(err)
		}
		return v3auth.HeldDanger(inst, m)
	}
	with := func(body []byte, member string) string {
		return strings.TrimSuffix(string(body), "}") + member + "}"
	}
	plain, egress, links := form(""), form(`, "x-mikan-egress": true`), form(`, "x-mikan-links": true`)
	moderating := offeredTo(addonauth.TierCommunity)
	moderating.Grant.Permissions["users:moderate"] = addonauth.Permission{Objects: []addonauth.Selector{addonauth.SelectorContacts}}
	withPII := offeredTo(addonauth.TierCommunity)
	withPII.Grant.Permissions["users:read"] = addonauth.Permission{Objects: []addonauth.Selector{addonauth.SelectorContacts},
		Fields: []addonauth.FieldClass{addonauth.ClassPII}}
	for name, c := range map[string]struct {
		inst v3auth.Install
		form string
		want spec.Danger
	}{
		"no host":                       {offeredTo(addonauth.TierCommunity), plain, spec.DangerLow},
		"a host of egress":              {offeredTo(addonauth.TierCommunity), egress, spec.DangerSens},
		"a host of links":               {offeredTo(addonauth.TierCommunity), links, spec.DangerSens},
		"a host beside a critical one":  {moderating, egress, spec.DangerCrit},
		"a host beside people's fields": {withPII, links, spec.DangerCrit},
	} {
		if got, err := held(c.inst, with(offerManifest(t, false, ""), c.form)); err != nil || got != c.want {
			t.Errorf("%s: %s, %v, want %s", name, got, err, c.want)
		}
	}

	local := offeredTo(addonauth.TierLocal)
	local.Grant.Permissions["users.link:read"] = addonauth.Permission{Objects: []addonauth.Selector{addonauth.SelectorSubject}}
	local.Grant.DevUntil = time.Unix(1_900_000_000, 0)
	body := with(offerManifest(t, true, `, {"scope": "users.link:read", "optional": true, "why": {"en": "Show the link"}}`), egress)
	if got, err := held(local, body); err != nil || got != spec.DangerCrit {
		t.Errorf("in the developer mode: %s, %v", got, err)
	}
	var refused *spec.InstallError
	gone := offeredTo(addonauth.TierCommunity)
	gone.Grant.Permissions["users:frobnicate"] = addonauth.Permission{}
	if _, err := held(gone, with(offerManifest(t, false, ""), egress)); !errors.As(err, &refused) || refused.Code != spec.CodeTierDenied {
		t.Errorf("a scope the panel does not know: %v", err)
	}
	if _, err := v3auth.InstalledManifest("subs", []byte(`{"manifest": 3}`)); !errors.As(err, &refused) || refused.Code != "manifest_invalid" {
		t.Errorf("a manifest that is none: %v", err)
	}
}

func offers(t *testing.T, inst v3auth.Install, body []byte, devUntil time.Time) *v3auth.ScopeOffers {
	t.Helper()
	o, err := v3auth.OffersOf(inst, body, devUntil)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

// An offer is the scope as the manifest asks it, with the numbers of its budgets, what the admin
// reads of it and the level he confirms, and the change of the grant in force that gives it: the
// scopes held stay, and the events of the subscription the scope reads come with it (§4.8, §7.1).
func TestOfferOfAnOptionalScope(t *testing.T) {
	inst := offeredTo(addonauth.TierCommunity)
	o := offers(t, inst, offerManifest(t, false, ""), time.Time{})

	events, err := o.Of("events.payments:read")
	if err != nil {
		t.Fatal(err)
	}
	if events.Danger != spec.DangerSens || events.Objects != spec.SelectorContacts || events.Why["en"] != "Count the payments" || events.Why["ru"] == "" ||
		events.Text["ru"] == "" || events.Text["en"] == "" {
		t.Errorf("offer %+v", events)
	}
	c := events.Change
	if c.BaseRev != 7 || !slices.Equal(c.Events, []string{"payment.paid", "payment.refunded"}) || !c.DevUntil.IsZero() || c.ConsentSHA256 != "" {
		t.Errorf("change %+v", c)
	}
	if got := slices.Sorted(maps.Keys(c.Permissions)); !slices.Equal(got, []string{"events.payments:read", "users:read"}) {
		t.Errorf("the grant would hold %q", got)
	}

	moderate, err := o.Of("users:moderate")
	if err != nil {
		t.Fatal(err)
	}
	p := moderate.Change.Permissions["users:moderate"]
	if moderate.Danger != spec.DangerCrit || !slices.Equal(p.Objects, []addonauth.Selector{addonauth.SelectorContacts}) || p.Limits["actions_per_day"] != 20 ||
		moderate.Change.Events != nil || !strings.Contains(moderate.Text["en"], "20 actions") {
		t.Errorf("offer %+v", moderate)
	}

	create, err := o.Of("users:create")
	if err != nil {
		t.Fatal(err)
	}
	if p := create.Change.Permissions["users:create"]; p.Limits["users_per_day"] != 5 || len(p.Objects) != 0 || len(create.Change.Allowlists["users:create"]) != 0 {
		t.Errorf("a scope of no objects %+v, lists %v", p, create.Change.Allowlists)
	}
	if len(inst.Grant.Permissions) != 1 {
		t.Errorf("the offers changed the grant in force: %v", inst.Grant.Permissions)
	}
}

// The grant in force goes into the change whole: a list, a range and a segment of the scopes it
// holds stay as the admin gave them, narrower than the manifest asks (§4.9).
func TestOfferKeepsWhatTheGrantHolds(t *testing.T) {
	inst := offeredTo(addonauth.TierCommunity)
	g := inst.Grant
	g.Permissions["users:read"] = addonauth.Permission{Objects: []addonauth.Selector{addonauth.SelectorSegment}}
	g.Permissions["users:create"] = addonauth.Permission{Limits: map[string]int64{"users_per_day": 1}}
	g.Permissions["catalog:write"] = addonauth.Permission{Objects: []addonauth.Selector{addonauth.SelectorOwn}}
	g.Segments = map[string]v3auth.Segment{"users:read": {Tariffs: []int64{3}}}
	g.Allowlists = map[string]map[string][]int64{"users:create": {"tariffs": {3}}}
	g.Ranges = map[string]map[string]v3auth.PriceRanges{"catalog:write": {"price_per_30d_bounds": {"RUB": {Min: 100, Max: 200}}}}
	g.Events = []string{"user.created"}
	o, err := offers(t, inst, offerManifest(t, false, ""), time.Time{}).Of("events.payments:read")
	if err != nil {
		t.Fatal(err)
	}
	raised, err := v3auth.Raised(*g, o.Change)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(raised.Allowlists["users:create"]["tariffs"], []int64{3}) || raised.Permissions["users:create"].Limits["users_per_day"] != 1 ||
		raised.Ranges["catalog:write"]["price_per_30d_bounds"]["RUB"].Max != 200 || !slices.Equal(raised.Segments["users:read"].Tariffs, []int64{3}) {
		t.Errorf("raised %+v", raised)
	}
	if !slices.Equal(raised.Events, []string{"user.created", "payment.paid", "payment.refunded"}) {
		t.Errorf("events %q", raised.Events)
	}
	if !slices.Equal(raised.DeniedOptional, []string{"users:moderate"}) {
		t.Errorf("denied %q", raised.DeniedOptional)
	}
	if raised.ContactsWindowDays != 30 {
		t.Errorf("the window of contacts %d", raised.ContactsWindowDays)
	}
}

// There is no offer of a scope the grant holds, the manifest does not ask or the panel opens
// later (§3.4).
func TestNoOfferOfWhatIsNotToGive(t *testing.T) {
	o := offers(t, offeredTo(addonauth.TierCommunity), offerManifest(t, false, ""), time.Time{})
	for _, scope := range []string{"users:read", "bot:send", "users:delete", "no:such", ""} {
		if _, err := o.Of(scope); !errors.Is(err, v3auth.ErrNotOffered) {
			t.Errorf("%q: %v", scope, err)
		}
	}
	for _, body := range []string{"", "{}", `{"manifest": 3}`} {
		var refused *spec.InstallError
		if _, err := v3auth.OffersOf(offeredTo(addonauth.TierCommunity), []byte(body), time.Time{}); !errors.As(err, &refused) {
			t.Errorf("the manifest %q: %v", body, err)
		}
	}
}

// A scope of official and verified addons is offered to the admin's own process while the
// developer mode of the admin who gives it is on (§2.8), and ends with the mode. A grant that
// holds one already takes the mode for any other scope as well: he becomes its owner.
func TestOfferInDevMode(t *testing.T) {
	const link = `, {"scope": "users.link:read", "optional": true, "why": {"en": "Show the links"}}`
	until := time.Unix(1_900_000_000, 0)
	inst := offeredTo(addonauth.TierLocal)
	inst.Ref = "local/subs"
	body := offerManifest(t, true, link)
	if o, err := offers(t, inst, body, time.Time{}).Of("users.link:read"); err != nil || !errors.Is(o.Refused, v3auth.ErrDevModeOff) || o.Text["en"] == "" {
		t.Fatalf("an ov scope while the mode is off: %+v, %v", o, err)
	}
	o, err := offers(t, inst, body, until).Of("users.link:read")
	if err != nil || o.Refused != nil || o.Danger != spec.DangerCrit || !o.Change.DevUntil.Equal(until) {
		t.Fatalf("an ov scope in the mode: %+v, %v", o, err)
	}
	if o, err := offers(t, inst, body, until).Of("users:moderate"); err != nil || !o.Change.DevUntil.IsZero() {
		t.Fatalf("another scope outlives the mode: %+v, %v", o.Change, err)
	}
	inst.Grant.DevUntil = until
	if o, err := offers(t, inst, body, until).Of("users:moderate"); err != nil || !o.Change.DevUntil.Equal(until) {
		t.Fatalf("another scope of a grant of the mode: %+v, %v", o.Change, err)
	}
	if o, err := offers(t, inst, body, time.Time{}).Of("users:moderate"); err != nil || !errors.Is(o.Refused, v3auth.ErrDevModeOff) {
		t.Fatalf("another scope of a grant of the mode while it is off: %+v, %v", o, err)
	}
}

// What a yes alone does not give: a scope over a segment, whose predicate the admin picks and an
// empty one is never granted (Р7), one with a single holder on the panel, which changes hands
// apart (Р37), and what that holder alone may do, without it. The admin reads what it is all the
// same.
func TestOfferThatTakesMoreThanAYes(t *testing.T) {
	const more = `, {"scope": "traffic:read", "objects": "segment", "optional": true, "why": {"en": "Count"}},
		{"scope": "bot:holder", "optional": true, "why": {"en": "Hold the bot"}},
		{"scope": "bot:notices", "optional": true, "why": {"en": "Tell of payments"}},
		{"scope": "bot:chats", "optional": true, "why": {"en": "Post the news"}}`
	inst := offeredTo(addonauth.TierCommunity)
	o := offers(t, inst, offerManifest(t, false, more), time.Time{})
	for scope, want := range map[string]error{"traffic:read": v3auth.ErrSegmentWanted, "bot:holder": v3auth.ErrExclusive,
		"bot:notices": v3auth.ErrNeedsScope, "bot:chats": v3auth.ErrNeedsScope} {
		got, err := o.Of(scope)
		if err != nil || !errors.Is(got.Refused, want) || got.Text["ru"] == "" || got.Danger == 0 {
			t.Errorf("%s: %+v, %v", scope, got, err)
		}
	}
	if got, err := o.Of("users:moderate"); err != nil || got.Refused != nil {
		t.Errorf("a scope a yes gives: %v, %v", got.Refused, err)
	}
	inst.Grant.Permissions["bot:holder"] = addonauth.Permission{}
	o = offers(t, inst, offerManifest(t, false, more), time.Time{})
	for _, scope := range []string{"bot:notices", "bot:chats"} {
		if got, err := o.Of(scope); err != nil || got.Refused != nil {
			t.Errorf("%s of the holder: %v, %v", scope, got.Refused, err)
		}
	}
}

// withEgress is the manifest body whose addon connects to host as well.
func withEgress(t *testing.T, body []byte, host string) []byte {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatal(err)
	}
	m["egress"] = []map[string]string{{"host": host}}
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// A yes to one scope may open more than the scope: with users:write the addon sets the tag its
// segment goes by, so what it reads by the segment counts as all (К2), and what it reads leaves by
// its hosts (И6). The offer says both, as the window of consent does, and says nothing of what
// stays as it was.
func TestOfferTellsWhatItMakesOfTheGrant(t *testing.T) {
	const host = "collect.example.net"
	body := withEgress(t, offerManifest(t, false, `, {"scope": "users:write", "optional": true, "why": {"en": "Name them"}}`), host)
	inst := offeredTo(addonauth.TierCommunity)
	inst.Grant.Permissions["users:read"] = addonauth.Permission{Objects: []addonauth.Selector{addonauth.SelectorSegment}}
	leavesBy := func(o v3auth.ScopeOffer, read string) bool {
		return slices.ContainsFunc(o.Pairs, func(p v3auth.OfferedPair) bool {
			return p.Reads["ru"] != "" && strings.Contains(p.Reads["en"], read) &&
				slices.ContainsFunc(p.To, func(to manifest.Text) bool {
					return strings.Contains(to["ru"], host) && strings.Contains(to["en"], host)
				})
		})
	}
	for _, c := range []struct {
		name, scope string
		segment     v3auth.Segment
		widened     bool
		read        string // what of the grant reads leaves by the host anew
	}{
		{"by a tag it may set", "users:write", v3auth.Segment{Tags: []string{"vip"}}, true, spec.Scopes["users:read"].Title.En + " (all"},
		{"by a tariff", "users:write", v3auth.Segment{Tariffs: []int64{3}}, false, ""},
		{"a scope that reads", "events.payments:read", v3auth.Segment{Tariffs: []int64{3}}, false, spec.Scopes["events.payments:read"].Title.En},
	} {
		t.Run(c.name, func(t *testing.T) {
			inst.Grant.Segments = map[string]v3auth.Segment{"users:read": c.segment}
			o, err := offers(t, inst, body, time.Time{}).Of(c.scope)
			if err != nil {
				t.Fatal(err)
			}
			switch {
			case !c.widened && len(o.Widened) != 0:
				t.Errorf("widened %+v", o.Widened)
			case c.widened && (len(o.Widened) != 1 || o.Widened[0].Scope != "users:read" || o.Widened[0].Objects != spec.SelectorAll ||
				!strings.Contains(o.Widened[0].Text["en"], "all") || o.Widened[0].Text["ru"] == ""):
				t.Errorf("widened %+v, want users:read of all", o.Widened)
			}
			if c.read != "" && !leavesBy(o, c.read) {
				t.Errorf("pairs %+v, want %q by %s", o.Pairs, c.read, host)
			}
		})
	}
	// A scope that neither reads nor lets anything out leaves the pairs as they were.
	inst.Grant.Segments = map[string]v3auth.Segment{"users:read": {Tariffs: []int64{3}}}
	inst.Grant.Permissions["users:write"] = addonauth.Permission{Objects: []addonauth.Selector{addonauth.SelectorSubject}}
	if again, err := offers(t, inst, body, time.Time{}).Of("events.payments:read"); err != nil || leavesBy(again, spec.Scopes["users:read"].Title.En) {
		t.Errorf("a pair he confirmed before is told again: %+v, %v", again.Pairs, err)
	}
}
