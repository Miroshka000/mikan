package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
)

// do is an action of the admin on the installation.
func (w *v3World) do(action, body string) addonAnswer {
	return w.admin(http.MethodPost, v3InstallPath+"/"+action, body)
}

// done is an action that must go through, with what became of the installation.
func (w *v3World) done(action, body string) AddonActionResult {
	w.t.Helper()
	got := w.do(action, body)
	expect(w.t, action, got, http.StatusOK, "")
	return decoded[AddonActionResult](w.t, got)
}

// installState is the state of the installation as the database holds it.
func (w *v3World) installState() string {
	w.t.Helper()
	var state string
	if err := w.st.DB.QueryRowContext(context.Background(), `SELECT state || '(' || state_reason || ')' FROM addon_installs WHERE iid = $1`, v3IID).Scan(&state); err != nil {
		w.t.Fatal(err)
	}
	return state
}

// handshakeCode is what a handshake of the build of epoch is refused with, and its reason.
func (w *v3World) handshakeCode(epoch int) string {
	got := call(w.via(v3Peer, true), http.MethodPost, sessionPath, sessionBody, "Authorization", v3auth.BootstrapScheme+v3Bootstrap(epoch))
	return strings.TrimSuffix(got.detail+" "+got.value, " ")
}

// A suspension holds from the next request, well within a second (§4.9, И11): the token of the addon is
// unknown, its handshake is refused with the reason, and the host is asked to stop it. The admin is told
// what went silent with it.
func TestSuspendedAddonIsOutAtOnce(t *testing.T) {
	for body, reason := range map[string]string{`{}`: "admin", `{"reason": "emergency_stop"}`: "emergency_stop"} {
		w := newInstallsWorld(t)
		expect(t, "before", w.addon(http.MethodGet, "/api/v1/users", ""), http.StatusOK, "")
		w.outside.asked()
		started := time.Now()
		got := w.done("suspend", body)
		expect(t, "after", w.addon(http.MethodGet, "/api/v1/users", ""), http.StatusUnauthorized, "unauthorized")
		if took := time.Since(started); took > time.Second {
			t.Errorf("%s: it took %v", reason, took)
		}
		if got.State != "suspended" || got.StateReason != reason || len(got.Warnings) != 0 {
			t.Errorf("answer %+v", got)
		}
		if code := w.handshakeCode(1); code != "grant_suspended "+reason {
			t.Errorf("handshake %s", code)
		}
		if calls := w.outside.asked(); !slices.Equal(calls, []string{"inbox.Revoke " + v3IID, "host.Stop " + v3IID}) {
			t.Errorf("%s: asked %q", reason, calls)
		}
		// Again it changes nothing. The emergency stop asks the host once more: the admin presses it
		// because the addon still runs.
		w.done("suspend", body)
		if calls := w.outside.asked(); (reason == "emergency_stop") != slices.Contains(calls, "host.Stop "+v3IID) {
			t.Errorf("%s again: asked %q", reason, calls)
		}
		if n := w.count(`SELECT count(*) FROM audit_log WHERE action = 'addon.suspended'`); n != 1 {
			t.Errorf("%d lines", n)
		}
	}
	w := newInstallsWorld(t)
	expect(t, "for a reason of the scanner's", w.do("suspend", `{"reason": "revoked"}`), http.StatusUnprocessableEntity, "validation failed")
	expect(t, "nobody", w.admin(http.MethodPost, addonInstallsPath+"/nobody/suspend", "{}"), http.StatusNotFound, "not_found")
}

