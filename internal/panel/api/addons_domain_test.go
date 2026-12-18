package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mikan/internal/panel/acme"
	"mikan/internal/panel/dnscheck"
	"mikan/internal/panel/presets"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/support"
)

// The addons' domain is a DNS name a CA certifies, in the form the panel keeps names (the
// final dot taken off): never an address, a special-use name or a bare label. None at all is
// fine: the pages stay on the panel's address.
func TestAddonsDomainForm(t *testing.T) {
	ctx := context.Background()
	h := &handlers{}
	for value, ok := range map[string]bool{
		"": true, "  ": true, " Addons.Example.com ": true, "addons.example.com": true, "addons.example.com.": true,
		"203.0.113.10": false, "2001:db8::1": false, "addons": false, "addons.example.test": false, "addons.local": false,
		"-addons.example.com": false, "addons..example.com": false, "addons.example.com..": false,
	} {
		details, err := h.checkSettingsForm(ctx, &patchSettingsBody{AddonsDomain: &value})
		if err != nil {
			t.Fatal(err)
		}
		got := refusedFields(t, details)
		if ok && got != nil || !ok && !slices.Equal(got, []string{"body.addons_domain addons_domain_invalid <nil>"}) {
			t.Errorf("%q: %q", value, got)
		}
	}
}

// refusedNames is what checkSettings refuses of b against the address saved now, as
// "location code value".
func refusedNames(t *testing.T, h *handlers, b patchSettingsBody) []string {
	t.Helper()
	ctx := context.Background()
	prev, err := h.d.Settings.Address(ctx)
	if err != nil {
		t.Fatal(err)
	}
	details, err := h.checkSettings(ctx, prev, &b)
	if err != nil {
		t.Fatal(err)
	}
	return refusedFields(t, details)
}

// setAll saves the settings values gives.
func setAll(t *testing.T, set *settings.Settings, values map[string]any) {
	t.Helper()
	for key, value := range values {
		if err := settings.Set(context.Background(), set, key, value); err != nil {
			t.Fatal(err)
		}
	}
}

// The addons' domain is a name of its own: neither the panel's domain nor the subscriptions',
// nor a former name of the panel's, the links handed out with it still lead to, one the very
// change leaves behind included. A refusal is at the addons' domain when the request gives
// it, else at the field the request moved onto it.
func TestAddonsDomainIsANameOfItsOwn(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	h, st, _ := lifecycleEnv(t, &now)
	set := settings.New(st.Q)
	setAll(t, set, map[string]any{settings.KeyPublicHost: "203.0.113.10", settings.KeyDomain: "vpn.example.com", settings.KeySubDomain: "sub.example.com",
		settings.KeyFormerDomains: []settings.Former{{Name: "old.example.com", Since: now.Unix()}}})
	check := func(what string, b patchSettingsBody, want ...string) {
		t.Helper()
		if got := refusedNames(t, h, b); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", what, got, want)
		}
	}
	check("the panel's domain", patchSettingsBody{AddonsDomain: ptrTo("VPN.example.com")}, "body.addons_domain addons_domain_panel <nil>")
	check("the subscriptions' domain", patchSettingsBody{AddonsDomain: ptrTo(" sub.example.com ")}, "body.addons_domain addons_domain_sub <nil>")
	check("a former name", patchSettingsBody{AddonsDomain: ptrTo("Old.example.com")}, "body.addons_domain addons_domain_former <nil>")
	check("the domain the change leaves behind", patchSettingsBody{Domain: ptrTo("new.example.com"), AddonsDomain: ptrTo("vpn.example.com")},
		"body.addons_domain addons_domain_former <nil>")
	check("a name of its own", patchSettingsBody{AddonsDomain: ptrTo("addons.example.com")})
	check("none", patchSettingsBody{AddonsDomain: ptrTo("")})

	setAll(t, set, map[string]any{settings.KeyAddonsDomain: "addons.example.com"})
	check("the panel's domain moved onto it", patchSettingsBody{Domain: ptrTo("addons.example.com")}, "body.domain addons_domain_taken <nil>")
	check("the subscriptions' domain moved onto it", patchSettingsBody{SubDomain: ptrTo("Addons.example.com")}, "body.sub_domain addons_domain_taken <nil>")
	check("the same domain again", patchSettingsBody{AddonsDomain: ptrTo("addons.example.com")})
	check("another change of the address", patchSettingsBody{PublicHost: ptrTo("198.51.100.9")})
}

