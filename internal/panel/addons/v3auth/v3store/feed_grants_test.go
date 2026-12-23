package v3store

import (
	"context"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/events"
	"mikan/internal/panel/events/feed"
	"mikan/internal/panel/store/db"
)

// eventGrant is a grant that reads the payments of everyone and subscribes to them; without
// scopes it subscribes still, and reads nothing.
func eventGrant(digest, manifest string, scopes ...string) v3auth.GrantRecord {
	g := v3auth.GrantRecord{Digest: digest, ManifestSHA256: manifest, ConsentSHA256: strings.Repeat("c", 64), Permissions: readAll(),
		Events: []string{events.PaymentPaid, events.UserCreated}}
	for _, scope := range scopes {
		g.Permissions[scope] = addonauth.Permission{Objects: []addonauth.Selector{addonauth.SelectorAll}}
	}
	return g
}

// approveGrant approves g in slot for the world's installation.
func (w *grantWorld) approveGrant(slot v3auth.GrantSlot, g v3auth.GrantRecord) {
	w.t.Helper()
	if err := w.tx(func(q *db.Queries) error {
		_, err := w.grants.Approve(context.Background(), q, v3auth.Approval{IID: worldIID, Slot: slot, Grant: g})
		return err
	}); err != nil {
		w.t.Fatalf("approve %s: %v", slot, err)
	}
}

// emitPaid writes an event and gives its id.
func (w *grantWorld) emitPaid() int64 {
	w.t.Helper()
	if err := w.tx(func(q *db.Queries) error {
		return feed.Emit(context.Background(), q, w.clock(), events.PaymentPaid, 0, 1, events.Payment{}, "")
	}); err != nil {
		w.t.Fatal(err)
	}
	return int64(countRows(w.t, w.st, `SELECT max(id) FROM addon_events`))
}

// cursorAt is where the event cursor of the world's installation stands, -1 without one.
func (w *grantWorld) cursorAt() int64 {
	w.t.Helper()
	return int64(countRows(w.t, w.st, `SELECT COALESCE((SELECT acked_id FROM addon_event_cursors WHERE iid = $1), -1)`, worldIID))
}

func (w *grantWorld) wantCursor(when string, want int64) {
	w.t.Helper()
	if got := w.cursorAt(); got != want {
		w.t.Fatalf("%s the cursor is at %d, want %d", when, got, want)
	}
}

// The cursor starts at the end of the feed when the admin gives the installation its first
// events: those before are not its. As long as its grant gives some, no change of the grant moves
// the cursor, and a grant that gave none for a while starts it anew.
func TestTheEventCursorStartsWithTheFirstEvents(t *testing.T) {
	const payments, users = "events.payments:read", "events.users:read"
	w := newGrantWorld(t)
	manifest := addManifest(t, w.st, worldRef, "1.4.0")
	w.emitPaid()
	w.wantCursor("with a grant of no events", -1)
	w.approveGrant(v3auth.SlotCurrent, eventGrant(worldBuild, manifest))
	w.wantCursor("with events subscribed to and none given", -1)

	change := func(raise bool, scopes ...string) {
		t.Helper()
		permissions := eventGrant("", "", scopes...).Permissions
		if _, err := w.change(raise, w.slots()[v3auth.SlotCurrent].Rev, permissions); err != nil {
			t.Fatal(err)
		}
	}
	start := w.emitPaid()
	change(true, payments)
	w.wantCursor("once the admin gives the payments", start)
	w.emitPaid()
	change(true, payments, users)
	w.wantCursor("with one more group", start)
	w.approveGrant(v3auth.SlotCurrent, eventGrant(worldBuild, manifest, payments))
	w.wantCursor("with the build approved again", start)
	w.suspend(v3auth.SuspendAdmin)
	w.resume()
	w.wantCursor("after a suspension", start)
	change(false)
	w.wantCursor("with every event taken away", start)
	again := w.emitPaid()
	change(true, users)
	w.wantCursor("once the admin gives events again", again)
}

// An update brings the first events at the handshake that puts its grant into force, not at its
// approval; one of a build that read some already leaves the cursor be.
func TestTheEventCursorOfAnUpdate(t *testing.T) {
	const payments = "events.payments:read"
	w := newGrantWorld(t)
	next := addManifest(t, w.st, worldRef, "1.5.0")
	w.approveGrant(v3auth.SlotNext, eventGrant("sha256:next", next, payments))
	w.wantCursor("with the update approved", -1)
	start := w.emitPaid()
	w.run(2, "sha256:next")
	w.session(2)
	w.wantCursor("once the update runs", start)

	later := addManifest(t, w.st, worldRef, "1.6.0")
	w.approveGrant(v3auth.SlotNext, eventGrant("sha256:later", later, payments, "events.users:read"))
	w.emitPaid()
	w.run(3, "sha256:later")
	w.session(3)
	w.wantCursor("once the next update runs", start)
}

// A new installation starts at the end of the feed, and one that takes its removed row back too.
func TestTheEventCursorOfANewInstallation(t *testing.T) {
	w := newGrantWorld(t)
	manifest := addManifest(t, w.st, worldRef, "1.4.0")
	install := func() int64 {
		t.Helper()
		exec(t, w.st, `DELETE FROM addon_grants_v3 WHERE iid = $1`, worldIID)
		exec(t, w.st, `UPDATE addon_installs SET state = 'installing', removed_at = NULL WHERE iid = $1`, worldIID)
		end := w.emitPaid()
		w.approveGrant(v3auth.SlotCurrent, eventGrant(worldBuild, manifest, "events.payments:read"))
		return end
	}
	w.wantCursor("after the installation", install())
	if err := w.tx(func(q *db.Queries) error {
		_, err := w.grants.Remove(context.Background(), q, worldIID, 1)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	w.wantCursor("after the removal", -1)
	w.wantCursor("after the installation of the same pair", install())
}
