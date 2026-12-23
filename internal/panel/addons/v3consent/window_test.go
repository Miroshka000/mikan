package v3consent

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
)

var updateGolden = flag.Bool("update", false, "write the golden windows of testdata anew")

// checkGolden compares the window with testdata/<name>.json byte for byte.
func checkGolden(t *testing.T, name string, w ConsentWindow) {
	t.Helper()
	var got bytes.Buffer
	enc := json.NewEncoder(&got)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(w); err != nil {
		t.Fatal(err)
	}
	path := "testdata/" + name + ".json"
	if *updateGolden {
		if err := os.WriteFile(path, got.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if want = bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n")); !bytes.Equal(got.Bytes(), want) {
		t.Errorf("the window differs from %s (-update writes it anew):\n%s", path, got.String())
	}
}

// The window of the example of §3.1 in this release of v3 (§4.8): bot.commands, routes and the
// other points of phase 2 wait, bot:send is not given.
func TestWindowOfTheExample(t *testing.T) {
	in := lookAt(t, v3auth.SourceRegistry, fixture(t, "referrals"))
	for _, lang := range []spec.Lang{spec.LangRu, spec.LangEn} {
		w, err := Build(in, lang)
		if err != nil {
			t.Fatal(err)
		}
		checkGolden(t, "referrals."+string(lang), w)
	}
}

func TestWindowWantsALanguageOfTheContract(t *testing.T) {
	if _, err := Build(lookAt(t, v3auth.SourceRegistry, tool(v3auth.SourceRegistry)), "de"); err == nil {
		t.Error("a window in de")
	}
}

// Code mikan has not looked at takes the admin's word at every tier but official (Р33); verified
// too until phase 4.
func TestWindowAck(t *testing.T) {
	want := map[v3auth.SourceKind]bool{v3auth.SourceCatalog: false, v3auth.SourceRegistry: true, v3auth.SourceThirdParty: true, v3auth.SourceLocal: true}
	for kind, ack := range want {
		if w := build(t, lookAt(t, kind, tool(kind))); w.RequiresAck != ack {
			t.Errorf("%s (%s): requires_ack %t", kind, w.Tier, w.RequiresAck)
		}
	}
	in := lookAt(t, v3auth.SourceRegistry, fixture(t, "referrals"))
	in.Version.Tier = "verified"
	if w := build(t, in); !w.RequiresAck || w.Tier != "verified" {
		t.Errorf("verified: requires_ack %t, tier %s", w.RequiresAck, w.Tier)
	}
}

// crit alone takes the password (Р10), and an addon that asks for nothing is low.
func TestWindowReauth(t *testing.T) {
	cases := []struct {
		name   string
		doc    doc
		danger string
	}{
		{"nothing asked", tool(v3auth.SourceRegistry), "low"},
		{"low", asking(t, "catalog:read"), "low"},
		{"sens", asking(t, `"scope": "users:read", "objects": "contacts"`), "sens"},
		{"crit", asking(t, "users:moderate"), "crit"},
	}
	for _, tc := range cases {
		in := lookAt(t, v3auth.SourceRegistry, tc.doc)
		w := build(t, in)
		_, danger := approve(t, in)
		if w.Danger != tc.danger || danger.String() != tc.danger || w.RequiresReauth != (tc.danger == "crit") || !w.Ready {
			t.Errorf("%s: danger %q and %q, requires_reauth %t, ready %t", tc.name, w.Danger, danger, w.RequiresReauth, w.Ready)
		}
	}
}

// The window shows the key that signed the version, and says when the publisher has another one
// by now (§2.6): a version from before a rotation stays what it was.
func TestWindowNamesTheKeyOfTheVersion(t *testing.T) {
	in := lookAt(t, v3auth.SourceRegistry, fixture(t, "referrals"))
	key, err := addontrust.ParsePublisherKey(testKey)
	if err != nil {
		t.Fatal(err)
	}
	in.Version.Doc = &v3trust.Document{Key: key}
	if p := build(t, in).Publisher; p == nil || *p != (ConsentPublisher{NS: "acme", FP: addontrust.Fingerprint(key)}) {
		t.Errorf("the current key: %+v", p)
	}
	in.Version.Doc = &v3trust.Document{Key: v3trusttest.Public(v3trusttest.Key("acme 2"))}
	if p := build(t, in).Publisher; p == nil || *p != (ConsentPublisher{NS: "acme", FP: addontrust.Fingerprint(key), FormerKey: true}) {
		t.Errorf("a former key: %+v", p)
	}
	if p := build(t, lookAt(t, v3auth.SourceLocal, tool(v3auth.SourceLocal))).Publisher; p != nil {
		t.Errorf("an unsigned one: %+v", p)
	}
}

// What a stranger writes shows without what hides or reorders the text around it.
func TestWindowCleansTheWordsOfTheAuthor(t *testing.T) {
	const bidi = "\u202e"
	d := asking(t, "catalog:read").with(t, `"name": {"en": "To`+bidi+`ol"}, "description": {"en": "A`+bidi+` tool"},
		"contacts": {"window_days": 30, "why": {"en": "be`+bidi+`cause"}},
		"egress": [{"host": "api.acme.dev"}],
		"secrets": {"token": {"title": {"en": "To`+bidi+`ken"}, "hosts": ["api.acme.dev"], "inject": {"query": "key"}}}`)
	d["permissions"].([]doc)[0]["why"] = doc{"en": "It" + bidi + " needs it"}
	in := lookAt(t, v3auth.SourceRegistry, d)
	source := *in.Version.Manifest
	in.Version.Source = fixtureSource()
	in.Version.Source.Repo += bidi
	w := build(t, in)
	b, err := json.Marshal(w)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), bidi) {
		t.Errorf("a bidi mark in %s", b)
	}
	if w.Name != "Tool" || scopeOf(t, w, "catalog:read").Why != "It needs it" || w.Secrets[0].Title != "Token" {
		t.Errorf("name %q, why %q, secret %q", w.Name, scopeOf(t, w, "catalog:read").Why, w.Secrets[0].Title)
	}
	if !reflect.DeepEqual(source, *in.Version.Manifest) {
		t.Error("the manifest changed")
	}
}

