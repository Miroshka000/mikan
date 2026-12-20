package v3store

import (
	"context"
	"database/sql"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3authtest"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// lockWait bounds how long a test waits for a session to queue behind a lock.
const lockWait = 10 * time.Second

// A change that commits while a handshake waits for the lock of the installation's row ends
// the handshake (§4.9, §5.2): the handshake checked the installation before its transaction,
// so only its check under the lock (Exchange inside IssueAccess) sees the change, and no token
// is issued past a suspension, a stop or a removal.
func TestHandshakeWaitsForAChange(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(ctx context.Context, g *Grants, q *db.Queries) error
		status int
		code   addonauth.Code
	}{
		{"a suspension", func(ctx context.Context, g *Grants, q *db.Queries) error {
			_, err := g.Suspend(ctx, q, worldIID, v3auth.SuspendAdmin, 0)
			return err
		}, http.StatusForbidden, addonauth.CodeGrantSuspended},
		{"a stop", func(ctx context.Context, g *Grants, q *db.Queries) error {
			_, err := g.Stop(ctx, q, worldIID, 0)
			return err
		}, http.StatusUnauthorized, addonauth.CodeBootstrapInvalid},
		{"a removal", func(ctx context.Context, g *Grants, q *db.Queries) error {
			_, err := g.Remove(ctx, q, worldIID, 0)
			return err
		}, http.StatusForbidden, addonauth.CodeNotApproved},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newGrantWorld(t)
			ctx := context.Background()
			tx := beginSerializable(t, w.st)
			if err := c.change(ctx, w.grants, w.st.Q.WithTx(tx)); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() {
				_, err := w.handshake(1)
				done <- err
			}()
			waitBlocked(t, w.st, tx, done)
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			v3authtest.WantRefusal(t, <-done, c.status, c.code)
			if n := countRows(t, w.st, `SELECT count(*) FROM addon_tokens WHERE iid = $1`, worldIID); n != 0 {
				t.Errorf("%d tokens after %s", n, c.name)
			}
		})
	}
}

// A handshake that holds the lock when a suspension comes commits its token first; the
// suspension waits for the lock and drops the token (§4.9): none outlives a suspension that
// committed after it.
func TestSuspensionWaitsForAHandshake(t *testing.T) {
	w := newGrantWorld(t)
	ctx := context.Background()
	inst, err := NewInstalls(w.st.Q, w.host).InstallByBootstrap(ctx, hashOf(worldBootstrap(1)))
	if err != nil {
		t.Fatal(err)
	}
	tx := beginSerializable(t, w.st)
	q := w.st.Q.WithTx(tx)
	if _, err := w.grants.Exchange(ctx, q, inst, worldStart); err != nil {
		t.Fatal(err)
	}
	if err := q.InsertAddonToken(ctx, db.InsertAddonTokenParams{Hash: strings.Repeat("e", 64), Iid: worldIID, Epoch: 1,
		Digest: worldBuild, Addr: bridgeAddr.String(), CreatedAt: worldStart.Unix(), ExpiresAt: worldStart.Add(time.Hour).Unix()}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	var suspended v3auth.Suspension
	go func() {
		done <- w.st.Tx(ctx, func(q *db.Queries) error {
			var err error
			suspended, err = w.grants.Suspend(ctx, q, worldIID, v3auth.SuspendAdmin, 0)
			return err
		})
	}()
	waitBlocked(t, w.st, tx, done)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, w.st, `SELECT count(*) FROM addon_tokens WHERE iid = $1`, worldIID); n != 0 || suspended.Tokens != 1 {
		t.Fatalf("%d tokens left, %d dropped", n, suspended.Tokens)
	}
}

// A verdict on the build before that comes while the update's handshake holds the lock reads the
// slots once it gets the lock (§2.7): it finds the update in force and changes nothing, rather
// than suspending the build that took over.
func TestVerdictWaitsForTheTakeover(t *testing.T) {
	w := newGrantWorld(t)
	w.approve(v3auth.SlotNext, "sha256:next", addManifest(t, w.st, worldRef, "1.5.0"), readAll())
	w.run(2, "sha256:next")
	ctx := context.Background()
	inst, err := NewInstalls(w.st.Q, w.host).InstallByBootstrap(ctx, hashOf(worldBootstrap(2)))
	if err != nil {
		t.Fatal(err)
	}
	tx := beginSerializable(t, w.st)
	if _, err := w.grants.Exchange(ctx, w.st.Q.WithTx(tx), inst, worldStart); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	var judged v3auth.Suspension
	go func() {
		done <- w.st.Tx(ctx, func(q *db.Queries) error {
			var err error
			judged, err = w.grants.SuspendBuilds(ctx, q, worldIID, verdictOn(v3auth.SuspendRevoked, "1.4.0"))
			return err
		})
	}()
	waitBlocked(t, w.st, tx, done)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil || judged.Changed {
		t.Fatalf("the verdict after the takeover: %+v, %v", judged, err)
	}
	if g := w.slots()[v3auth.SlotCurrent]; g.Digest != "sha256:next" || g.State != "active" {
		t.Fatalf("the update's grant %+v", g)
	}
}

