package feed_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"mikan/internal/panel/events"
	"mikan/internal/panel/events/feed"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
)

// An event for one installation of protocol v3 is kept as its own, and the feed that the addons of
// protocol 2, by pull and by push, and the webhooks read has nothing of it.
func TestEmitTo(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.DB.ExecContext(ctx, `INSERT INTO addon_manifests (sha256, body, sig, ref, version, publisher_fp, created_at)
		SELECT encode(sha256(b), 'hex'), b, decode(repeat('00', 64), 'hex'), 'acme/subs', '1.0.0', 'SHA256:PqOVfzoFnkE4HpsV5mo2LZj1EAu570Lcy7azAEQ0FqQ', 1
		FROM convert_to('subs', 'UTF8') AS b;
		INSERT INTO addon_installs (iid, ref, publisher_fp, tier, protocol, version, digest, state, source_kind, manifest_sha256, created_at, updated_at)
		SELECT 'subs', m.ref, m.publisher_fp, 'community', 3, '1.0.0', 'sha256:build', 'running', 'registry', m.sha256, 1, 1 FROM addon_manifests m`); err != nil {
		t.Fatal(err)
	}
	if err := st.Tx(ctx, func(q *db.Queries) error {
		return feed.EmitTo(ctx, q, "subs", time.Unix(1, 0), events.TransferConfirmed, 0, 555, struct{}{}, "transfer:1")
	}); err != nil {
		t.Fatal(err)
	}
	var iid string
	if err := st.DB.QueryRowContext(ctx, `SELECT iid FROM addon_events WHERE type = 'account.transfer.confirmed' AND tg_id = 555 AND data = '{}'`).Scan(&iid); err != nil || iid != "subs" {
		t.Errorf("the event is for %q, %v", iid, err)
	}
	if evs, err := st.Q.ListAddonEvents(ctx, db.ListAddonEventsParams{Types: []string{}, Lim: 100}); err != nil || len(evs) != 0 {
		t.Errorf("every reader gets %+v, %v", evs, err)
	}
}

// An event written on a transaction that rolls back is never told, and one written twice
// under the same key is told once.
func TestEmitIsPartOfTheTransaction(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	now := time.Unix(1_800_000_000, 0)
	count := func() int {
		evs, err := st.Q.ListAddonEvents(ctx, db.ListAddonEventsParams{Types: []string{}, Lim: 100})
		if err != nil {
			t.Fatal(err)
		}
		return len(evs)
	}
	boom := errors.New("boom")
	err = st.Tx(ctx, func(q *db.Queries) error {
		if err := feed.Emit(ctx, q, now, events.UserCreated, 1, 0, events.User{Source: "admin"}, "user.created:1"); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) || count() != 0 {
		t.Fatalf("a rolled back transaction told %d events (%v)", count(), err)
	}
	// The key of the rolled back one is free: the retry tells it.
	for range 2 {
		if err := st.Tx(ctx, func(q *db.Queries) error {
			return feed.Emit(ctx, q, now, events.UserCreated, 1, 0, events.User{Source: "admin"}, "user.created:1")
		}); err != nil {
			t.Fatal(err)
		}
	}
	if count() != 1 {
		t.Fatalf("%d events after a retry", count())
	}
}
