package spec

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// rule is a manifest of one way and what the check says of it, "" when it passes.
type rule struct {
	name, members, want string
}

func checkRules(t *testing.T, way string, rules []rule) {
	t.Helper()
	for _, r := range rules {
		if _, got := checkWith(t, installs[way], r.members); got != r.want {
			t.Errorf("%s, %s: got %q, want %q", way, r.name, got, r.want)
		}
	}
}

// §4.1, §4.6: a permission names a scope once, with a selector, fields and refs the scope has,
// asks no budget above the scope's maximum and says why when it is sens or crit.
func TestCheckManifestPermissions(t *testing.T) {
	permission := func(members string) string { return `"permissions": [{` + members + `}]` }
	asking := func(scope, limits string) string {
		return permission(`"scope": "` + scope + `", "limits": {` + limits + `}, ` + why)
	}
	checkRules(t, "community", []rule{
		{"an unknown scope", permission(`"scope": "users:everything", ` + why), "manifest_invalid /permissions/0/scope"},
		{"a scope twice", `"permissions": [{"scope": "catalog:read"}, {"scope": "stats:read"}, {"scope": "catalog:read", "optional": true}]`, "manifest_invalid /permissions/2/scope"},
		{"an unknown scope twice", `"permissions": [{"scope": "a:b", "optional": true}, {"scope": "a:b", "optional": true}]`, "manifest_invalid /permissions/1/scope"},
		{"a selector of the scope", permission(`"scope": "users:read", "objects": "contacts", ` + why), ""},
		{"a selector of other scopes", permission(`"scope": "users:delete", "objects": "all", ` + why), "manifest_invalid /permissions/0/objects"},
		{"a selector of a scope without objects", permission(`"scope": "catalog:read", "objects": "all"`), "manifest_invalid /permissions/0/objects"},
		{"the event of a read", permission(`"scope": "users:read", "objects": "event", ` + why), "manifest_invalid /permissions/0/objects"},
		{"a field class of the scope", permission(`"scope": "users:read", "fields": ["pii"], ` + why), ""},
		{"a field class of its own scope alone", permission(`"scope": "users:read", "fields": ["pii", "credential"], ` + why), "manifest_invalid /permissions/0/fields/1"},
		{"a field class of a scope without any", permission(`"scope": "service:read", "fields": ["pii"]`), "manifest_invalid /permissions/0/fields/0"},
		{"refs of events.x:read", permission(`"scope": "events.x:read", "refs": ["acme/other"]`), ""},
		{"events.x:read of nobody", permission(`"scope": "events.x:read"`), "manifest_invalid /permissions/0/refs"},
		{"refs of another scope", permission(`"scope": "catalog:read", "refs": ["acme/other"]`), "manifest_invalid /permissions/0/refs"},

		{"a budget up to its maximum", asking("users:grant", `"days_per_day": 3650, "switches_per_day": 0`), ""},
		{"a budget above its maximum", asking("users:grant", `"days_per_day": 3651`), "manifest_invalid /permissions/0/limits/days_per_day"},
		{"a size up to its maximum", asking("users:grant", `"bytes_per_day": "100TiB"`), ""},
		{"a size a byte above it", asking("users:grant", `"bytes_per_day": 109951162777601`), "manifest_invalid /permissions/0/limits/bytes_per_day"},
		{"a size above it", asking("users:grant", `"bytes_per_day": "100.1TiB"`), "manifest_invalid /permissions/0/limits/bytes_per_day"},
		{"a size beyond any number", asking("users:grant", `"bytes_per_day": "99999999999999999999TiB"`), "manifest_invalid /permissions/0/limits/bytes_per_day"},
		{"a size written at length", asking("users:grant", `"bytes_per_day": "`+strings.Repeat("0", 60000)+`1B"`), "manifest_invalid /permissions/0/limits/bytes_per_day"},
		{"a size for a number of days", asking("users:grant", `"days_per_day": "30B"`), "manifest_invalid /permissions/0/limits/days_per_day"},
		{"a budget of another scope", asking("users:grant", `"users_per_day": 1`), "manifest_invalid /permissions/0/limits/users_per_day"},
		{"a budget of the installation", asking("users:read", `"rps": 10`), "manifest_invalid /permissions/0/limits/rps"},
		{"a list the admin picks", asking("users:create", `"tariffs": 1`), "manifest_invalid /permissions/0/limits/tariffs"},
		{"a range the admin picks", asking("catalog:write", `"price_per_30d_bounds": 1`), "manifest_invalid /permissions/0/limits/price_per_30d_bounds"},

		{"no why at low", permission(`"scope": "users:read"`), ""},
		{"no why at sens by the selector", permission(`"scope": "users:read", "objects": "all"`), "manifest_invalid /permissions/0/why"},
		{"no why at sens by the field", permission(`"scope": "users:read", "fields": ["pii"]`), "manifest_invalid /permissions/0/why"},
		{"no why at crit", permission(`"scope": "users:grant"`), "manifest_invalid /permissions/0/why"},
		{"no why of an optional scope", permission(`"scope": "users:grant", "optional": true`), "manifest_invalid /permissions/0/why"},
		{"no why of a later phase", permission(`"scope": "bot:send"`), "manifest_invalid /permissions/0/why"},
		{"a why that shows nothing", permission(`"scope": "users:grant", "why": {"en": "\u200b\u202e \u3164", "de": "Gebraucht"}`), "manifest_invalid /permissions/0/why"},
		{"a low why that shows nothing", permission(`"scope": "catalog:read", "why": {"en": "\u2800"}`), "manifest_invalid /permissions/0/why"},
	})
}