// A text the author wrote in the other language alone shows as it is.
func TestWindowTakesTheOtherLanguage(t *testing.T) {
	w, err := Build(lookAt(t, v3auth.SourceRegistry, fixture(t, "referrals")), spec.LangEn)
	if err != nil {
		t.Fatal(err)
	}
	if got := scopeOf(t, w, "users:read").Why; got != "Показать другу срок его подписки" {
		t.Errorf("why %q", got)
	}
}

// A manifest the panel does not install answers with the refusal of its check (§4.5).
func TestWindowRefusesAsTheCheckOfTheManifest(t *testing.T) {
	link := asking(t, "users.link:read")
	cases := []struct {
		name string
		in   func() WindowInput
		want string
	}{
		{"a scope of official and verified ones", func() WindowInput { return lookAt(t, v3auth.SourceRegistry, link) }, spec.CodeTierDenied},
		{"a host without addons-v3", func() WindowInput {
			in := lookAt(t, v3auth.SourceRegistry, link)
			in.Version = verified(t, v3auth.SourceRegistry, asking(t, "catalog:read"))
			in.HostFeatures = nil
			return in
		}, spec.CodeHostOutdated},
		{"a secret to the panel itself", func() WindowInput {
			in := lookAt(t, v3auth.SourceRegistry, fixture(t, "referrals"))
			in.PanelHosts = []string{"api.acme.dev"}
			return in
		}, "manifest_invalid"},
	}
	for _, tc := range cases {
		_, err := Build(tc.in(), spec.LangEn)
		var refused *spec.InstallError
		if !errors.As(err, &refused) || refused.Code != tc.want {
			t.Errorf("%s: %v, want %s", tc.name, err, tc.want)
		}
	}
	if _, err := Build(WindowInput{}, spec.LangEn); err == nil {
		t.Error("a window of no version")
	}
}

