package app

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"mikan/internal/panel/tlscert"
)

// The subscription domain leads to the subscriptions alone: the admin panel stays on the
// panel's own address.
func TestSubDomainRouter(t *testing.T) {
	names := &tlscert.BySNI{Panel: &tlscert.Holder{}, Sub: &tlscert.Holder{}}
	h := subDomainRouter{names: names,
		sub: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("sub")) }),
		all: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("all")) })}
	serve := func(host string) string {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Host = host
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Body.String()
	}
	if serve("sub.example.com") != "all" {
		t.Fatal("no subscription domain: everything as before")
	}
	names.SetName("sub.example.com")
	for host, want := range map[string]string{"sub.example.com": "sub", "Sub.Example.com:2053": "sub", "sub.example.com.": "sub",
		"panel.example.com": "all", "203.0.113.7:2053": "all", "": "all"} {
		if got := serve(host); got != want {
			t.Errorf("%q: %s, want %s", host, got, want)
		}
	}
}

// The addons' domain reaches nothing of the panel's: neither the admin panel, nor its API,
// nor the subscriptions, nor the admin's own site. Every path gets the plain 404 with the
// panel's headers, as an unknown one does, until the addons' pages are served there.
func TestAddonsDomainReachesNothingOfThePanel(t *testing.T) {
	names := &tlscert.BySNI{Panel: &tlscert.Holder{}, Sub: &tlscert.Holder{}}
	names.SetPanelName("panel.example.com")
	names.SetName("sub.example.com")
	h := subDomainRouter{names: names,
		sub: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("sub")) }),
		all: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("all")) })}
	serve := func(host, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Host = host
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := serve("addons.example.com", "/"); w.Body.String() != "all" {
		t.Fatal("no addons' domain: its name is one more the panel answers")
	}
	names.SetAddonsName("addons.example.com")
	for _, host := range []string{"addons.example.com", "Addons.Example.com:2053", "addons.example.com."} {
		for _, path := range []string{"/", "/" + adminPath + "/", "/" + adminPath + "/api/v1/auth/me", "/" + subPath + "/token", "/ui/x/index.html"} {
			w := serve(host, path)
			if w.Code != http.StatusNotFound || w.Body.String() == "all" || w.Body.String() == "sub" ||
				w.Header().Get("X-Frame-Options") != "DENY" || w.Header().Get("Content-Security-Policy") == "" {
				t.Errorf("%s%s: %d %q %v", host, path, w.Code, w.Body.String(), w.Header())
			}
		}
	}
	for host, want := range map[string]string{"panel.example.com": "all", "sub.example.com": "sub", "203.0.113.7:2053": "all"} {
		if got := serve(host, "/").Body.String(); got != want {
			t.Errorf("%q: %s, want %s", host, got, want)
		}
	}
	// A panel whose domain is the addons' one still has its admin panel there.
	names.SetPanelName("addons.example.com")
	if got := serve("addons.example.com", "/").Body.String(); got != "all" {
		t.Fatalf("the panel's own domain: %s", got)
	}
}