// required and optional are a permission of the scope with a why, the second the admin's to leave
// out, and permissions those of a manifest.
func required(scope string) string { return `{"scope": "` + scope + `", ` + why + `}` }

func optional(scope string) string {
	return `{"scope": "` + scope + `", "optional": true, ` + why + `}`
}

func permissions(list ...string) string { return `"permissions": [` + strings.Join(list, ",") + `]` }

// §4.3, §7.5: the notices of the bot are its holder's alone, so they come with the scope of the
// holder, and with one the admin may leave out they are his to leave out as well.
func TestCheckManifestScopesThatNeedAnother(t *testing.T) {
	const (
		first  = "manifest_invalid /permissions/0/scope"
		second = "manifest_invalid /permissions/1/scope"
	)
	rules := []rule{
		{"the holder's notices", permissions(required("bot:holder"), required("bot:notices")), ""},
		{"in the other order", permissions(required("bot:notices"), required("bot:holder")), ""},
		{"notices a holder may go without", permissions(required("bot:holder"), optional("bot:notices")), ""},
		{"both optional", permissions(optional("bot:holder"), optional("bot:notices")), ""},
		{"notices of no holder", permissions(required("bot:notices")), first},
		{"optional notices of no holder", permissions(optional("bot:notices")), first},
		{"notices of a holder the admin may refuse", permissions(optional("bot:holder"), required("bot:notices")), second},
		{"beside other scopes", permissions(required("accounts:read"), required("bot:notices"), required("billing:invoice")), second},
	}
	for way := range installs {
		checkRules(t, way, rules)
	}
}

// §4.3, §8.9: until a later phase opens bot:send, the holder's proxy is the only way into a chat
// the admin granted. A phase refuses nothing (Р36), so without the holder bot:chats waits for it.
func TestCheckManifestChatsWaitWithoutTheHolder(t *testing.T) {
	for name, tc := range map[string]struct {
		permissions string
		given       bool
	}{
		"alone":                              {permissions(required("bot:chats")), false},
		"optional":                           {permissions(optional("bot:chats")), false},
		"beside another that waits":          {permissions(required("bot:chats"), required("bot:send")), false},
		"with the holder":                    {permissions(required("bot:chats"), required("bot:holder")), true},
		"with a holder the admin may refuse": {permissions(optional("bot:holder"), required("bot:chats")), true},
	} {
		got, e := checkWith(t, installs["community"], tc.permissions)
		waits := slices.Contains(got.Grant.Inactive, Inactive{Scope: "bot:chats", Reason: InactivePhase})
		if e != "" || asksScope(got.Grant, "bot:chats") != tc.given || waits == tc.given {
			t.Errorf("%s: %q, permissions %v, inactive %v", name, e, got.Grant.Permissions, got.Grant.Inactive)
		}
		if !tc.given && (len(got.Optional) != 0 || len(got.Assessment.Channels) != 0) {
			t.Errorf("%s: optional %v, channels %v of what waits", name, got.Optional, got.Assessment.Channels)
		}
	}
}