// In the developer mode local holds what is for official and verified ones, as long as the mode
// lasts (§2.8). Without such a scope the grant outlives it.
func TestWindowInDeveloperMode(t *testing.T) {
	until := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	d := tool(v3auth.SourceLocal)
	d["permissions"] = []doc{{"scope": "users.link:read", "optional": true, "why": doc{"en": "To send links"}}, {"scope": "catalog:read"}}
	in := lookAt(t, v3auth.SourceLocal, d)
	if _, err := Build(in, spec.LangEn); err == nil {
		t.Error("the mode is off: the window opened")
	}
	in.DevUntil = until
	w := build(t, in)
	grant, danger := approve(t, in)
	if w.DevUntil == nil || !w.DevUntil.Equal(until) || !grant.DevUntil.Equal(until) || danger != spec.DangerCrit {
		t.Errorf("dev_until %v and %v, danger %s", w.DevUntil, grant.DevUntil, danger)
	}
	in = choosing(t, in, `{"denied": ["users.link:read"]}`)
	w = build(t, in)
	if grant, _ := approve(t, in); w.DevUntil != nil || !grant.DevUntil.IsZero() {
		t.Errorf("without the scope of the mode: dev_until %v and %v", w.DevUntil, grant.DevUntil)
	}
	in.Version = verified(t, v3auth.SourceLocal, tool(v3auth.SourceLocal))
	in.Choices = ConsentChoices{}
	if w := build(t, in); w.DevUntil != nil {
		t.Errorf("an addon that needs nothing of the mode: dev_until %v", w.DevUntil)
	}
	// No contribution of the mode is open in this phase. One that is holds the grant to the mode,
	// whether it is of the mode by its point or, as transform.servers, by its part.
	checked := spec.Checked{DevMode: true}
	for path, want := range map[string]bool{"node.data": true, "transform.servers": true, "transform.policy": false, "ui.pages": false} {
		if got := checked.NeedsDevMode(spec.Grant{Contributes: []string{path}}, spec.TierLocal); got != want {
			t.Errorf("%s holds the grant to the developer mode: %t, want %t", path, got, want)
		}
	}
}

// payment is a payment adapter of the catalog as YooKassa's is.
func payment(t *testing.T) doc {
	t.Helper()
	return tool(v3auth.SourceCatalog).with(t, `
		"secrets": {"secret_key": {"title": {"ru": "Секретный ключ", "en": "Secret key"}, "hosts": ["api.yookassa.ru"], "inject": {"basic": {"user": {"setting": "shop_id"}}}}},
		"settings": {"type": "object", "properties": {"shop_id": {"type": "string", "title": {"ru": "ID магазина", "en": "Shop ID"}}}, "required": ["shop_id"]},
		"contributes": {"payment": {"currencies": ["RUB"], "capabilities": ["webhook", "refund", "receipt_email"],
			"api_hosts": ["api.yookassa.ru"], "checkout_hosts": ["yoomoney.ru"]}}`)
}

// A payment adapter asks no scope, so the window tells by its contribution where it goes, where it
// leads a buyer and what of the buyer it sees (§8.14).
func TestWindowOfAPaymentAdapter(t *testing.T) {
	w := build(t, lookAt(t, v3auth.SourceCatalog, payment(t)))
	if w.Danger != "crit" || !w.RequiresReauth || w.RequiresAck || w.Unfilled != nil {
		t.Errorf("danger %s, requires_reauth %t, requires_ack %t, unfilled %+v", w.Danger, w.RequiresReauth, w.RequiresAck, w.Unfilled)
	}
	if want := []string{"Connect to api.yookassa.ru"}; !slices.Equal(w.Egress, want) {
		t.Errorf("egress %q", w.Egress)
	}
	if want := []string{"subscribers will get links to yoomoney.ru"}; !slices.Equal(w.Links, want) {
		t.Errorf("links %q", w.Links)
	}
	if len(w.Contributions) != 1 || w.Contributions[0].Point != "payment" || w.Contributions[0].Danger != "crit" ||
		!slices.Equal(w.Contributions[0].Items, []string{"Takes the provider's notifications", "Refunds payments", "Sees the buyer's e-mail for the receipt"}) {
		t.Errorf("contributions %+v", w.Contributions)
	}
	if w.Contacts != nil {
		t.Errorf("contacts %+v of an addon without a scope", w.Contacts)
	}
}

