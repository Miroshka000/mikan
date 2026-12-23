package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/sub/serve"
)

// The subscription port taken by anything is refused with what holds it: an inbound by its
// name, the rest by the port. A node's API, its own site or another subscription port have
// no words of the subscription's own and keep the inbound's, with the port: never an
// inbound's refusal with no name.
func TestSubPortTakenSaysByWhat(t *testing.T) {
	want := map[string]struct {
		code  string
		value any
	}{
		domain.PortInbound:   {"sub_port_inbound", "vless-xhttp"},
		domain.PortPanel:     {"sub_port_panel", 2083},
		domain.PortRelay:     {"sub_port_relay", 2083},
		domain.PortSNIRouter: {"sub_port_sni_router", 2083},
		domain.PortSub:       {"port_sub", 2083},
		domain.PortNodeAPI:   {"port_node_api", 2083},
		domain.PortSelfSteal: {"port_self_steal", 2083},
	}
	for _, kind := range domain.PortKinds() {
		w, ok := want[kind]
		if !ok {
			t.Errorf("%s: no refusal of the subscription port named here", kind)
			continue
		}
		got := subPortTaken(domain.PortHolder{Kind: kind, Name: "vless-xhttp"}, 2083)
		if got.Location != "body.sub_port" || got.Message != w.code || got.Value != w.value {
			t.Errorf("%s: %+v, want %s %v", kind, got, w.code, w.value)
		}
	}
}

// Through the API: a port an inbound of the panel's own node holds names that inbound.
func TestSubPortTakenByAnInbound(t *testing.T) {
	f := newHostFixture(t, false, func(d *Deps) {
		d.Nodes = nil
		d.SubPort = func(int) error { return nil }
	})
	code, body := f.send(http.MethodPatch, "/api/v1/settings", `{"sub_port": 8443}`)
	var p routingProblem
	_ = json.Unmarshal([]byte(body), &p)
	if code != http.StatusUnprocessableEntity || len(p.Errors) != 1 || p.Errors[0].Location != "body.sub_port" ||
		p.Errors[0].Message != "sub_port_inbound" || p.Errors[0].Value != "vless-vision" {
		t.Fatalf("%d %s", code, body)
	}
}

// refusedFields is each of details as "location code value", in their order.
func refusedFields(t *testing.T, details []error) []string {
	t.Helper()
	var out []string
	for _, d := range details {
		var fd *huma.ErrorDetail
		if !errors.As(d, &fd) {
			t.Fatalf("%v is no field's refusal", d)
		}
		out = append(out, fmt.Sprintf("%s %s %v", fd.Location, fd.Message, fd.Value))
	}
	return out
}

// The form's refusals come together, each at its field, in the order the form has them: the
// access to payments, the server's address, the devices' and the links' rules, the domains.
// Only an access to payments that passes reads its inbound, and its domains are kept in the
// form they are saved in.
func TestSettingsFormRefusals(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	h, st, _ := lifecycleEnv(t, &now)
	ctx := context.Background()
	gone, cancel := context.WithCancel(ctx)
	cancel()
	check := func(ctx context.Context, b *patchSettingsBody) ([]string, error) {
		t.Helper()
		details, err := h.checkSettingsForm(ctx, b)
		return refusedFields(t, details), err
	}
	if got, err := check(ctx, &patchSettingsBody{}); got != nil || err != nil {
		t.Fatalf("an empty body: %q %v", got, err)
	}
	all := &patchSettingsBody{
		PaymentAccess: &domain.PaymentAccess{InboundID: 9999, Days: 3, TrafficMiB: 150, SpeedMbps: 1, Domains: []string{"*.bank.com"}},
		PublicHost:    ptrTo("bad host"), DeviceUnbind: &domain.UnbindRules{Limit: -1, Days: 1}, LinkReissue: &domain.ReissueRules{Limit: 1},
		Domain: ptrTo("bad domain"), SubDomain: ptrTo(" vpn.test "),
	}
	want := []string{
		"body.sub_payment_access payment_access_domain <nil>",
		"body.public_host public_host_invalid <nil>",
		"body.device_unbind.limit bad_unbind_limit <nil>",
		"body.link_reissue.days bad_reissue_days <nil>",
		"body.domain domain_invalid <nil>",
		"body.sub_domain sub_domain_invalid <nil>",
	}
	if got, err := check(gone, all); err != nil || !slices.Equal(got, want) {
		t.Fatalf("everything wrong: %q %v", got, err)
	}
	if got, err := check(ctx, &patchSettingsBody{SubDomain: ptrTo("203.0.113.10")}); err != nil || !slices.Equal(got, want[5:]) {
		t.Fatalf("an address for the subscription domain: %q %v", got, err)
	}

	pay := &domain.PaymentAccess{InboundID: 9999, Days: 3, TrafficMiB: 150, SpeedMbps: 1}
	if got, err := check(ctx, &patchSettingsBody{PaymentAccess: pay}); err != nil ||
		!slices.Equal(got, []string{"body.sub_payment_access.inbound_id payment_access_inbound <nil>"}) {
		t.Fatalf("an inbound that is not there: %q %v", got, err)
	}
	if got, err := check(gone, &patchSettingsBody{PaymentAccess: pay, PublicHost: ptrTo("bad host")}); !errors.Is(err, context.Canceled) || got != nil {
		t.Fatalf("an inbound that cannot be read: %q %v", got, err)
	}
	off := &domain.PaymentAccess{Days: 3, TrafficMiB: 150, SpeedMbps: 1}
	if got, err := check(gone, &patchSettingsBody{PaymentAccess: off}); err != nil || got != nil {
		t.Fatalf("the access off: %q %v", got, err)
	}
	inbounds, err := st.Q.ListInbounds(ctx)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(inbounds, func(in db.Inbound) bool { return in.Name == "vless-vision" })
	if i < 0 {
		t.Fatal("no vless-vision among the seeded inbounds")
	}
	pay = &domain.PaymentAccess{InboundID: inbounds[i].ID, Days: 3, TrafficMiB: 150, SpeedMbps: 1, Domains: []string{" Pay.Bank.com ", "pay.bank.com", "a.bank.com"}}
	if got, err := check(ctx, &patchSettingsBody{PaymentAccess: pay}); err != nil || got != nil {
		t.Fatalf("an inbound that may serve it: %q %v", got, err)
	}
	if !slices.Equal(pay.Domains, []string{"a.bank.com", "pay.bank.com"}) {
		t.Fatalf("the domains as saved: %q", pay.Domains)
	}

	fine := &patchSettingsBody{
		PublicHost: ptrTo("203.0.113.5"), Domain: ptrTo("panel.example.com"), SubDomain: ptrTo("  "),
		DeviceUnbind: &domain.UnbindRules{Limit: 1, Days: 1, ReturnHours: 24}, LinkReissue: &domain.ReissueRules{Limit: 1, Days: 1},
	}
	if got, err := check(ctx, fine); err != nil || got != nil {
		t.Fatalf("all well: %q %v", got, err)
	}
}

