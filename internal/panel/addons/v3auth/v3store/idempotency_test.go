package v3store

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

func answer(iid, key, request string, at time.Time) v3auth.IdempotencyRecord {
	return v3auth.IdempotencyRecord{
		IID: iid, Key: key, RequestSHA256: hashOf(request), Status: 201, Body: []byte(`{"id":7}`),
		CreatedAt: at, ExpiresAt: at.Add(v3auth.IdempotencyTTL),
	}
}

// inTx runs fn in one transaction of st and fails the test on its error.
func inTx(ctx context.Context, t *testing.T, st *store.Store, fn func(q *db.Queries) error) {
	t.Helper()
	if err := st.Tx(ctx, fn); err != nil {
		t.Fatal(err)
	}
}

func TestIdempotencyReplaysTheFirstAnswer(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	addInstall(t, st, "other", 3)
	ctx := context.Background()
	at := time.Unix(1_800_000_000, 0)
	var keys Idempotency
	inTx(ctx, t, st, func(q *db.Queries) error { return keys.Save(ctx, q, answer("subs", "evt:9:1", "body-a", at)) })

	inTx(ctx, t, st, func(q *db.Queries) error {
		rec, ok, err := keys.Stored(ctx, q, "subs", "evt:9:1", at.Add(time.Hour))
		if err != nil || !ok {
			t.Fatalf("stored = %v, %v", ok, err)
		}
		if rec.Status != 201 || !bytes.Equal(rec.Body, []byte(`{"id":7}`)) || rec.RequestSHA256 != hashOf("body-a") {
			t.Fatalf("record = %+v", rec)
		}
		// The same key with another body cannot replace the answer: the caller sees the
		// hash it must compare, and a save over it is refused.
		if err := keys.Save(ctx, q, answer("subs", "evt:9:1", "body-b", at.Add(time.Hour))); !errors.Is(err, ErrKeyTaken) {
			t.Fatalf("save over a live answer: err = %v, want ErrKeyTaken", err)
		}
		_, ok, err = keys.Stored(ctx, q, "other", "evt:9:1", at)
		if err != nil || ok {
			t.Fatalf("another installation sees the answer: %v, %v", ok, err)
		}
		return nil
	})
}

func TestIdempotencyKeyIsFreeAfterExpiry(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	ctx := context.Background()
	at := time.Unix(1_800_000_000, 0)
	later := at.Add(v3auth.IdempotencyTTL)
	var keys Idempotency
	inTx(ctx, t, st, func(q *db.Queries) error { return keys.Save(ctx, q, answer("subs", "k", "body-a", at)) })
	inTx(ctx, t, st, func(q *db.Queries) error {
		if _, ok, err := keys.Stored(ctx, q, "subs", "k", later); err != nil || ok {
			t.Fatalf("expired answer: %v, %v", ok, err)
		}
		return keys.Save(ctx, q, answer("subs", "k", "body-b", later))
	})
	inTx(ctx, t, st, func(q *db.Queries) error {
		rec, ok, err := keys.Stored(ctx, q, "subs", "k", later)
		if err != nil || !ok || rec.RequestSHA256 != hashOf("body-b") {
			t.Fatalf("new answer = %+v, %v, %v", rec, ok, err)
		}
		return nil
	})
}

// Only the answer of an action that happened is kept: a refusal is no answer of the key.
func TestIdempotencyKeepsSuccessesOnly(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	ctx := context.Background()
	at := time.Unix(1_800_000_000, 0)
	var keys Idempotency
	refusal := answer("subs", "k", "body", at)
	refusal.Status = 422
	err := st.Tx(ctx, func(q *db.Queries) error { return keys.Save(ctx, q, refusal) })
	if err == nil {
		t.Fatal("a 422 was kept")
	}
	inTx(ctx, t, st, func(q *db.Queries) error {
		if _, ok, err := keys.Stored(ctx, q, "subs", "k", at); err != nil || ok {
			t.Fatalf("answer of a refusal: %v, %v", ok, err)
		}
		return nil
	})
}

// The answer is kept if and only if the action is.
func TestIdempotencyRollsBackWithTheAction(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	ctx := context.Background()
	var keys Idempotency
	err := st.Tx(ctx, func(q *db.Queries) error {
		if err := keys.Save(ctx, q, answer("subs", "k", "body", time.Unix(1_800_000_000, 0))); err != nil {
			return err
		}
		return context.Canceled
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	inTx(ctx, t, st, func(q *db.Queries) error {
		if _, ok, err := keys.Stored(ctx, q, "subs", "k", time.Unix(1_800_000_000, 0)); err != nil || ok {
			t.Fatalf("answer of a rolled back action: %v, %v", ok, err)
		}
		return nil
	})
}
