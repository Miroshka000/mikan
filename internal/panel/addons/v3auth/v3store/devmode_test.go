package v3store

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3authtest"
	"mikan/internal/panel/store/db"
)

// ownerIP is the address the owner turns his developer mode on and off from.
const ownerIP = "198.51.100.7"

// newDevWorld is newGrantWorld whose owner, admin 1, has 2FA.
func newDevWorld(t *testing.T) *grantWorld {
	t.Helper()
	w := newGrantWorld(t)
	exec(t, w.st, `UPDATE admins SET totp_secret = 'secret' WHERE id = 1`)
	return w
}

// turnBy is a turn of his developer mode by admin himself.
func turnBy(admin int64) v3auth.DevModeChange {
	return v3auth.DevModeChange{Admin: admin, Login: map[int64]string{1: "owner", 2: "second"}[admin], By: admin, IP: ownerIP}
}

// turnOn turns the developer mode of admin on, or extends it, in a transaction of its own.
func (w *grantWorld) turnOn(admin int64) (time.Time, error) {
	var until time.Time
	err := w.tx(func(q *db.Queries) error {
		var err error
		until, err = w.grants.TurnOnDevMode(context.Background(), q, turnBy(admin))
		return err
	})
	return until, err
}

func (w *grantWorld) devMode(admin int64) time.Time {
	w.t.Helper()
	until, err := w.turnOn(admin)
	if err != nil {
		w.t.Fatalf("the developer mode of %d: %v", admin, err)
	}
	return until
}

// turnOff turns the developer mode of admin off by his own word.
func (w *grantWorld) turnOff(admin int64) []EndedDevGrant {
	w.t.Helper()
	return w.endDevModes(func(q *db.Queries) ([]EndedDevGrant, error) {
		return w.grants.TurnOffDevMode(context.Background(), q, turnBy(admin))
	})
}

// expire is the housekeeping's round.
func (w *grantWorld) expire() []EndedDevGrant {
	w.t.Helper()
	return w.endDevModes(func(q *db.Queries) ([]EndedDevGrant, error) {
		return w.grants.ExpireDevModes(context.Background(), q)
	})
}

func (w *grantWorld) endDevModes(end func(q *db.Queries) ([]EndedDevGrant, error)) []EndedDevGrant {
	w.t.Helper()
	var ended []EndedDevGrant
	if err := w.tx(func(q *db.Queries) error {
		var err error
		ended, err = end(q)
		return err
	}); err != nil {
		w.t.Fatalf("the end of the developer mode: %v", err)
	}
	return ended
}

// tryApproveInDevMode approves the build of digest in slot by admin in his developer mode.
func (w *grantWorld) tryApproveInDevMode(slot v3auth.GrantSlot, digest, manifest string, admin int64) error {
	return w.tx(func(q *db.Queries) error {
		_, err := w.grants.Approve(context.Background(), q, v3auth.Approval{IID: worldIID, Slot: slot, By: admin, Grant: v3auth.GrantRecord{
			Digest: digest, ManifestSHA256: manifest, ConsentSHA256: strings.Repeat("c", 64), Permissions: readAll(), DevUntil: w.clock().Add(time.Hour)}})
		return err
	})
}

// approveInDevMode approves the build in force again by the owner in his developer mode.
func (w *grantWorld) approveInDevMode() {
	w.t.Helper()
	if err := w.tryApproveInDevMode(v3auth.SlotCurrent, worldBuild, sha256Hex(manifestBody(worldRef, "1.4.0")), 1); err != nil {
		w.t.Fatalf("approve in the developer mode: %v", err)
	}
}

// devUntilOf is dev_until of the slot, 0 for none.
func (w *grantWorld) devUntilOf(slot v3auth.GrantSlot) int64 {
	w.t.Helper()
	return int64(countRows(w.t, w.st, `SELECT coalesce(max(dev_until), 0) FROM addon_grants_v3 WHERE iid = $1 AND slot = $2`, worldIID, string(slot)))
}

func (w *grantWorld) lines() int {
	w.t.Helper()
	return countRows(w.t, w.st, `SELECT count(*) FROM audit_log`)
}