// The texts' refusals come together, each at its field, in the order the form has them, Happ's
// own settings last. Hiding Happ's settings needs a provider id, the body's or the saved one:
// only then is the saved one read, and a failure to read it fails the check.
func TestSettingsTextsRefusals(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	h, _, _ := lifecycleEnv(t, &now)
	ctx := context.Background()
	gone, cancel := context.WithCancel(ctx)
	cancel()
	check := func(ctx context.Context, b *patchSettingsBody) ([]string, error) {
		t.Helper()
		details, err := h.checkSettingsTexts(ctx, b)
		return refusedFields(t, details), err
	}
	yes, no := true, false
	if got, err := check(gone, &patchSettingsBody{}); got != nil || err != nil {
		t.Fatalf("an empty body: %q %v", got, err)
	}
	all := &patchSettingsBody{
		SupportURL: ptrTo("javascript:alert(1)"), AnnounceURL: ptrTo("ftp://example.com"), SubTitle: ptrTo("a\nb"),
		Announce: ptrTo(strings.Repeat("line\n", serve.AnnounceLines)), BrandAccent: ptrTo("red"), BrandLogoURL: ptrTo("http://example.com/logo.png"),
		HappRouting: ptrTo("https://example.com/routing"), HappProvider: ptrTo("two words"), HappHide: &yes,
	}
	want := []string{
		"body.support_url support_url_invalid <nil>",
		"body.sub_announce_url support_url_invalid <nil>",
		"body.sub_title one_line <nil>",
		"body.sub_announce announce_lines <nil>",
		"body.brand_accent color_invalid <nil>",
		"body.brand_logo_url url_invalid <nil>",
		"body.happ_routing happ_routing <nil>",
		"body.happ_provider_id happ_provider_id <nil>",
	}
	if got, err := check(ctx, all); err != nil || !slices.Equal(got, want) {
		t.Fatalf("everything wrong: %q %v", got, err)
	}
	fine := &patchSettingsBody{
		SupportURL: ptrTo(" https://t.me/support "), AnnounceURL: ptrTo("tg:resolve?domain=news"), SubTitle: ptrTo("{username}"),
		Announce: ptrTo("one\ntwo"), BrandAccent: ptrTo(" #ff8800 "), BrandLogoURL: ptrTo("https://example.com/logo.png"),
		HappRouting: ptrTo(" happ://routing/off "), HappProvider: ptrTo(" prov-2 "), HappHide: &yes,
	}
	if got, err := check(ctx, fine); err != nil || got != nil {
		t.Fatalf("all well: %q %v", got, err)
	}

	needs := []string{"body.happ_hide_settings happ_needs_provider <nil>"}
	for name, c := range map[string]struct {
		b    *patchSettingsBody
		want []string
	}{
		"nothing saved, none given": {&patchSettingsBody{HappHide: &yes}, needs},
		"a provider of spaces":      {&patchSettingsBody{HappHide: &yes, HappProvider: ptrTo("  ")}, needs},
		"after the texts' refusals": {&patchSettingsBody{SubTitle: ptrTo("a\rb"), HappHide: &yes}, append([]string{"body.sub_title one_line <nil>"}, needs...)},
		"hiding off":                {&patchSettingsBody{HappHide: &no}, nil},
		"a provider given":          {&patchSettingsBody{HappHide: &yes, HappProvider: ptrTo("prov-2")}, nil},
	} {
		if got, err := check(ctx, c.b); err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%s: %q %v", name, got, err)
		}
	}
	if err := settings.Set(ctx, h.d.Settings, settings.KeyHappProvider, "prov-1"); err != nil {
		t.Fatal(err)
	}
	if got, err := check(ctx, &patchSettingsBody{HappHide: &yes}); err != nil || got != nil {
		t.Fatalf("the saved provider: %q %v", got, err)
	}
	if got, err := check(ctx, &patchSettingsBody{HappHide: &yes, HappProvider: ptrTo("")}); err != nil || !slices.Equal(got, needs) {
		t.Fatalf("the saved provider cleared: %q %v", got, err)
	}
	if got, err := check(gone, &patchSettingsBody{HappHide: &no, HappProvider: ptrTo("")}); err != nil || got != nil {
		t.Fatalf("hiding off reads nothing: %q %v", got, err)
	}
	if got, err := check(gone, &patchSettingsBody{SubTitle: ptrTo("a\nb"), HappHide: &yes}); !errors.Is(err, context.Canceled) || got != nil {
		t.Fatalf("a provider that cannot be read: %q %v", got, err)
	}
}