// The host that does not tell it stopped the container is a warning, not a refusal (step 6, section 7):
// the grant and the tokens are gone. So are the warnings that the bot is silent and a payment method away
// (§4.9).
func TestStoppedAddonWarns(t *testing.T) {
	w := newInstallsWorld(t)
	w.useManifest(installManifest("1.4.0", map[string]any{"ref": "getmikan/pay", "publisher": map[string]string{"ns": "getmikan", "key": "ed25519:MCowBQYDK2VwAyEAPUAXw+hDiVqStwqnTRt+vJyYLM8uxJaMwM1V8Sr0Zgw="},
		"runtime":     map[string]string{"type": "container", "image": "ghcr.io/getmikan/pay", "digest": "sha256:" + strings.Repeat("ab", 32)},
		"contributes": map[string]any{"payment": map[string]any{"currencies": []string{"RUB"}, "api_hosts": []string{"api.pay.dev"}, "checkout_hosts": []string{"pay.dev"}}}}))
	w.exec(`UPDATE addon_installs SET ref = 'getmikan/pay', tier = 'official', source_kind = 'catalog'`)
	w.exec(`UPDATE addon_grants_v3 SET permissions = '{"bot:holder": {"objects": [], "fields": []}}'`)
	if card := w.card(); !card.Holder || !card.Payment {
		t.Fatalf("card %+v", card.AddonInstallBrief)
	}
	w.outside.stopErr = errors.New("the host is away")
	got := w.done("suspend", `{"reason": "emergency_stop"}`)
	if got.State != "suspended" || !slices.Equal(got.Warnings, []string{"host_not_stopped", "bot_holder", "payment_adapter"}) {
		t.Errorf("answer %+v", got)
	}
	expect(t, "the addon", w.addon(http.MethodGet, "/api/v1/addon/kv", ""), http.StatusUnauthorized, "unauthorized")
}

// The admin resumes what he suspended (§4.9), with his password when the grant is crit (Р10), and the
// host is asked to run it. The addon is let in after its handshake.
func TestResumeAddon(t *testing.T) {
	w := newInstallsWorld(t)
	w.done("suspend", `{}`)
	expect(t, "no password", w.do("resume", `{}`), http.StatusUnprocessableEntity, "validation")
	if got := w.installState(); got != "suspended(admin)" {
		t.Fatalf("resumed without the password: %s", got)
	}
	w.outside.asked()
	if got := w.done("resume", w.credentials("")); got.State != "installing" || len(got.Warnings) != 0 {
		t.Errorf("answer %+v", got)
	}
	if calls := w.outside.asked(); !slices.Equal(calls, []string{"host.Apply " + v3IID + " 1.4.0"}) {
		t.Errorf("asked %q", calls)
	}
	w.run(2)
	w.token = w.session(v3Peer, v3Bootstrap(2))
	expect(t, "after the handshake", w.addon(http.MethodGet, "/api/v1/users", ""), http.StatusOK, "")
	expect(t, "what is not suspended", w.do("resume", w.credentials("")), http.StatusConflict, "addon_state")

	// Of a grant that is not crit no password is asked.
	w.exec(`UPDATE addon_grants_v3 SET permissions = '{"catalog:read": {"objects": [], "fields": []}}'`)
	w.done("suspend", `{}`)
	w.done("resume", `{}`)
	// One the admin stopped before stays stopped, and nobody is asked to run it.
	w.done("stop", "")
	w.done("suspend", `{}`)
	w.outside.asked()
	if got := w.done("resume", `{}`); got.State != "stopped" || got.StateReason != "admin" {
		t.Errorf("answer %+v", got)
	}
	if calls := w.outside.asked(); len(calls) != 0 {
		t.Errorf("asked %q", calls)
	}
}

// A resume makes the approved update active as well, and the host runs it: the password is asked by the
// level of that one too (Р10), whatever the build in force may do.
func TestResumeTakesThePasswordOfTheUpdate(t *testing.T) {
	w := newInstallsWorld(t)
	w.exec(`UPDATE addon_grants_v3 SET permissions = '{"catalog:read": {"objects": [], "fields": []}}'`)
	if err := w.approveNext(installManifest("1.5.0", nil), "sha256:next", critGrant()); err != nil {
		t.Fatal(err)
	}
	w.done("suspend", `{}`)
	expect(t, "no password", w.do("resume", `{}`), http.StatusUnprocessableEntity, "validation")
	if got := w.installState(); got != "suspended(admin)" {
		t.Fatalf("resumed without the password: %s", got)
	}
	if got := w.done("resume", w.credentials("")); got.State != "installing" {
		t.Errorf("answer %+v", got)
	}
}

// critGrant is a grant of the level crit.
func critGrant() v3auth.GrantRecord {
	return v3auth.GrantRecord{Permissions: map[string]v3Permission{
		"users:moderate": {Objects: []v3Selector{"contacts"}, Limits: map[string]int64{"actions_per_day": 20}}}}
}

