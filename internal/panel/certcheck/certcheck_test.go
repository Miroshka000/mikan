package certcheck

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"mikan/internal/acmechallenge"
	"mikan/internal/panel/acme"
	"mikan/internal/panel/dnscheck"
	"mikan/internal/panel/safefetch"
)

type pki struct {
	root, inter       *x509.Certificate
	rootKey, interKey *ecdsa.PrivateKey
	pool              *x509.CertPool
}

func newPKI(t *testing.T) *pki {
	t.Helper()
	p := &pki{}
	p.rootKey, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	p.interKey, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ca := func(name string, key *ecdsa.PrivateKey, parent *x509.Certificate, parentKey *ecdsa.PrivateKey) *x509.Certificate {
		tmpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: name, Organization: []string{"Test CA"}},
			NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(365 * 24 * time.Hour), IsCA: true, BasicConstraintsValid: true,
			KeyUsage: x509.KeyUsageCertSign}
		if parent == nil {
			parent, parentKey = tmpl, key
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, &key.PublicKey, parentKey)
		if err != nil {
			t.Fatal(err)
		}
		c, _ := x509.ParseCertificate(der)
		return c
	}
	p.root = ca("Test Root", p.rootKey, nil, nil)
	p.inter = ca("Test R1", p.interKey, p.root, p.rootKey)
	p.pool = x509.NewCertPool()
	p.pool.AddCert(p.root)
	return p
}

// leaf issues a certificate for name; self: signed by itself.
func (p *pki) leaf(t *testing.T, name string, until time.Time, self bool) tls.Certificate {
	t.Helper()
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: name}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: until, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	if ip := net.ParseIP(name); ip != nil {
		tmpl.IPAddresses = []net.IP{ip}
	} else {
		tmpl.DNSNames = []string{name}
	}
	parent, parentKey := p.inter, p.interKey
	if self {
		parent, parentKey = tmpl, k
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, &k.PublicKey, parentKey)
	if err != nil {
		t.Fatal(err)
	}
	c := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: k}
	if !self {
		c.Certificate = append(c.Certificate, p.inter.Raw)
	}
	c.Leaf, _ = x509.ParseCertificate(der)
	return c
}

func serve(t *testing.T, c tls.Certificate) int {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.NotFoundHandler())
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{c}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().(*net.TCPAddr).Port
}

type fakeDNS map[string][]netip.Addr

func (f fakeDNS) Lookup(_ context.Context, name string) ([]netip.Addr, error) {
	if a, ok := f[name]; ok {
		return a, nil
	}
	return nil, dnscheck.ErrNotFound
}

// checker dials 127.0.0.1 whatever the host, as if the world reached this server.
func checker(p *pki, dns fakeDNS) *Checker {
	return &Checker{DNS: dns, Roots: p.pool, Now: time.Now,
		Dial: func(ctx context.Context, addr, sni string) ([]*x509.Certificate, error) {
			_, port, _ := net.SplitHostPort(addr)
			return dialChain(ctx, net.JoinHostPort("127.0.0.1", port), sni)
		},
		Fetch: func(context.Context, string) (int, string, string, error) { return 0, "", "", errors.New("unused") },
	}
}

