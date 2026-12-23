package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/pquerna/otp/totp"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/auth"
	"mikan/internal/panel/store/db"
)

// devModeHarness is a panel with the listener of addons, on or off, whose admin has 2FA, signed in,
// and the installation of his own process local/tool, which the host runs.
type devModeHarness struct {
	*harness
	secret string
}

func newDevModeHarness(t *testing.T, addonsV3 bool) *devModeHarness {
	t.Helper()
	h := &devModeHarness{harness: newHarness(t, func(o *Options) { o.AddonsV3 = addonsV3 })}
	h.setNow(h.now.Truncate(time.Second)) // the database keeps seconds
	key, err := auth.NewTOTPKey("admin")
	if err != nil {
		t.Fatal(err)
	}
	h.secret = key.Secret()
	h.exec(`UPDATE admins SET totp_secret = $1`, h.secret)
	h.exec(`INSERT INTO addon_manifests (sha256, body, ref, version, created_at) VALUES (encode(sha256('{}'::bytea), 'hex'), '{}', 'local/tool', '1.0.0', 1)`)
	h.exec(`INSERT INTO addon_installs (iid, ref, tier, protocol, version, digest, manifest_sha256, source_kind, state, created_at, updated_at)
		SELECT 'tool', ref, 'local', 3, version, 'sha256:b', sha256, 'local', 'running', 1, 1 FROM addon_manifests`)
	h.p.AddonHost.Run("tool", v3store.HostRuntime{Epoch: 1, RunningDigest: "sha256:b", Addr: netip.MustParseAddr("127.0.0.1")}, "", "")
	h.signIn()
	return h
}

func (h *devModeHarness) exec(query string, args ...any) {
	h.t.Helper()
	if _, err := h.st.DB.ExecContext(context.Background(), query, args...); err != nil {
		h.t.Fatalf("%s: %v", query, err)
	}
}

// code is a code of the admin's 2FA no request has used.
func (h *devModeHarness) code() string {
	h.t.Helper()
	h.advance(time.Minute)
	code, err := totp.GenerateCode(h.secret, h.now)
	if err != nil {
		h.t.Fatal(err)
	}
	return code
}

// signIn signs the admin in and gives what the answer tells of the panel.
func (h *devModeHarness) signIn() (me devModeMe) {
	h.t.Helper()
	resp, body := h.login(password, h.code())
	if err := json.Unmarshal(body, &me); resp.StatusCode != http.StatusOK || err != nil {
		h.t.Fatalf("sign in: %d %s", resp.StatusCode, body)
	}
	return me
}

// devModeMe is what the admin panel reads of addons v3 before any page.
type devModeMe struct {
	AddonsV3 bool   `json:"addons_v3"`
	Until    string `json:"addon_dev_mode_until"`
}

func (h *devModeHarness) me() (me devModeMe) {
	h.t.Helper()
	resp, body := h.do(http.MethodGet, "/"+adminPath+"/api/v1/auth/me", nil, nil)
	if err := json.Unmarshal(body, &me); resp.StatusCode != http.StatusOK || err != nil {
		h.t.Fatalf("me: %d %s", resp.StatusCode, body)
	}
	return me
}

// turnOn asks for the developer mode with the admin's password and a code.
func (h *devModeHarness) turnOn() (int, string) {
	h.t.Helper()
	resp, body := h.do(http.MethodPut, "/"+adminPath+"/api/v1/addon-dev-mode", map[string]string{"password": password, "totp": h.code()},
		map[string]string{"X-CSRF-Token": h.csrf})
	return resp.StatusCode, string(body)
}

// approve approves the installation in the admin's developer mode with an ov scope (§2.8).
func (h *devModeHarness) approve() {
	h.t.Helper()
	ctx := context.Background()
	if err := h.st.Tx(ctx, func(q *db.Queries) error {
		admin, err := q.GetAdminByUsername(ctx, "admin")
		if err != nil {
			return err
		}
		inst, err := q.GetAddonInstallV3(ctx, "tool")
		if err != nil {
			return err
		}
		_, err = h.p.AddonGrants.Approve(ctx, q, v3auth.Approval{IID: "tool", Slot: v3auth.SlotCurrent, By: admin.ID, Grant: v3auth.GrantRecord{
			Digest: "sha256:b", ManifestSHA256: inst[0].ManifestSha256.String, ConsentSHA256: strings.Repeat("c", 64), DevUntil: h.now,
			Permissions: addonauth.Grant{"users.link:read": {Objects: []addonauth.Selector{addonauth.SelectorAll}}}}})
		return err
	}); err != nil {
		h.t.Fatal(err)
	}
}