// A why is wanted exactly where Assess finds the permission sens or crit, for every scope,
// selector, field class and tier: the check counts the danger without the rest of the grant.
func TestWhyIsWantedByTheDanger(t *testing.T) {
	for name, in := range installs {
		for _, scope := range ScopeNames {
			s := Scopes[scope]
			for _, objects := range append([]Selector{""}, s.Objects...) {
				for _, fields := range [][]FieldClass{nil, s.OptionalFields} {
					if slices.Contains([]Selector{SelectorGranted, SelectorBotContacts, SelectorRefs}, objects) || Eligible(Permission{Scope: scope}, in.tier, in.devMode, in.runtime, false) != nil {
						continue // the schema has no such selector, or the tier is refused
					}
					p := manifest.Permission{Scope: scope, Objects: string(objects)}
					for _, f := range fields {
						p.Fields = append(p.Fields, string(f))
					}
					if slices.Contains(s.Objects, SelectorRefs) {
						p.Refs = []string{"acme/other"}
					}
					a, err := Assess(Grant{Permissions: []Permission{{Scope: scope, Objects: objects, Fields: fields}}}, in.tier, inDevMode(in.tier, in.devMode, in.runtime, false))
					if err != nil {
						t.Fatal(err)
					}
					m := manifestWith(t, in, "")
					m.Permissions = []manifest.Permission{p}
					_, e := CheckManifest(m, in.env())
					want := ""
					if a.Permissions[0].Danger >= DangerSens {
						want = "manifest_invalid /permissions/0/why"
					}
					if got := verdict(e); got != want {
						t.Errorf("%s: %s %s %v is %s: got %q, want %q", name, scope, objects, fields, a.Permissions[0].Danger, got, want)
					}
				}
			}
		}
	}
}

// §3.4, §7.1, §8.2: a contribution has the scope that makes it work, and a subscription names
// events there are.
func TestCheckManifestContributions(t *testing.T) {
	const (
		first    = "manifest_invalid /contributes/events/subscribe/0"
		payments = `"permissions": [{"scope": "events.payments:read", ` + why + `}]`
		others   = `"permissions": [{"scope": "events.x:read", "refs": ["other/rewards"]}]`
	)
	subscribe := func(types string) string { return `"contributes": {"events": {"subscribe": [` + types + `]}}` }
	checkRules(t, "community", []rule{
		{"the holder", `"contributes": {"bot": {"holder": true}}, "permissions": [{"scope": "bot:holder", ` + why + `}]`, ""},
		{"the holder without its scope", `"contributes": {"bot": {"holder": true}}, "permissions": [{"scope": "accounts:read"}]`, "manifest_invalid /contributes/bot/holder"},
		{"no holder", `"contributes": {"bot": {"holder": false}}`, ""},

		{"an event with its scope", subscribe(`"payment.paid", "payment.refunded"`) + "," + payments, ""},
		{"an event with the scope of others", subscribe(`"user.expired"`) + "," + payments, first},
		{"an event without a scope", subscribe(`"payment.paid"`), first},
		{"the second of the events", subscribe(`"payment.paid", "node.down"`) + "," + payments, "manifest_invalid /contributes/events/subscribe/1"},
		{"an event there is not", subscribe(`"payment.stolen"`) + "," + payments, first},
		{"a group of events", subscribe(`"payment.*"`) + "," + payments, first},
		{"an event that comes by itself", subscribe(`"gap"`) + "," + payments, first},

		{"the events of an addon", subscribe(`"x.other.rewards.*", "x.other.rewards.bonus.paid"`) + "," + others, ""},
		{"the events of an addon not in refs", subscribe(`"x.other.reward.*"`) + "," + others, first},
		{"the events of an addon without a scope", subscribe(`"x.other.rewards.*"`), first},
		{"the events of a publisher", subscribe(`"x.other.*"`) + "," + others, first},
		{"the events of everyone", subscribe(`"x.*"`) + "," + others, first},
	})
}