func find(t *testing.T, r CertReport, id string) CertCheck {
	t.Helper()
	for _, c := range r.Checks {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("no %s check in %+v", id, r.Checks)
	return CertCheck{}
}

// What the panel's port presents, as a client sees it.
func TestServed(t *testing.T) {
	p := newPKI(t)
	good := p.leaf(t, "vpn.example.com", time.Now().Add(60*24*time.Hour), false)
	soon := p.leaf(t, "vpn.example.com", time.Now().Add(2*24*time.Hour), false)
	self := p.leaf(t, "vpn.example.com", time.Now().Add(60*24*time.Hour), true)
	other := p.leaf(t, "other.example.com", time.Now().Add(60*24*time.Hour), false)
	bare := p.leaf(t, "vpn.example.com", time.Now().Add(60*24*time.Hour), false)
	bare.Certificate = bare.Certificate[:1] // no intermediate
	for _, c := range []struct {
		name     string
		cert     tls.Certificate
		expected *x509.Certificate
		status   string
		code     string
	}{
		{"trusted", good, good.Leaf, OK, "served_ok"},
		{"expiring", soon, soon.Leaf, Warn, "served_expiring"},
		{"self-signed", self, self.Leaf, Warn, "served_self_signed"},
		{"another name", other, other.Leaf, Fail, "served_wrong_host"},
		{"no intermediate", bare, bare.Leaf, Fail, "served_chain_incomplete"},
		{"someone else's (nginx with certbot)", good, other.Leaf, Fail, "served_foreign"},
	} {
		port := serve(t, c.cert)
		r := checker(p, fakeDNS{}).Run(context.Background(), Input{Domain: "vpn.example.com", Host: "vpn.example.com", Ports: []int{port}, Expected: c.expected})
		got := find(t, r, "served")
		if got.Status != c.status || got.Code != c.code {
			t.Errorf("%s: %s %s (%v)", c.name, got.Status, got.Code, got.Params)
		}
	}
	// Nothing listens.
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	r := checker(p, fakeDNS{}).Run(context.Background(), Input{Domain: "vpn.example.com", Host: "vpn.example.com", Ports: []int{port}})
	if got := find(t, r, "served"); got.Status != Fail || got.Code != "served_unreachable" || got.Detail == "" {
		t.Errorf("unreachable: %+v", got)
	}
}

func TestDNS(t *testing.T) {
	own := []netip.Addr{netip.MustParseAddr("198.51.100.7")}
	p := newPKI(t)
	for _, c := range []struct {
		dns  fakeDNS
		code string
	}{
		{fakeDNS{"vpn.example.com": {netip.MustParseAddr("198.51.100.7")}}, "dns_ok"},
		{fakeDNS{"vpn.example.com": {netip.MustParseAddr("104.21.32.1")}}, "dns_cloudflare"},
		{fakeDNS{"vpn.example.com": {netip.MustParseAddr("198.51.100.7"), netip.MustParseAddr("203.0.113.9")}}, "dns_elsewhere"},
		{fakeDNS{}, "dns_none"},
	} {
		r := checker(p, c.dns).Run(context.Background(), Input{Domain: "vpn.example.com", Host: "vpn.example.com", Own: own})
		if got := find(t, r, "dns"); got.Code != c.code {
			t.Errorf("%v: %s", c.dns, got.Code)
		}
	}
	r := checker(p, fakeDNS{}).Run(context.Background(), Input{Host: "198.51.100.7", Own: own})
	if got := find(t, r, "dns"); got.Code != "dns_ip_only" || got.Status != Info {
		t.Errorf("IP: %+v", got)
	}
}

// Port 80: the check's own token is fetched through the public address; what comes back
// tells a firewall from another web server.
func TestPort80(t *testing.T) {
	p := newPKI(t)
	ch := acmechallenge.New("127.0.0.1:0")
	t.Cleanup(ch.Close)
	in := Input{Host: "198.51.100.7", Challenge: ch, Status: acme.Status{Kind: "acme"}}

	c := checker(p, fakeDNS{})
	c.Fetch = func(ctx context.Context, url string) (int, string, string, error) {
		path := url[strings.Index(url, acmechallenge.Prefix):]
		resp, err := http.Get("http://" + ch.Bound() + path)
		if err != nil {
			return 0, "", "", err
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body), "", nil
	}
	if got := find(t, c.Run(context.Background(), in), "port80"); got.Code != "port80_ok" {
		t.Fatalf("reachable: %+v", got)
	}
	if ch.Bound() != "" {
		t.Fatal("the check left port 80 held")
	}

	c.Fetch = func(context.Context, string) (int, string, string, error) {
		return 0, "", "", errors.New("i/o timeout")
	}
	got := find(t, c.Run(context.Background(), in), "port80")
	if got.Code != "port80_closed" || got.CertFix == nil || got.CertFix.Command != "ufw allow 80/tcp" {
		t.Fatalf("closed: %+v", got)
	}
	c.Fetch = func(context.Context, string) (int, string, string, error) { return 404, "<html>", "nginx/1.24", nil }
	if got := find(t, c.Run(context.Background(), in), "port80"); got.Code != "port80_foreign" || got.Params["server"] != "nginx/1.24" {
		t.Fatalf("another server: %+v", got)
	}
	// Port 80 answered with a redirect to https that led nowhere: another server holds the
	// path, and the firewall has nothing to do with it.
	c.Fetch = func(context.Context, string) (int, string, string, error) {
		return 0, "", "", &acmechallenge.RedirectError{Status: 301, Server: "nginx/1.24", Err: errors.New("tls: failed to verify certificate")}
	}
	if got := find(t, c.Run(context.Background(), in), "port80"); got.Code != "port80_foreign" || got.Params["status"] != "301" || got.Params["server"] != "nginx/1.24" || got.CertFix != nil {
		t.Fatalf("a redirect that led nowhere: %+v", got)
	}
	// The panel's address leads into a private network (a panel on the LAN, a test stand): a
	// CA does not get there either, and no firewall rule changes that.
	c.Fetch = func(context.Context, string) (int, string, string, error) {
		return 0, "", "", fmt.Errorf("dial tcp 10.0.0.5:80: %w: 10.0.0.5", safefetch.ErrBlocked)
	}
	if got := find(t, c.Run(context.Background(), in), "port80"); got.Code != "port80_private" || got.Status != Fail || got.CertFix != nil ||
		got.Params["host"] != in.Host || !strings.Contains(got.Detail, "10.0.0.5") {
		t.Fatalf("a private address: %+v", got)
	}

	held, _ := net.Listen("tcp", "127.0.0.1:0")
	defer held.Close()
	busy := acmechallenge.New(held.Addr().String())
	in.Challenge = busy
	if got := find(t, c.Run(context.Background(), in), "port80"); got.Code != "port80_busy" || got.CertFix == nil || got.CertFix.Action != FixCopy {
		t.Fatalf("busy: %+v", got)
	}
}

// The token is fetched as a CA fetches it: from the internet, so never from this server or its
// network, and a server that answers may not send the fetch there with a redirect.
func TestFetchGoesWhereACAGoes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Server", "nginx/1.26.3")
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
	}))
	defer srv.Close()
	if _, _, _, err := New(nil).Fetch(t.Context(), srv.URL+acmechallenge.Prefix+"t"); !errors.Is(err, safefetch.ErrBlocked) {
		t.Fatalf("a loopback address: %v", err)
	}
	loopback := netip.MustParseAddr("127.0.0.1")
	fetch := fetcher(func(a netip.Addr) error {
		if a == loopback {
			return nil // this test's server stands for one on the internet
		}
		return safefetch.PublicOnly(a)
	})
	_, _, _, err := fetch(t.Context(), srv.URL+acmechallenge.Prefix+"t")
	var redirect *acmechallenge.RedirectError
	if !errors.As(err, &redirect) || redirect.Status != http.StatusFound || redirect.Server != "nginx/1.26.3" || !errors.Is(err, safefetch.ErrBlocked) {
		t.Fatalf("a redirect to the metadata service: %v", err)
	}
}