// wantModeLine fails unless the journal has one line of action, by the owner from his address, of
// his own mode.
func (w *grantWorld) wantModeLine(action string) {
	w.t.Helper()
	if n := countRows(w.t, w.st, `SELECT count(*) FROM audit_log WHERE action = $1 AND admin_id = 1 AND ip = $2
		AND target_type = 'admin' AND target_id = 'owner'`, action, ownerIP); n != 1 {
		w.t.Fatalf("%d lines of %s by the owner", n, action)
	}
}

// The developer mode takes 2FA (§2.8), as it is when the mode is written: an admin whose 2FA went
// between the handler's look and the transaction gets none, and nothing is written.
func TestDevModeTakesTOTP(t *testing.T) {
	w := newGrantWorld(t)
	lines := w.lines()
	if _, err := w.turnOn(1); !errors.Is(err, v3auth.ErrNoTOTP) {
		t.Fatalf("the mode without 2FA: %v", err)
	}
	if n := countRows(t, w.st, `SELECT count(*) FROM addon_dev_mode`); n != 0 || w.lines() != lines {
		t.Fatalf("the refusal wrote %d rows, %d lines", n, w.lines()-lines)
	}
}

// The mode lasts 7 days, and extended before its end it carries the grants approved in it along
// (§2.8): the grant works past the first term, to the second one's end. Each turn is a line of
// the journal with the admin and his address.
func TestDevModeExtendedCarriesItsGrants(t *testing.T) {
	w := newDevWorld(t)
	first := w.devMode(1)
	if !first.Equal(worldStart.Add(v3auth.DevModeTerm)) {
		t.Fatalf("the mode ends at %v", first)
	}
	if action, details := w.lastAudit(); action != "addon.dev_mode_on" || details["until"] != float64(first.Unix()) {
		t.Fatalf("audit %s %v", action, details)
	}
	w.wantModeLine("addon.dev_mode_on")
	w.approveInDevMode()
	if at := w.devUntilOf(v3auth.SlotCurrent); at != first.Unix() {
		t.Fatalf("dev_until %d, want the mode's end %d", at, first.Unix())
	}
	rev := w.slots()[v3auth.SlotCurrent].Rev
	w.wait(6 * 24 * time.Hour)
	second := w.devMode(1)
	if !second.Equal(first.Add(6*24*time.Hour)) || w.devUntilOf(v3auth.SlotCurrent) != second.Unix() {
		t.Fatalf("extended to %v, the grant to %d", second, w.devUntilOf(v3auth.SlotCurrent))
	}
	if action, details := w.lastAudit(); action != "addon.dev_mode_extended" || details["grants"] != float64(1) {
		t.Fatalf("audit %s %v", action, details)
	}
	if got := w.slots()[v3auth.SlotCurrent].Rev; got != rev {
		t.Fatalf("rev %d after the extension, want %d: nothing of the grant changed for the addon", got, rev)
	}
	w.wait(3 * 24 * time.Hour)
	if ended := w.expire(); len(ended) != 0 {
		t.Fatalf("the housekeeping ended %+v past the first term", ended)
	}
	if s := w.session(1); !s.Principal.DevMode {
		t.Fatal("the grant left the mode past its first term")
	}
	w.wait(4 * 24 * time.Hour)
	_, err := w.handshake(1)
	v3authtest.WantSuspended(t, err, v3auth.SuspendDevMode)
}

// The mode ends on the eighth day by itself (§2.8): the housekeeping deletes it and suspends the
// grants approved in it, once. Until it runs, the grant refuses by its own end.
func TestDevModeIsOverOnTheEighthDay(t *testing.T) {
	w := newDevWorld(t)
	w.devMode(1)
	w.approveInDevMode()
	w.wait(v3auth.DevModeTerm - time.Second)
	if ended := w.expire(); len(ended) != 0 || countRows(t, w.st, `SELECT count(*) FROM addon_dev_mode`) != 1 {
		t.Fatalf("a second before the end: %+v", ended)
	}
	w.session(1)
	w.wait(time.Second)
	if ended := w.expire(); !slices.Equal(ended, []EndedDevGrant{{IID: worldIID, InForce: true}}) {
		t.Fatalf("at the end: %+v", ended)
	}
	if n := countRows(t, w.st, `SELECT count(*) FROM addon_dev_mode`); n != 0 {
		t.Fatal("the mode is still there")
	}
	w.wantEndedByDevMode(0)
	if action, details := w.lastAudit(); action != "addon.dev_mode_over" || fmt.Sprint(details["admins"]) != "[owner]" ||
		fmt.Sprint(details["suspended"]) != "[subs]" || details["tokens"] != float64(1) {
		t.Fatalf("audit %s %v", action, details)
	}
	lines := w.lines()
	if ended := w.expire(); len(ended) != 0 || w.lines() != lines {
		t.Fatalf("the next round: %+v, %d new lines", ended, w.lines()-lines)
	}
}