// grantState is the state of the installation and the reason its grant is suspended for.
func (h *devModeHarness) grantState() string {
	h.t.Helper()
	var state, reason string
	if err := h.st.DB.QueryRow(`SELECT i.state, g.suspend_reason FROM addon_installs i JOIN addon_grants_v3 g ON g.iid = i.iid`).Scan(&state, &reason); err != nil {
		h.t.Fatal(err)
	}
	return state + " " + reason
}

// toldOfStops is the inbox and the host as the end of the mode tells them (v3auth.Hooks).
type toldOfStops struct {
	v3auth.Host // no other request of the host comes
	calls       []string
}

func (s *toldOfStops) Revoke(iid string) { s.calls = append(s.calls, "inbox.Revoke "+iid) }

func (s *toldOfStops) Stop(_ context.Context, iid string) error {
	s.calls = append(s.calls, "host.Stop "+iid)
	return nil
}

// The developer mode goes through the panel as it is wired (§2.8): on by the API, it is told by me
// and by the answer of a sign-in, for the banner; the housekeeping leaves it for 7 days, and on the
// eighth day it is off and the grant with an ov scope is suspended.
func TestDevModeEndsOnTheEighthDay(t *testing.T) {
	h := newDevModeHarness(t, true)
	told := &toldOfStops{}
	h.p.AddonGrants = v3store.NewGrants(v3auth.Hooks{Inbox: told, Host: told}, h.p.AddonHost, h.clock)
	if me := h.me(); !me.AddonsV3 || me.Until != "" {
		t.Fatalf("me before: %+v", me)
	}
	if status, body := h.turnOn(); status != http.StatusOK {
		t.Fatalf("on: %d %s", status, body)
	}
	until := h.now.Add(v3auth.DevModeTerm)
	want := until.UTC().Format(time.RFC3339)
	if me := h.me(); me.Until != want {
		t.Fatalf("me until %q, want %q", me.Until, want)
	}
	h.approve()
	h.setNow(until.Add(-time.Hour))
	h.p.maintain(context.Background())
	if me := h.signIn(); me.Until != want {
		t.Fatalf("the sign-in tells until %q, want %q", me.Until, want)
	}
	if got := h.grantState(); got != "running " && got != "installing " {
		t.Fatalf("the grant an hour before the end: %q", got)
	}
	h.setNow(until)
	h.p.maintain(context.Background())
	if got := h.grantState(); got != "suspended dev_mode" {
		t.Fatalf("the grant on the eighth day: %q", got)
	}
	if want := []string{"inbox.Revoke tool", "host.Stop tool"}; !slices.Equal(told.calls, want) {
		t.Fatalf("told outside the database %q, want %q", told.calls, want)
	}
	if me := h.signIn(); me.Until != "" {
		t.Fatalf("the sign-in after the end tells until %q", me.Until)
	}
	var modes int
	if err := h.st.DB.QueryRow(`SELECT count(*) FROM addon_dev_mode`).Scan(&modes); err != nil || modes != 0 {
		t.Fatalf("%d modes left, %v", modes, err)
	}
}

// Without MIKAN_ADDONS_LISTEN nothing of v3 is set up (Р24): the UI is told so, the mode is refused,
// and one left on in the database is not shown but still ends in its time.
func TestDevModeWithoutTheAddonListener(t *testing.T) {
	h := newDevModeHarness(t, false)
	if status, body := h.turnOn(); status != http.StatusConflict || !strings.Contains(body, "addons_v3_off") {
		t.Fatalf("on: %d %s", status, body)
	}
	h.exec(`INSERT INTO addon_dev_mode (admin_id, enabled_at, until) SELECT id, $1, $2 FROM admins`, h.now.Unix(), h.now.Add(time.Hour).Unix())
	h.approve()
	if me := h.me(); me.AddonsV3 || me.Until != "" {
		t.Fatalf("me %+v", me)
	}
	h.advance(time.Hour)
	h.p.maintain(context.Background())
	if got := h.grantState(); got != "suspended dev_mode" {
		t.Fatalf("the grant past the end: %q", got)
	}
}
