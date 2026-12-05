package certcheck

import (
	"context"
	"crypto/tls"
	"net"
	"net/netip"
	"testing"
	"time"

	"mikan/internal/panel/acme"
	"mikan/internal/panel/tlscert"
)

// serveByName serves TLS as a panel with a domain does: by name alone, with no certificate to
// fall back on, so a name it has none for ends the handshake with unrecognized_name.
func serveByName(t *testing.T, names *tlscert.BySNI) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	srv := tls.NewListener(ln, &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: names.Get})
	go func() {
		for {
			c, err := srv.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(5 * time.Second))
				_ = c.(*tls.Conn).Handshake()
			}()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

// strictPanel is a panel whose domain is name, serving cert for it.
func strictPanel(name string, cert *tls.Certificate) *tlscert.BySNI {
	b := &tlscert.BySNI{Panel: &tlscert.Holder{}, Sub: &tlscert.Holder{}}
	b.Panel.Set(cert)
	b.SetPanelName(name)
	return b
}

// A panel with a domain refuses the subscription domain until that has a certificate of its
// own: the check tells it as the missing certificate, with the button that gets it, not as a
// port closed from outside. The panel's own name is answered as before.
func TestSubDomainRefusedUntilItsCertificateComes(t *testing.T) {
	p := newPKI(t)
	own := []netip.Addr{netip.MustParseAddr("198.51.100.7")}
	panel := p.leaf(t, "admin.example.com", time.Now().Add(60*24*time.Hour), false)
	names := strictPanel("admin.example.com", &panel)
	names.SetName("sub.example.com")
	port := serveByName(t, names)
	in := Input{Domain: "admin.example.com", Host: "admin.example.com", Ports: []int{port}, Own: own, Expected: panel.Leaf,
		Sub: &Sub{Domain: "sub.example.com", Port: port, Status: acme.Status{Kind: "self-signed", WantCA: acme.CALetsEncrypt}}}
	r := checker(p, fakeDNS{"admin.example.com": own, "sub.example.com": own}).Run(context.Background(), in)
	got := find(t, r, "sub_served")
	if got.Status != Fail || got.Code != "sub_served_no_cert" || got.Params["domain"] != "sub.example.com" || got.Detail == "" {
		t.Errorf("no certificate of its own yet: %+v", got)
	}
	if got.CertFix == nil || got.CertFix.Action != FixRenewSub {
		t.Errorf("no certificate of its own yet, fix: %+v", got.CertFix)
	}
	if got := find(t, r, "served"); got.Status != OK || got.Code != "served_ok" {
		t.Errorf("the panel's own name: %+v", got)
	}
}

// What refuses a name this panel answers at is not this panel: its domain, or the subscription
// domain that has its certificate, leads to another server, or another web server stands in
// front. Nothing the panel's buttons fix, and no port closed either.
func TestNameRefusedAtTheAddress(t *testing.T) {
	p := newPKI(t)
	own := []netip.Addr{netip.MustParseAddr("198.51.100.7")}
	panel := p.leaf(t, "admin.example.com", time.Now().Add(60*24*time.Hour), false)
	sub := p.leaf(t, "sub.example.com", time.Now().Add(60*24*time.Hour), false)
	other := p.leaf(t, "other.example.com", time.Now().Add(60*24*time.Hour), false)
	port := serveByName(t, strictPanel("other.example.com", &other))
	in := Input{Domain: "admin.example.com", Host: "admin.example.com", Ports: []int{port}, Own: own, Expected: panel.Leaf,
		Sub: &Sub{Domain: "sub.example.com", Port: port, Expected: sub.Leaf, Status: acme.Status{Kind: "acme", CA: acme.CALetsEncrypt, WantCA: acme.CALetsEncrypt}}}
	r := checker(p, fakeDNS{"admin.example.com": own, "sub.example.com": own}).Run(context.Background(), in)
	for id, domain := range map[string]string{"served": "admin.example.com", "sub_served": "sub.example.com"} {
		got := find(t, r, id)
		if got.Status != Fail || got.Code != "served_name_refused" || got.Params["domain"] != domain || got.Detail == "" || got.CertFix != nil {
			t.Errorf("%s: %+v", id, got)
		}
	}
}