// wantEndedByDevMode fails unless the build in force is suspended for dev_mode by the admin by,
// the installation with it, and nothing of it is left to act by.
func (w *grantWorld) wantEndedByDevMode(by int64) {
	w.t.Helper()
	g := w.slots()[v3auth.SlotCurrent]
	if g.State != "suspended" || g.SuspendReason != "dev_mode" || g.SuspendedAt.Int64 != w.clock().Unix() {
		w.t.Fatalf("grant %+v", g)
	}
	if got := countRows(w.t, w.st, `SELECT coalesce(suspended_by, 0) FROM addon_grants_v3 WHERE iid = $1 AND slot = 'current'`, worldIID); int64(got) != by {
		w.t.Fatalf("suspended by %d, want %d", got, by)
	}
	if state, reason := w.state(); state != v3auth.InstallSuspended || reason != "dev_mode" {
		w.t.Fatalf("installation %s (%s)", state, reason)
	}
	for _, table := range []string{"addon_tokens", "addon_interactions"} {
		if n := countRows(w.t, w.st, `SELECT count(*) FROM `+table+` WHERE iid = $1`, worldIID); n != 0 {
			w.t.Fatalf("%d rows of %s", n, table)
		}
	}
	_, err := w.handshake(1)
	v3authtest.WantSuspended(w.t, err, v3auth.SuspendDevMode)
}

// Turned off, the mode takes its grants along at once (§2.8), in the same transaction: the next
// request with a token answers 401. The grants of another admin's mode and the ones approved
// outside of any stay. Turned off again, it changes nothing and writes no line.
func TestDevModeTurnedOffSuspendsItsGrants(t *testing.T) {
	w := newDevWorld(t)
	w.devMode(1)
	w.approveInDevMode()
	addInstall(t, w.st, "ordinary", 3)
	addGrant(t, w.st, "ordinary", nil)
	exec(t, w.st, `UPDATE addon_grants_v3 SET dev_until = NULL, approved_by = 1 WHERE iid = 'ordinary'`)
	exec(t, w.st, `INSERT INTO admins (id, username, password_hash, totp_secret, created_at) VALUES (2, 'second', 'x', 'secret', 1)`)
	w.devMode(2)
	addInstall(t, w.st, "theirs", 3)
	addGrant(t, w.st, "theirs", nil)
	exec(t, w.st, `UPDATE addon_grants_v3 SET approved_by = 2 WHERE iid = 'theirs'`)
	s := w.session(1)
	addInteraction(t, w.st, "itx_s", worldIID, worldStart.Add(time.Hour).Unix())

	if ended := w.turnOff(1); !slices.Equal(ended, []EndedDevGrant{{IID: worldIID, InForce: true}}) {
		t.Fatalf("ended %+v", ended)
	}
	_, err := w.authenticate(s.Token)
	v3authtest.WantRefusal(t, err, http.StatusUnauthorized, addonauth.CodeUnauthorized)
	w.wantEndedByDevMode(1)
	if n := countRows(t, w.st, `SELECT count(*) FROM addon_grants_v3 WHERE iid IN ('ordinary', 'theirs') AND state = 'active'`); n != 2 {
		t.Fatalf("%d grants of the others are active, want both", n)
	}
	if until, err := w.grants.DevModeUntil(context.Background(), w.st.Q, 2); err != nil || until.IsZero() {
		t.Fatalf("the other admin's mode ends at %v, %v", until, err)
	}
	if until, err := w.grants.DevModeUntil(context.Background(), w.st.Q, 1); err != nil || !until.IsZero() {
		t.Fatalf("the mode is on until %v, %v", until, err)
	}
	if action, details := w.lastAudit(); action != "addon.dev_mode_off" || fmt.Sprint(details["suspended"]) != "[subs]" ||
		details["tokens"] != float64(1) || details["totp_off"] != nil {
		t.Fatalf("audit %s %v", action, details)
	}
	w.wantModeLine("addon.dev_mode_off")
	lines := w.lines()
	if ended := w.turnOff(1); len(ended) != 0 || w.lines() != lines {
		t.Fatalf("turned off again: %+v, %d new lines", ended, w.lines()-lines)
	}
}

