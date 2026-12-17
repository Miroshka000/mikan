package api

import (
	"context"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"mikan/internal/panel/acme"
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

// The addons' domain is a name of its own: neither the panel's domain nor the subscriptions',
// nor a former name of the panel's, the links handed out with it still lead to, one the very
// change leaves behind included. A refusal is at the addons' domain when the request gives
// it, else at the field the request moved onto it.
func TestAddonsDomainIsANameOfItsOwn(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	h, st, _ := lifecycleEnv(t, &now)
	ctx := context.Background()
	set := settings.New(st.Q)
	for key, value := range map[string]any{settings.KeyPublicHost: "203.0.113.10", settings.KeyDomain: "vpn.example.com", settings.KeySubDomain: "sub.example.com",
		settings.KeyFormerDomains: []settings.Former{{Name: "old.example.com", Since: now.Unix()}}} {
		if err := settings.Set(ctx, set, key, value); err != nil {
			t.Fatal(err)
		}
	}
	check := func(what string, b patchSettingsBody, want ...string) {
		t.Helper()
		prev, err := h.d.Settings.Address(ctx)
		if err != nil {
			t.Fatal(err)
		}
		details, err := h.checkSettings(ctx, prev, &b)
		if err != nil {
			t.Fatal(err)
		}
		if got := refusedFields(t, details); !slices.Equal(got, want) {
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

	if err := settings.Set(ctx, set, settings.KeyAddonsDomain, "addons.example.com"); err != nil {
		t.Fatal(err)
	}
	check("the panel's domain moved onto it", patchSettingsBody{Domain: ptrTo("addons.example.com")}, "body.domain addons_domain_taken <nil>")
	check("the subscriptions' domain moved onto it", patchSettingsBody{SubDomain: ptrTo("Addons.example.com")}, "body.sub_domain addons_domain_taken <nil>")
	check("the same domain again", patchSettingsBody{AddonsDomain: ptrTo("addons.example.com")})
	check("another change of the address", patchSettingsBody{PublicHost: ptrTo("198.51.100.9")})
}

// A new addons' domain gets its certificate ready before it is saved, as a new panel's or
// subscription domain does: a name that has none yet is refused with the CA's reason, and
// nothing is saved; the admin may save without waiting. The same name, or none, waits for
// nothing.
func TestAddonsDomainIsStagedBeforeItIsSaved(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	h, _, _ := lifecycleEnv(t, &now)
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

// The addons' domain counts among the panel's own names: a REALITY protocol of the panel's
// own node may show the panel's HTTPS under it (posture), and a telling word in it stands out
// from outside as one in the panel's domain does (exposure).
func TestAddonsDomainIsOneOfThePanelsNames(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	h, st, _ := lifecycleEnv(t, &now)
	ctx := context.Background()
	set := settings.New(st.Q)
	for key, value := range map[string]string{settings.KeyDomain: "My.example.com.", settings.KeySubDomain: "my.example.com", settings.KeyAddonsDomain: "addons.myvpn.example.com"} {
		if err := settings.Set(ctx, set, key, value); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"my.example.com", "addons.myvpn.example.com"}
	if got, err := h.panelDomains(ctx); err != nil || !slices.Equal(got, want) {
		t.Fatalf("the panel's domains: %q %v", got, err)
	}
	if p, err := h.posture(ctx, false); err != nil || !slices.Equal(p.own, want) {
		t.Fatalf("the names a preset may give the panel's own node: %+v %v", p.own, err)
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
}

// refusedAt says whether err is a refusal of status whose first detail is code at location.
func refusedAt(err error, status int, location, code string) bool {
	got, at, c := refusalOf(err)
	return got == status && at == location && c == code
}