func TestNodeCert(t *testing.T) {
	until := time.Now().Add(80 * 24 * time.Hour)
	for _, c := range []struct {
		name   string
		node   Node
		status string
		code   string
		fix    string
	}{
		{"public", Node{ID: 2, Kind: "acme", ACME: &acme.NodeStatus{CA: "letsencrypt", NotAfter: &until}}, OK, "node_acme_ok", ""},
		{"old node", Node{ID: 2, Kind: "self-signed", Pinned: true, ACME: &acme.NodeStatus{Error: acme.CodeNodeOutdated}}, Warn, "node_outdated", FixUpdateNode},
		{"firewall", Node{ID: 2, Kind: "self-signed", Pinned: true, ACME: &acme.NodeStatus{Error: acme.CodePort80Timeout}}, Fail, "node_acme_error", FixCopy},
		{"renewal failed", Node{ID: 2, Kind: "acme", ACME: &acme.NodeStatus{Error: acme.CodeRateLimited}}, Warn, "node_acme_error", FixRenewNode},
		{"not yet", Node{ID: 2, Kind: "self-signed", Pinned: true}, Warn, "node_self_signed", FixRenewNode},
		{"own", Node{ID: 2, Kind: "custom"}, OK, "node_own", ""},
		{"panel's own node", Node{ID: 1, Local: true, Kind: "panel"}, OK, "node_panel", ""},
	} {
		got := nodeCert(c.node, acme.Status{})
		fix := ""
		if got.CertFix != nil {
			fix = got.CertFix.Action
		}
		if got.Status != c.status || got.Code != c.code || fix != c.fix {
			t.Errorf("%s: %s %s fix %q", c.name, got.Status, got.Code, fix)
		}
	}
}

// A node's TLS port: the certificate it should serve, a pinned one, or something else.
func TestNodePort(t *testing.T) {
	p := newPKI(t)
	good := p.leaf(t, "nl.example.com", time.Now().Add(60*24*time.Hour), false)
	port := serve(t, good)
	c := checker(p, fakeDNS{})
	n := Node{ID: 3, Name: "NL", Host: "nl.example.com", SNI: "nl.example.com", Kind: "acme", Expected: good.Leaf, Ports: []Port{{Inbound: "anytls", Port: port}}}
	r := c.Run(context.Background(), Input{Nodes: []Node{n}})
	if got := find(t, r, "node_port"); got.Code != "node_port_ok" || got.NodeID != 3 {
		t.Fatalf("ok: %+v", got)
	}
	n.Expected = p.leaf(t, "nl.example.com", time.Now().Add(60*24*time.Hour), false).Leaf
	if got := find(t, c.Run(context.Background(), Input{Nodes: []Node{n}}), "node_port"); got.Code != "node_port_other" {
		t.Fatalf("other: %+v", got)
	}
}

