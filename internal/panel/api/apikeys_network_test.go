package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3net"
	"mikan/internal/panel/auth"
	"mikan/internal/panel/store/db"
	"mikan/internal/subrelay"
)

const (
	keyOwnerPassword = "correct horse battery"
	keysPath         = "/api/v1/api-keys"
	keysOpen         = "/api/v1/tariffs" // what any live key of the scope read opens
)

// keysWorld is the panel behind a trusted proxy, its admin's password known and one wrong key
// closing the entrance to its address.
type keysWorld struct {
	*hostFixture
	relay http.Handler
	sent  int // requests the subscription handler had from the relay
}

func newKeysWorld(t *testing.T) *keysWorld {
	t.Helper()
	w := &keysWorld{hostFixture: newHostFixture(t, false, func(d *Deps) {
		d.TrustProxy = true
		d.IPLimit = auth.NewLimiter(1, time.Minute, time.Minute, time.Hour)
	})}
	hash, err := auth.HashPassword(keyOwnerPassword)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.deps.Store.DB.ExecContext(t.Context(), `UPDATE admins SET password_hash = $1`, hash); err != nil {
		t.Fatal(err)
	}
	relay := SubscriptionRelay(w.deps, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { w.sent++ }))
	w.relay = http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if !relay(rw, r) {
			http.NotFound(rw, r)
		}
	})
	return w
}

// key makes a key of scope for networks, a JSON list, as the admin does.
func (w *keysWorld) key(scope, networks string) (APIKeyView, string) {
	w.t.Helper()
	code, body := w.send(http.MethodPost, keysPath, fmt.Sprintf(`{"name": "k", "scope": %q, "password": %q, "allowed_cidrs": %s}`, scope, keyOwnerPassword, networks))
	var made struct {
		APIKeyView
		Key string `json:"key"`
	}
	if code != http.StatusCreated || json.Unmarshal([]byte(body), &made) != nil {
		w.t.Fatalf("a key for %s: %d %s", networks, code, body)
	}
	return made.APIKeyView, made.Key
}

func (w *keysWorld) row(id int64) db.ApiKey {
	w.t.Helper()
	keys, err := w.st.ListAPIKeys(context.Background())
	if err != nil {
		w.t.Fatal(err)
	}
	i := slices.IndexFunc(keys, func(k db.ApiKey) bool { return k.ID == id })
	if i < 0 {
		w.t.Fatalf("no key %d", id)
	}
	return keys[i]
}