// The addresses the subscriptions move to: a domain or a public IP, ":port" after it, and the
// spare one another than the new one, the body's or the saved one, which is read only then.
func TestMoveHostsRefusals(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	h, _, _ := lifecycleEnv(t, &now)
	ctx := context.Background()
	check := func(ctx context.Context, b *patchSettingsBody) ([]string, error) {
		t.Helper()
		details, err := h.checkSettingsTexts(ctx, b)
		return refusedFields(t, details), err
	}
	invalid := func(field string) []string { return []string{"body." + field + " move_host_invalid <nil>"} }
	same := []string{"body.sub_fallback_host move_host_same <nil>"}
	for name, c := range map[string]struct {
		b    *patchSettingsBody
		want []string
	}{
		"both fine":        {&patchSettingsBody{SubMoveHost: ptrTo(" New.Example.net "), SubFallbackHost: ptrTo("203.0.113.10:8443")}, nil},
		"both cleared":     {&patchSettingsBody{SubMoveHost: ptrTo(""), SubFallbackHost: ptrTo("  ")}, nil},
		"a link":           {&patchSettingsBody{SubMoveHost: ptrTo("https://new.example.net/sub")}, invalid("sub_move_host")},
		"a private IP":     {&patchSettingsBody{SubFallbackHost: ptrTo("10.0.0.5")}, invalid("sub_fallback_host")},
		"a port too big":   {&patchSettingsBody{SubMoveHost: ptrTo("new.example.net:65536")}, invalid("sub_move_host")},
		"a reserved name":  {&patchSettingsBody{SubFallbackHost: ptrTo("spare.test")}, invalid("sub_fallback_host")},
		"the same address": {&patchSettingsBody{SubMoveHost: ptrTo("new.example.net"), SubFallbackHost: ptrTo(" NEW.example.net")}, same},
		"both wrong":       {&patchSettingsBody{SubMoveHost: ptrTo("new example"), SubFallbackHost: ptrTo("new example")}, append(invalid("sub_move_host"), invalid("sub_fallback_host")...)},
	} {
		if got, err := check(ctx, c.b); err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%s: %q %v, want %q", name, got, err, c.want)
		}
	}
	if err := settings.Set(ctx, h.d.Settings, settings.KeySubMoveHost, "new.example.net"); err != nil {
		t.Fatal(err)
	}
	if got, err := check(ctx, &patchSettingsBody{SubFallbackHost: ptrTo("new.example.net")}); err != nil || !slices.Equal(got, same) {
		t.Errorf("a spare that is the saved new address: %q %v", got, err)
	}
	if got, err := check(ctx, &patchSettingsBody{SubMoveHost: ptrTo(""), SubFallbackHost: ptrTo("new.example.net")}); err != nil || got != nil {
		t.Errorf("the new address cleared with it: %q %v", got, err)
	}
	// An address without a port has the links' own, so it is one with the address that names it.
	for base, c := range map[string]struct {
		move, spare string
		want        []string
	}{
		"https://vpn.example.com/sub":      {"new.example.net", "new.example.net:443", same},
		"https://vpn.example.com:8443/sub": {"new.example.net:8443", "new.example.net", same},
		"https://vpn.example.com:2053/sub": {"new.example.net", "new.example.net:443", nil},
	} {
		h.d.SubBase = func(context.Context) string { return base }
		if got, err := check(ctx, &patchSettingsBody{SubMoveHost: ptrTo(c.move), SubFallbackHost: ptrTo(c.spare)}); err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%s, %s at %s: %q %v, want %q", c.move, c.spare, base, got, err, c.want)
		}
	}
	h.d.SubBase = nil
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := check(gone, &patchSettingsBody{SubFallbackHost: ptrTo("spare.example.org")}); err == nil {
		t.Error("the saved new address was not read, and nothing failed")
	}
}
