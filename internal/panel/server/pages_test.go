package server

import (
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mikan/internal/panel/settings"
)

// fakePages are the addons' pages as the server meets them: one address they answer, and the
// origins the admin panel may frame.
type fakePages struct {
	address string
	sources []string
	asked   int
}

func (f *fakePages) ServeFallback(w http.ResponseWriter, r *http.Request) bool {
	f.asked++
	if r.URL.Path != f.address {
		return false
	}
	w.Header().Set("X-Frame-Options", "SAMEORIGIN")
	_, _ = io.WriteString(w, "the addon's page")
	return true
}

func (f *fakePages) FrameSources() []string { return f.sources }

// pagesServer is a server with the secret paths set and pages.
func pagesServer(pages AddonPages) *Server {
	says := func(what string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, what) })
	}
	s := New(says("admin"), says("subscriptions"))
	s.SetPaths(settings.Paths{Admin: "secret-admin", Sub: "secret-sub"})
	s.SetAddonPages(pages)
	return s
}

func answer(h http.Handler, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	return w
}

// The addons' pages answer on the panel's own listener alone, before the admin's own site: a
// file the site has at the very address never stands in for a page. What they do not answer,
// and every address of theirs on the subscriptions' port, gets the answer of any unknown path.
func TestAddonPagesAnswerBeforeTheOwnSite(t *testing.T) {
	const address = "/_a/k/subs/0a1b/page.html"
	dir := t.TempDir()
	for _, name := range []string{"index.html", strings.TrimPrefix(address, "/")} {
		file := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("the admin's own site"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	pages := &fakePages{address: address}
	s := pagesServer(pages)
	unknown := answer(s, "/anything")
	for _, path := range []string{"/_a/", "/_a", "/_a/k/subs/0a1b/other.js"} {
		if w := answer(s, path); w.Code != unknown.Code || w.Body.String() != unknown.Body.String() || !maps.EqualFunc(w.Header(), unknown.Header(), equalValues) {
			t.Errorf("%s: %d %q %v, want the answer of any unknown path", path, w.Code, w.Body, w.Header())
		}
	}
	s.SetSite(OwnSite(dir, nil))
	if w := answer(s, address); w.Code != http.StatusOK || w.Body.String() != "the addon's page" || w.Header().Get("X-Frame-Options") != "SAMEORIGIN" {
		t.Errorf("the page: %d %q %v", w.Code, w.Body, w.Header())
	}
	asked := pages.asked
	if w := answer(s.SubOnly(), address); w.Body.String() != "the admin's own site" || pages.asked != asked {
		t.Errorf("on the subscriptions' port: %d %q, the pages asked %d times", w.Code, w.Body, pages.asked-asked)
	}
	for _, path := range []string{"/secret-admin/", "/secret-sub/token"} {
		if answer(s, path); pages.asked != asked {
			t.Errorf("%s: the pages asked", path)
		}
	}
}

func equalValues(a, b []string) bool { return strings.Join(a, "\n") == strings.Join(b, "\n") }

// frameSrc is the frame-src of a policy, "" without one.
func frameSrc(policy string) string {
	for directive := range strings.SplitSeq(policy, ";") {
		if sources, ok := strings.CutPrefix(strings.TrimSpace(directive), "frame-src "); ok {
			return sources
		}
	}
	return ""
}

// The admin panel frames its own origin and the addons' domain while there is one, read anew
// for every answer. The domain is told to the admin panel alone: neither a subscriber's page
// nor an answer to a stranger names it.
func TestTheAdminPanelFramesTheAddonsDomain(t *testing.T) {
	pages := &fakePages{}
	s := pagesServer(pages)
	policy := func(path string) string { return answer(s, path).Header().Get("Content-Security-Policy") }
	if got := frameSrc(policy("/secret-admin/")); got != "'self'" {
		t.Errorf("without the domain: %q", got)
	}
	pages.sources = []string{"https://addons.example.com:*"}
	if got := frameSrc(policy("/secret-admin/")); got != "'self' https://addons.example.com:*" {
		t.Errorf("the next answer once there is one: %q", got)
	}
	for _, path := range []string{"/", "/secret-sub/token", "/_a/k/subs/0a1b/page.html"} {
		if got := policy(path); frameSrc(got) != "'self'" || strings.Contains(got, "addons.example.com") {
			t.Errorf("%s names the addons' domain: %q", path, got)
		}
	}
	pages.sources = nil
	if got := frameSrc(policy("/secret-admin/")); got != "'self'" {
		t.Errorf("the next answer once it is gone: %q", got)
	}
	if got := frameSrc(answer(New(http.NotFoundHandler(), http.NotFoundHandler()), "/").Header().Get("Content-Security-Policy")); got != "'self'" {
		t.Errorf("a panel without the addons' pages: %q", got)
	}
}

// The frames are all that sets the admin panel's policy apart from the one of every other
// answer: the rest of it stays what it was.
func TestThePolicyOfThePanel(t *testing.T) {
	const want = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self'; " +
		"connect-src 'self'; frame-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'; object-src 'none'"
	h := http.Header{}
	SecurityHeaders(h)
	if got := h.Get("Content-Security-Policy"); got != want {
		t.Errorf("every answer: %q", got)
	}
	s := pagesServer(&fakePages{sources: []string{"https://addons.example.com:*"}})
	got := answer(s, "/secret-admin/").Header().Get("Content-Security-Policy")
	if got != strings.Replace(want, "frame-src 'self'", "frame-src 'self' https://addons.example.com:*", 1) {
		t.Errorf("the admin panel: %q", got)
	}
}