// Turned on again after its end, or after it was turned off, the mode brings no grant back
// (§2.8): only a new approval in it does, whether the housekeeping has written the suspension yet
// or not.
func TestDevModeTurnedOnAgainBringsNothingBack(t *testing.T) {
	for _, c := range []struct {
		name string
		end  func(w *grantWorld)
	}{
		{"over, the housekeeping ran", func(w *grantWorld) { w.wait(v3auth.DevModeTerm); w.expire() }},
		{"over, the housekeeping has not run", func(w *grantWorld) { w.wait(v3auth.DevModeTerm) }},
		{"turned off", func(w *grantWorld) { w.turnOff(1) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newDevWorld(t)
			w.devMode(1)
			w.approveInDevMode()
			c.end(w)
			w.devMode(1)
			_, err := w.handshake(1)
			v3authtest.WantSuspended(t, err, v3auth.SuspendDevMode)
			w.expire()
			if g := w.slots()[v3auth.SlotCurrent]; g.SuspendReason != "dev_mode" {
				t.Fatalf("grant %+v", g)
			}
			w.approveInDevMode()
			if s := w.session(1); !s.Principal.DevMode {
				t.Fatal("the new approval is not in the mode")
			}
		})
	}
}

// The end of the mode holds for the slots approved in it alone (§2.8): one approved outside of the
// mode holds none of its scopes. An update approved in the mode leaves the build that runs to
// its own grant, and the build approved in the mode leaves the update without its scopes to take
// over.
func TestDevModeEndHoldsForItsSlotsAlone(t *testing.T) {
	t.Run("the update", func(t *testing.T) {
		w := newDevWorld(t)
		w.devMode(1)
		s := w.session(1)
		if err := w.tryApproveInDevMode(v3auth.SlotNext, "sha256:next", addManifest(t, w.st, worldRef, "1.5.0"), 1); err != nil {
			t.Fatal(err)
		}
		exec(t, w.st, `UPDATE addon_grants_v3 SET approved_by = 1`) // both are the owner's, one of them in the mode
		if ended := w.turnOff(1); !slices.Equal(ended, []EndedDevGrant{{IID: worldIID}}) {
			t.Fatalf("ended %+v", ended)
		}
		if slots := w.slots(); slots[v3auth.SlotCurrent].State != "active" || slots[v3auth.SlotNext].SuspendReason != "dev_mode" {
			t.Fatalf("slots %+v", slots)
		}
		if _, err := w.authenticate(s.Token); err != nil {
			t.Fatalf("the token of the build in force: %v", err)
		}
		if state, _ := w.state(); state != v3auth.InstallRunning {
			t.Fatalf("installation %s", state)
		}
		w.run(2, "sha256:next")
		_, err := w.handshake(2)
		v3authtest.WantSuspended(t, err, v3auth.SuspendDevMode)
	})
	t.Run("the build in force", func(t *testing.T) {
		w := newDevWorld(t)
		w.devMode(1)
		w.approveInDevMode()
		w.approve(v3auth.SlotNext, "sha256:next", addManifest(t, w.st, worldRef, "1.5.0"), readAll())
		exec(t, w.st, `UPDATE addon_grants_v3 SET approved_by = 1`)
		w.turnOff(1)
		if slots := w.slots(); slots[v3auth.SlotCurrent].SuspendReason != "dev_mode" || slots[v3auth.SlotNext].State != "active" {
			t.Fatalf("slots %+v", slots)
		}
		w.run(2, "sha256:next")
		if s := w.session(2); s.Principal.Version != "1.5.0" || s.Principal.DevMode {
			t.Fatalf("the update's session %+v", s.Principal)
		}
	})
}

