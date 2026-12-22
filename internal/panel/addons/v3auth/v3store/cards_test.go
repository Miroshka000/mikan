package v3store

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

// The card of an installation has both slots of its grant with the builds they were approved for,
// whichever the host runs (§11.4, §11.5), and where it came from.
func TestInstallCard(t *testing.T) {
	w := newGrantWorld(t)
	ctx := context.Background()
	w.approve(v3auth.SlotNext, "sha256:next", addManifest(t, w.st, worldRef, "1.5.0"), holderGrant())
	w.run(2, "sha256:next") // the host has started the update, and its handshake has not come yet
	card, err := w.grants.Card(ctx, w.st.Q, worldIID)
	if err != nil {
		t.Fatal(err)
	}
	inst := card.Install
	if inst.IID != worldIID || inst.Ref != worldRef || inst.Version != "1.4.0" || inst.State != v3auth.InstallRunning || card.PublisherFP != publisherFP || card.Source != "" {
		t.Errorf("card %+v", card)
	}
	if inst.Grant == nil || inst.Grant.Slot != v3auth.SlotCurrent || inst.Grant.Digest != worldBuild || inst.Next == nil || inst.Next.Rev != 2 {
		t.Fatalf("grant %+v, next %+v", inst.Grant, inst.Next)
	}
	if card.Current == nil || card.Current.Version != "1.4.0" || !bytes.Equal(card.Current.Manifest, manifestBody(worldRef, "1.4.0")) ||
		!card.Current.ApprovedAt.Equal(worldStart) || card.Next == nil || card.Next.Version != "1.5.0" {
		t.Errorf("builds %+v, %+v", card.Current, card.Next)
	}
	if _, holds := inst.Next.Permissions["bot:holder"]; !holds {
		t.Errorf("the update's permissions %v", inst.Next.Permissions)
	}
}

// The list has the installations of protocol 3 by their iid, those that wait for a decision included,
// and neither a removed one, whose data alone are left (§9.4), nor one of protocol 1 or 2.
func TestInstallCards(t *testing.T) {
	w := newGrantWorld(t)
	ctx := context.Background()
	addInstall(t, w.st, "old", 2)
	addInstall(t, w.st, "bare", 3)
	source := addSource(t, w.st)
	addInstall(t, w.st, "third", 3)
	exec(t, w.st, `UPDATE addon_installs SET source_kind = 'source', source_id = $1 WHERE iid = 'third'`, source)
	addInstall(t, w.st, "gone", 3)
	if err := w.tx(func(q *db.Queries) error { _, err := w.grants.Remove(ctx, q, "gone", 1); return err }); err != nil {
		t.Fatal(err)
	}
	cards, err := w.grants.Cards(ctx, w.st.Q)
	if err != nil {
		t.Fatal(err)
	}
	var iids []string
	for _, card := range cards {
		iids = append(iids, card.Install.IID)
	}
	if !slices.Equal(iids, []string{"bare", worldIID, "third"}) {
		t.Fatalf("cards of %q", iids)
	}
	if bare := cards[0]; bare.Install.Grant != nil || bare.Current != nil || bare.Next != nil {
		t.Errorf("an installation with no grant: %+v", bare)
	}
	if third := cards[2]; third.Source != "Example" || third.Install.SourceID != source {
		t.Errorf("from a source: %+v", third)
	}
	for _, iid := range []string{"gone", "old", "nobody", ""} {
		if _, err := w.grants.Card(ctx, w.st.Q, iid); !errors.Is(err, v3auth.ErrNotFound) {
			t.Errorf("the card of %q: %v", iid, err)
		}
	}
}

// undo runs an undoing of a start or a resume in a transaction of its own, by admin 1.
func (w *grantWorld) undo(fn func(context.Context, *db.Queries, v3auth.Install, int64) (bool, error), was v3auth.Install) bool {
	w.t.Helper()
	var undone bool
	if err := w.tx(func(q *db.Queries) error {
		var err error
		undone, err = fn(context.Background(), q, was, 1)
		return err
	}); err != nil {
		w.t.Fatal(err)
	}
	return undone
}

func (w *grantWorld) card() v3auth.Install {
	w.t.Helper()
	card, err := w.grants.Card(context.Background(), w.st.Q, worldIID)
	if err != nil {
		w.t.Fatal(err)
	}
	return card.Install
}

