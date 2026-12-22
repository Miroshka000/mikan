package app

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mikan/internal/acmechallenge"
	"mikan/internal/panel/acme"
	"mikan/internal/panel/dnscheck"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/storetest"
	"mikan/internal/panel/tlscert"
)

// The addons' domain through the settings page: refused while it is not a name of its own
// or leads elsewhere, then served at once, on the next handshake that names it, with its own
// certificate, and framed by the admin panel from the next answer (spec §8.6); a stranger's name
// still gets none. A change written straight to the database, as the CLI writes the settings, is
// followed the same way by the address follower.
func TestAddonsDomainHoldsFromTheNextAnswer(t *testing.T) {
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
	origins := &addonsOrigins{names: names}
	h := newHarness(t, func(o *Options) {
		o.DNS = &dnscheck.Checker{Resolvers: []string{doh.URL}, HTTP: http.DefaultClient}
		o.Names = names
		o.AddonsV3, o.DataDir, o.AddonsOrigins = true, t.TempDir(), origins
	})
	ctx := t.Context()
	set := settings.New(h.st.Q)
	// The CA's certificate for the domain is on disk already, as one it had before leaves it.
	data, log := t.TempDir(), slog.New(slog.DiscardHandler)
	pairFor(t, filepath.Join(data, "tls", "addons", "acme"), "addons.vpn.example.com", time.Now().Add(60*24*time.Hour))
	origins.panel = acme.New(data, names.Panel, panelCert, set, log, time.Now)
	origins.own = acme.NewExtra(data, acme.AddonsDomain, names.Addons, set, acmechallenge.New("127.0.0.1:0"), log, time.Now)
	h.p.address.addonsCerts = origins.own
	framed := func() string {
		t.Helper()
		resp, _ := h.do(http.MethodGet, "/"+adminPath+"/", nil, nil)
		_, sources, _ := strings.Cut(resp.Header.Get("Content-Security-Policy"), "; frame-src ")
		sources, _, _ = strings.Cut(sources, ";")
		return sources
	}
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
	if names.AddonsName() != "" || handshake(t, names, "addons.vpn.example.com") != "" || framed() != "'self'" {
		t.Fatalf("a refused domain is served, frames %s", framed())
	}

	resp, body := h.do(http.MethodPatch, api, map[string]any{"addons_domain": "Addons.VPN.example.com"}, csrf)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"addons_domain":"addons.vpn.example.com","addons_domain_ready":true`) {
		t.Fatalf("saved: %d %s", resp.StatusCode, body)
	}
	if got := handshake(t, names, "addons.vpn.example.com"); got != "addons.vpn.example.com" {
		t.Fatalf("the next handshake that names the domain: %q", got)
	}
	if got := framed(); got != "'self' https://addons.vpn.example.com:*" || origins.PanelDomain() != "vpn.example.com" {
		t.Fatalf("the next answer of the admin panel frames %s, for a panel at %q", got, origins.PanelDomain())
	}
	if handshake(t, names, "pages.example.com") != "" || handshake(t, names, "vpn.example.com") != "vpn.example.com" {
		t.Fatal("the other names")
	}
	settingsHave := func(domain string, ready bool) {
		t.Helper()
		want := fmt.Sprintf(`"addons_domain":%q,"addons_domain_ready":%v`, domain, ready)
		if resp, body := h.do(http.MethodGet, api, nil, nil); resp.StatusCode != http.StatusOK || !strings.Contains(string(body), want) {
			t.Fatalf("the settings read %d %s, want %s", resp.StatusCode, body, want)
		}
	}
	settingsHave("addons.vpn.example.com", true)

	// The CLI writes the database and the running panel follows within its next look.
	follow := func(key, value string) {
		t.Helper()
		if err := settings.Set(ctx, set, key, value); err != nil {
			t.Fatal(err)
		}
		if err := h.p.address.Check(ctx); err != nil {
			t.Fatal(err)
		}
	}
	follow(settings.KeyAddonsDomain, "")
	if names.AddonsName() != "" || handshake(t, names, "addons.vpn.example.com") != "" || framed() != "'self'" {
		t.Fatalf("the domain dropped outside the settings page is still served, frames %s", framed())
	}
	follow(settings.KeyAddonsDomain, "addons.vpn.example.com")
	if got := handshake(t, names, "addons.vpn.example.com"); got != "addons.vpn.example.com" || framed() != "'self' https://addons.vpn.example.com:*" {
		t.Fatalf("the domain set outside the settings page: %q, frames %s", got, framed())
	}
	// A domain without a certificate has the pages wait on the panel's address.
	follow(settings.KeyAddonsDomain, "pages.example.com")
	if got := framed(); names.AddonsName() != "pages.example.com" || got != "'self'" {
		t.Fatalf("a domain without a certificate: frames %s", got)
	}
	settingsHave("pages.example.com", false)
	if follow(settings.KeyDomain, "new.example.com"); origins.PanelDomain() != "new.example.com" {
		t.Fatalf("the panel's domain changed outside the settings page: %q", origins.PanelDomain())
	}
}

// The addons' pages go by the addons' domain while browsers trust the certificate the panel's TLS
// shows there, its own or a wildcard of the panel's: a frame of a domain they do not trust stays
// blank, and nothing tells the admin why. With none, one for another name, one that ran out or one
// nobody vouches for, the pages stay on the panel's address.
func TestAddonsOriginsFollowTheCertificate(t *testing.T) {
	const panelName, addonsName, wildcard = "panel.example.com", "addons.example.com", "*.example.com"
	t.Setenv("MIKAN_ACME_DIRECTORY", "http://127.0.0.1:1/directory") // the CA is unreachable here
	st, err := storetest.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	set := settings.New(st.Q)
	for key, value := range map[string]string{settings.KeyDomain: panelName, settings.KeyAddonsDomain: addonsName} {
		if err := settings.Set(t.Context(), set, key, value); err != nil {
			t.Fatal(err)
		}
	}
	// certs are the certificates of a case: each function puts one in place before the panel starts.
	type certs struct {
		data  string
		own   func(name string) // the admin's own for the addons' domain, which no CA vouches for
		panel func(name string) // and for the panel
	}
	until := time.Now().Add(60 * 24 * time.Hour)
	ours := func(name string) func(certs) {
		return func(c certs) { pairFor(t, filepath.Join(c.data, "tls", "addons", "acme"), name, until) }
	}
	panels := func(name string) func(certs) {
		return func(c certs) { pairFor(t, filepath.Join(c.data, "tls", "acme"), name, until) }
	}
	for _, tc := range []struct {
		name  string
		have  []func(certs)
		since func(names *tlscert.BySNI, now *time.Time) // what happens once they are served
		shown string                                     // the certificate a client that names the domain gets
		want  string
	}{
		{name: "none"},
		{name: "the CA's", have: []func(certs){ours(addonsName)}, shown: addonsName, want: addonsName},
		{name: "one for another name", have: []func(certs){ours("old.example.com")}},
		{name: "one of the name before, kept until the new name has its own", have: []func(certs){ours(addonsName)},
			since: func(names *tlscert.BySNI, _ *time.Time) { names.SetAddonsName("pages.example.com") }, shown: ""},
		{name: "one that ran out", have: []func(certs){ours(addonsName)},
			since: func(_ *tlscert.BySNI, now *time.Time) { *now = until }, shown: addonsName},
		{name: "one nobody vouches for", have: []func(certs){func(c certs) { c.own(addonsName) }}, shown: addonsName},
		{name: "the panel's, for the panel alone", have: []func(certs){panels(panelName)}},
		{name: "a wildcard of the panel's", have: []func(certs){panels(wildcard)}, shown: wildcard, want: addonsName},
		{name: "a wildcard of the panel's nobody vouches for", have: []func(certs){func(c certs) { c.panel(wildcard) }}, shown: wildcard},
		{name: "one nobody vouches for beside the panel's wildcard", have: []func(certs){func(c certs) { c.own(addonsName) }, panels(wildcard)}, shown: addonsName},
		{name: "the CA's, once the domain is gone", have: []func(certs){ours(addonsName), panels(wildcard)},
			since: func(names *tlscert.BySNI, _ *time.Time) { names.SetAddonsName("") }, shown: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now, data, log := time.Now(), t.TempDir(), slog.New(slog.DiscardHandler)
			clock := func() time.Time { return now }
			names := &tlscert.BySNI{Panel: &tlscert.Holder{}, Sub: &tlscert.Holder{}, Addons: &tlscert.Holder{}}
			names.SetPanelName(panelName)
			names.SetAddonsName(addonsName)
			origins := addonsOrigins{names: names, panel: acme.New(data, names.Panel, nil, set, log, clock),
				own: acme.NewExtra(data, acme.AddonsDomain, names.Addons, set, acmechallenge.New("127.0.0.1:0"), log, clock)}
			untrusted := func(m *acme.Manager) func(string) {
				return func(name string) {
					certPEM, keyPEM := testCert(t, name, until)
					if err := m.SetCustom(t.Context(), []byte(certPEM), []byte(keyPEM)); err != nil {
						t.Fatal(err)
					}
				}
			}
			for _, put := range tc.have {
				put(certs{data: data, own: untrusted(origins.own), panel: untrusted(origins.panel)})
			}
			origins.own.Load(t.Context())
			origins.panel.Load(t.Context())
			if tc.since != nil {
				tc.since(names, &now)
			}
			domain := names.AddonsName()
			if domain == "" {
				domain = addonsName
			}
			if got := handshake(t, names, domain); got != tc.shown {
				t.Errorf("the panel's TLS shows %q at the domain, want %q", got, tc.shown)
			}
			if got := origins.AddonsDomain(); got != tc.want {
				t.Errorf("the pages go by %q, want %q", got, tc.want)
			}
		})
	}
}

// An addons' domain that is the panel's own name, its domain or, without one, its address, is
// none: the admin panel, its API and the links stay at that name. The settings page and the
// CLI refuse such a domain; one written to the database some other way locks no admin out.
func TestTheAddonsDomainIsNeverThePanelsOwnName(t *testing.T) {
	names := &tlscert.BySNI{Panel: &tlscert.Holder{}, Sub: &tlscert.Holder{}, Addons: &tlscert.Holder{}}
	follower := &addressFollower{names: names}
	router := subDomainRouter{names: names, sub: says("sub"), addons: says("addons"), all: says("all")}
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
	if names.AddonsName() != "addons.example.com" || admin("addons.example.com") != "addons" || admin("panel.example.com") != "all" {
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