// The mode's end takes the place of a suspension the admin would lift himself (§4.9): resumed, the
// grant would come back past the mode. A reason harder to lift stays, and so does the admin's
// stop, which only Start ends.
func TestDevModeEndAndOtherSuspensions(t *testing.T) {
	suspended := func(t *testing.T, before func(w *grantWorld)) *grantWorld {
		t.Helper()
		w := newDevWorld(t)
		w.devMode(1)
		w.approveInDevMode()
		before(w)
		w.wait(time.Minute)
		w.turnOff(1)
		return w
	}
	t.Run("the admin's own", func(t *testing.T) {
		w := suspended(t, func(w *grantWorld) { w.suspend(v3auth.SuspendAdmin) })
		w.wantEndedByDevMode(1)
		err := w.tx(func(q *db.Queries) error {
			_, err := w.grants.Resume(context.Background(), q, worldIID, 1)
			return err
		})
		wantSuspendedError(t, err, v3auth.SuspendDevMode)
	})
	t.Run("a revoked version", func(t *testing.T) {
		w := suspended(t, func(w *grantWorld) { w.judge(verdictOn(v3auth.SuspendRevoked, "1.4.0")) })
		if g := w.slots()[v3auth.SlotCurrent]; g.SuspendReason != "revoked" || g.SuspendedAt.Int64 != worldStart.Unix() {
			t.Fatalf("grant %+v", g)
		}
		if state, _ := w.state(); state != v3auth.InstallRevoked {
			t.Fatalf("installation %s", state)
		}
	})
	t.Run("the admin's stop", func(t *testing.T) {
		w := suspended(t, func(w *grantWorld) { w.stop() })
		if state, reason := w.state(); state != v3auth.InstallStopped || reason != "admin" {
			t.Fatalf("installation %s (%s)", state, reason)
		}
		_, err := w.start()
		wantSuspendedError(t, err, v3auth.SuspendDevMode)
	})
}

// A grant in the mode is approved by an admin whose mode is on when the approval commits, and ends
// with it whatever end the caller names (§2.8). An approval outside of the mode asks nothing of it.
func TestApprovalInDevModeGoesByTheMode(t *testing.T) {
	w := newDevWorld(t)
	manifest := sha256Hex(manifestBody(worldRef, "1.4.0"))
	lines := w.lines()
	if err := w.tryApproveInDevMode(v3auth.SlotCurrent, worldBuild, manifest, 1); !errors.Is(err, v3auth.ErrDevModeOff) {
		t.Fatalf("an approval in the mode while it is off: %v", err)
	}
	if w.devUntilOf(v3auth.SlotCurrent) != 0 || w.lines() != lines {
		t.Fatal("the refused approval wrote")
	}
	until := w.devMode(1)
	exec(t, w.st, `INSERT INTO admins (id, username, password_hash, totp_secret, created_at) VALUES (2, 'second', 'x', 'secret', 1)`)
	if err := w.tryApproveInDevMode(v3auth.SlotCurrent, worldBuild, manifest, 2); !errors.Is(err, v3auth.ErrDevModeOff) {
		t.Fatalf("an approval in another admin's mode: %v", err)
	}
	w.approveInDevMode()
	if at := w.devUntilOf(v3auth.SlotCurrent); at != until.Unix() {
		t.Fatalf("dev_until %d, want the mode's end %d", at, until.Unix())
	}
	if action, details := w.lastAudit(); action != "addon.approved_in_dev_mode" || details["dev_until"] != float64(until.Unix()) {
		t.Fatalf("audit %s %v", action, details)
	}
	w.wait(v3auth.DevModeTerm)
	if err := w.tryApproveInDevMode(v3auth.SlotCurrent, worldBuild, manifest, 1); !errors.Is(err, v3auth.ErrDevModeOff) {
		t.Fatalf("an approval in a mode that is over: %v", err)
	}
	w.approve(v3auth.SlotCurrent, worldBuild, manifest, readAll())
}

