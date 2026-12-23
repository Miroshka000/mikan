package v3store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3authtest"
	"mikan/internal/panel/store/db"
)

// A repeat of a verdict that holds changes no row and writes no line (§4.9): the trust scanner
// passes every 10 minutes, and its next pass over the version it revoked is no second
// suspension, so the caller tells neither the host nor the admin again. Nor does it touch the
// update to a safe version an admin approved meanwhile, which is what lifts revoked (§2.7): its
// handshake takes over, and the installation runs it.
func TestSuspendRepeatChangesNothing(t *testing.T) {
	w := newGrantWorld(t)
	w.session(1)
	revoked := verdictOn(v3auth.SuspendRevoked, "1.4.0")
	if done := w.judge(revoked); !done.Changed || done.Tokens != 1 {
		t.Fatalf("the first suspension: %+v", done)
	}
	w.approve(v3auth.SlotNext, "sha256:next", addManifest(t, w.st, worldRef, "1.5.0"), readAll())
	lines, updated := countRows(t, w.st, `SELECT count(*) FROM audit_log`), w.updatedAt()
	w.wait(10 * time.Minute)
	if done := w.judge(revoked); done.Changed || done.Tokens != 0 {
		t.Fatalf("the repeat: %+v", done)
	}
	slots := w.slots()
	if g := slots[v3auth.SlotCurrent]; g.SuspendedAt.Int64 != worldStart.Unix() {
		t.Errorf("the repeat moved suspended_at to %d", g.SuspendedAt.Int64)
	}
	if g := slots[v3auth.SlotNext]; g.State != "active" {
		t.Errorf("the repeat suspended the update: %+v", g)
	}
	if at := w.updatedAt(); at != updated {
		t.Errorf("the repeat moved updated_at from %d to %d", updated, at)
	}
	if n := countRows(t, w.st, `SELECT count(*) FROM audit_log`); n != lines {
		t.Errorf("%d lines of the journal, want %d", n, lines)
	}
	w.run(2, "sha256:next")
	if s := w.session(2); s.Principal.Version != "1.5.0" || s.Principal.Digest != "sha256:next" {
		t.Fatalf("the update's session %+v", s.Principal)
	}
	if state, _ := w.state(); state != v3auth.InstallRunning {
		t.Fatalf("after the update's handshake: %s", state)
	}
}

// An update approved while the admin's stop holds outlives the scanner's next pass as well:
// Start runs it, not the version revoked, and its handshake takes over (§11.4, В14).
func TestSuspendRepeatLeavesTheUpdateOfAStoppedOne(t *testing.T) {
	w := newGrantWorld(t)
	w.stop()
	revoked := verdictOn(v3auth.SuspendRevoked, "1.4.0")
	w.judge(revoked)
	if approved := w.approve(v3auth.SlotNext, "sha256:next", addManifest(t, w.st, worldRef, "1.5.0"), readAll()); approved.Apply != nil {
		t.Fatalf("an update of a stopped one runs %+v", approved.Apply)
	}
	if done := w.judge(revoked); done.Changed {
		t.Fatalf("the repeat: %+v", done)
	}
	if apply, err := w.start(); err != nil || apply != buildOf("1.5.0", "sha256:next") {
		t.Fatalf("start: %+v, %v", apply, err)
	}
	w.run(2, "sha256:next")
	if s := w.session(2); s.Principal.Version != "1.5.0" {
		t.Fatalf("session %+v", s.Principal)
	}
}