// §2.1, §2.5: a namespace is its owner's.
func TestCheckManifestNamespaces(t *testing.T) {
	signed := func(ns string) string {
		return `"ref": "` + ns + `/tool", "publisher": {"ns": "` + ns + `", "key": "` + testPublisherKey + `"}`
	}
	for _, ns := range []string{"mikan", "core", "legacy"} {
		for _, way := range []string{"verified", "community", "local", "local external, dev"} {
			checkRules(t, way, []rule{{ns, signed(ns), "ns_reserved " + ns}})
		}
	}
	for _, way := range []string{"verified", "community", "local", "local external, dev"} {
		checkRules(t, way, []rule{
			{"getmikan off the catalog", signed("getmikan"), "ns_reserved getmikan"},
			{"local with a signature", signed("local"), "ns_reserved local"},
			{"a namespace that starts as a closed one", signed("mikan-fan"), ""},
		})
	}
	checkRules(t, "official", []rule{
		{"another's addon in the catalog", signed("acme"), "publisher_mismatch"},
		{"a closed namespace in the catalog", signed("core"), "ns_reserved core"},
	})
	unsigned := manifestWith(t, installs["local"], "")
	for _, tier := range []Tier{TierOfficial, TierVerified, TierCommunity} {
		env := installs["community"].env()
		env.Tier = tier
		unsigned.Runtime.Image = "ghcr.io/getmikan/tool"
		unsigned.Source = &manifest.Source{Repo: "github.com/acme/tool"}
		if _, e := CheckManifest(unsigned, env); verdict(e) != "manifest_signature" {
			t.Errorf("an unsigned manifest at %s: %v", tier, e)
		}
	}
}

// Parse holds an unsigned manifest to local/<name>, and the check does not lean on it.
func TestCheckManifestRefusesAnUnsignedManifestOfOthers(t *testing.T) {
	m := manifestWith(t, installs["local"], "")
	m.Ref = "acme/tool"
	if _, e := CheckManifest(m, installs["local"].env()); verdict(e) != "manifest_signature" {
		t.Errorf("got %v", e)
	}
}

// x is one character, which the schema's ns does not allow: the check refuses it all the same.
func TestCheckManifestRefusesTheNamespaceX(t *testing.T) {
	m := manifestWith(t, installs["community"], "")
	m.Ref, m.Publisher.NS = "x/tool", "x"
	if _, e := CheckManifest(m, installs["community"].env()); verdict(e) != "ns_reserved x" {
		t.Errorf("got %v", e)
	}
}

// core has no addons, and an environment without a tier is nobody's: neither installs.
func TestCheckManifestRefusesATierWithoutInstalls(t *testing.T) {
	for _, tier := range []Tier{TierCore, "", "partner"} {
		env := installs["community"].env()
		env.Tier = tier
		if _, e := CheckManifest(manifestWith(t, installs["community"], ""), env); e == nil || e.Code != CodeTierDenied {
			t.Errorf("%q: got %v", tier, e)
		}
	}
}

func TestCheckManifestWantsTheSourceOfAVerifiedAddon(t *testing.T) {
	for name, in := range installs {
		m := manifestWith(t, in, "")
		m.Source = nil
		want := ""
		if in.tier == TierVerified {
			want = "manifest_invalid /source"
		}
		if _, e := CheckManifest(m, in.env()); verdict(e) != want {
			t.Errorf("%s: got %v, want %q", name, e, want)
		}
	}
}

// §3.2: the grant never carries a container without its limits, whoever made the manifest.
func TestCheckManifestRuntimeNumbers(t *testing.T) {
	in := installs["community"]
	for _, tc := range []struct {
		memMB int
		cpus  float64
		want  string
	}{
		{64, 0.1, ""}, {512, 1, ""},
		{0, 0.25, "manifest_invalid /runtime/mem_mb"}, {63, 0.25, "manifest_invalid /runtime/mem_mb"}, {513, 0.25, "manifest_invalid /runtime/mem_mb"},
		{128, 0, "manifest_invalid /runtime/cpus"}, {128, 0.05, "manifest_invalid /runtime/cpus"}, {128, 1.5, "manifest_invalid /runtime/cpus"},
		{128, math.NaN(), "manifest_invalid /runtime/cpus"}, {128, math.Inf(1), "manifest_invalid /runtime/cpus"},
	} {
		m := manifestWith(t, in, "")
		m.Runtime.MemMB, m.Runtime.CPUs = tc.memMB, tc.cpus
		got, e := CheckManifest(m, in.env())
		if verdict(e) != tc.want || e == nil && (got.Grant.Runtime.MemMB != tc.memMB || got.Grant.Runtime.CPUs != tc.cpus) {
			t.Errorf("%d MiB and %v CPU: %v %+v, want %q", tc.memMB, tc.cpus, e, got.Grant.Runtime, tc.want)
		}
	}
	if got, e := checkWith(t, in, ""); e != "" || got.Grant.Runtime != (Runtime{Type: "container", Image: "ghcr.io/acme/tool", MemMB: 128, CPUs: 0.25}) {
		t.Errorf("a container by default: %q %+v", e, got.Grant.Runtime)
	}
}