// from calls h with the key from peer, whose request says forwarded in X-Forwarded-For.
func from(h http.Handler, peer, forwarded, method, path, key string, headers ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	r.RemoteAddr = peer
	r.Header.Set("Authorization", "Bearer "+key)
	if forwarded != "" {
		r.Header.Set("X-Forwarded-For", forwarded)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

// The networks of a key are written one way, at its making and at a change; what is none, and a list
// that would open the key to everybody without saying so, is refused and nothing is written.
func TestAPIKeyNetworksAreWrittenOneWay(t *testing.T) {
	w := newKeysWorld(t)
	many := make([]string, 17)
	for i := range many {
		many[i] = fmt.Sprintf(`"203.0.113.%d"`, i+1)
	}
	made, _ := w.key("read", `["203.0.113.7"]`)
	change := fmt.Sprintf("%s/%d", keysPath, made.ID)
	for _, tc := range []struct{ networks, code string }{
		{`["0.0.0.0/33"]`, "api_allow_invalid"},
		{`["0.0.0.0/0"]`, "api_allow_invalid"},
		{`["203.0.113.7", "nope"]`, "api_allow_invalid"},
		{`["fe80::1%eth0"]`, "api_allow_invalid"},
		{`[" "]`, "api_allow_invalid"},
		{`[` + strings.Join(many, ",") + `]`, "api_allow_many"},
	} {
		body := fmt.Sprintf(`{"name": "k", "scope": "read", "password": %q, "allowed_cidrs": %s}`, keyOwnerPassword, tc.networks)
		if code, out := w.send(http.MethodPost, keysPath, body); code != http.StatusUnprocessableEntity || !strings.Contains(out, tc.code) || !strings.Contains(out, "body.allowed_cidrs") {
			t.Errorf("a key for %s: %d %s", tc.networks, code, out)
		}
		body = fmt.Sprintf(`{"password": %q, "allowed_cidrs": %s}`, keyOwnerPassword, tc.networks)
		if code, out := w.send(http.MethodPatch, change, body); code != http.StatusUnprocessableEntity || !strings.Contains(out, tc.code) || !strings.Contains(out, "body.allowed_cidrs") {
			t.Errorf("a change to %s: %d %s", tc.networks, code, out)
		}
	}
	if code, out := w.send(http.MethodPatch, change, fmt.Sprintf(`{"password": %q, "allowed_cidrs": null}`, keyOwnerPassword)); code != http.StatusUnprocessableEntity {
		t.Errorf("a change to nothing said: %d %s", code, out)
	}
	if got := w.row(made.ID).AllowedCidrs; !slices.Equal(got, []string{"203.0.113.7/32"}) {
		t.Errorf("a refused change was written: %v", got)
	}
	for networks, want := range map[string][]string{
		`["198.51.100.7/24", " 203.0.113.9 ", "::ffff:203.0.113.9", "2001:db8::1/64"]`: {"198.51.100.0/24", "2001:db8::/64", "203.0.113.9/32"},
		`[]`: {},
	} {
		if view, _ := w.key("read", networks); !slices.Equal(view.AllowedCIDRs, want) || !slices.Equal(w.row(view.ID).AllowedCidrs, want) {
			t.Errorf("a key for %s has %v", networks, view.AllowedCIDRs)
		}
		code, out := w.send(http.MethodPatch, change, fmt.Sprintf(`{"password": %q, "allowed_cidrs": %s}`, keyOwnerPassword, networks))
		var view APIKeyView
		if code != http.StatusOK || json.Unmarshal([]byte(out), &view) != nil || !slices.Equal(view.AllowedCIDRs, want) || !slices.Equal(w.row(made.ID).AllowedCidrs, want) {
			t.Errorf("a change to %s: %d %s", networks, code, out)
		}
	}
	if w.audited("api_key.update") != 2 {
		t.Error("the changes are not in the journal")
	}
}

// A stolen session changes no key's networks: the password is asked, and the operation takes neither a
// key nor a key that is gone.
func TestAPIKeyNetworksAskForThePassword(t *testing.T) {
	w := newKeysWorld(t)
	made, key := w.key("full", `["192.0.2.0/24"]`)
	change := fmt.Sprintf("%s/%d", keysPath, made.ID)
	if code, out := w.send(http.MethodPatch, change, `{"allowed_cidrs": []}`); code != http.StatusUnprocessableEntity {
		t.Errorf("no password: %d %s", code, out)
	}
	if code, out := w.send(http.MethodPatch, change, `{"allowed_cidrs": [], "password": "wrong"}`); code != http.StatusUnprocessableEntity || !strings.Contains(out, "wrong_password") {
		t.Errorf("a wrong password: %d %s", code, out)
	}
	if rec := from(w.handler, "192.0.2.1:1", "", http.MethodPatch, change, key); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "session_only") {
		t.Errorf("a key changes itself: %d %s", rec.Code, rec.Body)
	}
	if got := w.row(made.ID).AllowedCidrs; !slices.Equal(got, []string{"192.0.2.0/24"}) {
		t.Errorf("a refused change was written: %v", got)
	}
	gone := fmt.Sprintf(`{"allowed_cidrs": [], "password": %q}`, keyOwnerPassword)
	if code, out := w.send(http.MethodPatch, keysPath+"/999", gone); code != http.StatusNotFound {
		t.Errorf("no such key: %d %s", code, out)
	}
}

// keyPeers are the addresses a key bound to networks is called from. The header X-Forwarded-For
// counts from the proxy of the panel alone, never from the internet or from the addons' bridge.
var keyPeers = []struct {
	name, networks, peer, forwarded string
	ip                              string // the address the attempt counts against
	taken                           bool
}{
	{name: "no networks", networks: `[]`, peer: "198.51.100.1:1", taken: true},
	{name: "in the network", networks: `["203.0.113.0/24"]`, peer: "203.0.113.200:1", taken: true},
	{name: "an address written with host bits", networks: `["203.0.113.77/24"]`, peer: "203.0.113.200:1", taken: true},
	{name: "the second network", networks: `["192.0.2.1", "203.0.113.0/24"]`, peer: "203.0.113.200:1", taken: true},
	{name: "IPv4 over a dual-stack socket", networks: `["203.0.113.5"]`, peer: "[::ffff:203.0.113.5]:1", taken: true},
	{name: "IPv6", networks: `["2001:db8:1::/48"]`, peer: "[2001:db8:1:2::9]:1", taken: true},
	{name: "a link-local peer", networks: `["fe80::/64"]`, peer: "[fe80::9%eth0]:1", taken: true},
	{name: "behind the proxy", networks: `["203.0.113.5"]`, peer: "127.0.0.1:1", forwarded: "198.51.100.1, 203.0.113.5", taken: true},
	{name: "another address", networks: `["203.0.113.0/24"]`, peer: "198.51.100.1:1", ip: "198.51.100.1"},
	{name: "another IPv6 network", networks: `["2001:db8:1::/48"]`, peer: "[2001:db8:2::9]:1", ip: "2001:db8:2::9"},
	{name: "the proxy without the header", networks: `["203.0.113.5"]`, peer: "127.0.0.1:1", ip: "127.0.0.1"},
	{name: "the client's own word before the proxy's", networks: `["203.0.113.5"]`, peer: "127.0.0.1:1", forwarded: "203.0.113.5, 198.51.100.1", ip: "198.51.100.1"},
	{name: "a forged header from the internet", networks: `["203.0.113.5"]`, peer: "198.51.100.1:1", forwarded: "203.0.113.5", ip: "198.51.100.1"},
	{name: "a forged header from the addons' bridge", networks: `["203.0.113.5"]`, peer: "172.30.0.9:1", forwarded: "203.0.113.5", ip: "172.30.0.9"},
}

func TestAPIKeyIsTakenFromItsNetworksAlone(t *testing.T) {
	v3net.Set(netip.MustParsePrefix("172.30.0.0/24"))
	t.Cleanup(func() { v3net.Set(netip.Prefix{}) })
	w := newKeysWorld(t)
	for _, tc := range keyPeers {
		t.Run(tc.name, func(t *testing.T) {
			made, key := w.key("read", tc.networks)
			rec := from(w.handler, tc.peer, tc.forwarded, http.MethodGet, keysOpen, key)
			if tc.taken {
				if row := w.row(made.ID); rec.Code != http.StatusOK || row.LastIp == "" {
					t.Errorf("%d %s, used from %q", rec.Code, rec.Body, row.LastIp)
				}
				return
			}
			w.wantDenied(t, made.ID, rec, "key:"+auth.ClientKey(tc.ip))
			// The address is judged before what the operation takes.
			if rec := from(w.handler, tc.peer, tc.forwarded, http.MethodGet, keysPath, key); !strings.Contains(rec.Body.String(), "key_address_denied") {
				t.Errorf("a closed operation: %d %s", rec.Code, rec.Body)
			}
			w.deps.IPLimit.Reset("key:" + auth.ClientKey(tc.ip))
		})
	}
}

// A subscription key is mikan-sub's: a stolen one opens no subscription from another server, and
// mikan-sub learns there that it is refused, so that it forgets the saved profiles.
func TestSubscriptionKeyIsTakenFromItsNetworksAlone(t *testing.T) {
	v3net.Set(netip.MustParsePrefix("172.30.0.0/24"))
	t.Cleanup(func() { v3net.Set(netip.Prefix{}) })
	w := newKeysWorld(t)
	for _, tc := range keyPeers {
		t.Run(tc.name, func(t *testing.T) {
			made, key := w.key("subscription", tc.networks)
			w.sent = 0
			rec := from(w.relay, tc.peer, tc.forwarded, http.MethodGet, "/assets/app-1.js", key)
			if tc.taken {
				if row := w.row(made.ID); rec.Code != http.StatusOK || w.sent != 1 || row.LastIp == "" {
					t.Errorf("%d %s, passed on %d times, used from %q", rec.Code, rec.Body, w.sent, row.LastIp)
				}
				return
			}
			w.wantDenied(t, made.ID, rec, "sub-key:"+auth.ClientKey(tc.ip))
			if w.sent != 0 || rec.Header().Get(subrelay.RelayAuthHeader) != "" || rec.Header().Get(subrelay.RelayProofHeader) != "" {
				t.Errorf("the relay let the key in: passed on %d times, %v", w.sent, rec.Header())
			}
		})
	}
	_, key := w.key("subscription", `["203.0.113.5"]`)
	proof := from(w.relay, "203.0.113.5:1", "", http.MethodGet, "/assets/app-1.js", key).Header().Get(subrelay.RelayProofHeader)
	asked := []string{subrelay.RelayNonceHeader, "nonce", subrelay.RelayProofHeader, proof}
	if rec := from(w.relay, "192.0.2.77:1", "", http.MethodHead, subrelay.AuthPath, key, asked...); rec.Code != http.StatusNoContent || rec.Header().Get(subrelay.RelayAuthHeader) != "revoked:nonce" {
		t.Errorf("mikan-sub asks from another address: %d %v", rec.Code, rec.Header())
	}
}

// wantDenied holds that rec refuses the key for its address: the key was not used, and the attempt
// counts against the address under limit, which it closes and which is opened again.
func (w *keysWorld) wantDenied(t *testing.T, id int64, rec *httptest.ResponseRecorder, limit string) {
	t.Helper()
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "key_address_denied") {
		t.Errorf("%d %s, want 403 key_address_denied", rec.Code, rec.Body)
	}
	if row := w.row(id); row.LastIp != "" || row.LastUsedAt.Valid {
		t.Errorf("a refused key counts as used: %+v", row)
	}
	if ok, _ := w.deps.IPLimit.Allowed(limit, w.deps.Now()); ok {
		t.Errorf("the attempt did not count against %s", limit)
	}
	w.deps.IPLimit.Reset(limit)
}
