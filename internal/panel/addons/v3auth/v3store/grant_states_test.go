package v3store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

// A repeat of a suspension that holds changes no row and writes no line (§4.9): the trust
// scanner passes every 10 minutes, and its next pass is no second suspension, so the caller
// tells neither the host nor the admin again.
func TestSuspendRepeatChangesNothing(t *testing.T) {
	w := newGrantWorld(t)
	w.session(1)
	if done := w.suspend(v3auth.SuspendRevoked); !done.Changed || done.Tokens != 1 {
		t.Fatalf("the first suspension: %+v", done)
	}
	lines, updated := countRows(t, w.st, `SELECT count(*) FROM audit_log`), w.updatedAt()
	w.wait(10 * time.Minute)
	if done := w.suspend(v3auth.SuspendRevoked); done.Changed || done.Tokens != 0 {
		t.Fatalf("the repeat: %+v", done)
	}
	if g := w.slots()[v3auth.SlotCurrent]; g.SuspendedAt.Int64 != worldStart.Unix() {
		t.Errorf("the repeat moved suspended_at to %d", g.SuspendedAt.Int64)
	}
	if at := w.updatedAt(); at != updated {
		t.Errorf("the repeat moved updated_at from %d to %d", updated, at)
	}
	if n := countRows(t, w.st, `SELECT count(*) FROM audit_log`); n != lines {
		t.Errorf("%d lines of the journal, want %d", n, lines)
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
	w.suspend(v3auth.SuspendDevMode)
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
	body := []byte(`{"manifest": 3, "ref": "acme/subs", "version": "1.5.0", "key": "other"}`)
	other := sha256Hex(body)
	exec(t, w.st, `INSERT INTO addon_manifests (sha256, body, sig, ref, version, publisher_fp, created_at) VALUES ($1, $2, $3, $4, '1.5.0', $5, 1)`,
		other, body, make([]byte, 64), worldRef, otherFP)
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
