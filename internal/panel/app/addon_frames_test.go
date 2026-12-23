package app

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mikan/internal/acmechallenge"
	"mikan/internal/panel/acme"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
	"mikan/internal/panel/tlscert"
)

// The page of the addon the tests of its frames run, and the bundle of it.
const framePage = "<!doctype html><title>Referrals</title>"

// frameBundle is a bundle of framePage alone and its name, as the manifest has it.
func frameBundle(t *testing.T) (archive []byte, bundle string) {
	t.Helper()
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	if err := w.WriteHeader(&tar.Header{Name: "index.html", Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(framePage)), Format: tar.FormatPAX}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(framePage)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b.Bytes())
	return b.Bytes(), "sha256:" + hex.EncodeToString(sum[:])
}

// runFrameAddon installs an addon with the page settings of bundle, has the host run it and gives
// the addon its session, whose token it returns.
func (h *harness) runFrameAddon(iid, bundle string) (token string) {
	h.t.Helper()
	manifest := fmt.Sprintf(`{"manifest": 3, "ref": "local/%s", "version": "1.0.0", "name": {"en": "Referrals"}, "description": {"en": "Referrals"},
		"engines": {"addon-api": ">=3.0 <4"}, "runtime": {"type": "external"},
		"contributes": {"ui": {"bundle": %q, "pages": [{"id": "settings", "title": {"en": "Settings"}}]}}}`, iid, bundle)
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO addon_manifests (sha256, body, ref, version, created_at)
			VALUES (encode(sha256(convert_to($2, 'UTF8')), 'hex'), convert_to($2, 'UTF8'), 'local/' || $1::text, '1.0.0', 1)`, []any{iid, manifest}},
		{`INSERT INTO addon_installs (iid, ref, tier, protocol, version, digest, manifest_sha256, source_kind, state, created_at, updated_at)
			VALUES ($1::text, 'local/' || $1::text, 'local', 3, '1.0.0', 'sha256:b', encode(sha256(convert_to($2, 'UTF8')), 'hex'), 'local', 'running', 1, 1)`, []any{iid, manifest}},
		{`INSERT INTO addon_grants_v3 (iid, slot, rev, state, digest, manifest_sha256, consent_sha256, permissions, approved_at, ui_bundle)
			VALUES ($1, 'current', 1, 'active', 'sha256:b', encode(sha256(convert_to($3, 'UTF8')), 'hex'), repeat('c', 64), '{}', 1, $2)`, []any{iid, bundle, manifest}},
	} {
		if _, err := h.st.DB.ExecContext(context.Background(), q.sql, q.args...); err != nil {
			h.t.Fatal(err)
		}
	}
	bootstrap := v3auth.BootstrapPrefix + strings.Repeat("Q", v3auth.TokenChars-1) + "A"
	h.p.AddonHost.Run(iid, v3store.HostRuntime{Epoch: 1, RunningDigest: "sha256:b", Addr: netip.MustParseAddr("127.0.0.1")},
		secure.SHA256Hex(bootstrap), "")
	got := h.addon(http.MethodPost, "/api/v1/addon/session", `{"sdk":"go","addon_api":["3.0"]}`, v3auth.BootstrapScheme+bootstrap)
	var session struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &session); got.Code != http.StatusOK || err != nil {
		h.t.Fatalf("handshake: %d %s", got.Code, got.Body)
	}
	return session.Token
}

// addon sends the addon's request to its listener.
func (h *harness) addon(method, path, body, authorization string) *httptest.ResponseRecorder {
	const addr = "127.0.0.1:9311"
	r := httptest.NewRequest(method, "http://"+addr+path, strings.NewReader(body))
	r.RemoteAddr = "127.0.0.1:40000"
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", authorization)
	w := httptest.NewRecorder()
	addonListener([]netip.AddrPort{netip.MustParseAddrPort(addr)}, h.p.addonsAPI, slog.New(slog.DiscardHandler)).ServeHTTP(w, r)
	return w
}

// frame asks handler at host for path as a frame of the admin panel does.
func frame(handler http.Handler, host, path string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, path, nil)
	r.Host = host
	r.Header.Set("Sec-Fetch-Dest", "iframe")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}

// nothingAt fails the test unless got is the answer of the addons' domain where it has no page:
// the plain 404 under a sandbox that lets nothing in (spec §8.6).
func nothingAt(t *testing.T, what string, got *httptest.ResponseRecorder) {
	t.Helper()
	if h := got.Header(); got.Code != http.StatusNotFound || got.Body.String() != "404 Not Found\n" || h.Get("X-Frame-Options") != "DENY" ||
		h.Get("Content-Security-Policy") != "sandbox; default-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'" {
		t.Errorf("%s at the addons' domain: %d %q %v", what, got.Code, got.Body, h)
	}
}

// The way of a page from its addon to the admin's frame: the addon uploads the bundle its
// manifest names, the panel serves it at the fallback address on its own listener and nowhere
// else, neither on the subscriptions' port nor at their domain. A panel restored from its copy
// in Telegram, which has no files, waits for the upload again, and a suspension takes the page
// away from the next request.
func TestAddonPageReachesTheAdminsFrame(t *testing.T) {
	dir := t.TempDir()
	names := &tlscert.BySNI{Panel: &tlscert.Holder{}, Sub: &tlscert.Holder{}}
	h := newHarness(t, func(o *Options) { o.AddonsV3, o.DataDir, o.Names = true, dir, names })
	ctx := context.Background()
	archive, bundle := frameBundle(t)
	token := h.runFrameAddon("refs", bundle)
	const host = "203.0.113.7:2053"
	address, err := h.p.frames.FrameURL(ctx, "refs", bundle, host)
	if err != nil || !strings.HasPrefix(address, "/_a/") {
		t.Fatalf("the frame's address: %q %v", address, err)
	}
	unknown := frame(h.p.Handler, host, "/anything")
	missing := func(what string, got *httptest.ResponseRecorder) {
		t.Helper()
		if got.Code != http.StatusNotFound || got.Body.String() != unknown.Body.String() || got.Header().Get("X-Frame-Options") != "DENY" {
			t.Errorf("%s: %d %q", what, got.Code, got.Body)
		}
	}
	upload := func() {
		t.Helper()
		if got := h.addon(http.MethodPut, "/api/v1/addon/ui/bundle", string(archive), "Bearer "+token); got.Code != http.StatusNoContent {
			t.Fatalf("upload: %d %s", got.Code, got.Body)
		}
	}
	missing("before the upload", frame(h.p.Handler, host, address))
	upload()

	got := frame(h.p.Handler, host, address)
	hd := got.Header()
	if got.Code != http.StatusOK || got.Body.String() != framePage || hd.Get("X-Frame-Options") != "SAMEORIGIN" || hd.Get("Cross-Origin-Opener-Policy") != "" ||
		!strings.HasPrefix(hd.Get("Content-Security-Policy"), "sandbox allow-scripts; default-src 'none';") || hd.Get("Set-Cookie") != "" {
		t.Errorf("the page: %d %q %v", got.Code, got.Body, hd)
	}
	names.SetName("sub.example.com")
	missing("on the subscriptions' port", frame(h.p.SubHandler, host, address))
	missing("at the subscriptions' domain", frame(h.p.Handler, "sub.example.com:2053", address))
	if got := frame(h.p.Handler, host, address); got.Code != http.StatusOK {
		t.Errorf("at the panel's address beside a subscriptions' domain: %d", got.Code)
	}

	if err := os.RemoveAll(filepath.Join(dir, addonUIDir)); err != nil {
		t.Fatal(err)
	}
	missing("with the files gone from the disk", frame(h.p.Handler, host, address))
	upload()
	if got := frame(h.p.Handler, host, address); got.Code != http.StatusOK {
		t.Errorf("uploaded again: %d", got.Code)
	}
	if err := h.st.Tx(ctx, func(q *db.Queries) error {
		_, err := h.p.AddonGrants.Suspend(ctx, q, "refs", v3auth.SuspendAdmin, 0)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	missing("after the suspension", frame(h.p.Handler, host, address))
}

// The addons' domain is an origin of the addons' code (spec §8.6): the admin panel at the panel's
// domain frames their pages there, and nothing of the panel's answers at it, whichever of the
// panel's ports a request comes to: neither the admin panel with its API and the way in, nor the
// subscriptions, nor the fallback path, nor the admin's own site. The pages are at no other name.
// The ports serve what NewPanel made for them, of the names and the certificates Serve gives it.
func TestTheAddonsDomainHasThePagesAlone(t *testing.T) {
	const panelHost, addonsHost = "panel.example.com:2053", "addons.example.com:2053"
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "www"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "www", "index.html"), []byte("the admin's own site"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MIKAN_ACME_DIRECTORY", "http://127.0.0.1:1/directory") // the CA is unreachable here
	pairFor(t, filepath.Join(dir, "tls", "addons", "acme"), "addons.example.com", time.Now().Add(60*24*time.Hour))
	st, err := storetest.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	set := settings.New(st.Q)
	for key, value := range map[string]string{settings.KeyDomain: "panel.example.com", settings.KeyAddonsDomain: "addons.example.com"} {
		if err := settings.Set(t.Context(), set, key, value); err != nil {
			t.Fatal(err)
		}
	}
	names := &tlscert.BySNI{Panel: &tlscert.Holder{}, Sub: &tlscert.Holder{}, Addons: &tlscert.Holder{}}
	names.SetPanelName("panel.example.com")
	names.SetAddonsName("addons.example.com")
	names.SetName("sub.example.com")
	log := slog.New(slog.DiscardHandler)
	own := acme.NewExtra(dir, acme.AddonsDomain, names.Addons, set, acmechallenge.New("127.0.0.1:0"), log, time.Now)
	own.Load(t.Context())
	h := newHarness(t, func(o *Options) {
		o.AddonsV3, o.DataDir, o.Names = true, dir, names
		o.Certs, o.AddonsCerts = acme.New(dir, names.Panel, nil, set, log, time.Now), own
	})
	archive, bundle := frameBundle(t)
	token := h.runFrameAddon("refs", bundle)
	if got := h.addon(http.MethodPut, "/api/v1/addon/ui/bundle", string(archive), "Bearer "+token); got.Code != http.StatusNoContent {
		t.Fatalf("upload: %d %s", got.Code, got.Body)
	}
	address := func(host string) string {
		t.Helper()
		url, err := h.p.frames.FrameURL(t.Context(), "refs", bundle, host)
		if err != nil {
			t.Fatal(err)
		}
		return url
	}
	page, ok := strings.CutPrefix(address(panelHost), "https://"+addonsHost)
	if !ok {
		t.Fatalf("the frame's address: %s", address(panelHost))
	}
	panel, subs := h.p.Handler, h.p.SubHandler

	got := frame(panel, addonsHost, page)
	csp := got.Header().Get("Content-Security-Policy")
	if got.Code != http.StatusOK || got.Body.String() != framePage || !strings.HasPrefix(csp, "sandbox allow-scripts; default-src 'none';") ||
		!strings.Contains(csp, "; frame-ancestors https://panel.example.com:*;") {
		t.Errorf("the page: %d %q, %s", got.Code, got.Body, csp)
	}
	for port, handler := range map[string]http.Handler{"the panel's port": panel, "the subscriptions' port": subs} {
		for _, path := range []string{"/", "/index.html", "/" + adminPath, "/" + adminPath + "/", "/" + adminPath + "/api/v1/auth/me", "/" + adminPath + "/api/v1/auth/login",
			"/api/v1/users", "/" + subPath + "/", "/" + subPath + "/token", address("203.0.113.7:2053"), page + "x"} {
			nothingAt(t, path+" on "+port, frame(handler, addonsHost, path))
		}
	}
	for host, handler := range map[string]http.Handler{panelHost: panel, "sub.example.com:2053": panel, "203.0.113.7:2053": panel, "203.0.113.7:2096": subs} {
		if got := frame(handler, host, page); got.Code != http.StatusNotFound || strings.Contains(got.Body.String(), framePage) {
			t.Errorf("the page's path at %s: %d %q", host, got.Code, got.Body)
		}
		if got := frame(handler, host, "/"); got.Body.String() != "the admin's own site" {
			t.Errorf("the site at %s: %d %q", host, got.Code, got.Body)
		}
	}
}

// Without MIKAN_ADDONS_LISTEN, or a data directory to keep the bundles in, the panel has no
// addons' pages at all: every path of an addons' domain saved before gets the plain 404.
func TestAddonPagesWaitForAddonsV3(t *testing.T) {
	for name, with := range map[string]func(*Options){
		"v3 is off":         func(o *Options) { o.DataDir = t.TempDir() },
		"no data directory": func(o *Options) { o.AddonsV3 = true },
	} {
		names := &tlscert.BySNI{Panel: &tlscert.Holder{}, Sub: &tlscert.Holder{}}
		names.SetAddonsName("addons.example.com")
		h := newHarness(t, with, func(o *Options) { o.Names = names })
		if h.p.frames != nil {
			t.Errorf("%s: the pages are served", name)
		}
		if csp := frame(h.p.Handler, "", "/"+adminPath+"/").Header().Get("Content-Security-Policy"); !strings.Contains(csp, "; frame-src 'self';") {
			t.Errorf("%s: the admin panel's policy: %s", name, csp)
		}
		for _, path := range []string{"/", "/" + adminPath + "/", "/" + subPath + "/token", "/ui/refs/" + strings.Repeat("0", 64) + "/index.html"} {
			nothingAt(t, name+": "+path, frame(h.p.Handler, "addons.example.com", path))
			nothingAt(t, name+", the subscriptions' port: "+path, frame(h.p.SubHandler, "addons.example.com", path))
		}
	}
}

// addonsNames are the domains of the addons' pages as a test sets them.
type addonsNames struct{ addons, panel string }

func (n *addonsNames) AddonsDomain() string { return n.addons }
func (n *addonsNames) PanelDomain() string  { return n.panel }

// The admin panel may frame the addons' domain from the answer after it has one, and tells its
// name to no one else: a stranger and a subscriber read the policy without it.
func TestAdminPanelFramesTheAddonsDomain(t *testing.T) {
	names := &addonsNames{panel: "panel.example.com"}
	h := newHarness(t, func(o *Options) { o.AddonsV3, o.DataDir, o.AddonsOrigins = true, t.TempDir(), names })
	policy := func(path string) string {
		resp, _ := h.do(http.MethodGet, path, nil, nil)
		return resp.Header.Get("Content-Security-Policy")
	}
	admin := "/" + adminPath + "/"
	if csp := policy(admin); !strings.Contains(csp, "; frame-src 'self';") {
		t.Errorf("without the domain: %s", csp)
	}
	names.addons = "addons.example.com"
	if csp := policy(admin); !strings.Contains(csp, "; frame-src 'self' https://addons.example.com:*/ui/;") {
		t.Errorf("with the domain: %s", csp)
	}
	for _, path := range []string{"/", "/" + subPath + "/tg"} {
		if csp := policy(path); csp == "" || strings.Contains(csp, "addons.example.com") {
			t.Errorf("%s: %q", path, csp)
		}
	}
}

// A page at the addons' domain, a subdomain of the panel's, is same-site with the admin panel:
// what changes something is refused to it, the CSRF token notwithstanding (Appendix B of the
// spec, item 6), and reaches the API from the panel's own pages alone.
func TestSameSiteChangeIsRefused(t *testing.T) {
	h := newHarness(t)
	if resp, _ := h.login(password, ""); resp.StatusCode != http.StatusOK {
		t.Fatal("login")
	}
	change := func(site string) (*http.Response, []byte) {
		return h.do(http.MethodPatch, "/"+adminPath+"/api/v1/settings", map[string]any{"brand": "Mandarin"},
			map[string]string{"X-CSRF-Token": h.csrf, "Sec-Fetch-Site": site})
	}
	for _, site := range []string{"same-site", "cross-site"} {
		if resp, body := change(site); resp.StatusCode != http.StatusForbidden || !strings.Contains(string(body), `"csrf"`) {
			t.Errorf("%s: %d %s, want 403 csrf", site, resp.StatusCode, body)
		}
	}
	if resp, body := change("same-origin"); resp.StatusCode != http.StatusOK {
		t.Errorf("the panel's own page: %d %s", resp.StatusCode, body)
	}
}