// While the host brings up the update that Start asked it for, the scanner's next pass over the version
// it revoked before is no news (§2.7): the state, the journal and the host stay as they are, and the
// update takes over. A verdict on the update itself ends the start,
// as the build in force is suspended still and nothing is left to come up.
func TestVerdictWhileTheUpdateStarts(t *testing.T) {
	for _, c := range []struct {
		name    string
		verdict v3auth.Verdict
		news    bool
	}{
		{"the same", verdictOn(v3auth.SuspendRevoked, "1.4.0"), false},
		{"on the update", verdictOn(v3auth.SuspendOutdated, "1.5.0"), true},
		{"on both", verdictOn(v3auth.SuspendRevoked, "1.4.0", "1.5.0"), true},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newGrantWorld(t)
			w.stop()
			w.judge(verdictOn(v3auth.SuspendRevoked, "1.4.0"))
			w.approve(v3auth.SlotNext, "sha256:next", addManifest(t, w.st, worldRef, "1.5.0"), readAll())
			if _, err := w.start(); err != nil {
				t.Fatal(err)
			}
			lines := countRows(t, w.st, `SELECT count(*) FROM audit_log`)
			done := w.judge(c.verdict)
			state, reason := w.state()
			if c.news {
				if !done.Changed || !done.InForce || state != v3auth.InstallRevoked || reason != "revoked" {
					t.Errorf("it did %+v, and the installation is %s (%s)", done, state, reason)
				}
				return
			}
			if done != (v3auth.Suspension{}) || state != v3auth.InstallInstalling {
				t.Errorf("it did %+v, and the installation is %s (%s)", done, state, reason)
			}
			if n := countRows(t, w.st, `SELECT count(*) FROM audit_log`); n != lines {
				t.Errorf("%d lines of the journal, want %d", n, lines)
			}
			w.run(2, "sha256:next")
			if s := w.session(2); s.Principal.Version != "1.5.0" {
				t.Errorf("session %+v", s.Principal)
			}
		})
	}
}

// A verdict the scanner read before an update took over changes nothing after it (§2.7): the
// version it judged runs no more, and the build in force keeps its grant, its tokens and the
// installation its state.
func TestVerdictOfTheBuildBeforeChangesNothing(t *testing.T) {
	w := newGrantWorld(t)
	w.session(1)
	w.approve(v3auth.SlotNext, "sha256:next", addManifest(t, w.st, worldRef, "1.5.0"), readAll())
	w.run(2, "sha256:next")
	s := w.session(2)
	lines := countRows(t, w.st, `SELECT count(*) FROM audit_log`)
	if done := w.judge(verdictOn(v3auth.SuspendRevoked, "1.4.0")); done.Changed {
		t.Fatalf("a verdict on the build before: %+v", done)
	}
	if _, err := w.authenticate(s.Token); err != nil {
		t.Fatalf("the update's token: %v", err)
	}
	if state, _ := w.state(); state != v3auth.InstallRunning || w.slots()[v3auth.SlotCurrent].State != "active" {
		t.Fatalf("after the verdict: %s, %+v", state, w.slots())
	}
	if n := countRows(t, w.st, `SELECT count(*) FROM audit_log`); n != lines {
		t.Fatalf("%d lines of the journal, want %d", n, lines)
	}
}

// A verdict on the approved update's build alone suspends its slot (§2.7): the update does not
// take over, its handshake answers 403 grant_suspended with the reason, and the build in force
// keeps its grant, its tokens and the installation its state.
func TestVerdictOfTheUpdateAlone(t *testing.T) {
	w := newGrantWorld(t)
	s := w.session(1)
	w.approve(v3auth.SlotNext, "sha256:next", addManifest(t, w.st, worldRef, "1.5.0"), readAll())
	if done := w.judge(verdictOn(v3auth.SuspendOutdated, "1.5.0")); !done.Changed || done.Tokens != 0 {
		t.Fatalf("a verdict on the update: %+v", done)
	}
	if slots := w.slots(); slots[v3auth.SlotNext].SuspendReason != "outdated" || slots[v3auth.SlotCurrent].State != "active" {
		t.Fatalf("slots %+v", slots)
	}
	if action, details := w.lastAudit(); action != "addon.suspended" || details["reason"] != "outdated" || fmt.Sprint(details["slots"]) != "[next]" {
		t.Fatalf("audit %s %v", action, details)
	}
	if _, err := w.authenticate(s.Token); err != nil {
		t.Fatalf("the token of the build in force: %v", err)
	}
	if state, _ := w.state(); state != v3auth.InstallRunning {
		t.Fatalf("installation %s", state)
	}
	w.run(2, "sha256:next")
	_, err := w.handshake(2)
	v3authtest.WantSuspended(t, err, v3auth.SuspendOutdated)
}

