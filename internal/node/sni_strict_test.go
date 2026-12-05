package node

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/tlscert"
)

// addressCertPEM is a certificate for an address alone, no name in it, and its key: what a
// node without a domain has.
func addressCertPEM(t *testing.T, ip string) (certPEM, keyPEM string) {
	t.Helper()
	dir := t.TempDir()
	if _, err := tlscert.LoadOrCreateSelfSigned(dir, ip, time.Now()); err != nil {
		t.Fatal(err)
	}
	certPEM, keyPEM, _, err := tlscert.PEM(dir)
	if err != nil {
		t.Fatal(err)
	}
	return certPEM, keyPEM
}

// tlsFiles is the node's TLS state of a certificate and its key, PEM.
func tlsFiles(certPEM, keyPEM string) *nodeapi.TLSFiles {
	return &nodeapi.TLSFiles{CertPEM: certPEM, KeyPEM: keyPEM}
}

// frontOn is a front page of kind over the node's TLS state; kind "" keeps the certificate
// with no page.
func frontOn(kind string, tlsState *nodeapi.TLSFiles) *frontPage {
	f := &frontPage{}
	f.set(kind, tlsState)
	return f
}

// certOf is what the node's site gives a client that names name; nil: a handshake refused
// with no certificate shown.
func certOf(t *testing.T, f *frontPage, name string) *tls.Certificate {
	t.Helper()
	c, err := f.certFor(&tls.ClientHelloInfo{ServerName: name})
	if err != nil {
		t.Fatalf("%q: %v", name, err)
	}
	return c
}

// The node's site answers the names its certificate is for and no other: a client that names
// nothing, or a name of its own choosing, gets no certificate, since the node's names its
// domain to whoever scans the address. A certificate for the node's address alone names no
// domain and answers everyone, as before.
func TestFrontPageCertificateByName(t *testing.T) {
	f := frontOn("cats", tlsFiles(testCertPEM(t, "node.example.com")))
	for _, name := range []string{"node.example.com", "NODE.example.com"} {
		if certOf(t, f, name) == nil {
			t.Errorf("%q: the node's own name gets no certificate", name)
		}
	}
	for _, name := range []string{"", "other.example.org", "example.com", "203.0.113.7"} {
		if certOf(t, f, name) != nil {
			t.Errorf("%q: a stranger gets the node's certificate", name)
		}
	}
	wild := frontOn("cats", tlsFiles(testCertPEM(t, "*.example.com")))
	if certOf(t, wild, "a.example.com") == nil || certOf(t, wild, "example.com") != nil || certOf(t, wild, "a.b.example.com") != nil {
		t.Fatal("a wildcard answers the names it covers alone")
	}
	plain := frontOn("cats", tlsFiles(addressCertPEM(t, "203.0.113.7")))
	for _, name := range []string{"", "203.0.113.7", "other.example.org"} {
		if certOf(t, plain, name) == nil {
			t.Errorf("%q: a certificate for the address alone answers no longer", name)
		}
	}
}

// The node's certificate stays with it while strangers get no page: the self-steal site on
// loopback answers with it, the page off or not. With no certificate there is nothing to
// answer with.
func TestFrontPageKeepsTheCertificateWithoutAPage(t *testing.T) {
	f := frontOn("", tlsFiles(testCertPEM(t, "node.example.com")))
	if f.on() {
		t.Fatal("a page nobody asked for")
	}
	if certOf(t, f, "node.example.com") == nil {
		t.Fatal("the certificate is not kept without a page")
	}
	f.set("", nil)
	if c, err := f.certFor(&tls.ClientHelloInfo{ServerName: "node.example.com"}); c != nil || !errors.Is(err, errNoFrontCert) {
		t.Fatalf("no certificate: %v %v", c, err)
	}
}

// Over the wire a stranger's handshake with the node's site (the self-steal one on loopback
// listens so) ends with unrecognized_name, as at a web server with no site for the name.
func TestFrontPageRefusesStrangersWithUnrecognizedName(t *testing.T) {
	certPEM, keyPEM := testCertPEM(t, "node.example.com")
	f := frontOn("", tlsFiles(certPEM, keyPEM))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	srv := tls.NewListener(ln, &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: f.certFor})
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
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM([]byte(certPEM))
	dial := func(cfg *tls.Config) error {
		d := &tls.Dialer{NetDialer: &net.Dialer{Timeout: 5 * time.Second}, Config: cfg}
		c, err := d.DialContext(t.Context(), "tcp", ln.Addr().String())
		if err == nil {
			c.Close()
		}
		return err
	}
	for _, name := range []string{"other.example.org", ""} {
		if err := dial(&tls.Config{ServerName: name, InsecureSkipVerify: true}); err == nil || !strings.Contains(err.Error(), "unrecognized name") {
			t.Errorf("%q: %v", name, err)
		}
	}
	if err := dial(&tls.Config{ServerName: "node.example.com", RootCAs: pool}); err != nil {
		t.Fatalf("the node's own name: %v", err)
	}
}

// pageRouter is a router with the page of the node's TLS state alone, its stub stub and no
// inbound; it returns the router's address.
func pageRouter(t *testing.T, tlsState *nodeapi.TLSFiles, stub ...string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	front := newFrontPage()
	t.Cleanup(func() { _ = front.srv.Close(); _ = front.ln.Close() })
	front.set("cats", tlsState)
	r := &sniRouter{ln: ln, log: slog.New(slog.DiscardHandler), front: front}
	r.set(&nodeapi.SNIRouter{Stub: stub}, nil)
	go r.serve(nil)
	t.Cleanup(r.close)
	return ln.Addr().String()
}

// pageStatus is the status of the page at addr for a client that names host (an address goes
// as no name), checking the certificate with roots; nil roots check nothing.
func pageStatus(t *testing.T, addr, host string, roots *x509.CertPool) int {
	t.Helper()
	cfg := &tls.Config{RootCAs: roots, InsecureSkipVerify: roots == nil}
	c := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: cfg,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
		}}}
	resp, err := c.Get("https://" + host + "/")
	if err != nil {
		t.Fatalf("%s: %v", host, err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp.StatusCode
}

// With no default inbound the router gives the page the names of its stub alone: any other
// name is closed without a word of TLS, and so is a ClientHello with no name when the page's
// certificate names the node's domain, though a panel from before still stubs it.
func TestRouterWithoutDefaultClosesStrangers(t *testing.T) {
	certPEM, keyPEM := testCertPEM(t, "node.example.com")
	addr := pageRouter(t, tlsFiles(certPEM, keyPEM), "node.example.com", "")
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM([]byte(certPEM))
	if got := pageStatus(t, addr, "node.example.com", pool); got != http.StatusOK {
		t.Fatalf("the page on the node's name: %d", got)
	}
	for _, name := range []string{"other.example.org", ""} {
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		err = tls.Client(conn, &tls.Config{ServerName: name, InsecureSkipVerify: true}).Handshake()
		conn.Close()
		if err == nil || strings.Contains(err.Error(), "remote error") || isTimeout(err) {
			t.Errorf("%q: %v, want the connection closed without a word of TLS", name, err)
		}
	}
}

// A node without a domain shows its page on its address to a ClientHello with no name, on
// the certificate for that address, as before.
func TestRouterPageOnTheAddressOfANodeWithoutDomain(t *testing.T) {
	addr := pageRouter(t, tlsFiles(addressCertPEM(t, "203.0.113.7")), "")
	if got := pageStatus(t, addr, "127.0.0.1", nil); got != http.StatusOK {
		t.Fatalf("the page with no name: %d", got)
	}
}
