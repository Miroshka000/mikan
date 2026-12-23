package v3store

import (
	"context"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

// Both slots lose the bot, and ReturnHolder gives it back to those that are as they were left: a
// suspension that came meanwhile stays, and an approval since keeps its own scopes.
func TestDropAndReturnHolder(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		meanwhile func(w *grantWorld, manifest string)
		returned  bool
		holds     bool
		state     v3auth.GrantState
	}{
		"nothing": {func(*grantWorld, string) {}, true, true, v3auth.GrantActive},
		"suspended": {func(w *grantWorld, _ string) {
			if err := w.tx(func(q *db.Queries) error {
				_, err := w.grants.Suspend(ctx, q, worldIID, v3auth.SuspendAdmin, 1)
				return err
			}); err != nil {
				w.t.Fatal(err)
			}
		}, true, true, v3auth.GrantSuspended},
		"approved anew": {func(w *grantWorld, manifest string) {
			exec(w.t, w.st, `DELETE FROM addon_grants_v3 WHERE slot = 'next'`)
			w.approve(v3auth.SlotCurrent, worldBuild, manifest, readAll())
		}, false, false, v3auth.GrantActive},
		"removed": {func(w *grantWorld, _ string) {
			if err := w.tx(func(q *db.Queries) error {
				_, err := w.grants.Remove(ctx, q, worldIID, 1)
				return err
			}); err != nil {
				w.t.Fatal(err)
			}
		}, false, false, ""},
	} {
		t.Run(name, func(t *testing.T) {
			w := newGrantWorld(t)
			manifest := addManifest(t, w.st, worldRef, "1.4.0")
			w.approve(v3auth.SlotCurrent, worldBuild, manifest, holderGrant())
			w.approve(v3auth.SlotNext, "sha256:next", addManifest(t, w.st, worldRef, "1.5.0"), holderGrant())
			holding := func() int {
				return countRows(t, w.st, `SELECT count(*) FROM addon_grants_v3 WHERE permissions ? 'bot:holder'`)
			}
			var lost *LostHolder
			if err := w.tx(func(q *db.Queries) (err error) { lost, err = w.grants.DropHolder(ctx, q, "another", 1); return err }); err != nil {
				t.Fatal(err)
			}
			if lost == nil || lost.IID != worldIID || holding() != 0 {
				t.Fatalf("lost %+v, %d slots hold the bot", lost, holding())
			}
			if n := countRows(t, w.st, `SELECT count(*) FROM addon_grants_v3 WHERE permissions ? 'users:read'`); n != 2 {
				t.Errorf("%d slots hold the rest", n)
			}
			c.meanwhile(w, manifest)
			var returned bool
			if err := w.tx(func(q *db.Queries) (err error) { returned, err = w.grants.ReturnHolder(ctx, q, lost, 1); return err }); err != nil {
				t.Fatal(err)
			}
			if returned != c.returned || (holding() == 2) != c.holds {
				t.Errorf("returned %v, %d slots hold the bot", returned, holding())
			}
			if c.state != "" && countRows(t, w.st, `SELECT count(*) FROM addon_grants_v3 WHERE slot = 'current' AND state = $1`, string(c.state)) != 1 {
				t.Errorf("the grant is not %s", c.state)
			}
		})
	}
}

// TakeHolder never makes a second holder.
func TestTakeHolderWhileAnotherHolds(t *testing.T) {
	w := newGrantWorld(t)
	w.approve(v3auth.SlotCurrent, worldBuild, addManifest(t, w.st, worldRef, "1.4.0"), holderGrant())
	addInstall(t, w.st, "second", 3)
	err := w.tx(func(q *db.Queries) error {
		return w.grants.TakeHolder(context.Background(), q, "second", v3auth.Change{Permissions: addonauth.Grant{"bot:holder": {}}, Told: []string{"+bot:holder"}})
	})
	if err == nil || countRows(t, w.st, `SELECT count(*) FROM addon_grants_v3 WHERE permissions ? 'bot:holder'`) != 1 {
		t.Errorf("taken with %v", err)
	}
}

// What was held by a developer mode the admin has ended since comes back with no return of the bot.
func TestReturnHolderAfterTheDevMode(t *testing.T) {
	w := newDevWorld(t)
	w.devMode(1)
	w.approveInDevMode()
	exec(t, w.st, `UPDATE addon_grants_v3 SET permissions = permissions || '{"bot:holder": {}}'`)
	var lost *LostHolder
	if err := w.tx(func(q *db.Queries) (err error) {
		lost, err = w.grants.DropHolder(context.Background(), q, "another", 1)
		return err
	}); err != nil || lost == nil {
		t.Fatalf("lost %+v, %v", lost, err)
	}
	w.turnOff(1)
	var returned bool
	if err := w.tx(func(q *db.Queries) (err error) {
		returned, err = w.grants.ReturnHolder(context.Background(), q, lost, 1)
		return err
	}); err != nil || returned {
		t.Errorf("returned %v, %v", returned, err)
	}
}