// A start the host did not take leaves the installation as it was: stopped by the admin, or in
// crashloop for the host's own reason, with a line of its own in the journal (§11.4, §11.5).
func TestUndoStart(t *testing.T) {
	for state, reason := range map[v3auth.InstallState]string{v3auth.InstallStopped: "admin", v3auth.InstallCrashloop: "restarts"} {
		w := newGrantWorld(t)
		exec(t, w.st, `UPDATE addon_installs SET state = $1, state_reason = $2`, string(state), reason)
		was := w.card()
		if _, err := w.start(); err != nil {
			t.Fatal(err)
		}
		if !w.undo(w.grants.UndoStart, was) {
			t.Fatalf("%s: not undone", state)
		}
		if got, why := w.state(); got != state || why != reason {
			t.Errorf("%s(%s) after the undoing, want %s(%s)", got, why, state, reason)
		}
		if action, _ := w.lastAudit(); action != "addon.start_undone" {
			t.Errorf("the journal ends with %s", action)
		}
		if w.undo(w.grants.UndoStart, was) {
			t.Errorf("%s: undone twice", state)
		}
	}
}

// A start whose build made its handshake meanwhile went through, and one the admin stopped again is
// his: neither is undone.
func TestUndoStartLeavesWhatMovedOn(t *testing.T) {
	w := newGrantWorld(t)
	w.stop()
	was := w.card()
	if _, err := w.start(); err != nil {
		t.Fatal(err)
	}
	w.run(2, worldBuild)
	s := w.session(2)
	if w.undo(w.grants.UndoStart, was) {
		t.Error("a build that runs was stopped")
	}
	if _, err := w.authenticate(s.Token); err != nil {
		t.Errorf("its token: %v", err)
	}
	if err := w.tx(func(q *db.Queries) error { _, err := w.grants.Remove(context.Background(), q, worldIID, 1); return err }); err != nil {
		t.Fatal(err)
	}
	if w.undo(w.grants.UndoStart, was) || w.undo(w.grants.UndoResume, was) {
		t.Error("a removed installation came back")
	}
}

// A resume the host did not take leaves both slots suspended for their reasons and since when they
// were, and nothing of the installation is let in.
func TestUndoResume(t *testing.T) {
	w := newGrantWorld(t)
	w.approve(v3auth.SlotNext, "sha256:next", addManifest(t, w.st, worldRef, "1.5.0"), readAll())
	w.suspend(v3auth.SuspendAdmin)
	exec(t, w.st, `UPDATE addon_grants_v3 SET suspend_reason = 'emergency_stop' WHERE slot = 'next'`)
	was := w.card()
	w.wait(time.Hour)
	if w.resume() == nil {
		t.Fatal("nothing to run")
	}
	if !w.undo(w.grants.UndoResume, was) {
		t.Fatal("not undone")
	}
	if state, why := w.state(); state != v3auth.InstallSuspended || why != "admin" {
		t.Errorf("%s(%s)", state, why)
	}
	slots := w.slots()
	for slot, reason := range map[v3auth.GrantSlot]string{v3auth.SlotCurrent: "admin", v3auth.SlotNext: "emergency_stop"} {
		if g := slots[slot]; g.State != "suspended" || g.SuspendReason != reason || g.SuspendedAt.Int64 != worldStart.Unix() {
			t.Errorf("%s: %s(%s) at %d", slot, g.State, g.SuspendReason, g.SuspendedAt.Int64)
		}
	}
	if action, details := w.lastAudit(); action != "addon.resume_undone" || details["reason"] != "admin" {
		t.Errorf("the journal ends with %s %v", action, details)
	}
	w.resume() // and it resumes again
}

// An undone resume touches neither a slot that was active before it nor an update approved since.
func TestUndoResumeLeavesOtherApprovals(t *testing.T) {
	w := newGrantWorld(t)
	w.suspend(v3auth.SuspendAdmin)
	w.approve(v3auth.SlotNext, "sha256:next", addManifest(t, w.st, worldRef, "1.5.0"), readAll()) // over the suspension
	was := w.card()
	w.resume()
	w.approve(v3auth.SlotNext, "sha256:later", addManifest(t, w.st, worldRef, "1.6.0"), addonauth.Grant{})
	if !w.undo(w.grants.UndoResume, was) {
		t.Fatal("not undone")
	}
	if slots := w.slots(); slots[v3auth.SlotCurrent].State != "suspended" || slots[v3auth.SlotNext].State != "active" {
		t.Errorf("current %s, next %s", slots[v3auth.SlotCurrent].State, slots[v3auth.SlotNext].State)
	}
}
