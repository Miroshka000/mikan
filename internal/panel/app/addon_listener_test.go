package app

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/store/db"
)

// The addon listener hands the API only its own requests, marked: a browser's, another
// Host's and a path outside /api/v1 never reach it, and what reaches it takes the addon branch.
func TestAddonListenerGuards(t *testing.T) {
	const addr = "172.30.0.1:9311"
	var marked, reached bool
	api := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		reached, marked = true, v3auth.OnAddonListener(r.Context())
	})
	h := addonListener(netip.MustParseAddrPort(addr), api, slog.New(slog.DiscardHandler))
	for _, tc := range []struct {
		name, host, path, origin string
		want                     int
	}{
		{"browser", addr, "/api/v1/users", "https://evil.example", http.StatusForbidden},
		{"another host", "panel.example:9311", "/api/v1/users", "", http.StatusMisdirectedRequest},
		{"another port", "172.30.0.1:9312", "/api/v1/users", "", http.StatusMisdirectedRequest},
		{"admin pages", addr, "/admin/", "", http.StatusNotFound},
		{"api", addr, "/api/v1/users", "", http.StatusOK},
	} {
		reached, marked = false, false
		r := httptest.NewRequest(http.MethodGet, "http://"+tc.host+tc.path, nil)
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want || reached != (tc.want == http.StatusOK) || marked != reached {
			t.Errorf("%s: status %d, reached %v, marked %v", tc.name, w.Code, reached, marked)
		}
	}
}

// The Host is compared as an address: an IPv6 listener answers the long spelling of its own
// address too, and a name still never matches.
func TestAddonListenerHostSpellings(t *testing.T) {
	h := addonListener(netip.MustParseAddrPort("[::1]:9311"), http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), slog.New(slog.DiscardHandler))
	for host, want := range map[string]int{
		"[::1]:9311":              http.StatusOK,
		"[0:0:0:0:0:0:0:1]:9311":  http.StatusOK,
		"[::1]:9312":              http.StatusMisdirectedRequest,
		"localhost:9311":          http.StatusMisdirectedRequest,
		"[::ffff:127.0.0.1]:9311": http.StatusMisdirectedRequest,
	} {
		r := httptest.NewRequest(http.MethodGet, "http://placeholder/api/v1/users", nil)
		r.Host = host
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("Host %s: %d, want %d", host, w.Code, want)
		}
	}
}

// NewPanel wires the gate: an installation the host runs makes a session on the addon
// listener, reads what its grant opens, and its token is no good on the main listener. A
// suspension through Panel.AddonGrants holds from the next request, and the handshake names
// its reason.
func TestAddonListenerServesThePanelsGate(t *testing.T) {
	const addr, peer = "127.0.0.1:9311", "127.0.0.1:40000"
	h := newHarness(t)
	ctx := context.Background()
	for _, q := range []string{
		`INSERT INTO addon_manifests (sha256, body, ref, version, created_at)
			VALUES (encode(sha256('{}'::bytea), 'hex'), '{}', 'local/inst1', '1.0.0', 1)`,
		`INSERT INTO addon_installs (iid, ref, tier, protocol, version, digest, manifest_sha256, source_kind, state, created_at, updated_at)
			VALUES ('inst1', 'local/inst1', 'local', 3, '1.0.0', 'sha256:b', encode(sha256('{}'::bytea), 'hex'), 'local', 'running', 1, 1)`,
		`INSERT INTO addon_grants_v3 (iid, slot, rev, state, digest, manifest_sha256, consent_sha256, permissions, approved_at)
			VALUES ('inst1', 'current', 1, 'active', 'sha256:b', encode(sha256('{}'::bytea), 'hex'), repeat('c', 64),
				'{"users:read": {"objects": ["all"]}}', 1)`,
	} {
		if _, err := h.st.DB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	bootstrap := v3auth.BootstrapPrefix + strings.Repeat("Q", v3auth.TokenChars-1) + "A"
	h.p.AddonHost.Run("inst1", v3store.HostRuntime{Epoch: 1, RunningDigest: "sha256:b", Addr: netip.MustParseAddr("127.0.0.1")},
		secure.SHA256Hex(bootstrap), "")
	listener := addonListener(netip.MustParseAddrPort(addr), h.p.addonsAPI, slog.New(slog.DiscardHandler))
	send := func(handler http.Handler, method, path, body, authorization string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://"+addr+path, strings.NewReader(body))
		r.RemoteAddr = peer
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", authorization)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	got := send(listener, http.MethodPost, "/api/v1/addon/session", `{"sdk":"go","addon_api":["3.0"]}`, v3auth.BootstrapScheme+bootstrap)
	var session struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &session); got.Code != http.StatusOK || err != nil {
		t.Fatalf("handshake: %d %s", got.Code, got.Body)
	}
	if got := send(listener, http.MethodGet, "/api/v1/users", "", "Bearer "+session.Token); got.Code != http.StatusOK {
		t.Errorf("list on the addon listener: %d %s", got.Code, got.Body)
	}
	if got := send(h.p.addonsAPI, http.MethodGet, "/api/v1/users", "", "Bearer "+session.Token); got.Code != http.StatusUnauthorized ||
		!strings.Contains(got.Body.String(), "wrong_listener") {
		t.Errorf("token on the main listener: %d %s", got.Code, got.Body)
	}
	if err := h.st.Tx(ctx, func(q *db.Queries) error {
		_, err := h.p.AddonGrants.Suspend(ctx, q, "inst1", v3auth.SuspendAdmin, 0)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if got := send(listener, http.MethodGet, "/api/v1/users", "", "Bearer "+session.Token); got.Code != http.StatusUnauthorized {
		t.Errorf("token after the suspension: %d %s", got.Code, got.Body)
	}
	got = send(listener, http.MethodPost, "/api/v1/addon/session", `{"sdk":"go","addon_api":["3.0"]}`, v3auth.BootstrapScheme+bootstrap)
	if got.Code != http.StatusForbidden || !strings.Contains(got.Body.String(), `"value":"admin"`) {
		t.Errorf("handshake after the suspension: %d %s", got.Code, got.Body)
	}
}
