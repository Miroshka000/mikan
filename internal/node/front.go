package node

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"mikan/internal/frontpage"
	"mikan/internal/nodeapi"
)

// The front page: what a stranger who opens the node's own domain over https gets (or, on a
// node without a domain, its address with no name at all): a page of the panel's templates
// on the node's real certificate, instead of the REALITY target's certificate for a name it
// was never made for. The SNI router hands such connections over inside the process
// (frontPage.take): there is no port of its own to find, and the router's address filter
// applies first.
type frontPage struct {
	ln   *handover
	srv  *http.Server
	page atomic.Pointer[[]byte]
	// site: the page is the admin's own, which may have files for more addresses than "/".
	site atomic.Bool
	cert atomic.Pointer[tls.Certificate]
}

func newFrontPage() *frontPage {
	f := &frontPage{ln: newHandover()}
	f.srv = &http.Server{
		Handler:           http.HandlerFunc(f.serve),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
		ErrorLog:          log.New(io.Discard, "", 0), // strangers' broken handshakes are no news
	}
	cfg := &tls.Config{
		MinVersion:     tls.VersionTLS12,
		NextProtos:     []string{"h2", "http/1.1"},
		GetCertificate: f.certFor,
	}
	go func() { _ = f.srv.Serve(tls.NewListener(f.ln, cfg)) }()
	return f
}

func (f *frontPage) serve(w http.ResponseWriter, r *http.Request) {
	page := f.page.Load()
	if page == nil {
		frontpage.NotFound(w)
		return
	}
	// Browsers come back over https only, as to any site that has it for good.
	w.Header().Set("Strict-Transport-Security", "max-age=31536000")
	// The admin's own site answers each of its addresses; any other page is one page.
	if f.site.Load() && frontpage.ServeSite(w, r) {
		return
	}
	frontpage.Serve(w, r, *page)
}

// set makes kind the page (frontpage.Templates) over tlsState, the node's certificate;
// either missing, or a certificate that does not load, turns the page off (on says which).
// The certificate is kept whether there is a page or not: the node's own site on loopback
// (the REALITY self-steal target) answers with it even when strangers get no page. Its leaf,
// which crypto/tls fills in since Go 1.23, gives the names the site answers (certFor).
func (f *frontPage) set(kind string, tlsState *nodeapi.TLSFiles) {
	f.site.Store(kind == frontpage.Custom)
	var cert *tls.Certificate
	if tlsState != nil && tlsState.CertPEM != "" {
		if c, err := tls.X509KeyPair([]byte(tlsState.CertPEM), []byte(tlsState.KeyPEM)); err == nil && c.Leaf != nil {
			cert = &c
		}
	}
	f.cert.Store(cert)
	page := frontpage.Page(kind)
	if page == nil || cert == nil {
		f.page.Store(nil)
		return
	}
	f.page.Store(&page)
}

// errNoFrontCert fails the handshake of a client the node has no certificate for.
var errNoFrontCert = errors.New("front page: no certificate")

// certFor is the certificate a TLS client of the node's own site gets: every listener of it
// asks here, the SNI router's hand-over and the self-steal one on loopback. A client that
// asks for a name the certificate is not for, or for none, gets none: the certificate names
// the node's domain to whoever scans its address. nil goes back to crypto/tls with no error:
// it then answers unrecognized_name, as a web server does for a name it has no site for,
// where an error would answer internal_error, which ordinary sites do not.
func (f *frontPage) certFor(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	c := f.cert.Load()
	if c == nil {
		return nil, errNoFrontCert
	}
	if !answers(c.Leaf, hello.ServerName) {
		return nil, nil
	}
	return c, nil
}

// serves says whether the node's site answers a client that asks for name (certFor).
func (f *frontPage) serves(name string) bool {
	c := f.cert.Load()
	return c != nil && answers(c.Leaf, name)
}

// answers says whether a certificate answers a client that asks for name: one that names
// domains answers those, wildcards included; one that names none (a node's address alone,
// the node has no domain) answers any name and none, as before there was a choice.
func answers(leaf *x509.Certificate, name string) bool {
	if len(leaf.DNSNames) == 0 {
		return true
	}
	return name != "" && leaf.VerifyHostname(name) == nil
}

// on says whether the page is on.
func (f *frontPage) on() bool { return f != nil && f.page.Load() != nil }

// take serves c, which sent hello already, and returns when c is done with.
func (f *frontPage) take(c net.Conn, hello []byte) {
	rc := &replayConn{Conn: c, r: io.MultiReader(bytes.NewReader(hello), c), done: make(chan struct{})}
	if f.ln.push(rc) {
		<-rc.done
	}
}

// handover is a listener whose connections come from inside the process.
type handover struct {
	ch   chan net.Conn
	done chan struct{}
	once sync.Once
}

func newHandover() *handover { return &handover{ch: make(chan net.Conn), done: make(chan struct{})} }

func (h *handover) Accept() (net.Conn, error) {
	select {
	case c := <-h.ch:
		return c, nil
	case <-h.done:
		return nil, net.ErrClosed
	}
}

func (h *handover) push(c net.Conn) bool {
	select {
	case h.ch <- c:
		return true
	case <-h.done:
		return false
	}
}

func (h *handover) Close() error {
	h.once.Do(func() { close(h.done) })
	return nil
}

func (h *handover) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }

// replayConn reads what was read of it already first, and says when it is closed.
type replayConn struct {
	net.Conn
	r    io.Reader
	done chan struct{}
	once sync.Once
}

func (c *replayConn) Read(p []byte) (int, error) { return c.r.Read(p) }

func (c *replayConn) Close() error {
	c.once.Do(func() { close(c.done) })
	return c.Conn.Close()
}