// Without a domain the panel is reached at its address, which may be a host name: the addons'
// domain is not that name, nor does the address move onto the addons' domain. Requests to the
// addons' domain reach the addons' pages alone, and the admin panel, its API and every link
// would be lost there. With a domain the address is no name the panel is reached at, until the
// domain is taken off it.
func TestAddonsDomainIsNotThePanelsAddress(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	h, st, _ := lifecycleEnv(t, &now)
	set := settings.New(st.Q)
	setAll(t, set, map[string]any{settings.KeyPublicHost: "panel.example.com"})
	check := func(what string, b patchSettingsBody, want ...string) {
		t.Helper()
		if got := refusedNames(t, h, b); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", what, got, want)
		}
	}
	check("the panel's address", patchSettingsBody{AddonsDomain: ptrTo("Panel.example.com")}, "body.addons_domain addons_domain_address <nil>")
	check("the address and the addons' domain at once", patchSettingsBody{PublicHost: ptrTo("pages.example.com"), AddonsDomain: ptrTo("pages.example.com")},
		"body.addons_domain addons_domain_address <nil>")
	check("a name of its own", patchSettingsBody{AddonsDomain: ptrTo("addons.example.com")})

	setAll(t, set, map[string]any{settings.KeyAddonsDomain: "addons.example.com"})
	check("the address moved onto it", patchSettingsBody{PublicHost: ptrTo("Addons.example.com")}, "body.public_host addons_domain_taken <nil>")
	check("an address of its own", patchSettingsBody{PublicHost: ptrTo("203.0.113.10")})

	setAll(t, set, map[string]any{settings.KeyDomain: "vpn.example.com", settings.KeyPublicHost: "addons.example.com"})
	check("the domain taken off an address that is the addons' domain", patchSettingsBody{Domain: ptrTo(""), PublicHost: ptrTo("addons.example.com")},
		"body.public_host addons_domain_taken <nil>")
	check("the domain taken off alone", patchSettingsBody{Domain: ptrTo("")}, "body.domain addons_domain_taken <nil>")
	check("the domain kept", patchSettingsBody{Brand: ptrTo("X"), Domain: ptrTo("vpn.example.com"), PublicHost: ptrTo("addons.example.com")})
}

// dnsAnswering is public DNS that answers from records, a name's A record each, and counts the
// questions it is asked. records is read by the server's goroutines: it is not changed after.
func dnsAnswering(t *testing.T, records map[string]string, asked *atomic.Int32) *dnscheck.Checker {
	t.Helper()
	doh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		ans := map[string]any{"Status": 3, "Answer": []any{}}
		if ip, ok := records[r.URL.Query().Get("name")]; ok {
			ans["Status"] = 0
			if r.URL.Query().Get("type") == "A" {
				ans["Answer"] = []any{map[string]any{"type": 1, "data": ip}}
			}
		}
		_ = json.NewEncoder(w).Encode(ans)
	}))
	t.Cleanup(doh.Close)
	return &dnscheck.Checker{Resolvers: []string{doh.URL}, HTTP: doh.Client()}
}