// The handshake goes by the host's part of the installation it was read with (v3auth.Handshake):
// its token is bound to that epoch, build and address, so a runtime the host moved on to before
// the transaction is the next request's to refuse (epoch_stale), not the handshake's. The store of
// the tests keeps the contract as the database's does, and the runtime it moved on to stays its
// own.
func TestHandshakeGoesByTheRuntimeItWasReadWith(t *testing.T) {
	moved := HostRuntime{Epoch: 2, RunningDigest: "sha256:other", Addr: netip.MustParseAddr("172.31.0.6")}
	t.Run("database", func(t *testing.T) {
		w := newGrantWorld(t)
		ctx := context.Background()
		read, err := NewInstalls(w.st.Q, w.host).InstallByBootstrap(ctx, hashOf(worldBootstrap(1)))
		if err != nil {
			t.Fatal(err)
		}
		w.host.Run(worldIID, moved, hashOf(worldBootstrap(2)), "")
		var got v3auth.Install
		err = w.st.Tx(ctx, func(q *db.Queries) error {
			var err error
			got, err = w.grants.Exchange(ctx, q, read, worldStart)
			return err
		})
		wantHostPart(t, got, err, read)
	})
	t.Run("the store of the tests", func(t *testing.T) {
		ctx := context.Background()
		mem := v3authtest.NewInstalls()
		mem.Put(v3auth.Install{IID: worldIID, Ref: worldRef, Version: "1.4.0", State: v3auth.InstallRunning, Epoch: 1, RunningDigest: worldBuild,
			Addr: bridgeAddr, Grant: &v3auth.GrantRecord{Slot: v3auth.SlotCurrent, Rev: 1, State: v3auth.GrantActive, Digest: worldBuild}})
		mem.SetBootstrap(worldBootstrap(1), worldIID, 1)
		read, err := mem.InstallByBootstrap(ctx, hashOf(worldBootstrap(1)))
		if err != nil {
			t.Fatal(err)
		}
		mem.Update(worldIID, func(i *v3auth.Install) {
			i.Epoch, i.RunningDigest, i.Addr = moved.Epoch, moved.RunningDigest, moved.Addr
		})
		got, err := mem.Exchange(ctx, nil, read, worldStart)
		wantHostPart(t, got, err, read)
		if inst, err := mem.InstallByIID(ctx, worldIID); err != nil || inst.Epoch != moved.Epoch || inst.RunningDigest != moved.RunningDigest ||
			inst.Addr != moved.Addr {
			t.Fatalf("after the handshake the store holds %+v, %v; want the runtime %+v", inst, err, moved)
		}
	})
}

// wantHostPart fails t unless the handshake of read came back with read's host part.
func wantHostPart(t *testing.T, got v3auth.Install, err error, read v3auth.Install) {
	t.Helper()
	if err != nil || got.Epoch != read.Epoch || got.RunningDigest != read.RunningDigest || got.Addr != read.Addr ||
		got.CredentialEpoch != read.CredentialEpoch {
		t.Fatalf("the handshake of %+v: %+v, %v", read, got, err)
	}
}

// beginSerializable opens a transaction as store.Tx runs them, rolled back with the test unless
// it commits.
func beginSerializable(t *testing.T, st *store.Store) *sql.Tx {
	t.Helper()
	tx, err := st.DB.BeginTx(context.Background(), &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback() })
	return tx
}

// waitBlocked waits until another session queues behind a lock tx holds. A session that
// finished instead (done) did not wait for the lock, which is the failure itself.
func waitBlocked(t *testing.T, st *store.Store, tx *sql.Tx, done <-chan error) {
	t.Helper()
	ctx := context.Background()
	var pid int
	if err := tx.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(lockWait)
	for time.Now().Before(deadline) {
		select {
		case err := <-done:
			t.Fatalf("it did not wait for the lock: %v", err)
		default:
		}
		var waiting int
		if err := st.DB.QueryRowContext(ctx, `SELECT count(*) FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid))`, pid).
			Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("nothing waited for the lock in %s", lockWait)
}
