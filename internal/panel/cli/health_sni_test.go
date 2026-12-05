package cli

import (
	"crypto/tls"
	"net"
	"net/http"
	"os"
	"testing"
	"time"

	"mikan/internal/panel/tlscert"
)

// strictPanelAt serves the panel's bare 404 over TLS on loopback as a panel with a domain
// does (tlscert.BySNI): its own names alone, and local to a client on its server that names
// nothing. It returns the address.
func strictPanelAt(t *testing.T, local *tls.Certificate) string {
	t.Helper()
	names := &tlscert.BySNI{Panel: &tlscert.Holder{}, Sub: &tlscert.Holder{}, Local: local}
	names.SetPanelName("panel.example.com")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.NotFoundHandler(), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		_ = srv.Serve(tls.NewListener(ln, &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: names.Get}))
	}()
	t.Cleanup(func() { _ = srv.Close() })
	return ln.Addr().String()
}

// The container's health check reaches a panel that answers its own names alone: it comes
// over loopback naming nothing and gets the local certificate, which it does not check.
func TestHealthReachesAPanelWithADomain(t *testing.T) {
	local, err := tlscert.NewLocalCert(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MIKAN_DEV", "")
	t.Setenv("MIKAN_DATABASE_URL", os.Getenv("MIKAN_TEST_DATABASE_URL"))
	t.Setenv("MIKAN_PANEL_LISTEN", strictPanelAt(t, local))
	if err := health(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MIKAN_PANEL_LISTEN", strictPanelAt(t, nil))
	if err := health(); err == nil {
		t.Fatal("a panel that gives a local client nothing passes the health check")
	}
}