// §12.2, §14.2: engines.features are the panel's, those of an open phase.
func TestCheckManifestPanelFeatures(t *testing.T) {
	if got, want := PanelFeatures(), []string{"inbox.batch", "kv.batch", "ui.bundle"}; !slices.Equal(got, want) {
		t.Errorf("PanelFeatures() = %v, want %v", got, want)
	}
	engines := func(features string) string {
		return `"engines": {"addon-api": ">=3.0 <4", "features": [` + features + `]}`
	}
	checkRules(t, "community", []rule{
		{"features of the panel", engines(`"inbox.batch", "ui.bundle"`), ""},
		{"an unknown feature", engines(`"inbox.batch", "time.travel"`), "panel_outdated time.travel"},
		{"a feature of a later phase", engines(`"bot.router"`), "panel_outdated bot.router"},
		{"a feature of the SDK", engines(`"relay"`), "panel_outdated relay"},
		{"an unknown feature beside a scope of a newer panel", engines(`"time.travel"`) + `, "permissions": [{"scope": "time:read"}]`, "panel_outdated time.travel"},
	})
}

// §14.2, §14.4: the runtime needs the host's capabilities, each with those it rests on, and a
// host without any names the one that brings v3.
func TestCheckManifestHostFeatures(t *testing.T) {
	without := func(names ...string) []string {
		return slices.DeleteFunc(slices.Clone(allHostFeatures), func(f string) bool { return slices.Contains(names, f) })
	}
	for _, tc := range []struct {
		way  string
		have []string
		want string
	}{
		{"community", allHostFeatures, ""},
		{"community", append([]string{"time-travel"}, allHostFeatures...), ""},
		{"community", nil, "host_outdated addons-v3"},
		{"community", without("addons-v3"), "host_outdated addons-v3"},
		{"community", without("egress"), "host_outdated egress"},
		{"community", without("uid"), "host_outdated uid"},
		{"local external", nil, "host_outdated addons-v3"},
		{"local external", without("nft"), "host_outdated nft"},
	} {
		env := installs[tc.way].env()
		env.HostFeatures = tc.have
		if _, e := CheckManifest(manifestWith(t, installs[tc.way], ""), env); verdict(e) != tc.want {
			t.Errorf("%s with %v: got %v, want %q", tc.way, tc.have, e, tc.want)
		}
	}
	// A host that says it runs WebAssembly does not make a panel of phase 1 run it.
	in := installs["community"]
	in.runtime = "wasm"
	env := in.env()
	env.HostFeatures = append([]string{"wasm"}, allHostFeatures...)
	m := manifestWith(t, in, `"runtime": {"type": "wasm", "module": "sha256:`+strings.Repeat("ab", 32)+`"}`)
	if _, e := CheckManifest(m, env); verdict(e) != "host_outdated wasm" {
		t.Errorf("wasm on a newer host: %v", e)
	}
}

// Р3: the checks go in one order, so one manifest has one refusal: the capabilities of the
// panel, what is wrong with the manifest, the tier, the host; a closed phase refuses nothing
// and comes before the host.
func TestCheckManifestOrder(t *testing.T) {
	const (
		feature = `"engines": {"addon-api": ">=3.0 <4", "features": ["time.travel"]}`
		noWhy   = `"permissions": [{"scope": "users.link:read"}]`
		ov      = `"permissions": [{"scope": "users.link:read", ` + why + `}]`
		wasm    = `"runtime": {"type": "wasm", "module": "sha256:abababababababababababababababababababababababababababababababab"}`
		node    = `"contributes": {"node": {"data": true}}`
	)
	checkRules(t, "community", []rule{
		{"a feature before the manifest", feature + "," + noWhy, "panel_outdated time.travel"},
		{"the manifest before the tier", noWhy + "," + wasm, "manifest_invalid /permissions/0/why"},
		{"the tier before the phase", node, "tier_denied contributes.node.data"},
		{"the tier before the host", ov + "," + wasm, "tier_denied users.link:read"},
	})
	got, e := checkWith(t, installs["official"], node)
	if want := []Inactive{{Point: "node.data", Reason: InactivePhase}}; e != "" || !slices.Equal(got.Grant.Inactive, want) {
		t.Errorf("a phase before the host: %q %v, want %v", e, got.Grant.Inactive, want)
	}
}

