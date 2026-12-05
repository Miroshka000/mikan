package filters

import (
	"bytes"
	"compress/gzip"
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
func TestListAddressPolicy(t *testing.T) {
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
		if got := publicAddr(netip.MustParseAddr(s)); got != want {
			t.Errorf("%s: %v, want %v", s, got, want)
		}
	}
}

// What the admin may save: https with a host that is no local one, no credentials, a port
// that exists. A name is looked at when it is dialled.
func TestCheckListURL(t *testing.T) {
	f := newFetcher(fetchOptions{})
	for raw, want := range map[string]error{
		"https://lists.example/scanners.txt":                       nil,
		"https://lists.example:8443/scanners.txt?k=1":              nil,
		"https://203.0.113.20/list":                                nil,
		"http://lists.example/scanners.txt":                        ErrListURLScheme,
		"ftp://lists.example/scanners.txt":                         ErrListURLScheme,
		"lists.example/scanners.txt":                               ErrListURLScheme,
		"https://":                                                 ErrListURL,
		"https://user:secret@lists.example/list":                   ErrListURL,
		"https://lists.example:0/list":                             ErrListURL,
		"https://lists.example:70000/list":                         ErrListURL,
		"https://lists.example/list#top":                           ErrListURL,
		"https://lists.example/" + strings.Repeat("a", maxListURL): ErrListURL,
		"https://127.0.0.1/list":                                   ErrListURLLocal,
		"https://[::1]/list":                                       ErrListURLLocal,
		"https://10.0.0.1/list":                                    ErrListURLLocal,
		"https://169.254.169.254/latest/meta-data/":                ErrListURLLocal,
		"https://localhost/list":                                   ErrListURLLocal,
		"https://intranet/list":                                    ErrListURLLocal,
	} {
		if err := f.checkURL(raw); !errors.Is(err, want) || (want == nil) != (err == nil) {
			t.Errorf("%.60s: %v, want %v", raw, err, want)
		}
	}
}

// listServer is a list's server on httptest's 127.0.0.1, and a fetcher that treats that one
// address as a public one: everything else is judged as the panel judges it.
func listServer(t *testing.T, mux *http.ServeMux, timeout time.Duration) (*httptest.Server, *fetcher) {
	t.Helper()
	srv := httptest.NewTLSServer(mux)
	t.Cleanup(srv.Close)
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	server := netip.MustParseAddr("127.0.0.1")
	f := newFetcher(fetchOptions{
		allowed: func(a netip.Addr) bool { return a == server || publicAddr(a) },
		tls:     &tls.Config{RootCAs: roots},
		timeout: timeout,
		agent:   "mikan-panel/test",
	})
	return srv, f
}

// The check is on the address a connection is made to: the panel's own fetcher refuses
// httptest's 127.0.0.1 before it connects, whatever the address was written as.
func TestFetchRefusesLocalAddresses(t *testing.T) {
	hit := false
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit = true }))
	defer srv.Close()
	_, status, err := newFetcher(fetchOptions{}).get(context.Background(), srv.URL+"/list")
	if failCode(err) != FailBlocked || status != 0 || hit {
		t.Fatalf("a local address: %v, status %d, reached %v", err, status, hit)
	}
}

// Every redirect is judged again: to https only, never to an address that is no public one,
// at most maxRedirects of them.
func TestFetchRedirects(t *testing.T) {
	mux := http.NewServeMux()
	var base string
	mux.HandleFunc("/list", func(w http.ResponseWriter, r *http.Request) {
		if r.UserAgent() != "mikan-panel/test" {
			http.Error(w, "who", http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte("203.0.113.0/24\n"))
	})
	mux.HandleFunc("/moved", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, base+"/list", http.StatusFound) })
	mux.HandleFunc("/plain", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, strings.Replace(base, "https://", "http://", 1)+"/list", http.StatusFound)
	})
	mux.HandleFunc("/private", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://10.0.0.1/list", http.StatusFound)
	})
	mux.HandleFunc("/metadata", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://169.254.169.254/latest/meta-data/", http.StatusFound)
	})
	mux.HandleFunc("/localhost", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://localhost/list", http.StatusFound)
	})
	mux.HandleFunc("/loop", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, base+"/loop", http.StatusFound) })
	srv, f := listServer(t, mux, 5*time.Second)
	base = srv.URL
	ctx := context.Background()
	if body, status, err := f.get(ctx, base+"/moved"); err != nil || status != http.StatusOK || string(body) != "203.0.113.0/24\n" {
		t.Fatalf("an https redirect: %q %d %v", body, status, err)
	}
	for path, want := range map[string]string{
		"/plain":     FailRedirect,
		"/loop":      FailRedirect,
		"/private":   FailBlocked,
		"/metadata":  FailBlocked,
		"/localhost": FailBlocked,
	} {
		if _, _, err := f.get(ctx, base+path); failCode(err) != want {
			t.Errorf("%s: %v, want %s", path, err, want)
		}
	}
}

// A download is bounded: maxListBody bytes as they come out of any compression, the timeout
// for the whole of it, an answer of 200 alone.
func TestFetchLimits(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/exact", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(bytes.Repeat([]byte("a"), maxListBody)) })
	mux.HandleFunc("/big", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(bytes.Repeat([]byte("a"), maxListBody+1)) })
	mux.HandleFunc("/bomb", func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			http.Error(w, "gzip only", http.StatusNotAcceptable)
			return
		}
		w.Header().Set("Content-Encoding", "gzip")
		z := gzip.NewWriter(w)
		_, _ = z.Write(bytes.Repeat([]byte("1.2.3.4\n"), 3*maxListBody/8))
		_ = z.Close()
	})
	mux.HandleFunc("/missing", http.NotFound)
	mux.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	})
	srv, f := listServer(t, mux, 300*time.Millisecond)
	ctx := context.Background()
	if body, _, err := f.get(ctx, srv.URL+"/exact"); err != nil || len(body) != maxListBody {
		t.Fatalf("at the limit: %d bytes, %v", len(body), err)
	}
	for path, want := range map[string]string{"/big": FailTooBig, "/bomb": FailTooBig, "/missing": FailStatus, "/slow": FailTimeout} {
		if _, _, err := f.get(ctx, srv.URL+path); failCode(err) != want {
			t.Errorf("%s: %v, want %s", path, err, want)
		}
	}
	if _, status, _ := f.get(ctx, srv.URL+"/missing"); status != http.StatusNotFound {
		t.Fatalf("the status of an answer that is not taken: %d", status)
	}
}