// An update approved between the look by which the level was told and the transaction of the resume is
// not what the admin confirmed (§4.8): the resume is refused, and nothing runs.
func TestResumeSeesAnUpdateApprovedMeanwhile(t *testing.T) {
	w := newInstallsWorld(t)
	w.exec(`UPDATE addon_grants_v3 SET permissions = '{"catalog:read": {"objects": [], "fields": []}}'`)
	w.done("suspend", `{}`)
	looks := 0
	raced, err := storetest.WithFault(context.Background(), w.st, func(query string) error {
		if strings.HasPrefix(query, "-- name: ListAddonInstallCards ") {
			if looks++; looks == 2 { // the first is the handler's own, this one that of the transaction
				return w.approveNext(installManifest("1.5.0", nil), "sha256:next", critGrant())
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer raced.Close()
	h := &handlers{d: Deps{Store: raced, AddonGrants: w.grants, AddonInstalls: w.outside.installs(), AddonsV3: true, Now: w.now, Log: slog.New(slog.DiscardHandler)}}
	asAdmin := context.WithValue(context.Background(), keySession, db.Session{AdminID: w.count(`SELECT id FROM admins`)})
	var refused huma.StatusError
	if _, err := h.resumeAddonInstall(asAdmin, &addonResumeInput{IID: v3IID}); !errors.As(err, &refused) || refused.Error() != "permissions_changed" {
		t.Errorf("resumed with %v, want permissions_changed", err)
	}
	if got := w.installState(); got != "suspended(admin)" {
		t.Errorf("the installation is %s", got)
	}
}

// What only an update, a removal or a new approval brings back the admin does not resume, and is told
// which (§2.7, Р34), before his password is asked.
func TestResumeRefusedByTheVerdict(t *testing.T) {
	for reason, code := range map[string]string{"revoked": "addon_revoked", "outdated": "version_unsafe", "key_revoked": "publisher_revoked", "dev_mode": "grant_suspended"} {
		w := newInstallsWorld(t)
		w.exec(`UPDATE addon_grants_v3 SET state = 'suspended', suspend_reason = $1, suspended_at = 1`, reason)
		w.exec(`UPDATE addon_installs SET state = 'suspended', state_reason = $1`, reason)
		got := w.do("resume", `{}`)
		expect(t, reason, got, http.StatusConflict, code)
		if (got.value == "dev_mode") != (reason == "dev_mode") {
			t.Errorf("%s: value %q", reason, got.value)
		}
		if state := w.installState(); state != "suspended("+reason+")" {
			t.Errorf("%s: %s", reason, state)
		}
	}
}

// The password confirms the grants the admin saw: an update approved while he typed it is another one
// (§4.8).
func TestResumeOfAGrantThatChanged(t *testing.T) {
	a := v3auth.Install{Grant: &v3auth.GrantRecord{Rev: 1, ManifestSHA256: "a"}}
	b := v3auth.Install{Grant: &v3auth.GrantRecord{Rev: 1, ManifestSHA256: "a"}, Next: &v3auth.GrantRecord{Rev: 2, ManifestSHA256: "b"}}
	c := v3auth.Install{Grant: &v3auth.GrantRecord{Rev: 2, ManifestSHA256: "a"}}
	if !sameGrants(a, a) || !sameGrants(b, b) || sameGrants(a, b) || sameGrants(b, a) || sameGrants(a, c) || !sameGrants(v3auth.Install{}, v3auth.Install{}) {
		t.Error("the grants are compared by something else")
	}
}

// A start the host did not take is undone, and the admin is told why (§11.5): a host without addons v3,
// or a request that was not written. One whose build made its handshake meanwhile stands.
func TestStartTheHostDidNotTake(t *testing.T) {
	outdated := fmt.Errorf("the host: %w", v3auth.ErrHostOutdated)
	for name, c := range map[string]struct {
		stop, start, state string
		err                error
		status             int
		code               string
	}{
		"start, an old host":     {"stop", "start", "stopped(admin)", outdated, http.StatusConflict, "host_outdated"},
		"start, no request":      {"stop", "start", "stopped(admin)", errors.New("disk full"), http.StatusInternalServerError, "host_failed"},
		"resume, an old host":    {"suspend", "resume", "suspended(admin)", outdated, http.StatusConflict, "host_outdated"},
		"resume, no request yet": {"suspend", "resume", "suspended(admin)", context.DeadlineExceeded, http.StatusInternalServerError, "host_failed"},
	} {
		w := newInstallsWorld(t)
		w.exec(`UPDATE addon_grants_v3 SET permissions = '{"catalog:read": {"objects": [], "fields": []}}'`)
		w.done(c.stop, "{}")
		w.outside.applyErr = c.err
		w.outside.asked()
		got := w.do(c.start, "{}")
		expect(t, name, got, c.status, c.code)
		if c.code == "host_outdated" && got.value != "addons-v3" {
			t.Errorf("%s: value %q", name, got.value)
		}
		if state := w.installState(); state != c.state {
			t.Errorf("%s: %s", name, state)
		}
		if calls := w.outside.asked(); !slices.Equal(calls, []string{"host.Apply " + v3IID + " 1.4.0", "host.Retract " + v3IID}) {
			t.Errorf("%s: asked %q", name, calls)
		}
		if n := w.count(`SELECT count(*) FROM audit_log WHERE action IN ('addon.start_undone', 'addon.resume_undone')`); n != 1 {
			t.Errorf("%s: %d lines of the undoing", name, n)
		}
		// The host that takes it later runs it.
		w.outside.applyErr = nil
		if again := w.done(c.start, "{}"); again.State != "installing" {
			t.Errorf("%s again: %+v", name, again)
		}
		w.outside.applyErr, w.outside.onApply = c.err, func() {
			w.run(3)
			w.token = w.session(v3Peer, v3Bootstrap(3))
		}
		w.done(c.stop, "{}")
		if through := w.done(c.start, "{}"); through.State != "running" {
			t.Errorf("%s, with a handshake meanwhile: %+v", name, through)
		}
		expect(t, name+", its token", w.addon(http.MethodGet, "/api/v1/tariffs", ""), http.StatusOK, "")
	}
}

// Stopped, an addon is out from its next request and its grant stays: a start takes no new consent
// (§11.4, В14). It is given its time to finish before that.
func TestStopAndStartAddon(t *testing.T) {
	w := newInstallsWorld(t)
	w.outside.controlErr = inbox.ErrUnavailable
	w.outside.asked()
	if got := w.done("stop", ""); got.State != "stopped" || got.StateReason != "admin" {
		t.Errorf("answer %+v", got)
	}
	if calls := w.outside.asked(); !slices.Equal(calls, []string{"addon.Stop " + v3IID + " admin", "inbox.Revoke " + v3IID, "host.Stop " + v3IID}) {
		t.Errorf("asked %q", calls)
	}
	expect(t, "after the stop", w.addon(http.MethodGet, "/api/v1/users", ""), http.StatusUnauthorized, "unauthorized")
	if code := w.handshakeCode(1); code != "bootstrap_invalid" {
		t.Errorf("handshake %s", code)
	}
	twice := w.do("stop", "")
	expect(t, "stopped twice", twice, http.StatusConflict, "addon_state")
	if twice.value != "stopped" {
		t.Errorf("value %q", twice.value)
	}
	if got := w.done("start", ""); got.State != "installing" {
		t.Errorf("answer %+v", got)
	}
	w.run(2)
	w.token = w.session(v3Peer, v3Bootstrap(2))
	expect(t, "after the start", w.addon(http.MethodGet, "/api/v1/users", ""), http.StatusOK, "")
	expect(t, "started twice", w.do("start", ""), http.StatusConflict, "addon_state")
	w.exec(`UPDATE addon_installs SET state = 'crashloop', state_reason = 'restarts'`)
	if got := w.done("start", ""); got.State != "installing" {
		t.Errorf("from crashloop %+v", got)
	}
	w.exec(`UPDATE addon_installs SET state = 'stopped', state_reason = 'admin'`)
	w.exec(`UPDATE addon_grants_v3 SET state = 'suspended', suspend_reason = 'revoked', suspended_at = 1`)
	expect(t, "a revoked one", w.do("start", ""), http.StatusConflict, "addon_revoked")
}

// A stop the admin asked for goes on when his connection is gone (§4.9): the addon was told to exit, and
// an emergency stop is not to be lost with a page he closed.
func TestStopOutlivesTheRequest(t *testing.T) {
	w := newInstallsWorld(t)
	h := &handlers{d: Deps{Store: w.st, AddonGrants: w.grants, AddonInstalls: w.outside.installs(), Now: w.now, Log: slog.New(slog.DiscardHandler)}}
	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), keySession, db.Session{AdminID: w.count(`SELECT id FROM admins`)}))
	defer cancel()
	w.outside.onStop = cancel
	if got, err := h.stopAddonInstall(ctx, &addonInstallInput{IID: v3IID}); err != nil || got.Body.State != "stopped" || w.installState() != "stopped(admin)" {
		t.Errorf("a stop: %+v, %v", got, err)
	}
	suspend := &addonSuspendInput{IID: v3IID}
	suspend.Body.Reason = "emergency_stop"
	if got, err := h.suspendAddonInstall(ctx, suspend); err != nil || w.count(`SELECT count(*) FROM addon_grants_v3 WHERE suspend_reason = 'emergency_stop'`) != 1 {
		t.Errorf("an emergency stop: %+v, %v", got, err)
	}
}

// Removed, an installation is gone from the admin's API with all it could do; its row waits 30 days for
// the same pair (§9.4).
func TestRemoveAddon(t *testing.T) {
	w := newInstallsWorld(t)
	w.outside.asked()
	if got := w.done("remove", ""); got.State != "removed" || got.StateReason != "" || len(got.Warnings) != 0 {
		t.Errorf("answer %+v", got)
	}
	if calls := w.outside.asked(); !slices.Equal(calls, []string{"addon.Stop " + v3IID + " remove", "inbox.Revoke " + v3IID, "host.Stop " + v3IID}) {
		t.Errorf("asked %q", calls)
	}
	expect(t, "its token", w.addon(http.MethodGet, "/api/v1/users", ""), http.StatusUnauthorized, "unauthorized")
	expect(t, "its card", w.admin(http.MethodGet, v3InstallPath, ""), http.StatusNotFound, "not_found")
	for _, action := range []string{"suspend", "resume", "stop", "start", "remove"} {
		expect(t, action, w.do(action, "{}"), http.StatusNotFound, "not_found")
	}
	if n := w.count(`SELECT count(*) FROM addon_installs WHERE state = 'removed'`); n != 1 || w.count(`SELECT count(*) FROM addon_grants_v3`) != 0 {
		t.Errorf("%d removed rows", n)
	}
}

// A panel that runs no addons of v3, or has no host to run them by, starts none; what is there it may
// stop and remove (Р24).
func TestInstallsWithoutAddonsV3(t *testing.T) {
	w := newInstallsWorld(t)
	asAdmin := context.WithValue(context.Background(), keySession, db.Session{AdminID: w.count(`SELECT id FROM admins`)})
	h := &handlers{d: Deps{Store: w.st, AddonGrants: w.grants, Now: w.now, Log: slog.New(slog.DiscardHandler)}}
	for want, enabled := range map[string]bool{"addons_v3_off": false, "host_outdated": true} {
		h.d.AddonsV3 = enabled
		for name, start := range map[string]func() error{
			"start":  func() error { _, err := h.startAddonInstall(asAdmin, &addonInstallInput{IID: v3IID}); return err },
			"resume": func() error { _, err := h.resumeAddonInstall(asAdmin, &addonResumeInput{IID: v3IID}); return err },
		} {
			var refused huma.StatusError
			if err := start(); !errors.As(err, &refused) || refused.GetStatus() != http.StatusConflict || refused.Error() != want {
				t.Errorf("%s: %v, want %s", name, err, want)
			}
		}
	}
	h.d.AddonsV3 = false
	raise := &addonGrantEditInput{IID: v3IID}
	raise.Body.Rev, raise.Body.Scopes = 1, map[string]AddonScopeEdit{"catalog:read": {}}
	var refused huma.StatusError
	if _, err := h.updateAddonGrant(asAdmin, raise); !errors.As(err, &refused) || refused.Error() != "addons_v3_off" {
		t.Errorf("a raise: %v", err)
	}
	for want, why := range map[string]func() string{"": nil, "no_nf_tables": func() string { return "no_nf_tables" }} {
		h.d.AddonsV3Off = why
		if got, err := h.listAddonCatalog(asAdmin, &addonCatalogInput{}); err != nil || got.Body.Off == nil || got.Body.Off.Code != want || got.Body.Places == nil || got.Body.Addons == nil {
			t.Errorf("the catalog: %+v, %v, want it off by %q", got, err, want)
		}
	}
	if got, err := h.getAddonInstall(asAdmin, &addonInstallInput{IID: v3IID}); err != nil || got.Body.Health != nil || got.Body.Outcome != nil || got.Body.State != "running" {
		t.Errorf("the card: %+v, %v", got, err)
	}
	if got, err := h.stopAddonInstall(asAdmin, &addonInstallInput{IID: v3IID}); err != nil || got.Body.State != "stopped" {
		t.Errorf("a stop: %+v, %v", got, err)
	}
	if got, err := h.removeAddonInstall(asAdmin, &addonInstallInput{IID: v3IID}); err != nil || got.Body.State != "removed" {
		t.Errorf("a removal: %+v, %v", got, err)
	}
}

// An update of the very image that runs is approved in the epoch the host reports (§11.5): until it has,
// the approval is 409 host_unknown, to be tried again in a few seconds, and then it goes through. Every
// handler of an approval answers so.
func TestApprovalBeforeTheHostReports(t *testing.T) {
	w := newInstallsWorld(t)
	w.host.Stop(v3IID) // the panel has just started
	grant := v3auth.GrantRecord{Permissions: map[string]v3Permission{"users:read": {Objects: []v3Selector{"all"}}}}
	err := answerRefusal(w.approveNext(installManifest("1.5.0", nil), v3Digest, grant))
	var refused huma.StatusError
	var headers huma.HeadersError
	if !errors.As(err, &refused) || refused.GetStatus() != http.StatusConflict || refused.Error() != "host_unknown" || !errors.As(err, &headers) ||
		headers.GetHeaders().Get("Retry-After") != "3" {
		t.Fatalf("%v, want 409 host_unknown with Retry-After", err)
	}
	if w.count(`SELECT count(*) FROM addon_grants_v3`) != 1 {
		t.Fatal("the refused approval was written")
	}
	w.run(1)
	if err := answerRefusal(w.approveNext(installManifest("1.5.0", nil), v3Digest, grant)); err != nil {
		t.Fatalf("once the host reported: %v", err)
	}
	if card := w.card(); card.Update == nil || card.Update.Version != "1.5.0" {
		t.Errorf("update %+v", card.Update)
	}
}

// While the addons of before v3 are being moved an approval is 409 migration_pending, to be tried again.
func TestApprovalDuringTheMove(t *testing.T) {
	err := (&handlers{}).approvalErr(v3auth.ErrMigrationPending)
	var refused huma.StatusError
	var headers huma.HeadersError
	if !errors.As(err, &refused) || refused.GetStatus() != http.StatusConflict || refused.Error() != "migration_pending" || !errors.As(err, &headers) ||
		headers.GetHeaders().Get("Retry-After") != "10" {
		t.Fatalf("%v, want 409 migration_pending with Retry-After", err)
	}
}

// The refusals of an approval the trust scanner's verdict holds back have the codes of an install
// (Р34, §2.7).
func TestApprovalRefusedByTheVerdict(t *testing.T) {
	for reason, code := range map[v3auth.SuspendReason]string{v3auth.SuspendRevoked: "addon_revoked", v3auth.SuspendOutdated: "version_unsafe",
		v3auth.SuspendKeyRevoked: "publisher_revoked", v3auth.SuspendAdmin: "grant_suspended", v3auth.SuspendEmergencyStop: "grant_suspended", v3auth.SuspendDevMode: "grant_suspended"} {
		var refused huma.StatusError
		if err := answerRefusal(&v3auth.SuspendedError{Reason: reason}); !errors.As(err, &refused) || refused.GetStatus() != http.StatusConflict || refused.Error() != code {
			t.Errorf("%s: %v, want 409 %s", reason, err, code)
		}
	}
	if err := errors.New("not a refusal"); !errors.Is(answerRefusal(err), err) || answerRefusal(nil) != nil {
		t.Error("an error that is no refusal changed")
	}
}
