package singbox

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"sync"
	"testing"
)

// The panel fetches a rule list itself, so the link must not lead it inside: an address of
// this server is refused as it is dialled, whatever name or redirect led there.
func TestFetchListRefusesAnAddressInside(t *testing.T) {
	hit := false
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hit = true
		_, _ = w.Write([]byte("payload:\n  - example.com\n"))
	}))
	defer srv.Close()
	if req, _ := http.NewRequest(http.MethodGet, srv.URL, nil); listClient(req) != guardedLists {
		t.Skip("the environment sets a proxy: it makes the connection, not the panel")
	}
	if _, err := fetchList(context.Background(), srv.URL+"/list.yaml"); !errors.Is(err, errListAddress) {
		t.Fatalf("a list on loopback: %v", err)
	}
	if hit {
		t.Fatal("the request reached the server inside")
	}
}

// A list comes from a public address alone: not this server, its network, or a cloud's
// metadata service, including the ones among public addresses (Azure's, Oracle's).
func TestCheckListAddress(t *testing.T) {
	for addr, ok := range map[string]bool{
		"1.1.1.1":              true,
		"2606:4700::1111":      true,
		"127.0.0.1":            false,
		"10.0.0.1":             false,
		"169.254.169.254":      false,
		"168.63.129.16":        false,
		"192.0.0.192":          false,
		"::ffff:168.63.129.16": false,
	} {
		if err := checkListAddress(netip.MustParseAddr(addr)); (err == nil) != ok {
			t.Errorf("%s: %v", addr, err)
		}
	}
}

// A redirect is followed over https alone and a few times at most.
func TestListRedirect(t *testing.T) {
	at := func(raw string) *http.Request {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		return &http.Request{URL: u}
	}
	if err := listRedirect(at("https://lists.example.org/a.yaml"), make([]*http.Request, 1)); err != nil {
		t.Fatalf("an https redirect: %v", err)
	}
	if err := listRedirect(at("http://169.254.169.254/latest/meta-data"), make([]*http.Request, 1)); !errors.Is(err, http.ErrUseLastResponse) {
		t.Fatalf("a redirect off https is followed: %v", err)
	}
	if err := listRedirect(at("https://lists.example.org/a.yaml"), make([]*http.Request, 3)); !errors.Is(err, http.ErrUseLastResponse) {
		t.Fatalf("the fourth redirect is followed: %v", err)
	}
}

// localLists lets a test serve rule lists from loopback, where httptest listens.
func localLists(t *testing.T) {
	t.Helper()
	old := listAddressOK
	listAddressOK = func(netip.Addr) bool { return true }
	t.Cleanup(func() { listAddressOK = old })
}

// Behind a proxy of the environment the proxy makes the connection: a list's host that is no
// public address, or leads to none, is refused before the proxy is asked for it, the host of
// a redirect too, and the download is bounded in time as without a proxy.
func TestProxiedListChecksTheHost(t *testing.T) {
	var mu sync.Mutex
	var asked []string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r.URL.String())
		mu.Unlock()
		if r.URL.Path == "/moved.yaml" {
			http.Redirect(w, r, "https://127.0.0.1:1/list.yaml", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("payload:\n  - ya.ru\n"))
	}))
	defer proxy.Close()
	old := listProxy
	listProxy = func(*http.Request) (*url.URL, error) { return url.Parse(proxy.URL) }
	t.Cleanup(func() { listProxy = old })

	if got, err := fetchList(t.Context(), "http://203.0.113.10/list.yaml"); err != nil || !slices.Equal(got, []string{"ya.ru"}) {
		t.Fatalf("through the proxy: %q %v", got, err)
	}
	for _, src := range []string{"http://127.0.0.1:1/list.yaml", "http://10.0.0.1/list.yaml", "http://[fd00::1]/list.yaml",
		"http://localhost/list.yaml", "http://203.0.113.10/moved.yaml"} {
		if _, err := fetchList(t.Context(), src); !errors.Is(err, errListAddress) {
			t.Errorf("%s: %v", src, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if want := []string{"http://203.0.113.10/list.yaml", "http://203.0.113.10/moved.yaml"}; !slices.Equal(asked, want) {
		t.Fatalf("the proxy was asked for %q", asked)
	}
	if tr := proxiedLists.Transport.(*http.Transport); tr.TLSHandshakeTimeout == 0 || tr.ResponseHeaderTimeout == 0 || tr.IdleConnTimeout == 0 {
		t.Fatalf("a proxied download is not bounded: %+v", tr)
	}
}
