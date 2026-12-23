package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/pquerna/otp/totp"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/auth"
	"mikan/internal/panel/store/db"
)

const (
	devModePath = "/api/v1/addon-dev-mode"
	// ownerPassword and ownerSecret are the credentials of the admin of newOwnerWorld.
	ownerPassword = "correct-horse-battery"
	ownerSecret   = "JBSWY3DPEHPK3PXP"
)

// newOwnerWorld is newV3World whose admin has the password ownerPassword and, by ownerSecret, 2FA.
func newOwnerWorld(t *testing.T) *v3World {
	t.Helper()
	w := newV3World(t)
	w.giveOwnerCredentials()
	return w
}

// giveOwnerCredentials gives the admin the password ownerPassword and, by ownerSecret, 2FA.
func (w *v3World) giveOwnerCredentials() {
	w.t.Helper()
	hash, err := auth.HashPassword(ownerPassword)
	if err != nil {
		w.t.Fatal(err)
	}
	w.exec(`UPDATE admins SET password_hash = $1, totp_secret = $2`, hash, ownerSecret)
}

// credentials is a body with the admin's password and a code of his 2FA no request has used, and
// the members of more.
func (w *v3World) credentials(more string) string {
	w.t.Helper()
	w.clock.Add(60) // a code is good once
	code, err := totp.GenerateCode(ownerSecret, w.now())
	if err != nil {
		w.t.Fatal(err)
	}
	return fmt.Sprintf(`{"password": %q, "totp": %q%s}`, ownerPassword, code, more)
}

// devModeOn turns the admin's developer mode on, or extends it, and gives its end.
func (w *v3World) devModeOn() time.Time {
	w.t.Helper()
	got := w.admin(http.MethodPut, devModePath, w.credentials(""))
	expect(w.t, "the mode on", got, http.StatusOK, "")
	return decoded[struct{ Until time.Time }](w.t, got).Until
}

// decoded is the answer's body as a T.
func decoded[T any](t *testing.T, a addonAnswer) T {
	t.Helper()
	var out T
	if err := json.Unmarshal([]byte(a.body), &out); err != nil {
		t.Fatalf("%s: %v", a.body, err)
	}
	return out
}

// approveInDevMode approves the installation's build again by the admin in his developer mode.
func (w *v3World) approveInDevMode() {
	w.t.Helper()
	if err := w.st.Tx(context.Background(), func(q *db.Queries) error {
		var manifest string
		var admin int64
		if err := w.st.DB.QueryRow(`SELECT manifest_sha256, (SELECT id FROM admins) FROM addon_installs WHERE iid = $1`, v3IID).Scan(&manifest, &admin); err != nil {
			return err
		}
		_, err := w.grants.Approve(context.Background(), q, v3auth.Approval{IID: v3IID, Slot: v3auth.SlotCurrent, By: admin, Grant: v3auth.GrantRecord{
			Digest: v3Digest, ManifestSHA256: manifest, ConsentSHA256: strings.Repeat("c", 64), DevUntil: w.now()}})
		return err
	}); err != nil {
		w.t.Fatal(err)
	}
}

// meDevMode is the end of the developer mode the admin panel reads for its banner, "" for none.
func (w *v3World) meDevMode() string {
	w.t.Helper()
	got := w.admin(http.MethodGet, "/api/v1/auth/me", "")
	expect(w.t, "me", got, http.StatusOK, "")
	return decoded[struct {
		Until string `json:"addon_dev_mode_until"`
	}](w.t, got).Until
}

