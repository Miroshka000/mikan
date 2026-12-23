package app

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"mikan/internal/panel/tlscert"
)

// says is a handler that answers everything with its name.
func says(what string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(what)) })
}

// The subscription domain leads to the subscriptions alone: the admin panel stays on the
// panel's own address.
func TestSubDomainRouter(t *testing.T) {
	names := &tlscert.BySNI{Panel: &tlscert.Holder{}, Sub: &tlscert.Holder{}}
	h := subDomainRouter{names: names, sub: says("sub"), addons: says("addons"), all: says("all")}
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

// The addons' domain has the addons' pages and nothing else (spec §8.6): the admin panel, its
// API, the subscriptions and the admin's own site are at none of its paths, whatever the port
// and the case the name comes in. A panel without such a domain answers its name as any other.
func TestAddonsDomainReachesNothingOfThePanel(t *testing.T) {
	names := &tlscert.BySNI{Panel: &tlscert.Holder{}, Sub: &tlscert.Holder{}}
	names.SetPanelName("panel.example.com")
	names.SetName("sub.example.com")
	h := subDomainRouter{names: names, sub: says("sub"), addons: says("addons"), all: says("all")}
	serve := func(host, path string) string {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Host = host
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Body.String()
	}
	if got := serve("addons.example.com", "/"); got != "all" {
		t.Fatalf("no addons' domain: its name is one more the panel answers, got %s", got)
	}
	names.SetAddonsName("addons.example.com")
	for _, host := range []string{"addons.example.com", "Addons.Example.com:2053", "addons.example.com."} {
		for _, path := range []string{"/", "/" + adminPath + "/", "/" + adminPath + "/api/v1/auth/me", "/" + subPath + "/token", "/_a/x", "/ui/x/index.html"} {
			if got := serve(host, path); got != "addons" {
				t.Errorf("%s%s: %s, want the addons' pages alone", host, path, got)
			}
		}
	}
	for host, want := range map[string]string{"panel.example.com": "all", "sub.example.com": "sub", "203.0.113.7:2053": "all", "x.addons.example.com": "all"} {
		if got := serve(host, "/"); got != want {
			t.Errorf("%q: %s, want %s", host, got, want)
		}
	}
}