// A raise makes the admin who approves it the grant's owner, the scopes of the mode included, so
// a grant of the mode is raised only by an admin in his own (§2.8): else the end of the first
// admin's mode would pass the grant over. The raise is a line of the mode's own.
func TestRaiseOfADevGrantTakesTheMode(t *testing.T) {
	w := newDevWorld(t)
	w.devMode(1)
	w.approveInDevMode()
	exec(t, w.st, `INSERT INTO admins (id, username, password_hash, totp_secret, created_at) VALUES (2, 'second', 'x', 'secret', 1)`)
	raise := func(by int64) (int64, error) {
		var rev int64
		err := w.tx(func(q *db.Queries) error {
			var err error
			rev, err = w.grants.Raise(context.Background(), q, worldIID, v3auth.Change{BaseRev: w.slots()[v3auth.SlotCurrent].Rev,
				Permissions: holderGrant(), By: by})
			return err
		})
		return rev, err
	}
	if _, err := raise(2); !errors.Is(err, v3auth.ErrDevModeOff) {
		t.Fatalf("a raise by an admin whose mode is off: %v", err)
	}
	if _, err := raise(1); err != nil {
		t.Fatalf("a raise in the mode: %v", err)
	}
	if action, _ := w.lastAudit(); action != "addon.grant_raised_in_dev_mode" {
		t.Fatalf("audit %s", action)
	}
	w.wait(24 * time.Hour)
	until := w.devMode(2)
	if _, err := raise(2); err != nil {
		t.Fatalf("a raise in the other admin's mode: %v", err)
	}
	if at := w.devUntilOf(v3auth.SlotCurrent); at != until.Unix() {
		t.Fatalf("dev_until %d, want the end of the second admin's mode %d", at, until.Unix())
	}
	if ended := w.turnOff(1); len(ended) != 0 {
		t.Fatalf("the first admin's mode ended %+v", ended)
	}
	if ended := w.turnOff(2); len(ended) != 1 {
		t.Fatalf("the second admin's mode ended %+v", ended)
	}
}

// A grant whose mode ended is the mode's no more (§2.8), before the housekeeping writes the
// suspension as well: neither a raise in a mode turned on anew, nor the admin's Resume or Start,
// brings it back. Only a new approval of the build does.
func TestNothingButAnApprovalBringsAGrantOfTheModeBack(t *testing.T) {
	overdue := func(t *testing.T, before func(w *grantWorld)) *grantWorld {
		t.Helper()
		w := newDevWorld(t)
		w.devMode(1)
		w.approveInDevMode()
		before(w)
		w.wait(v3auth.DevModeTerm)
		w.devMode(1)
		return w
	}
	t.Run("a raise", func(t *testing.T) {
		w := overdue(t, func(*grantWorld) {})
		end := w.devUntilOf(v3auth.SlotCurrent)
		_, err := w.change(true, w.slots()[v3auth.SlotCurrent].Rev, holderGrant())
		wantSuspendedError(t, err, v3auth.SuspendDevMode)
		if got := w.devUntilOf(v3auth.SlotCurrent); got != end {
			t.Fatalf("dev_until moved from %d to %d", end, got)
		}
	})
	t.Run("a raise after the mode was turned off", func(t *testing.T) {
		w := newDevWorld(t)
		w.devMode(1)
		w.approveInDevMode()
		w.turnOff(1)
		w.devMode(1) // the end the grant was approved with is still ahead
		_, err := w.change(true, w.slots()[v3auth.SlotCurrent].Rev, holderGrant())
		wantSuspendedError(t, err, v3auth.SuspendDevMode)
	})
	t.Run("a resume", func(t *testing.T) {
		w := overdue(t, func(w *grantWorld) { w.suspend(v3auth.SuspendAdmin) })
		err := w.tx(func(q *db.Queries) error {
			_, err := w.grants.Resume(context.Background(), q, worldIID, 1)
			return err
		})
		wantSuspendedError(t, err, v3auth.SuspendDevMode)
	})
	t.Run("a start", func(t *testing.T) {
		w := overdue(t, func(w *grantWorld) { w.stop() })
		_, err := w.start()
		wantSuspendedError(t, err, v3auth.SuspendDevMode)
	})
}

// An approval in the mode and the mode's end cannot both commit (§2.8): turned off between the
// approval and its commit, the mode leaves no grant behind.
func TestDevModeTurnedOffDuringAnApproval(t *testing.T) {
	w := newDevWorld(t)
	w.devMode(1)
	manifest := sha256Hex(manifestBody(worldRef, "1.4.0"))
	turned := false
	err := w.tx(func(q *db.Queries) error {
		_, err := w.grants.Approve(context.Background(), q, v3auth.Approval{IID: worldIID, Slot: v3auth.SlotCurrent, By: 1, Grant: v3auth.GrantRecord{
			Digest: worldBuild, ManifestSHA256: manifest, ConsentSHA256: strings.Repeat("c", 64), Permissions: readAll(), DevUntil: w.clock()}})
		if err == nil && !turned {
			turned = true
			w.turnOff(1)
		}
		return err
	})
	if !turned || !errors.Is(err, v3auth.ErrDevModeOff) {
		t.Fatalf("the approval: %v", err)
	}
	if n := countRows(t, w.st, `SELECT count(*) FROM addon_grants_v3 WHERE dev_until IS NOT NULL`); n != 0 {
		t.Fatalf("%d grants of a mode that is off", n)
	}
}

