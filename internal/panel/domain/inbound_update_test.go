package domain

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
)

// A serialization failure on the last read of Update's transaction runs the transaction again
// on the row the checks ran on, never on what the failed read left: a patch of the node's
// side writes its own fields and leaves the rest, the automatic moves included.
func TestUpdateRetriedAfterItsLastReadWritesThePatchAlone(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, s := inbounds(t, &now, nil)
	ctx := context.Background()
	pool, err := st.Q.CreateTrafficPool(ctx, db.CreateTrafficPoolParams{Name: "WL", CreatedAt: now.Unix()})
	if err != nil {
		t.Fatal(err)
	}
	x := find(t, s, 1, "vless-xhttp")
	if _, x, err = s.Update(ctx, x.ID, InboundPatch{AutoPort: ptr(true), AutoSNI: ptr(true)}); err != nil {
		t.Fatal(err)
	}

	var wrote, failed bool
	faulty, err := storetest.WithFault(ctx, st, func(query string) error {
		switch {
		case strings.HasPrefix(query, "-- name: SetInbound"):
			wrote = true
		case wrote && !failed && strings.HasPrefix(query, "-- name: GetInbound :"):
			failed = true
			return &pgconn.PgError{Code: "40001", Message: "could not serialize access due to read/write dependencies among transactions"}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer faulty.Close()
	_, next, err := NewInbounds(faulty, nil, func() time.Time { return now }).Update(ctx, x.ID, InboundPatch{AutoSNI: ptr(false), PoolID: &pool.ID})
	if err != nil {
		t.Fatal(err)
	}
	if !failed || faulty.Conflicts() != 1 {
		t.Fatalf("the last read failed: %v, retries: %d", failed, faulty.Conflicts())
	}
	want := x
	want.AutoSni, want.PoolID = 0, sql.NullInt64{Int64: pool.ID, Valid: true}
	after, err := st.Q.GetInbound(ctx, x.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after != want || next != want {
		t.Fatalf("saved:\n%+v\nreturned:\n%+v\nwant:\n%+v", after, next, want)
	}
}

// A write of Update's transaction that fails is Update's error, with no rows, and the writes
// before it go with the transaction.
func TestUpdateFailingToWriteWritesNothing(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, s := inbounds(t, &now, nil)
	ctx := context.Background()
	pool, err := st.Q.CreateTrafficPool(ctx, db.CreateTrafficPoolParams{Name: "WL", CreatedAt: now.Unix()})
	if err != nil {
		t.Fatal(err)
	}
	x := find(t, s, 1, "vless-xhttp")
	broken := errors.New("the database fails")
	faulty, err := storetest.WithFault(ctx, st, func(query string) error {
		if strings.HasPrefix(query, "-- name: SetInboundTags ") {
			return broken
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer faulty.Close()
	prev, next, err := NewInbounds(faulty, nil, func() time.Time { return now }).Update(ctx, x.ID, InboundPatch{PoolID: &pool.ID, Tags: &[]string{"vip"}})
	if !errors.Is(err, broken) || prev != (db.Inbound{}) || next != (db.Inbound{}) {
		t.Fatalf("a failed write: %+v %+v %v", prev, next, err)
	}
	if after, err := st.Q.GetInbound(ctx, x.ID); err != nil || after != x {
		t.Fatalf("the failed update wrote:\n%+v\nwant:\n%+v", after, x)
	}
}
