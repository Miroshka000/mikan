package app

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"mikan/internal/acmechallenge"
	"mikan/internal/panel/acme"
	"mikan/internal/panel/dnscheck"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/tlscert"
)

// The addons' domain through the settings page: refused while it is not a name of its own
// or leads elsewhere, then served at once, on the next handshake that names it, with its own
// certificate; a stranger's name still gets none. A change written straight to the database,
// as the CLI writes the settings, is followed the same way by the address follower.
func TestAddonsDomainIsServedOnTheNextHandshake(t *testing.T) {
	t.Setenv("MIKAN_ACME_DIRECTORY", "http://127.0.0.1:1/directory") // the CA is unreachable here
	records := map[string]string{"vpn.example.com": "203.0.113.10", "addons.vpn.example.com": "203.0.113.10", "other.example.com": "198.51.100.7"}
	doh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	names := &tlscert.BySNI{Panel: &tlscert.Holder{}, Sub: &tlscert.Holder{}, Addons: &tlscert.Holder{}}
	panelCert, err := tlscert.LoadOrCreateSelfSigned(t.TempDir(), "vpn.example.com", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	names.Panel.Set(panelCert)
	h := newHarness(t, func(o *Options) {
		o.DNS = &dnscheck.Checker{Resolvers: []string{doh.URL}, HTTP: http.DefaultClient}
		o.Names = names
		o.AddonsV3 = true
	})
	ctx := t.Context()
	set := settings.New(h.st.Q)
	// The addons' domain's certificate, the admin's own one for it, kept while no domain is set.
	certs := acme.NewExtra(t.TempDir(), acme.AddonsDomain, names.Addons, set, acmechallenge.New("127.0.0.1:0"), slog.New(slog.DiscardHandler), time.Now)
	certPEM, keyPEM := testCert(t, "addons.vpn.example.com", time.Now().Add(90*24*time.Hour))
	if err := certs.SetCustom(ctx, []byte(certPEM), []byte(keyPEM)); err != nil {
		t.Fatal(err)
	}
	h.p.address.addonsCerts = certs
	// The panel starts: the address as it is now is the one followed (Serve hands it to names).
	if err := h.p.address.Check(ctx); err != nil {
		t.Fatal(err)
	}
	if resp, _ := h.login(password, ""); resp.StatusCode != http.StatusOK {
		t.Fatal("login")
	}
	csrf := map[string]string{"X-CSRF-Token": h.csrf}
	api := "/" + adminPath + "/api/v1/settings"
	if resp, body := h.do(http.MethodPatch, api, map[string]any{"public_host": "203.0.113.10", "domain": "vpn.example.com"}, csrf); resp.StatusCode != http.StatusOK {
		t.Fatalf("the panel's domain: %d %s", resp.StatusCode, body)
	}
	for name, code := range map[string]string{"vpn.example.com": "addons_domain_panel", "other.example.com": "domain_elsewhere",
		"nowhere.example.com": "domain_not_found", "203.0.113.10": "addons_domain_invalid"} {
		resp, body := h.do(http.MethodPatch, api, map[string]any{"addons_domain": name}, csrf)
		if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(string(body), code) || !strings.Contains(string(body), "body.addons_domain") {
			t.Fatalf("%s: %d %s", name, resp.StatusCode, body)
		}
	}
	if names.AddonsName() != "" || handshake(t, names, "addons.vpn.example.com") != "" {
		t.Fatal("a refused domain is served")
	}

	var v struct {
		AddonsDomain string `json:"addons_domain"`
	}
	resp, body := h.do(http.MethodPatch, api, map[string]any{"addons_domain": "Addons.VPN.example.com"}, csrf)
	if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &v) != nil || v.AddonsDomain != "addons.vpn.example.com" {
		t.Fatalf("saved: %d %s", resp.StatusCode, body)
	}
	if got := handshake(t, names, "addons.vpn.example.com"); got != "addons.vpn.example.com" {
		t.Fatalf("the next handshake that names the domain: %q", got)
	}
	if handshake(t, names, "pages.example.com") != "" || handshake(t, names, "vpn.example.com") != "vpn.example.com" {
		t.Fatal("the other names")
	}
	if resp, body := h.do(http.MethodGet, api, nil, nil); resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"addons_domain":"addons.vpn.example.com"`) {
		t.Fatalf("the next read: %d %s", resp.StatusCode, body)
	}

	// The CLI writes the database and the running panel follows within its next look.
	follow := func(value string) {
		t.Helper()
		if err := settings.Set(ctx, set, settings.KeyAddonsDomain, value); err != nil {
			t.Fatal(err)
		}
		if err := h.p.address.Check(ctx); err != nil {
			t.Fatal(err)
		}
	}
	follow("")
	if names.AddonsName() != "" || handshake(t, names, "addons.vpn.example.com") != "" {
		t.Fatal("the domain dropped outside the settings page is still served")
	}
	follow("addons.vpn.example.com")
	if got := handshake(t, names, "addons.vpn.example.com"); got != "addons.vpn.example.com" {
		t.Fatalf("the domain set outside the settings page: %q", got)
	}
}

// An addons' domain that is the panel's own name, its domain or, without one, its address, is
// none: the admin panel, its API and the links stay at that name. The settings page and the
// CLI refuse such a domain; one written to the database some other way locks no admin out.
func TestTheAddonsDomainIsNeverThePanelsOwnName(t *testing.T) {
	names := &tlscert.BySNI{Panel: &tlscert.Holder{}, Sub: &tlscert.Holder{}, Addons: &tlscert.Holder{}}
	follower := &addressFollower{names: names}
	router := subDomainRouter{names: names,
		sub: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("sub")) }),
		all: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("all")) })}
	admin := func(host string) string {
		r := httptest.NewRequest(http.MethodGet, "/"+adminPath+"/", nil)
		r.Host = host
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w.Body.String()
	}
	var prev settings.Address
	for _, next := range []settings.Address{
		{PublicHost: "panel.example.com", AddonsDomain: "Panel.example.com"},
		{Domain: "vpn.example.com", PublicHost: "203.0.113.10", AddonsDomain: "vpn.example.com"},
	} {
		follower.serveNames(t.Context(), prev, next)
		if got := admin(next.Identifier()); names.AddonsName() != "" || got != "all" {
			t.Errorf("%+v: the addons' domain %q, the admin panel at the panel's name: %q", next, names.AddonsName(), got)
		}
		prev = next
	}
	follower.serveNames(t.Context(), prev, settings.Address{PublicHost: "panel.example.com", AddonsDomain: "addons.example.com"})
	if names.AddonsName() != "addons.example.com" || admin("addons.example.com") == "all" || admin("panel.example.com") != "all" {
		t.Fatalf("an addons' domain of its own: %q", names.AddonsName())
	}
}

// handshake is the name of the certificate the panel's TLS (names) shows a client on
// loopback that names name; "" when it shows none and refuses the handshake.
func handshake(t *testing.T, names *tlscert.BySNI, name string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := tls.NewListener(ln, &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: names.Get}).Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		_ = c.(*tls.Conn).Handshake()
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	d := &tls.Dialer{Config: &tls.Config{ServerName: name, InsecureSkipVerify: true}}
	c, err := d.DialContext(ctx, "tcp", ln.Addr().String())
	if err != nil {
		return ""
	}
	defer c.Close()
	return c.(*tls.Conn).ConnectionState().PeerCertificates[0].Subject.CommonName
}