// The mode and the end of 2FA cannot both commit either (§2.8): 2FA turned off between the turn of
// the mode and its commit leaves no mode without it.
func TestDevModeTurnedOnDuringTheEndOfTOTP(t *testing.T) {
	w := newDevWorld(t)
	turned := false
	err := w.tx(func(q *db.Queries) error {
		_, err := w.grants.TurnOnDevMode(context.Background(), q, turnBy(1))
		if err == nil && !turned {
			turned = true
			w.endDevModes(func(q *db.Queries) ([]EndedDevGrant, error) {
				if err := q.SetAdminTOTP(context.Background(), db.SetAdminTOTPParams{ID: 1}); err != nil {
					return nil, err
				}
				return w.grants.TurnOffDevMode(context.Background(), q, turnBy(1))
			})
		}
		return err
	})
	if !turned || !errors.Is(err, v3auth.ErrNoTOTP) {
		t.Fatalf("the turn of the mode: %v", err)
	}
	if n := countRows(t, w.st, `SELECT count(*) FROM addon_dev_mode`); n != 0 {
		t.Fatal("a mode without 2FA")
	}
}

// Once the transaction commits, each installation whose build in force the mode's end suspended is
// stopped, all at once; one whose update alone it did runs on, and the host gives the update up. The
// installations the host did not take it of are named for the admin.
func TestAfterDevModeEnd(t *testing.T) {
	w := newDevWorld(t)
	failed, err := w.grants.AfterDevModeEnd(context.Background(), []EndedDevGrant{{IID: "a", InForce: true}, {IID: "b"}, {IID: "c", InForce: true}})
	if err != nil || len(failed) != 0 {
		t.Fatalf("not stopped %q, %v", failed, err)
	}
	got := w.hooks.got()
	slices.Sort(got)
	if !slices.Equal(got, []string{"egress.Drop a", "egress.Drop c", "fetches.Cancel a", "fetches.Cancel c", "host.Retract b", "host.Stop a", "host.Stop c",
		"inbox.Revoke a", "inbox.Revoke c"}) {
		t.Fatalf("hooks %q", got)
	}
	away := NewGrants(v3auth.Hooks{Host: awayHost{}}, w.host, w.clock)
	failed, err = away.AfterDevModeEnd(context.Background(), []EndedDevGrant{{IID: "c", InForce: true}, {IID: "b"}, {IID: "a", InForce: true}})
	if !slices.Equal(failed, []string{"a", "b", "c"}) || !errors.Is(err, errHostAway) {
		t.Fatalf("not stopped %q, %v", failed, err)
	}
}

var errHostAway = errors.New("the host is away")

// awayHost is a host that does nothing it is asked.
type awayHost struct{}

func (awayHost) Apply(context.Context, v3auth.HostApply) error { return errHostAway }
func (awayHost) Retract(context.Context, string) error         { return errHostAway }
func (awayHost) GrantsChanged()                                {}
func (awayHost) Stop(context.Context, string) error            { return errHostAway }

// localManifest stores the manifest of the admin's own process local/subs at version, which asks an
// ov scope beside two ordinary ones, and gives its hex sha256.
func localManifest(t *testing.T, w *grantWorld, version string) string {
	t.Helper()
	body := fmt.Appendf(nil, `{"manifest": 3, "ref": "local/subs", "version": %q, "name": {"en": "Subs"}, "description": {"en": "Subs"},
		"engines": {"addon-api": ">=3.0 <4"}, "runtime": {"type": "external"},
		"permissions": [{"scope": "users:read", "objects": "all", "why": {"en": "List them"}}, {"scope": "catalog:read", "optional": true}, {"scope": "users.link:read", "optional": true, "why": {"en": "Show the links"}}]}`, version)
	sum := sha256Hex(body)
	exec(t, w.st, `INSERT INTO addon_manifests (sha256, body, ref, version, created_at) VALUES ($1, $2, 'local/subs', $3, 1)`, sum, body, version)
	return sum
}

