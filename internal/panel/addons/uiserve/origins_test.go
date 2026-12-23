package uiserve

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"mikan/internal/panel/addons/v3auth"
)

// domain asks the addons' domain for path.
func (w *world) domain(method, path, dest string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	if dest != "" {
		r.Header.Set("Sec-Fetch-Dest", dest)
	}
	rec := httptest.NewRecorder()
	w.pages.ServeDomain(rec, r)
	return rec
}

// The addons' domain serves the files the addresses it is framed at name, for the admin panel
// on the panel's domain alone to frame: exactly these headers, with X-Frame-Options left out,
// as it can name no other origin. The panel's domain is read anew for every answer.
func TestDomainServesTheFiles(t *testing.T) {
	w := newWorld(t)
	w.origins.addons, w.origins.panel = "addons.example.com", "panel.example.com"
	address := strings.TrimPrefix(w.frameURL(testIID, testBundle, "panel.example.com:2053"), "https://addons.example.com:2053")
	policy := func(ancestors string) string {
		return "sandbox allow-scripts; default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; " +
			"connect-src 'none'; frame-ancestors " + ancestors + "; base-uri 'none'; form-action 'none'"
	}
	got := w.domain(http.MethodGet, address, "iframe")
	want := headers(map[string]string{
		"Accept-Ranges":                "bytes",
		"Access-Control-Allow-Origin":  "*",
		"Cache-Control":                "no-store",
		"Content-Length":               strconv.Itoa(len(page)),
		"Content-Security-Policy":      policy("https://panel.example.com:*"),
		"Content-Type":                 "text/html; charset=utf-8",
		"Cross-Origin-Resource-Policy": "cross-origin",
		"ETag":                         `"` + sha256Hex(page) + `"`,
		"Permissions-Policy":           "camera=(), microphone=(), geolocation=(), payment=(), usb=()",
		"Referrer-Policy":              "no-referrer",
		"Vary":                         "Sec-Fetch-Dest, Sec-Fetch-Site",
		"X-Content-Type-Options":       "nosniff",
	})
	if got.Code != http.StatusOK || got.Body.String() != page || flat(got.Header()) != want {
		t.Errorf("the page: %d %q\n%s\nwant\n%s", got.Code, got.Body.String(), flat(got.Header()), want)
	}
	for _, c := range []struct{ panel, ancestors string }{{"new.example.com", "https://new.example.com:*"}, {"", "'none'"}} {
		w.origins.panel = c.panel
		if csp := w.domain(http.MethodGet, address, "iframe").Header().Get("Content-Security-Policy"); csp != policy(c.ancestors) {
			t.Errorf("the panel at %q: %s", c.panel, csp)
		}
	}
	script := strings.TrimSuffix(address, "index.html") + "assets/app.js"
	for _, dest := range []string{"script", "worker", "empty", ""} {
		if got := w.domain(http.MethodGet, script, dest); got.Code != http.StatusOK || got.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
			t.Errorf("a file to %q: %d %s", dest, got.Code, flat(got.Header()))
		}
	}
}

// A page of the addons' domain opens from the admin panel, whose domain is of the same site. A page
// that goes there by itself is of no site, and gets the plain 404: the bridge would go to the
// document it put in place of its own. Where the two domains share no site, the browser tells the
// panel's frame no better, and the page opens. What a page loads is asked for by the page itself.
func TestDomainOpensAPageToThePanelAlone(t *testing.T) {
	w := newWorld(t)
	files := "/ui/subs/" + strings.TrimPrefix(testBundle, "sha256:") + "/"
	for _, c := range []struct {
		addons, panel, site, file string
		want                      int
	}{
		{"addons.example.com", "panel.example.com", "same-site", "index.html", http.StatusOK},
		{"addons.example.com", "panel.example.com", "cross-site", "index.html", http.StatusNotFound},
		{"addons.example.com", "panel.example.com", "cross-site", "assets/app.js", http.StatusOK},
		{"addons.vpn.example.co.uk", "vpn.example.co.uk", "cross-site", "index.html", http.StatusNotFound},
		{"addons.example.net", "panel.example.com", "cross-site", "index.html", http.StatusOK},
		{"one.duckdns.org", "two.duckdns.org", "cross-site", "index.html", http.StatusOK},
		{"addons.example.com", "", "cross-site", "index.html", http.StatusOK},
	} {
		w.origins.addons, w.origins.panel = c.addons, c.panel
		r := httptest.NewRequest(http.MethodGet, files+c.file, nil)
		r.Header.Set("Sec-Fetch-Dest", "iframe")
		r.Header.Set("Sec-Fetch-Site", c.site)
		got := httptest.NewRecorder()
		w.pages.ServeDomain(got, r)
		if got.Code != c.want || c.want == http.StatusNotFound && strings.Contains(got.Body.String(), page) {
			t.Errorf("%s on %s from %s, %s: %d, want %d", c.file, c.addons, c.panel, c.site, got.Code, c.want)
		}
	}
}

