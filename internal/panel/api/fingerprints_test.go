package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/domain"
)

// The summary names every place an outdated fingerprint is set: the panel's own, a protocol's
// own and an external proxy's. The replacement is the admin's session alone: the protocols
// follow the panel's again, the external proxies and the panel's own get the panel's when it is
// recommended, else chrome; one line of the journal says it, and a second run finds nothing.
func TestOutdatedFingerprints(t *testing.T) {
	f := newRoutingFixture(t, func(d *Deps) {
		d.Inbounds = domain.NewInbounds(d.Store, nil, d.Now)
	})
	summary := func(as string) FingerprintsView {
		t.Helper()
		code, body := f.do(http.MethodGet, "/api/v1/settings/fingerprints", as)
		if code != http.StatusOK {
			t.Fatalf("summary as %q: %d %s", as, code, body)
		}
		var v FingerprintsView
		if err := json.Unmarshal([]byte(body), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	if v := summary(""); v.Default != "chrome" || v.DefaultOutdated || v.Replacement != "chrome" || len(v.Inbounds) != 0 || len(v.Outbounds) != 0 {
		t.Fatalf("a new panel: %+v", v)
	}

	inbound := func(fp string) InboundView {
		t.Helper()
		var in InboundView
		f.ok(http.MethodPost, "/api/v1/inbounds", map[string]any{"preset": "vless_tls_ws"}, http.StatusCreated, &in)
		f.ok(http.MethodPatch, "/api/v1/inbounds/"+strconv.FormatInt(in.ID, 10), map[string]any{"fingerprint": fp}, http.StatusOK, &in)
		return in
	}
	old, today := inbound("ios"), inbound("firefox")
	outbound := func(name, fp string) domain.EgressOutbound {
		t.Helper()
		var o domain.EgressOutbound
		f.ok(http.MethodPost, outboundsPath, domain.EgressOutboundInput{Name: name, Type: "vless", Server: "proxy.example.com", Port: 443, Enabled: true,
			Secret: "b9a8f4e6-1c2d-4e5f-8a9b-0c1d2e3f4a5b", Config: nodeapi.ExtSettings{TLS: true, SNI: "front.example.com", Fingerprint: fp}}, http.StatusCreated, &o)
		return o
	}
	edge, chrome := outbound("Edge", "edge"), outbound("Chrome", "chrome")
	f.ok(http.MethodPatch, "/api/v1/settings", map[string]any{"client_fingerprint": "qq"}, http.StatusOK, nil)

	v := summary("read")
	if v.Default != "qq" || !v.DefaultOutdated || v.Replacement != "chrome" {
		t.Fatalf("the panel's own: %+v", v)
	}
	if len(v.Inbounds) != 1 || v.Inbounds[0].ID != old.ID || v.Inbounds[0].Fingerprint != "ios" || v.Inbounds[0].NodeID != 1 {
		t.Fatalf("protocols: %+v", v.Inbounds)
	}
	if len(v.Outbounds) != 1 || v.Outbounds[0].ID != edge.ID || v.Outbounds[0].Fingerprint != "edge" {
		t.Fatalf("external proxies: %+v", v.Outbounds)
	}

	// A key replaces nothing.
	for _, as := range []string{"full", "read"} {
		if code, body := f.do(http.MethodPost, "/api/v1/settings/fingerprints/replace", as); code != http.StatusForbidden {
			t.Fatalf("replace with a %s key: %d %s", as, code, body)
		}
	}
	changed := *f.changed
	var r FingerprintsReplaced
	f.ok(http.MethodPost, "/api/v1/settings/fingerprints/replace", nil, http.StatusOK, &r)
	if r.Replaced != 3 || len(r.Failed) != 0 || r.Left.Default != "chrome" || r.Left.DefaultOutdated || len(r.Left.Inbounds) != 0 || len(r.Left.Outbounds) != 0 {
		t.Fatalf("replaced: %+v", r)
	}
	if *f.changed == changed {
		t.Fatal("the nodes and subscriptions were not told")
	}
	fingerprintOf := func(id int64) string {
		t.Helper()
		var ins []InboundView
		f.ok(http.MethodGet, "/api/v1/inbounds", nil, http.StatusOK, &ins)
		for _, in := range ins {
			if in.ID == id && in.Fingerprint != nil {
				return *in.Fingerprint
			}
		}
		t.Fatalf("inbound %d with a fingerprint is not listed", id)
		return ""
	}
	if fingerprintOf(old.ID) != "" || fingerprintOf(today.ID) != "firefox" {
		t.Fatalf("protocols after: %q %q", fingerprintOf(old.ID), fingerprintOf(today.ID))
	}
	var outs []domain.EgressOutbound
	f.ok(http.MethodGet, outboundsPath, nil, http.StatusOK, &outs)
	for _, o := range outs {
		if want := map[int64]string{edge.ID: "chrome", chrome.ID: "chrome"}[o.ID]; o.Config.Fingerprint != want || !o.HasSecret || o.Config.SNI != "front.example.com" {
			t.Fatalf("external proxy after: %+v", o)
		}
	}
	if n := f.audited("settings.fingerprints_replaced"); n != 1 {
		t.Fatalf("journal lines: %d", n)
	}

	// The panel's own is a recommended one: the external proxies get it, and it stays.
	f.ok(http.MethodPatch, "/api/v1/settings", map[string]any{"client_fingerprint": "firefox"}, http.StatusOK, nil)
	browser := outbound("360", "360")
	f.ok(http.MethodPost, "/api/v1/settings/fingerprints/replace", nil, http.StatusOK, &r)
	if r.Replaced != 1 || r.Left.Default != "firefox" || len(r.Left.Outbounds) != 0 {
		t.Fatalf("replaced with the panel's own: %+v", r)
	}
	f.ok(http.MethodGet, outboundsPath, nil, http.StatusOK, &outs)
	for _, o := range outs {
		if o.ID == browser.ID && o.Config.Fingerprint != "firefox" {
			t.Fatalf("the 360 one after: %+v", o)
		}
	}
	// Nothing left: nothing written, nothing logged.
	f.ok(http.MethodPost, "/api/v1/settings/fingerprints/replace", nil, http.StatusOK, &r)
	if r.Replaced != 0 || f.audited("settings.fingerprints_replaced") != 2 {
		t.Fatalf("a run with nothing to do: %+v", r)
	}
}