// A grant approved in the mode that the admin narrowed to what is outside of it works on when the
// mode ends (§2.8), the approved update likewise by its own manifest. One that still holds a scope of
// the mode ends with it, and so does one narrowed after the end, which a new approval alone brings
// back.
func TestNarrowLeavesTheDevMode(t *testing.T) {
	perms := func(scopes ...string) addonauth.Grant {
		g := addonauth.Grant{}
		for _, scope := range scopes {
			g[scope] = addonauth.Permission{}
			if scope != "catalog:read" {
				g[scope] = addonauth.Permission{Objects: []addonauth.Selector{addonauth.SelectorAll}}
			}
		}
		return g
	}
	for _, c := range []struct {
		name     string
		wait     time.Duration
		kept     []string
		outlives bool
	}{
		{"the scope of the mode goes", 0, []string{"users:read", "catalog:read"}, true},
		{"another scope goes", 0, []string{"users:read", "users.link:read"}, false},
		{"the mode is over", v3auth.DevModeTerm, []string{"users:read"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newDevWorld(t)
			manifests := map[v3auth.GrantSlot]string{v3auth.SlotCurrent: localManifest(t, w, "1.4.0"), v3auth.SlotNext: localManifest(t, w, "1.5.0")}
			exec(t, w.st, `UPDATE addon_installs SET ref = 'local/subs', publisher_fp = '', tier = 'local', source_kind = 'local', source_id = NULL,
				manifest_sha256 = $1 WHERE iid = $2`, manifests[v3auth.SlotCurrent], worldIID)
			until := w.devMode(1)
			var rev int64
			if err := w.tx(func(q *db.Queries) error {
				for _, slot := range []v3auth.GrantSlot{v3auth.SlotCurrent, v3auth.SlotNext} {
					approved, err := w.grants.Approve(context.Background(), q, v3auth.Approval{IID: worldIID, Slot: slot, By: 1, Grant: v3auth.GrantRecord{
						Digest: "sha256:" + string(slot), ManifestSHA256: manifests[slot], ConsentSHA256: strings.Repeat("c", 64), DevUntil: until,
						Permissions: perms("users:read", "catalog:read", "users.link:read")}})
					if err != nil {
						return err
					}
					if slot == v3auth.SlotCurrent {
						rev = approved.Rev
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			w.wait(c.wait)
			if _, err := w.change(false, rev, perms(c.kept...)); err != nil {
				t.Fatal(err)
			}
			if _, details := w.lastAudit(); (details["left_dev_mode"] == true) != c.outlives {
				t.Errorf("audit %v", details)
			}
			w.turnOff(1)
			for slot, g := range w.slots() {
				if (g.State == "active") != c.outlives || (w.devUntilOf(slot) == 0) != c.outlives {
					t.Errorf("%s after the mode: %s (%s), dev_until %d", slot, g.State, g.SuspendReason, w.devUntilOf(slot))
				}
			}
		})
	}
}

// The mode extended carries along the grants of its admin that work alone (§2.8): not one of another
// admin's mode, nor one the admin suspended.
func TestDevModeExtendedLeavesTheOthers(t *testing.T) {
	for name, change := range map[string]string{
		"another admin's":        `UPDATE addon_grants_v3 SET approved_by = 2`,
		"suspended by the admin": `UPDATE addon_grants_v3 SET state = 'suspended', suspend_reason = 'admin', suspended_at = 1`,
	} {
		t.Run(name, func(t *testing.T) {
			w := newDevWorld(t)
			exec(t, w.st, `INSERT INTO admins (id, username, password_hash, totp_secret, created_at) VALUES (2, 'second', 'x', 'secret', 1)`)
			first := w.devMode(1)
			w.approveInDevMode()
			exec(t, w.st, change)
			w.wait(time.Hour)
			w.devMode(1)
			if got := w.devUntilOf(v3auth.SlotCurrent); got != first.Unix() {
				t.Errorf("dev_until %d, want %d as it was", got, first.Unix())
			}
		})
	}
}