// A save that repeats the saved address, as the card of the service sends it with every save,
// asks public DNS nothing: a name of the panel's that leads elsewhere now (an AAAA record to
// another server, a CDN in front of the addons' domain) does not stop the brand from being
// saved. A real move of the address still has each name lead to the new one, the addons'
// domain too.
func TestSavingTheSameAddressAsksNoDNS(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	h, st, _ := lifecycleEnv(t, &now)
	setAll(t, settings.New(st.Q), map[string]any{settings.KeyPublicHost: "203.0.113.10", settings.KeyDomain: "vpn.example.com",
		settings.KeySubDomain: "sub.example.com", settings.KeyAddonsDomain: "addons.example.com"})
	var asked atomic.Int32
	h.d.DNS = dnsAnswering(t, map[string]string{"vpn.example.com": "198.51.100.7", "sub.example.com": "198.51.100.7", "addons.example.com": "198.51.100.7"}, &asked)
	same := patchSettingsBody{Brand: ptrTo("X"), PublicHost: ptrTo("203.0.113.10"), Domain: ptrTo("VPN.example.com"), SupportURL: ptrTo("")}
	if got := refusedNames(t, h, same); got != nil || asked.Load() != 0 {
		t.Fatalf("the same address: %q, %d questions to DNS", got, asked.Load())
	}
	h.d.DNS = dnsAnswering(t, map[string]string{"vpn.example.com": "203.0.113.99", "sub.example.com": "203.0.113.99", "addons.example.com": "198.51.100.7"}, &asked)
	moved := patchSettingsBody{PublicHost: ptrTo("203.0.113.99"), Domain: ptrTo("vpn.example.com")}
	// The server's own addresses follow the arrow: the one saved, then any public one of its own.
	if got := refusedNames(t, h, moved); len(got) != 1 || !strings.HasPrefix(got[0], "body.addons_domain domain_elsewhere 198.51.100.7 → 203.0.113.99") {
		t.Fatalf("the address moved off the addons' domain: %q", got)
	}
	h.d.DNS = dnsAnswering(t, map[string]string{"vpn.example.com": "203.0.113.99", "sub.example.com": "203.0.113.99", "addons.example.com": "203.0.113.99"}, &asked)
	if got := refusedNames(t, h, moved); got != nil {
		t.Fatalf("every name leads to the new address: %q", got)
	}
}

