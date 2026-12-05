package tlscert

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/tls"
	"net"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"
)

// helloConn is a connection as GetCertificate sees it, from remote to local.
type helloConn struct {
	net.Conn
	remote, local net.Addr
}

func (c helloConn) RemoteAddr() net.Addr { return c.remote }
func (c helloConn) LocalAddr() net.Addr  { return c.local }

func connFrom(remote, local string) net.Conn {
	return helloConn{remote: net.TCPAddrFromAddrPort(netip.MustParseAddrPort(remote)), local: net.TCPAddrFromAddrPort(netip.MustParseAddrPort(local))}
}

// outside is a client on the internet reaching the panel's address.
var outside = connFrom("198.51.100.9:50000", "203.0.113.8:2053")

func selfSignedFor(t *testing.T, name string) *tls.Certificate {
	t.Helper()
	c, err := LoadOrCreateSelfSigned(t.TempDir(), name, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// strictPanel is a panel on panel.example.com with the subscription domain sub.example.com
// (no certificate of its own yet) and the local certificate.
func strictPanel(t *testing.T) (b *BySNI, panel, local *tls.Certificate) {
	t.Helper()
	local, err := NewLocalCert(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	panel = selfSignedFor(t, "panel.example.com")
	b = &BySNI{Panel: &Holder{}, Sub: &Holder{}, Local: local}
	b.Panel.Set(panel)
	b.SetName("sub.example.com")
	b.SetPanelName("Panel.Example.com.")
	return b, panel, local
}

// served is what b serves a client on c that names name; nil is a handshake refused with no
// certificate shown.
func served(t *testing.T, b *BySNI, name string, c net.Conn) *tls.Certificate {
	t.Helper()
	cert, err := b.Get(&tls.ClientHelloInfo{ServerName: name, Conn: c})
	if err != nil {
		t.Fatalf("%q: %v", name, err)
	}
	return cert
}

// A panel with a domain serves the names it answers at alone: its domain, the subscription
// domain once that has a certificate of its own, the former names that keep theirs. A client
// that names nothing or a name of its own choosing gets no certificate: the panel's names
// the domain to whoever scans the address.
func TestStrictSNIServesThePanelsNamesAlone(t *testing.T) {
	b, panel, _ := strictPanel(t)
	if b.PanelName() != "panel.example.com" {
		t.Fatalf("the panel's name is kept as SNI names come: %q", b.PanelName())
	}
	if served(t, b, "panel.example.com", outside) != panel || served(t, b, "PANEL.example.com", outside) != panel {
		t.Fatal("the panel's domain gets its certificate")
	}
	for _, name := range []string{"", "evil.example", "203.0.113.8", "example.com"} {
		if served(t, b, name, outside) != nil {
			t.Errorf("%q: a stranger gets a certificate", name)
		}
	}
	if served(t, b, "sub.example.com", outside) != nil {
		t.Fatal("the subscription domain without a certificate gets the panel's, which names another domain")
	}
	sub := selfSignedFor(t, "sub.example.com")
	b.Sub.Set(sub)
	if served(t, b, "Sub.Example.com", outside) != sub {
		t.Fatal("the subscription domain gets its own certificate")
	}

	old, gone := &Holder{}, &Holder{}
	old.Set(selfSignedFor(t, "old.example.com"))
	b.SetFormer(&Former{Certs: map[string]*Holder{"old.example.com": old, "gone.example.com": gone}})
	if c := served(t, b, "old.example.com", outside); c == nil || c.Leaf.DNSNames[0] != "old.example.com" {
		t.Fatal("a former name gets its own certificate")
	}
	if served(t, b, "gone.example.com", outside) != nil {
		t.Fatal("a former name whose certificate is gone gets the panel's")
	}
}

// A panel that had no domain until it got one still answers its former address, to the
// clients that name nothing, with the certificate that address keeps; once that one is gone,
// they get none, not the panel's.
func TestStrictSNIFormerAddress(t *testing.T) {
	b, _, _ := strictPanel(t)
	ip := &Holder{}
	ip.Set(selfSignedFor(t, "203.0.113.7"))
	b.SetFormer(&Former{Certs: map[string]*Holder{"": ip}})
	if c := served(t, b, "", outside); c == nil || c.Leaf.IPAddresses[0].String() != "203.0.113.7" {
		t.Fatal("the former address gets its own certificate")
	}
	ip.Set(nil)
	if served(t, b, "", outside) != nil {
		t.Fatal("the former address without a certificate gets the panel's")
	}
}

// Until the subscription domain has a certificate, the panel's serves it only when it is
// valid for that name as well (a wildcard): then it shows no other domain.
func TestStrictSNISubDomainOnAWildcard(t *testing.T) {
	b, _, _ := strictPanel(t)
	wildcard := selfSignedFor(t, "*.example.com")
	b.Panel.Set(wildcard)
	if served(t, b, "sub.example.com", outside) != wildcard {
		t.Fatal("a wildcard of the panel's covers the subscription domain")
	}
}

// A client on the panel's own server that names nothing (the container's health check, a
// proxy in front that sends no name, a panel bound to one address of its server) gets the
// local certificate, which names nothing of the panel's; a name of the panel's gets its
// certificate as anywhere, and any other name nothing.
func TestStrictSNILocalClients(t *testing.T) {
	b, panel, local := strictPanel(t)
	for _, c := range []net.Conn{
		connFrom("127.0.0.1:50000", "127.0.0.1:2053"),
		connFrom("[::1]:50000", "[::1]:2053"),
		connFrom("[::ffff:127.0.0.1]:50000", "[::ffff:127.0.0.1]:2053"),
		connFrom("203.0.113.8:50000", "203.0.113.8:2053"),
	} {
		if served(t, b, "", c) != local {
			t.Errorf("%v: no name from this server", c.RemoteAddr())
		}
		if served(t, b, "evil.example", c) != nil {
			t.Errorf("%v: another name from this server", c.RemoteAddr())
		}
		if served(t, b, "panel.example.com", c) != panel {
			t.Errorf("%v: the panel's name from this server", c.RemoteAddr())
		}
	}
	if served(t, b, "", nil) != nil {
		t.Fatal("a client of no known address is no local one")
	}
	b.Local = nil
	if served(t, b, "", connFrom("127.0.0.1:50000", "127.0.0.1:2053")) != nil {
		t.Fatal("without a local certificate a local client gets the panel's")
	}
}

// The local certificate names the server's loopback alone, nothing of the panel's.
func TestLocalCertNamesNothingOfThePanel(t *testing.T) {
	c, err := NewLocalCert(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	leaf := c.Leaf
	if leaf == nil || leaf.Subject.CommonName != "localhost" || !slices.Equal(leaf.DNSNames, []string{"localhost"}) ||
		len(leaf.IPAddresses) != 2 || !Covers(leaf, "127.0.0.1") || !Covers(leaf, "::1") {
		t.Fatalf("names: %+v", leaf)
	}
	if k, ok := c.PrivateKey.(*ecdsa.PrivateKey); !ok || k.Curve != elliptic.P256() {
		t.Fatalf("key: %T", c.PrivateKey)
	}
	if !time.Now().Before(leaf.NotAfter) || time.Now().Before(leaf.NotBefore) {
		t.Fatalf("validity: %v to %v", leaf.NotBefore, leaf.NotAfter)
	}
}

// A panel reached at its address (no domain) serves everyone as before.
func TestNoPanelNameServesEveryone(t *testing.T) {
	b, panel, _ := strictPanel(t)
	b.SetPanelName("")
	for _, name := range []string{"", "evil.example", "sub.example.com", "panel.example.com"} {
		if served(t, b, name, outside) != panel {
			t.Errorf("%q: not the panel's certificate", name)
		}
	}
}

// Over the wire a stranger's handshake ends with unrecognized_name, as at a web server with
// no site for the name, and shows no certificate; the panel's name and a local client that
// names nothing complete it.
func TestStrictSNIHandshake(t *testing.T) {
	b, _, _ := strictPanel(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	srv := tls.NewListener(ln, &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: b.Get})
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
	dial := func(name string) (string, error) {
		t.Helper()
		d := &tls.Dialer{NetDialer: &net.Dialer{Timeout: 5 * time.Second}, Config: &tls.Config{ServerName: name, InsecureSkipVerify: true}}
		c, err := d.DialContext(t.Context(), "tcp", ln.Addr().String())
		if err != nil {
			return "", err
		}
		defer c.Close()
		return c.(*tls.Conn).ConnectionState().PeerCertificates[0].Subject.CommonName, nil
	}
	if _, err := dial("evil.example"); err == nil || !strings.Contains(err.Error(), "unrecognized name") {
		t.Fatalf("a stranger's name: %v", err)
	}
	if cn, err := dial("panel.example.com"); err != nil || cn != "panel.example.com" {
		t.Fatalf("the panel's name: %q %v", cn, err)
	}
	if cn, err := dial(""); err != nil || cn != "localhost" {
		t.Fatalf("no name from loopback: %q %v", cn, err)
	}
}