// The addons' domain has nothing but the files (§8.6): any other path, a file of an
// installation that is suspended and one opened as a page of its own, which would show an
// addon's words under the admin's name without the panel around them, get the plain 404 under a
// sandbox that lets nothing in.
func TestDomainHasNothingElse(t *testing.T) {
	w := newWorld(t)
	w.origins.addons, w.origins.panel = "addons.example.com", "panel.example.com"
	files := "/ui/subs/" + strings.TrimPrefix(testBundle, "sha256:") + "/"
	refused := func(what string, got *httptest.ResponseRecorder) {
		t.Helper()
		h := got.Header()
		if got.Code != http.StatusNotFound || got.Body.String() != "404 Not Found\n" || h.Get("X-Frame-Options") != "DENY" || h.Get("Cache-Control") != "no-store" ||
			h.Get("Content-Security-Policy") != "sandbox; default-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'" {
			t.Errorf("%s: %d %q\n%s", what, got.Code, got.Body.String(), flat(h))
		}
	}
	for _, path := range []string{"/", "/secret-admin/", "/secret-admin/api/v1/auth/me", "/secret-sub/token", "/ui", "/ui/", "/ui/subs/", files,
		files + "%00", files + "%ff", "/ui/subs/hash/index.html", "/ui/SUBS/" + strings.TrimPrefix(files, "/ui/subs/") + "index.html",
		"/ui/" + strings.Repeat("a", 4096) + strings.TrimPrefix(files, "/ui/subs") + "index.html", "/x" + files + "index.html", w.file("index.html")} {
		refused(path, w.domain(http.MethodGet, path, "iframe"))
	}
	for _, name := range []string{"index.html", "logo.svg", "assets/app.js"} {
		refused(name+" in a tab of its own", w.domain(http.MethodGet, files+name, "document"))
	}
	if w.installs.asked != 0 || w.bundles.asked != 0 {
		t.Errorf("the installations asked %d times, the bundles %d", w.installs.asked, w.bundles.asked)
	}
	for _, path := range []string{files + "missing.js", files + "index.html/", "/ui/shop/" + strings.TrimPrefix(files, "/ui/subs/") + "index.html",
		"/ui/subs/" + strings.Repeat("0", 64) + "/index.html"} {
		refused(path, w.domain(http.MethodGet, path, "iframe"))
	}
	if got := w.domain(http.MethodPost, files+"index.html", "iframe"); got.Code != http.StatusMethodNotAllowed || got.Header().Get("Allow") != "GET, HEAD" {
		t.Errorf("POST: %d\n%s", got.Code, flat(got.Header()))
	}
	w.grant(func(g *v3auth.GrantRecord) { g.State, g.Reason = v3auth.GrantSuspended, v3auth.SuspendAdmin })
	refused("suspended", w.domain(http.MethodGet, files+"index.html", "iframe"))
	if w.log.Len() != 0 {
		t.Errorf("logged: %s", w.log.String())
	}
}

// The admin panel may frame the pages of the addons' domain on any port while there is one, and
// nothing but itself without it (§8.6): the next answer has what holds then.
func TestFrameSources(t *testing.T) {
	w := newWorld(t)
	policy := func() string { return w.get("/secret-admin/", "document").Header().Get("Content-Security-Policy") }
	if got := w.pages.FrameSources(); len(got) != 0 || !strings.Contains(policy(), "; frame-src 'self';") {
		t.Errorf("without the domain: %v, %s", got, policy())
	}
	w.origins.addons = "addons.example.com"
	if got := w.pages.FrameSources(); !slices.Equal(got, []string{"https://addons.example.com:*/ui/"}) ||
		!strings.Contains(policy(), "; frame-src 'self' https://addons.example.com:*/ui/;") {
		t.Errorf("with the domain: %v, %s", got, policy())
	}
	w.origins.addons = ""
	if !strings.Contains(policy(), "; frame-src 'self';") {
		t.Errorf("once it is gone: %s", policy())
	}
	if none := New(Deps{}); len(none.FrameSources()) != 0 {
		t.Errorf("a panel that has no names of its own: %v", none.FrameSources())
	}
}