// A new addons' domain gets its certificate ready before it is saved, as a new panel's or
// subscription domain does: a name that has none yet is refused with the CA's reason, and
// nothing is saved; the admin may save without waiting. The same name, or none, waits for
// nothing.
func TestAddonsDomainIsStagedBeforeItIsSaved(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	h, _, _ := lifecycleEnv(t, &now)
	h.d.AddonsV3 = true
	ctx := context.Background()
	var (
		mu     sync.Mutex
		staged []string
	)
	h.d.StageAddonsCert = func(_ context.Context, id string, _ time.Duration) acme.Staged {
		mu.Lock()
		defer mu.Unlock()
		staged = append(staged, id)
		switch id {
		case "nowhere.example.com":
			return acme.Staged{Code: "dns"}
		case "slow.example.com":
			return acme.Staged{Ordering: true}
		}
		return acme.Staged{OK: true}
	}
	h.d.AddonsCert = func() acme.Status { return acme.Status{Kind: "acme", Identifier: "addons.example.com"} }
	saved := func() string {
		t.Helper()
		v, err := h.d.Settings.String(ctx, settings.KeyAddonsDomain)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	patch := func(b patchSettingsBody) (*settingsOutput, error) {
		t.Helper()
		return h.updateSettings(ctx, &patchSettingsInput{Body: b})
	}
	for name, code := range map[string]string{"nowhere.example.com": "cert_not_ready", "slow.example.com": "cert_ordering"} {
		if _, err := patch(patchSettingsBody{AddonsDomain: &name}); !refusedAt(err, http.StatusUnprocessableEntity, "body.addons_domain", code) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if saved() != "" {
		t.Fatalf("a refused name was saved: %q", saved())
	}
	out, err := patch(patchSettingsBody{AddonsDomain: ptrTo(" Addons.Example.com ")})
	if err != nil || out.Body.AddonsDomain != "addons.example.com" || out.Body.AddonsCertificate == nil || out.Body.AddonsCertificate.Kind != "acme" {
		t.Fatalf("saved: %+v %v", out, err)
	}
	if _, err := patch(patchSettingsBody{AddonsDomain: ptrTo("addons.example.com"), Brand: ptrTo("X")}); err != nil {
		t.Fatal(err)
	}
	if _, err := patch(patchSettingsBody{AddonsDomain: ptrTo("nowhere.example.com"), ForceDomain: ptrTo(true)}); err != nil || saved() != "nowhere.example.com" {
		t.Fatalf("saved without waiting: %q %v", saved(), err)
	}
	if _, err := patch(patchSettingsBody{AddonsDomain: ptrTo("")}); err != nil || saved() != "" {
		t.Fatalf("removed: %q %v", saved(), err)
	}
	mu.Lock()
	defer mu.Unlock()
	if want := []string{"addons.example.com", "nowhere.example.com", "slow.example.com"}; !slices.Equal(slices.Sorted(slices.Values(staged)), want) {
		t.Fatalf("staged: %q, want %q", staged, want)
	}
}

// Which origin the admin panel frames the addons' code from is the admin's call: an API key
// is refused the field, an operator too unless the admin opened the extended mode.
func TestAddonsDomainTakesTheSession(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	h, _, _ := lifecycleEnv(t, &now)
	h.d.AddonsV3 = true
	ctx := context.Background()
	name := "addons.example.com"
	for who, c := range map[string]struct {
		ctx  context.Context
		code string
	}{
		"a full key":  {context.WithValue(ctx, keyAPIKey, db.ApiKey{Scope: "full"}), "session_only"},
		"an operator": {context.WithValue(ctx, keySupport, supportCtx{grant: db.SupportGrant{Level: support.LevelChange}}), "support_extended"},
	} {
		if _, err := h.updateSettings(c.ctx, &patchSettingsInput{Body: patchSettingsBody{AddonsDomain: &name}}); !refusedAt(err, http.StatusForbidden, "body.addons_domain", c.code) {
			t.Errorf("%s: %v", who, err)
		}
	}
	extended := context.WithValue(ctx, keySupport, supportCtx{grant: db.SupportGrant{Level: support.LevelChange, Extended: true}})
	if out, err := h.updateSettings(extended, &patchSettingsInput{Body: patchSettingsBody{AddonsDomain: &name}}); err != nil || out.Body.AddonsDomain != name {
		t.Fatalf("an operator in the extended mode: %+v %v", out, err)
	}
}

// The addons' domain is set up only on a panel that runs the addons of protocol v3 (their
// listener, MIKAN_ADDONS_LISTEN): until they are released, a panel without them takes no
// such domain and tells the admin panel so (addons_v3), which shows no card for it then.
// One saved while they ran can be taken off all the same.
func TestAddonsDomainWaitsForAddonsV3(t *testing.T) {
	ctx := context.Background()
	for _, on := range []bool{false, true} {
		f := newHostFixture(t, false, func(d *Deps) { d.AddonsV3 = on })
		code, body := f.send(http.MethodGet, "/api/v1/auth/me", "")
		var me MeBody
		if code != http.StatusOK || json.Unmarshal([]byte(body), &me) != nil || me.AddonsV3 != on {
			t.Fatalf("v3 %v: me %d %s", on, code, body)
		}
		set := settings.New(f.st)
		saved := func() string {
			t.Helper()
			v, err := set.String(ctx, settings.KeyAddonsDomain)
			if err != nil {
				t.Fatal(err)
			}
			return v
		}
		code, body = f.send(http.MethodPatch, "/api/v1/settings", `{"addons_domain": "addons.example.com"}`)
		switch {
		case on && (code != http.StatusOK || saved() != "addons.example.com"):
			t.Errorf("v3 on: %d %s, saved %q", code, body, saved())
		case !on && (code != http.StatusConflict || !strings.Contains(body, `"addons_v3_off"`) || !strings.Contains(body, `"body.addons_domain"`) || saved() != ""):
			t.Errorf("v3 off: %d %s, saved %q", code, body, saved())
		}
		if err := settings.Set(ctx, set, settings.KeyAddonsDomain, "addons.example.com"); err != nil {
			t.Fatal(err)
		}
		if code, body := f.send(http.MethodPatch, "/api/v1/settings", `{"addons_domain": " "}`); code != http.StatusOK || saved() != "" {
			t.Errorf("v3 %v: taken off: %d %s, saved %q", on, code, body, saved())
		}
	}
}

// The addons' domain counts among the panel's own names: a telling word in it stands out from
// outside as one in the panel's domain does (exposure), and a REALITY protocol of the panel's
// own node on it shows the panel's own name, no stranger's site (posture). But it is no site a
// security preset gives a protocol: only the panel's domain and the subscriptions' are.
func TestAddonsDomainIsOneOfThePanelsNames(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	h, st, _ := lifecycleEnv(t, &now)
	ctx := context.Background()
	setAll(t, settings.New(st.Q), map[string]any{settings.KeyDomain: "My.example.com.", settings.KeySubDomain: "my.example.com", settings.KeyAddonsDomain: "addons.myvpn.example.com"})
	names, err := h.panelNames(ctx)
	if err != nil || !slices.Equal(names.sites, []string{"my.example.com"}) || names.addons != "addons.myvpn.example.com" ||
		!slices.Equal(names.all(), []string{"my.example.com", "addons.myvpn.example.com"}) {
		t.Fatalf("the panel's names: %+v %v", names, err)
	}
	if p, err := h.posture(ctx, false); err != nil || !slices.Equal(p.own, []string{"my.example.com"}) || p.addons != "addons.myvpn.example.com" {
		t.Fatalf("the names a preset may give the panel's own node: %+v %q %v", p.own, p.addons, err)
	}
	node, err := st.Q.GetNode(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(h.exposureItems(ctx, node), func(it CheckItem) bool {
		return it.Code == "telling_name" && it.Params["name"] == "addons.myvpn.example.com" && it.Params["word"] == "vpn"
	}) {
		t.Fatalf("the telling word of the addons' domain: %+v", h.exposureItems(ctx, node))
	}
	// An addons' domain that is the panel's domain as well is that domain, a site to give.
	setAll(t, settings.New(st.Q), map[string]any{settings.KeyAddonsDomain: "my.example.com"})
	if names, err := h.panelNames(ctx); err != nil || !slices.Equal(names.sites, []string{"my.example.com"}) || names.addons != "" {
		t.Fatalf("the addons' domain on the panel's: %+v %v", names, err)
	}
}

// The secure preset gives no protocol the addons' domain: nothing follows that name when it
// changes (it becomes no former name, as the panel's domain is followed), and the protocol
// would lose its site with it. One that is on it already keeps it, as a name of the panel's
// own, and is not told it shows a stranger's site.
func TestSecurePresetGivesNoProtocolTheAddonsDomain(t *testing.T) {
	p := posture{own: []string{"my.example.com"}, addons: "addons.example.com", panelPort: 21355, page: "cats", fragment: "record", nodes: []postureNode{{
		node: db.Node{ID: 1, Name: "main", Enabled: 1, FrontPage: "cats"},
		inbounds: []db.Inbound{
			postureInbound(t, 1, "xhttp", "vless_reality_xhttp", "443", presets.DefaultDest),
			postureInbound(t, 2, "vision", "vless_reality_vision", "8443", presets.DefaultDest),
		},
		spare:   []string{"20000"},
		scanned: true,
	}}}
	want := []string{"xhttp site my.example.com@127.0.0.1:21355", "xhttp port 20000", "xhttp through_443", "vision no_site (manual)", "router_on"}
	if got := postureLines(p.secure()); !slices.Equal(got, want) {
		t.Fatalf("no protocol on the addons' domain:\n got  %s\n want %s", strings.Join(got, "\n      "), strings.Join(want, "\n      "))
	}
	on := panelSite(t, postureInbound(t, 3, "grpc", "vless_reality_grpc", "2053", presets.DefaultDest), 21355, "Addons.example.com")
	p.nodes[0].inbounds = append(p.nodes[0].inbounds, on)
	want = []string{"xhttp site my.example.com@127.0.0.1:21355", "xhttp port 20000", "xhttp through_443", "vision no_site (manual)", "grpc through_443", "router_on"}
	if got := postureLines(p.secure()); !slices.Equal(got, want) {
		t.Fatalf("a protocol on the addons' domain:\n got  %s\n want %s", strings.Join(got, "\n      "), strings.Join(want, "\n      "))
	}
}

// refusedAt says whether err is a refusal of status whose first detail is code at location.
func refusedAt(err error, status int, location, code string) bool {
	got, at, c := refusalOf(err)
	return got == status && at == location && c == code
}
