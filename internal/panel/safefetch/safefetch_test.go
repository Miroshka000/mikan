package safefetch

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

// The panel downloads from public addresses alone: not this server's, its network's, a
// carrier's NAT, link-local (the cloud's metadata) or what no unicast connection reaches,
// however the address is written.
func TestAddressPolicy(t *testing.T) {
	for s, want := range map[string]bool{
		"8.8.8.8":            true,
		"2606:4700::1111":    true,
		"203.0.113.20":       true,
		"127.0.0.1":          false,
		"::1":                false,
		"::ffff:127.0.0.1":   false,
		"10.1.2.3":           false,
		"172.16.0.1":         false,
		"192.168.1.1":        false,
		"100.64.0.1":         false,
		"169.254.169.254":    false,
		"64:ff9b::a9fe:a9fe": false,
		"fe80::1":            false,
		"fd00::1":            false,
		"224.0.0.1":          false,
		"ff02::1":            false,
		"0.0.0.0":            false,
		"::":                 false,
		"255.255.255.255":    false,
		"2001:db8::1%eth0":   false,
	} {
		if got := PublicAddr(netip.MustParseAddr(s)); got != want {
			t.Errorf("%s: %v, want %v", s, got, want)
		}
	}
}

// What the admin may save: https with a host that is no local one, no credentials, a port
// that exists. A name is looked at when it is dialled.
func TestCheckURL(t *testing.T) {
	c := New(Options{})
	for raw, want := range map[string]error{
		"https://lists.example/scanners.txt":                   nil,
		"https://lists.example:8443/scanners.txt?k=1":          nil,
		"https://203.0.113.20/list":                            nil,
		"http://lists.example/scanners.txt":                    ErrURLScheme,
		"ftp://lists.example/scanners.txt":                     ErrURLScheme,
		"lists.example/scanners.txt":                           ErrURLScheme,
		"https://":                                             ErrURL,
		"https://user:secret@lists.example/list":               ErrURL,
		"https://lists.example:0/list":                         ErrURL,
		"https://lists.example:70000/list":                     ErrURL,
		"https://lists.example/list#top":                       ErrURL,
		"https://lists.example/" + strings.Repeat("a", MaxURL): ErrURL,
		"https://127.0.0.1/list":                               ErrURLLocal,
		"https://[::1]/list":                                   ErrURLLocal,
		"https://10.0.0.1/list":                                ErrURLLocal,
		"https://169.254.169.254/latest/meta-data/":            ErrURLLocal,
		"https://localhost/list":                               ErrURLLocal,
		"https://intranet/list":                                ErrURLLocal,
	} {
		if err := c.CheckURL(raw); !errors.Is(err, want) || (want == nil) != (err == nil) {
			t.Errorf("%.60s: %v, want %v", raw, err, want)
		}
	}
}

// Fetch streams the answer into the writer, up to the limit the caller names, and says why
// it did not take one: the status, the size, the address.
func TestFetch(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/ok", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != "application/octet-stream" || r.UserAgent() != "mikan-panel/test" {
			http.Error(w, "who", http.StatusForbidden)
			return
		}
		_, _ = w.Write(bytes.Repeat([]byte("x"), 100))
	})
	mux.HandleFunc("/gone", func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "gone", http.StatusGone) })
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	loopback := netip.MustParseAddr("127.0.0.1")
	c := New(Options{Allowed: func(a netip.Addr) bool { return a == loopback }, TLS: &tls.Config{RootCAs: roots}, Timeout: 5 * time.Second, Agent: "mikan-panel/test"})
	ctx := context.Background()
	var got bytes.Buffer
	if status, err := c.Fetch(ctx, srv.URL+"/ok", "application/octet-stream", 100, &got); err != nil || status != http.StatusOK || got.Len() != 100 {
		t.Fatalf("at the limit: %d %d %v", got.Len(), status, err)
	}
	if _, err := c.Fetch(ctx, srv.URL+"/ok", "application/octet-stream", 99, &bytes.Buffer{}); !errors.Is(err, ErrTooBig) {
		t.Fatalf("past the limit: %v", err)
	}
	var se *StatusError
	if status, err := c.Fetch(ctx, srv.URL+"/gone", "*/*", 100, &bytes.Buffer{}); !errors.As(err, &se) || se.Code != http.StatusGone || status != http.StatusGone {
		t.Fatalf("an error page: %d %v", status, err)
	}
	if _, err := New(Options{}).Fetch(ctx, srv.URL+"/ok", "*/*", 100, &bytes.Buffer{}); !errors.Is(err, ErrBlocked) {
		t.Fatalf("a local address: %v", err)
	}
}