// What Parse refuses keeps its code, with the value errors.yaml gives it.
func TestParseRefusal(t *testing.T) {
	for _, tc := range []struct{ name, members, want string }{
		{"a newer addon API before a broken field", `"engines": {"addon-api": ">=3.1"}, "permissions": 5`, "panel_outdated addon-api 3.1"},
		{"an upper bound", `"engines": {"addon-api": ">=3.0 <3.2"}`, "manifest_invalid /engines/addon-api"},
		{"an unknown contribution", `"contributes": {"widgets": {}}`, "panel_outdated contributes.widgets"},
		{"no publisher", `"ref": "acme/tool"`, "manifest_signature"},
		{"a field of another type", `"permissions": 5`, "manifest_invalid /permissions"},
	} {
		doc := installs["local"].members()
		if err := json.Unmarshal([]byte("{"+tc.members+"}"), &doc); err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		_, err = manifest.Parse(b)
		var refused *manifest.Error
		if !errors.As(err, &refused) {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got := ParseRefusal(refused); verdict(got) != tc.want || got.Reason == "" {
			t.Errorf("%s: got %+v, want %q", tc.name, got, tc.want)
		}
	}
}

// Every code of a refusal is one the install answers with, and has a value exactly when
// errors.yaml says so.
func TestInstallErrorCodes(t *testing.T) {
	for code, value := range map[string]bool{
		manifest.CodeInvalid: true, manifest.CodePanelOutdated: true, manifest.CodeSignature: false,
		CodeNSReserved: true, CodePublisherMismatch: false, CodeTierDenied: true, CodeHostOutdated: true,
	} {
		if e, ok := Errors[code]; !ok || (e.Value != "") != value {
			t.Errorf("%s: %+v", code, e)
		}
	}
}

// The §3.1 example installs in the release of v3 as the grant written by hand, of the same
// danger: what a later phase brings waits, bot:send is not given.
func TestCheckManifestOfTheReferralsExample(t *testing.T) {
	m := fixtureManifest(t, "referrals")
	got, e := CheckManifest(m, installs["community"].env())
	if e != nil {
		t.Fatal(e)
	}
	want := referralsGrant()
	want.Permissions = append(want.Permissions, Permission{Scope: "billing.payments:read", Objects: SelectorContacts})
	want.PublisherFP = "SHA256:OfcT0KZEJT8EUpQhufUbmwiXnQgpWVnE85kO5hf1E58"
	bySomeOrder := func(a, b Inactive) int { return strings.Compare(a.Point+a.Scope, b.Point+b.Scope) }
	slices.SortFunc(want.Inactive, bySomeOrder)
	slices.Sort(want.Contributes)
	slices.SortFunc(got.Grant.Inactive, bySomeOrder)
	if !reflect.DeepEqual(got.Grant, want) {
		t.Errorf("the grant is\n%+v, want\n%+v", got.Grant, want)
	}
	byHand, err := Assess(want, TierCommunity, false)
	if err != nil {
		t.Fatal(err)
	}
	if got.Assessment.Danger != byHand.Danger || !slices.Equal(got.Assessment.Combos, byHand.Combos) || !slices.Equal(got.Assessment.Channels, byHand.Channels) {
		t.Errorf("assessed %+v, by hand %+v", got.Assessment, byHand)
	}
	if !slices.Equal(got.Optional, []string{"billing.payments:read"}) || !slices.Equal(got.Events, []string{"payment.paid"}) || got.DevMode {
		t.Errorf("optional %v, events %v, developer mode %t", got.Optional, got.Events, got.DevMode)
	}
}

// fixtureManifest reads a manifest of testdata/addons-v3/manifests/valid.
func fixtureManifest(t *testing.T, name string) *manifest.Manifest {
	t.Helper()
	return readManifest(t, "../../../../testdata/addons-v3/manifests/valid/"+name+".json")
}

func readManifest(t *testing.T, path string) *manifest.Manifest {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Parse(b)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return m
}

// The manifests authors start from install as community addons.
func TestCheckManifestOfTheExamples(t *testing.T) {
	examples, err := filepath.Glob("../../../../sdk/*/examples/*/mikan.addon.json")
	if err != nil || len(examples) < 3 {
		t.Fatalf("the SDK examples are %v (%v)", examples, err)
	}
	for _, path := range examples {
		if _, e := CheckManifest(readManifest(t, path), installs["community"].env()); e != nil {
			t.Errorf("%s: %v", path, e)
		}
	}
	got, e := CheckManifest(fixtureManifest(t, "local-external"), installs["local external"].env())
	if e != nil || !slices.Equal(got.Grant.SettingsExtensions, []string{ExtensionEgress, ExtensionLinks}) || got.Grant.PublisherFP != "" {
		t.Errorf("local-external: %v, extensions %v, fingerprint %q", e, got.Grant.SettingsExtensions, got.Grant.PublisherFP)
	}
	if _, e := CheckManifest(fixtureManifest(t, "wasm"), installs["community"].env()); verdict(e) != "host_outdated wasm" {
		t.Errorf("wasm: %v", e)
	}
}

// What the panel does not give yet, or does not know, is in no part of the grant but Inactive.
func TestCheckManifestLeavesInactiveOut(t *testing.T) {
	got, e := checkWith(t, installs["community"], `
		"permissions": [{"scope": "events.x:read", "refs": ["other/rewards"]}, {"scope": "time:read", "optional": true},
			{"scope": "storage:series", "optional": true}, {"scope": "catalog:read", "optional": true}],
		"egress": [{"host": "api.acme.dev"}],
		"secrets": {"drive": {"title": {"en": "Drive"}, "oauth2": {"authorize_url": "https://a.acme.dev/a", "token_url": "https://a.acme.dev/t"}},
			"key": {"title": {"en": "Key"}, "hosts": ["api.acme.dev"], "inject": {"query": "key"}}},
		"contributes": {"events": {"subscribe": ["x.other.rewards.*"]}, "widgets": {"optional": true}, "bot": {"callbacks": true, "links": ["acme.dev"]}}`)
	want := []Inactive{
		{Point: "bot.callbacks", Reason: InactivePhase}, {Point: "events.subscribe", Reason: InactivePhase},
		{Scope: "events.x:read", Reason: InactivePhase}, {Scope: "storage:series", Reason: InactivePhase},
		{Point: "secrets.drive", Reason: InactivePhase},
		{Scope: "time:read", Reason: InactiveUnsupported}, {Point: "widgets", Reason: InactiveUnsupported},
	}
	if e != "" || !slices.Equal(got.Grant.Inactive, want) {
		t.Errorf("%q: inactive %v, want %v", e, got.Grant.Inactive, want)
	}
	if g := got.Grant; !slices.Equal(g.Contributes, []string{"bot.links"}) || len(g.Permissions) != 1 || len(g.Secrets) != 1 || len(got.Events) != 0 {
		t.Errorf("the grant has %v, %v, %v, events %v", g.Contributes, g.Permissions, g.Secrets, got.Events)
	}
	if !slices.Equal(got.Optional, []string{"catalog:read"}) {
		t.Errorf("optional %v", got.Optional)
	}
}

// §2.8: a grant lives by the developer mode only when it holds what local has in the mode alone.
func TestCheckManifestDevMode(t *testing.T) {
	in := installs["local external, dev"]
	for members, want := range map[string]bool{
		``: false,
		`"permissions": [{"scope": "users:read"}]`:                                                 false,
		`"permissions": [{"scope": "users.link:read", ` + why + `}]`:                               true,
		`"permissions": [{"scope": "net:via_node", ` + why + `}]`:                                  false, // waits for its phase
		`"contributes": {"hooks": [{"point": "before.trial"}, {"point": "before.promo.resolve"}]}`: false,
	} {
		got, e := checkWith(t, in, members)
		if e != "" || got.DevMode != want {
			t.Errorf("%s: %q, developer mode %t, want %t", members, e, got.DevMode, want)
		}
	}
}

// One parsed manifest serves many requests: the check changes nothing of it, and its answer
// shares nothing a caller could change it by.
func TestCheckManifestLeavesTheManifestAlone(t *testing.T) {
	m, before := fixtureManifest(t, "referrals"), fixtureManifest(t, "referrals")
	env := installs["community"].env()
	done := make(chan Checked)
	const requests = 4
	for range requests {
		go func() {
			got, e := CheckManifest(m, env)
			if e != nil {
				t.Error(e)
			}
			done <- got
		}()
	}
	for range requests {
		got := <-done
		got.Grant.Egress[0].Ports[0] = 1
		got.Grant.Contributes[0] = "changed"
		got.Grant.LinkHosts[0] = "changed"
		got.Texts.Name["ru"] = "changed"
	}
	if !reflect.DeepEqual(m, before) {
		t.Errorf("the manifest changed to %+v", m)
	}
}

func TestSizeBytes(t *testing.T) {
	for text, want := range map[string]int64{
		"0B": 0, "7B": 7, "1KiB": 1024, "1.5GiB": 1610612736, "0.5B": 0, "0.1KiB": 102, "100TiB": 109951162777600, "8388607TiB": 8388607 << 40,
		"1.50000000000000000000000001B": 1,
	} {
		if got, err := sizeBytes(text); err != nil || got != want {
			t.Errorf("%s = %d (%v), want %d", text, got, err, want)
		}
	}
	for _, text := range []string{"", "1", "GiB", "-1B", "1e3B", "1.B", ".5B", "1 GiB", "1gib", "1/2B", "8388608TiB", strings.Repeat("9", 40) + "B"} {
		if got, err := sizeBytes(text); err == nil {
			t.Errorf("%q = %d", text, got)
		}
	}
}

// Each path of contributes has a phase for each tier that may have it, and the scopes of phase 1
// alone are given.
func TestPhases(t *testing.T) {
	for _, tc := range []struct {
		path string
		tier Tier
		want int
	}{
		{"bot.holder", TierCommunity, 1}, {"bot.links", TierCommunity, 1}, {"bot.commands", TierCommunity, 2},
		{"events.subscribe", TierCommunity, 1}, {"events.publish", TierCommunity, 2}, {"ui.pages", TierLocal, 1}, {"ui.bundle", TierLocal, 1},
		{"payment", TierOfficial, 1}, {"hooks", TierOfficial, 3}, {"hooks", TierVerified, 4}, {"hooks", TierCommunity, 3}, {"hooks", TierLocal, 3},
		{"node.data", TierOfficial, 3}, {"node.data", TierVerified, 4}, {"node.data", TierLocal, 4},
		{"transform.policy", TierCommunity, 2}, {"transform.servers", TierOfficial, 3},
	} {
		if got := contributionPhase(tc.path, tc.tier); got != tc.want {
			t.Errorf("%s of %s opens in phase %d, want %d", tc.path, tc.tier, got, tc.want)
		}
	}
	for path := range Contributions {
		for _, tier := range installTiers {
			if contributionPhase(path, tier) < 1 {
				t.Errorf("%s of %s has no phase", path, tier)
			}
		}
	}
	for scope, open := range map[string]bool{"users:read": true, "bot:holder": true, "bot:send": false, "storage:series": false, "accounts:identity": false, "hooks:before.trial": false,
		"notify:credentials": false, "events.x:read": false} {
		if scopeOpen(Scopes[scope]) != open {
			t.Errorf("%s open: %t", scope, !open)
		}
	}
	for name, e := range EventTypes {
		if _, ok := Scopes[e.Scope]; !ok || e.Phase < 1 {
			t.Errorf("event %s: %+v", name, e)
		}
	}
}

// Eligible says for one permission what the check says for the manifest.
func TestEligible(t *testing.T) {
	for _, scope := range ScopeNames {
		for name, in := range installs {
			for _, hostBuilt := range []bool{false, true} {
				err := Eligible(Permission{Scope: scope}, in.tier, in.devMode, in.runtime, hostBuilt)
				s := Scopes[scope]
				want := slices.Contains(s.Tiers, in.tier) || s.DevMode && (name == "local external, dev" || hostBuilt && name == "local, dev")
				if (err == nil) != want {
					t.Errorf("%s, %s, built here %t: %v, want eligible %t", scope, name, hostBuilt, err, want)
				}
			}
		}
	}
	if err := Eligible(Permission{Scope: "users:everything"}, TierOfficial, false, "container", false); err == nil {
		t.Error("an unknown scope is eligible")
	}
	if err := Eligible(Permission{Scope: "users.link:read"}, TierCommunity, true, "external", true); err == nil {
		t.Error("the developer mode opens an ov scope to community")
	}
	if s := fmt.Sprint(Eligible(Permission{Scope: "users.link:read"}, TierLocal, true, "container", false)); !strings.Contains(s, "external") {
		t.Errorf("the refusal does not say what the mode covers: %s", s)
	}
}