// The developer mode takes 2FA, the password and a code (§2.8): without 2FA the admin is told to
// turn it on, whatever password he gives. On, it lasts 7 days from the request, and me tells the
// admin panel its end; asked for again, it is extended.
func TestDevModeTakesThePasswordAndTOTP(t *testing.T) {
	w := newOwnerWorld(t)
	w.exec(`UPDATE admins SET totp_secret = NULL`)
	expect(t, "no 2FA", w.admin(http.MethodPut, devModePath, w.credentials("")), http.StatusForbidden, "totp_required")
	expect(t, "no 2FA and no code", w.admin(http.MethodPut, devModePath, fmt.Sprintf(`{"password": %q}`, ownerPassword)), http.StatusForbidden, "totp_required")
	w.exec(`UPDATE admins SET totp_secret = $1`, ownerSecret)
	for body, code := range map[string]string{
		strings.Replace(w.credentials(""), ownerPassword, "wrong", 1):         "wrong_password",
		fmt.Sprintf(`{"password": %q}`, ownerPassword):                        "invalid_totp",
		fmt.Sprintf(`{"password": %q, "totp": "000000"}`, ownerPassword):      "invalid_totp",
		fmt.Sprintf(`{"password": %q, "totp": "aaaaa-bbbbb"}`, ownerPassword): "invalid_totp",
	} {
		got := w.admin(http.MethodPut, devModePath, body)
		expect(t, code, got, http.StatusUnprocessableEntity, "validation")
		if !strings.Contains(got.body, code) {
			t.Errorf("%s, want %s", got.body, code)
		}
	}
	expect(t, "no password", w.admin(http.MethodPut, devModePath, `{"totp": "000000"}`), http.StatusUnprocessableEntity, "validation failed")
	if n := w.count(`SELECT count(*) FROM addon_dev_mode`); n != 0 || w.meDevMode() != "" {
		t.Fatalf("the refused requests turned the mode on: %d rows, me %q", n, w.meDevMode())
	}
	until := w.devModeOn()
	if want := w.now().Add(v3auth.DevModeTerm); !until.Equal(want) {
		t.Errorf("until %v, want %v", until, want)
	}
	if got := w.meDevMode(); got != until.UTC().Format(time.RFC3339) {
		t.Errorf("me %q, want %v", got, until)
	}
	w.clock.Add(3600)
	if again := w.devModeOn(); !again.After(until.Add(time.Hour)) {
		t.Errorf("extended to %v from %v", again, until)
	}
}

// The developer mode and the answers to an addon are the admin's own session's alone (§2.8, §4.8):
// neither a key nor a support operator, the extended mode included, nor an addon. The gates
// refuse them (TestAccessDecisionsSnapshot); this is the refusal of the handlers, so that a lost
// mark lets none of them through.
func TestDevModeIsTheOwnersAlone(t *testing.T) {
	h := &handlers{} // the refusal comes before anything is looked up
	calls := map[string]func(ctx context.Context) error{
		"enable":  func(ctx context.Context) error { _, err := h.enableAddonDevMode(ctx, &addonDevModeInput{}); return err },
		"disable": func(ctx context.Context) error { _, err := h.disableAddonDevMode(ctx, nil); return err },
		"answer": func(ctx context.Context) error {
			_, err := h.answerAddonGrantRequest(ctx, &addonGrantAnswerInput{})
			return err
		},
	}
	for name, call := range calls {
		for code, ctx := range map[string]context.Context{
			"session_only":   context.WithValue(context.Background(), keyAPIKey, db.ApiKey{Scope: "full"}),
			"support_denied": withSupportGrant(context.Background(), db.SupportGrant{Level: "terminal", Extended: true}),
		} {
			var refused huma.StatusError
			if err := call(ctx); !errors.As(err, &refused) || refused.GetStatus() != http.StatusForbidden || refused.Error() != code {
				t.Errorf("%s: %v, want 403 %s", name, err, code)
			}
		}
	}
	w := newV3World(t)
	for _, c := range [][2]string{{http.MethodPut, devModePath}, {http.MethodDelete, devModePath}, {http.MethodGet, grantRequestsPath}, {http.MethodPost, grantRequestsPath}} {
		expect(t, c[0]+" "+c[1]+" by the addon", w.addon(c[0], c[1], "{}"), http.StatusForbidden, "scope_never")
	}
}