// The hosts the admin entered in the settings stand in the window by name (§3.3, И6).
func TestWindowNamesTheHostsOfTheSettings(t *testing.T) {
	d := asking(t, `"scope": "users:read", "objects": "contacts"`, "bot:holder").with(t, `
		"settings": {"type": "object", "properties": {
			"crm": {"type": "string", "format": "host", "x-mikan-egress": true, "x-mikan-egress-ports": [443, 8443], "title": {"en": "CRM"}},
			"site": {"type": "string", "format": "url", "x-mikan-links": true, "title": {"en": "Site"}}}},
		"contributes": {"bot": {"holder": true, "links": ["acme.dev"]}}`)
	in := lookAt(t, v3auth.SourceRegistry, d)
	w := build(t, in)
	if want := []string{"Connect to the hosts you set in the settings: ports 443, 8443"}; !slices.Equal(w.Egress, want) {
		t.Errorf("no host entered: egress %q", w.Egress)
	}
	if want := []string{"subscribers will get links to acme.dev", "subscribers will get links to hosts from the settings"}; !slices.Equal(w.Links, want) {
		t.Errorf("no host entered: links %q", w.Links)
	}
	in = update(t, v3auth.SourceRegistry, installed(t, v3auth.SourceRegistry, d, ""), d)
	in.Installed.Settings = map[string]any{"crm": "crm.example.com", "site": "https://acme.dev/help"}
	if want := []string{"subscribers will get links to acme.dev"}; !slices.Equal(build(t, in).Links, want) {
		t.Errorf("a host of the manifest entered as well: links %q", build(t, in).Links)
	}
	in.Installed.Settings["site"] = "https://shop.example.com/help"
	w = build(t, in)
	if want := []string{"Connect to the hosts you set in the settings: ports 443, 8443", "Connect to crm.example.com: ports 443, 8443"}; !slices.Equal(w.Egress, want) {
		t.Errorf("egress %q", w.Egress)
	}
	if want := []string{"subscribers will get links to acme.dev", "subscribers will get links to shop.example.com"}; !slices.Equal(w.Links, want) {
		t.Errorf("links %q", w.Links)
	}
	to := w.Pairs[0].To
	if !slices.Contains(to, "crm.example.com") || !slices.Contains(to, "subscribers will get links to shop.example.com") {
		t.Errorf("pairs %+v", w.Pairs)
	}
}

// The scopes stand in the order of scopes.yaml, whatever the manifest's.
func TestWindowOrdersTheScopes(t *testing.T) {
	w := build(t, lookAt(t, v3auth.SourceRegistry, asking(t, "alerts:send", "catalog:read", "users:read")))
	var got []string
	for _, s := range w.Scopes {
		got = append(got, s.Scope)
	}
	if want := []string{"users:read", "catalog:read", "alerts:send"}; !slices.Equal(got, want) {
		t.Errorf("scopes %q, want %q", got, want)
	}
}

// No list of the window is null: the page goes over each.
func TestWindowHasNoNullList(t *testing.T) {
	w := build(t, lookAt(t, v3auth.SourceLocal, tool(v3auth.SourceLocal)))
	b, err := json.Marshal(w)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "null") {
		t.Errorf("a null in %s", b)
	}
}

// The word of a segment the addon can put anybody into is all (K2), and the window says so.
func TestWindowCountsASelfWrittenSegmentAsAll(t *testing.T) {
	in := lookAt(t, v3auth.SourceRegistry, asking(t, `"scope": "users:read", "objects": "segment"`, "users:write"))
	s := scopeOf(t, build(t, choosing(t, in, `{"scopes": {"users:read": {"segment": {"tags": ["vip"]}}}}`)), "users:read")
	if s.Objects != "segment" || s.CountsAs != "all" || !strings.Contains(s.Text, "all subscribers") {
		t.Errorf("objects %q, counts_as %q, text %q", s.Objects, s.CountsAs, s.Text)
	}
	s = scopeOf(t, build(t, choosing(t, in, `{"scopes": {"users:read": {"segment": {"tariffs": [1]}}}}`)), "users:read")
	if s.Objects != "segment" || s.CountsAs != "" {
		t.Errorf("by tariff: objects %q, counts_as %q", s.Objects, s.CountsAs)
	}

	in = lookAt(t, v3auth.SourceRegistry, asking(t, `"scope": "users:read", "objects": "segment"`, "users:annotate"))
	for name, want := range map[string]string{"x.acme.vip": "all", "x.other.vip": ""} {
		s = scopeOf(t, build(t, choosing(t, in, `{"scopes": {"users:read": {"segment": {"annotations": {"`+name+`": "1"}}}}}`)), "users:read")
		if s.Objects != "segment" || s.CountsAs != want {
			t.Errorf("by %s: objects %q, counts_as %q, want %q", name, s.Objects, s.CountsAs, want)
		}
	}
}