// The worst comes first.
func TestOrder(t *testing.T) {
	cs := []CertCheck{{ID: "dns", Status: OK}, {ID: "port80", Status: Fail}, {ID: "served", Status: OK}, {ID: "acme", Status: Warn}}
	sortChecks(cs)
	if cs[0].ID != "port80" || cs[1].ID != "acme" || cs[2].ID != "served" || cs[3].ID != "dns" {
		t.Fatalf("%+v", cs)
	}
}

// The subscription domain is checked on its own name and port: its certificate, a proxy in
// front of the panel that answers with another one, the panel's served while its own is
// missing, its records and its order.
func TestSubDomain(t *testing.T) {
	p := newPKI(t)
	own := []netip.Addr{netip.MustParseAddr("198.51.100.7")}
	panel := p.leaf(t, "admin.example.com", time.Now().Add(60*24*time.Hour), false)
	sub := p.leaf(t, "sub.example.com", time.Now().Add(60*24*time.Hour), false)
	proxy := p.leaf(t, "admin.example.com", time.Now().Add(60*24*time.Hour), false) // a proxy's certbot copy
	dns := fakeDNS{"admin.example.com": own, "sub.example.com": own}
	for _, c := range []struct {
		name         string
		served       tls.Certificate
		expected     *x509.Certificate
		status, code string
		fix          string
	}{
		{"its own certificate", sub, sub.Leaf, OK, "served_ok", ""},
		{"a proxy in front answers with another", proxy, sub.Leaf, Fail, "served_foreign", ""},
		{"a proxy in front, none of its own yet", proxy, nil, Fail, "served_foreign", ""},
		{"none of its own yet: the panel's", panel, nil, Fail, "sub_served_wrong_host", FixRenewSub},
	} {
		port := serve(t, c.served)
		in := Input{Domain: "admin.example.com", Host: "admin.example.com", Own: own, Expected: panel.Leaf,
			Sub: &Sub{Domain: "sub.example.com", Port: port, Expected: c.expected, Status: acme.Status{Kind: "acme", CA: acme.CALetsEncrypt, WantCA: acme.CALetsEncrypt}}}
		r := checker(p, dns).Run(context.Background(), in)
		got := find(t, r, "sub_served")
		if got.Status != c.status || got.Code != c.code || got.Params["domain"] != "sub.example.com" {
			t.Errorf("%s: %s %s %v", c.name, got.Status, got.Code, got.Params)
		}
		if (got.CertFix == nil && c.fix != "") || (got.CertFix != nil && got.CertFix.Action != c.fix) {
			t.Errorf("%s: fix %+v", c.name, got.CertFix)
		}
	}

	in := Input{Domain: "admin.example.com", Host: "admin.example.com", Own: own,
		Sub: &Sub{Domain: "sub.example.com", Port: serve(t, sub), Status: acme.Status{Kind: "self-signed", Error: acme.CodePort80Busy, WantCA: acme.CALetsEncrypt}}}
	r := checker(p, fakeDNS{"admin.example.com": own, "sub.example.com": {netip.MustParseAddr("203.0.113.9")}}).Run(context.Background(), in)
	if got := find(t, r, "sub_dns"); got.Code != "dns_elsewhere" || got.Params["domain"] != "sub.example.com" {
		t.Errorf("sub dns: %+v", got)
	}
	if got := find(t, r, "sub_acme"); got.Code != "acme_error" || got.CertFix == nil || got.CertFix.Action != FixRenewSub {
		t.Errorf("sub order: %+v", got)
	}
	if got := find(t, r, "dns"); got.Code != "dns_ok" {
		t.Errorf("the panel's own records: %+v", got)
	}

	// Without a subscription domain nothing of it is checked.
	r = checker(p, dns).Run(context.Background(), Input{Domain: "admin.example.com", Host: "admin.example.com", Own: own})
	for _, c := range r.Checks {
		if strings.HasPrefix(c.ID, "sub_") {
			t.Errorf("checked without a subscription domain: %+v", c)
		}
	}
}
