package filters

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/safefetch"
)

// listServer is a list's server on httptest's 127.0.0.1, and a client of it (listClient).
func listServer(t *testing.T, mux *http.ServeMux, timeout time.Duration) (*httptest.Server, *safefetch.Client) {
	t.Helper()
	srv := httptest.NewTLSServer(mux)
	t.Cleanup(srv.Close)
	return srv, listClient(srv, timeout)
}

// listClient is a client of srv that treats its one address as a public one: everything else
// is judged as the panel judges it.
func listClient(srv *httptest.Server, timeout time.Duration) *safefetch.Client {
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	server := netip.MustParseAddr("127.0.0.1")
	return safefetch.New(safefetch.Options{
		Allowed: func(a netip.Addr) bool { return a == server || safefetch.PublicAddr(a) },
		TLS:     &tls.Config{RootCAs: roots},
		Timeout: timeout,
		Agent:   "mikan-panel/test",
	})
}

// The check is on the address a connection is made to: the panel's own client refuses
// httptest's 127.0.0.1 before it connects, whatever the address was written as.
func TestFetchRefusesLocalAddresses(t *testing.T) {
	hit := false
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit = true }))
	defer srv.Close()
	_, status, err := getList(context.Background(), safefetch.New(safefetch.Options{}), srv.URL+"/list")
	if failCode(err) != FailBlocked || status != 0 || hit {
		t.Fatalf("a local address: %v, status %d, reached %v", err, status, hit)
	}
}

// Every redirect is judged again: to https only, never to an address that is no public one,
// at most a few of them.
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
	if body, status, err := getList(ctx, f, base+"/moved"); err != nil || status != http.StatusOK || string(body) != "203.0.113.0/24\n" {
		t.Fatalf("an https redirect: %q %d %v", body, status, err)
	}
	for path, want := range map[string]string{
		"/plain":     FailRedirect,
		"/loop":      FailRedirect,
		"/private":   FailBlocked,
		"/metadata":  FailBlocked,
		"/localhost": FailBlocked,
	} {
		if _, _, err := getList(ctx, f, base+path); failCode(err) != want {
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
		// Never an answer. Returning would send an empty 200: at its deadline the client closes
		// the connection with a TLS close alert first, which ends this context, and under load
		// it could still read that 200 and take it (Go's transport uses a response that races
		// its own cancel), a download that did not time out.
		panic(http.ErrAbortHandler)
	})
	// The sizes are judged with time to spare: under the race detector making and unpacking
	// the bomb alone took longer than the slow answer's timeout below, which then won.
	srv, f := listServer(t, mux, 30*time.Second)
	ctx := context.Background()
	if body, _, err := getList(ctx, f, srv.URL+"/exact"); err != nil || len(body) != maxListBody {
		t.Fatalf("at the limit: %d bytes, %v", len(body), err)
	}
	for path, want := range map[string]string{"/big": FailTooBig, "/bomb": FailTooBig, "/missing": FailStatus} {
		if _, _, err := getList(ctx, f, srv.URL+path); failCode(err) != want {
			t.Errorf("%s: %v, want %s", path, err, want)
		}
	}
	if _, status, _ := getList(ctx, f, srv.URL+"/missing"); status != http.StatusNotFound {
		t.Fatalf("the status of an answer that is not taken: %d", status)
	}
	if _, _, err := getList(ctx, listClient(srv, 300*time.Millisecond), srv.URL+"/slow"); failCode(err) != FailTimeout {
		t.Errorf("/slow: %v, want %s", err, FailTimeout)
	}
}