// A revoked key holds for the builds whose manifests it signed (§2.6, §2.7), as they are under
// the lock: not for one another key of the publisher's chain signed, which a verdict on that key
// suspends in turn.
func TestVerdictOfAKey(t *testing.T) {
	w := newGrantWorld(t)
	other := addManifestOf(t, w.st, worldRef, "1.5.0", otherFP)
	if err := w.tx(func(q *db.Queries) error {
		_, err := w.grants.Approve(context.Background(), q, v3auth.Approval{IID: worldIID, Slot: v3auth.SlotNext, ChainFPs: []string{otherFP},
			Grant: v3auth.GrantRecord{Digest: "sha256:next", ManifestSHA256: other, ConsentSHA256: strings.Repeat("c", 64)}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	keyRevoked := func(key string) v3auth.Verdict {
		return v3auth.Verdict{Reason: v3auth.SuspendKeyRevoked, Keys: []string{key}}
	}
	if done := w.judge(keyRevoked(publisherFP)); !done.Changed {
		t.Fatalf("a verdict on the installation's key: %+v", done)
	}
	if slots := w.slots(); slots[v3auth.SlotCurrent].SuspendReason != "key_revoked" || slots[v3auth.SlotNext].State != "active" {
		t.Fatalf("after the installation's key: %+v", slots)
	}
	if state, _ := w.state(); state != v3auth.InstallRevoked {
		t.Fatalf("installation %s", state)
	}
	if done := w.judge(keyRevoked(otherFP)); !done.Changed || w.slots()[v3auth.SlotNext].SuspendReason != "key_revoked" {
		t.Fatalf("a verdict on the other key: %+v, %+v", done, w.slots())
	}
}

// A suspension takes the reasons of its kind alone (§4.9) and writes nothing otherwise: the
// trust scanner's hold for builds, which its verdict names, the end of a developer mode for the
// slots approved in it, and the admin's own for the installation, both slots.
func TestSuspensionTakesReasonsOfItsKind(t *testing.T) {
	w := newGrantWorld(t)
	for _, reason := range []v3auth.SuspendReason{v3auth.SuspendRevoked, v3auth.SuspendOutdated, v3auth.SuspendKeyRevoked,
		v3auth.SuspendDevMode, "bored"} {
		err := w.tx(func(q *db.Queries) error {
			_, err := w.grants.Suspend(context.Background(), q, worldIID, reason, 0)
			return err
		})
		if err == nil {
			t.Errorf("Suspend for %s", reason)
		}
	}
	for _, v := range []v3auth.Verdict{verdictOn(v3auth.SuspendAdmin, "1.4.0"), verdictOn(v3auth.SuspendDevMode, "1.4.0"), verdictOn(v3auth.SuspendRevoked)} {
		err := w.tx(func(q *db.Queries) error {
			_, err := w.grants.SuspendBuilds(context.Background(), q, worldIID, v)
			return err
		})
		if !errors.Is(err, v3auth.ErrVerdict) {
			t.Errorf("SuspendBuilds %+v: %v", v, err)
		}
	}
	if g := w.slots()[v3auth.SlotCurrent]; g.State != "active" {
		t.Fatalf("grant %+v", g)
	}
}

// A suspension of an installation the admin stopped leaves it stopped (§11.4, В14): the grant
// is suspended, so Start waits for the suspension to be lifted, and Resume lifts it without
// running anything. A new approval that lifts developer mode leaves the stop too: only Start
// runs the installation again.
func TestSuspendKeepsTheAdminsStop(t *testing.T) {
	w := newGrantWorld(t)
	w.stop()
	w.suspend(v3auth.SuspendEmergencyStop)
	if state, reason := w.state(); state != v3auth.InstallStopped || reason != "admin" {
		t.Fatalf("after the suspension: %s (%s)", state, reason)
	}
	if g := w.slots()[v3auth.SlotCurrent]; g.State != "suspended" || g.SuspendReason != "emergency_stop" {
		t.Fatalf("grant %+v", g)
	}
	var refused *v3auth.SuspendedError
	if _, err := w.start(); !errors.As(err, &refused) || refused.Reason != v3auth.SuspendEmergencyStop {
		t.Fatalf("a start of a suspended grant: %v", err)
	}
	if apply := w.resume(); apply != nil {
		t.Fatalf("the resume runs %+v", apply)
	}
	if state, _ := w.state(); state != v3auth.InstallStopped || w.slots()[v3auth.SlotCurrent].State != "active" {
		t.Fatalf("after the resume: %s, %+v", state, w.slots())
	}
	if apply, err := w.start(); err != nil || apply != buildOf("1.4.0", worldBuild) {
		t.Fatalf("start: %+v, %v", apply, err)
	}

	w = newGrantWorld(t)
	w.stop()
	w.suspendInForce(v3auth.SuspendDevMode)
	approved := w.approve(v3auth.SlotCurrent, worldBuild, sha256Hex(manifestBody(worldRef, "1.4.0")), readAll())
	if state, _ := w.state(); approved.Apply != nil || state != v3auth.InstallStopped || w.slots()[v3auth.SlotCurrent].State != "active" {
		t.Fatalf("an approval of a stopped one: %+v, %s, %+v", approved, state, w.slots())
	}
}

// The build to run is the approved update's (§11.5): an update approved while the admin's stop
// holds waits for Start, and Start and Resume run it rather than the build before, an update
// approved before the stop as well.
func TestStartRunsTheApprovedUpdate(t *testing.T) {
	update := buildOf("1.5.0", "sha256:next")
	w := newGrantWorld(t)
	w.stop()
	approved := w.approve(v3auth.SlotNext, "sha256:next", addManifest(t, w.st, worldRef, "1.5.0"), readAll())
	if state, _ := w.state(); approved.Apply != nil || state != v3auth.InstallStopped {
		t.Fatalf("an update of a stopped one: %+v, %s", approved, state)
	}
	if apply, err := w.start(); err != nil || apply != update {
		t.Fatalf("start: %+v, %v", apply, err)
	}
	w.run(2, "sha256:next")
	if s := w.session(2); s.Principal.Version != "1.5.0" {
		t.Fatalf("session %+v", s.Principal)
	}

	w = newGrantWorld(t)
	w.approve(v3auth.SlotNext, "sha256:next", addManifest(t, w.st, worldRef, "1.5.0"), readAll())
	w.stop()
	if apply, err := w.start(); err != nil || apply != update {
		t.Fatalf("start after a stop: %+v, %v", apply, err)
	}
	w.suspend(v3auth.SuspendAdmin)
	if apply := w.resume(); apply == nil || *apply != update {
		t.Fatalf("resume: %+v", apply)
	}
}

// The handshake that makes next current gives the grant in force a rev past both slots'
// (§12.2): after a raise or a narrowing of the build before, the update's grant never comes
// with a rev the addon saw for another grant, and the change after it takes a new one too.
func TestTakeoverTakesANewRev(t *testing.T) {
	for name, raise := range map[string]bool{"after a raise": true, "after a narrowing": false} {
		t.Run(name, func(t *testing.T) {
			w := newGrantWorld(t)
			w.approve(v3auth.SlotNext, "sha256:next", addManifest(t, w.st, worldRef, "1.5.0"), readAll())
			changed, err := w.change(raise, 1, readAll())
			if err != nil {
				t.Fatal(err)
			}
			before := w.session(1).Principal.GrantRev
			w.run(2, "sha256:next")
			after := w.session(2).Principal.GrantRev
			if before != changed || after <= before {
				t.Fatalf("the build before at rev %d, the update at rev %d", before, after)
			}
			if action, details := w.lastAudit(); action != "addon.updated" || details["rev"] != float64(after) {
				t.Fatalf("audit %s %v", action, details)
			}
			if next, err := w.change(false, after, readAll()); err != nil || next <= after {
				t.Fatalf("the change after the update has rev %d, %v", next, err)
			}
		})
	}
}

// A change decided from a grant no longer in force is refused under the lock (v3auth.ErrStale)
// and the slot stays as it is: a narrowing of the build before, laid over the grant of the update
// that took over meanwhile, would widen it (segment to all), and a raise would give what the
// update's manifest may not ask.
func TestChangeOfAStaleGrantIsRefused(t *testing.T) {
	w := newGrantWorld(t)
	withPII := addonauth.Grant{"users:read": {Objects: []addonauth.Selector{addonauth.SelectorAll}, Fields: []addonauth.FieldClass{addonauth.ClassPII}}}
	base := w.approve(v3auth.SlotCurrent, worldBuild, sha256Hex(manifestBody(worldRef, "1.4.0")), withPII).Rev
	segment := addonauth.Grant{"users:read": {Objects: []addonauth.Selector{addonauth.SelectorSegment}}}
	segments := map[string]v3auth.Segment{"users:read": {Tariffs: []int64{3}}}
	update := v3auth.Approval{IID: worldIID, Slot: v3auth.SlotNext, Grant: v3auth.GrantRecord{Digest: "sha256:next",
		ManifestSHA256: addManifest(t, w.st, worldRef, "1.5.0"), ConsentSHA256: strings.Repeat("c", 64), Permissions: segment, Segments: segments}}
	if err := w.tx(func(q *db.Queries) error {
		_, err := w.grants.Approve(context.Background(), q, update)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	w.run(2, "sha256:next")
	w.session(2)
	held := w.slots()[v3auth.SlotCurrent]
	for _, raise := range []bool{false, true} {
		if _, err := w.change(raise, base, readAll()); !errors.Is(err, v3auth.ErrStale) {
			t.Fatalf("raise %t from rev %d: %v", raise, base, err)
		}
	}
	if g := w.slots()[v3auth.SlotCurrent]; g.Rev != held.Rev || string(g.Permissions) != string(held.Permissions) {
		t.Fatalf("the update's grant %+v, was %+v", g, held)
	}
	if err := w.tx(func(q *db.Queries) error {
		_, err := w.grants.Narrow(context.Background(), q, worldIID, v3auth.Change{BaseRev: held.Rev, Permissions: segment, Segments: segments})
		return err
	}); err != nil {
		t.Fatalf("a change of the grant in force: %v", err)
	}
}

// A grant names a manifest of its installation's ref signed by its key, or by a key of the
// publisher's chain of rotations the caller verified (§2.6): another key of the same ref is
// another addon (T9), whose manifest no approval of this installation takes. The admin's own
// unsigned addon has no key, as its manifests have none.
func TestApproveTakesTheKeysOwnManifest(t *testing.T) {
	w := newGrantWorld(t)
	other := addManifestOf(t, w.st, worldRef, "1.5.0", otherFP)
	approve := func(iid string, slot v3auth.GrantSlot, manifest string, chain []string) error {
		return w.tx(func(q *db.Queries) error {
			_, err := w.grants.Approve(context.Background(), q, v3auth.Approval{IID: iid, Slot: slot, ChainFPs: chain,
				Grant: v3auth.GrantRecord{Digest: "sha256:" + manifest[:8], ManifestSHA256: manifest, ConsentSHA256: strings.Repeat("c", 64)}})
			return err
		})
	}
	if err := approve(worldIID, v3auth.SlotNext, other, nil); err == nil ||
		countRows(t, w.st, `SELECT count(*) FROM addon_grants_v3 WHERE manifest_sha256 = $1`, other) != 0 {
		t.Fatalf("a manifest of another key: %v", err)
	}
	if err := approve(worldIID, v3auth.SlotNext, other, []string{otherFP}); err != nil {
		t.Fatalf("a manifest of a key of the chain: %v", err)
	}
	first := addLocalManifest(t, w.st, "dev", 1)
	addLocalInstall(t, w.st, "dev", first)
	if err := approve("dev", v3auth.SlotCurrent, first, nil); err != nil {
		t.Fatalf("the admin's own build: %v", err)
	}
	if err := approve("dev", v3auth.SlotNext, addLocalManifest(t, w.st, "dev", 2), nil); err != nil {
		t.Fatalf("the admin's own rebuild: %v", err)
	}
}