// Turned off, the mode takes the grants approved in it along at once (§2.8): the addon's next
// request answers 401, and the admin is told which addons it suspended. No password: less is what
// a stolen session may do (Р10).
func TestDevModeTurnedOffStopsTheAddon(t *testing.T) {
	w := newOwnerWorld(t)
	w.devModeOn()
	w.approveInDevMode()
	expect(t, "the addon in the mode", w.addon(http.MethodGet, "/api/v1/addon/kv", ""), http.StatusOK, "")
	got := w.admin(http.MethodDelete, devModePath, "")
	expect(t, "the mode off", got, http.StatusOK, "")
	if off := decoded[addonDevModeOff](t, got); !slices.Equal(off.Suspended, []string{v3IID}) || len(off.NotStopped) != 0 {
		t.Errorf("answer %s", got.body)
	}
	w.outside.wantStopped(t)
	expect(t, "the addon after it", w.addon(http.MethodGet, "/api/v1/addon/kv", ""), http.StatusUnauthorized, "unauthorized")
	handshake := call(w.via(v3Peer, true), http.MethodPost, sessionPath, sessionBody, "Authorization", v3auth.BootstrapScheme+v3Bootstrap(1))
	if handshake.detail != "grant_suspended" || handshake.value != "dev_mode" {
		t.Errorf("handshake %s", handshake.body)
	}
	if got := w.meDevMode(); got != "" {
		t.Errorf("me %q", got)
	}
	again := w.admin(http.MethodDelete, devModePath, "")
	expect(t, "off again", again, http.StatusOK, "")
	if again.body != "{\"suspended\":[],\"not_stopped\":[]}\n" {
		t.Errorf("answer %s", again.body)
	}
	if n := w.count(`SELECT count(*) FROM audit_log WHERE action IN ('addon.dev_mode_on', 'addon.dev_mode_off') AND admin_id IS NOT NULL AND ip <> ''`); n != 2 {
		t.Errorf("%d lines of the turns by the admin, want 2", n)
	}
}

// Turning 2FA off ends the developer mode in the same transaction (§2.8): the mode does not
// outlive what it takes to turn it on. A wrong code leaves both, and so does an end of the mode the
// database refuses.
func TestTOTPDisabledEndsTheDevMode(t *testing.T) {
	w := newOwnerWorld(t)
	w.devModeOn()
	w.approveInDevMode()
	disable := func(code string) addonAnswer {
		return w.admin(http.MethodPost, "/api/v1/auth/totp/disable", fmt.Sprintf(`{"password": %q, "code": %q}`, ownerPassword, code))
	}
	expect(t, "a wrong code", disable("000000"), http.StatusUnprocessableEntity, "validation")
	if w.meDevMode() == "" || w.count(`SELECT count(*) FROM addon_grants_v3 WHERE state = 'active'`) != 1 {
		t.Fatal("a wrong code ended the mode")
	}
	code := func() string {
		w.clock.Add(60) // a code is good once
		code, err := totp.GenerateCode(ownerSecret, w.now())
		if err != nil {
			t.Fatal(err)
		}
		return code
	}
	w.exec(`CREATE FUNCTION refuse_mode_end() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'refused'; END $$`)
	w.exec(`CREATE TRIGGER refuse_mode_end BEFORE DELETE ON addon_dev_mode FOR EACH ROW EXECUTE FUNCTION refuse_mode_end()`)
	if got := disable(code()); got.status != http.StatusInternalServerError {
		t.Fatalf("with the mode's end refused: %d %s", got.status, got.body)
	}
	if w.meDevMode() == "" || w.count(`SELECT count(*) FROM admins WHERE totp_secret IS NOT NULL`) != 1 || len(w.outside.asked()) != 0 {
		t.Fatal("2FA went without the mode")
	}
	w.exec(`DROP TRIGGER refuse_mode_end ON addon_dev_mode`)
	expect(t, "2FA off", disable(code()), http.StatusNoContent, "")
	w.outside.wantStopped(t)
	if n := w.count(`SELECT count(*) FROM admins WHERE totp_secret IS NULL`); n != 1 {
		t.Fatal("2FA is on")
	}
	if w.meDevMode() != "" || w.count(`SELECT count(*) FROM addon_grants_v3 WHERE suspend_reason = 'dev_mode'`) != 1 {
		t.Fatal("the mode outlived 2FA")
	}
	expect(t, "the addon after it", w.addon(http.MethodGet, "/api/v1/addon/kv", ""), http.StatusUnauthorized, "unauthorized")
	if n := w.count(`SELECT count(*) FROM audit_log WHERE action = 'addon.dev_mode_off' AND details::jsonb @> '{"totp_off": true}'`); n != 1 {
		t.Errorf("%d lines of the mode's end", n)
	}
	expect(t, "the mode without 2FA", w.admin(http.MethodPut, devModePath, w.credentials("")), http.StatusForbidden, "totp_required")
}
