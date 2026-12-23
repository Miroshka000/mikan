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

var keysAt = time.Unix(1_800_000_000, 0)

func keyed(iid, key, request string, at time.Time) v3auth.IdempotencyRecord {
	return v3auth.IdempotencyRecord{IID: iid, Key: key, RequestSHA256: hashOf(request), CreatedAt: at}
}

// inTx runs fn in one transaction of st and fails the test on its error.
func inTx(ctx context.Context, t *testing.T, st *store.Store, fn func(q *db.Queries) error) {
	t.Helper()
	if err := st.Tx(ctx, fn); err != nil {
		t.Fatal(err)
	}
}

// keyWorld is the store of keys with the installations subs and other.
type keyWorld struct {
	t    *testing.T
	st   *store.Store
	keys *Idempotency
}

func newKeyWorld(t *testing.T) *keyWorld {
	t.Helper()
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	addInstall(t, st, "other", 3)
	return &keyWorld{t: t, st: st, keys: NewIdempotency(st.Q)}
}

func (w *keyWorld) reserve(rec v3auth.IdempotencyRecord) (taken bool) {
	w.t.Helper()
	inTx(context.Background(), w.t, w.st, func(q *db.Queries) error {
		var err error
		taken, err = w.keys.Reserve(context.Background(), q, rec)
		return err
	})
	return taken
}

func (w *keyWorld) finish(iid, key string, status int, body string) error {
	return w.st.Tx(context.Background(), func(q *db.Queries) error {
		return w.keys.Finish(context.Background(), q, iid, key, status, []byte(body))
	})
}

func (w *keyWorld) stored(iid, key string, now time.Time) (rec v3auth.IdempotencyRecord, ok bool) {
	w.t.Helper()
	inTx(context.Background(), w.t, w.st, func(q *db.Queries) error {
		var err error
		rec, ok, err = w.keys.Stored(context.Background(), q, iid, key, now)
		return err
	})
	return rec, ok
}

// The key is taken with the action and says that its answer is lost until it is kept; then it
// gives that answer, and nothing takes the key or replaces the answer while it lives.
func TestIdempotencyKeepsTheFirstAnswer(t *testing.T) {
	w := newKeyWorld(t)
	if !w.reserve(keyed("subs", "k", "body-a", keysAt)) {
		t.Fatal("a free key is not taken")
	}
	if rec, ok := w.stored("subs", "k", keysAt); !ok || rec.Status != v3auth.AnswerLost || rec.RequestSHA256 != hashOf("body-a") {
		t.Fatalf("before the answer: %+v, %v", rec, ok)
	}
	if err := w.finish("subs", "k", 422, "{}"); err == nil {
		t.Fatal("a 422 was kept")
	}
	if err := w.finish("subs", "k", 201, `{"id":7}`); err != nil {
		t.Fatal(err)
	}
	if w.reserve(keyed("subs", "k", "body-b", keysAt.Add(time.Hour))) {
		t.Error("a live key is taken again")
	}
	if err := w.finish("subs", "k", 200, "another"); !errors.Is(err, errKeyGone) {
		t.Errorf("a second answer: %v", err)
	}
	rec, ok := w.stored("subs", "k", keysAt.Add(time.Hour))
	if !ok || rec.Status != 201 || !bytes.Equal(rec.Body, []byte(`{"id":7}`)) || rec.RequestSHA256 != hashOf("body-a") {
		t.Errorf("the answer: %+v, %v", rec, ok)
	}
	if _, ok := w.stored("other", "k", keysAt); ok {
		t.Error("another installation sees the answer")
	}
}

// A key past its term is free though the sweep has not come yet, the answer it had gone.
func TestIdempotencyKeyIsFreeAfterItsTerm(t *testing.T) {
	w := newKeyWorld(t)
	w.reserve(keyed("subs", "k", "body-a", keysAt))
	if err := w.finish("subs", "k", 200, "old"); err != nil {
		t.Fatal(err)
	}
	later := keysAt.Add(v3auth.IdempotencyTTL)
	if _, ok := w.stored("subs", "k", later); ok {
		t.Fatal("the answer outlives its term")
	}
	if !w.reserve(keyed("subs", "k", "body-b", later)) {
		t.Fatal("a key past its term is not taken")
	}
	if rec, ok := w.stored("subs", "k", later); !ok || rec.Status != v3auth.AnswerLost || len(rec.Body) != 0 || rec.RequestSHA256 != hashOf("body-b") {
		t.Errorf("taken again: %+v, %v", rec, ok)
	}
}

// evt:<event id>:<n> lives eight days when the installation got that event, a day otherwise: a
// key of a made-up event keeps nothing longer (§6.7). An event it got before its cursor began anew
// still opens its object, so its key lives as long.
func TestIdempotencyTermOfAnEventsKey(t *testing.T) {
	w := newKeyWorld(t)
	exec(t, w.st, `INSERT INTO addon_event_cursors (iid, floor_id, acked_id, delivered_id, updated_at) VALUES ('subs', 10, 15, 20, 1), ('other', 0, 0, 0, 1)`)
	exec(t, w.st, `INSERT INTO addon_events (id, type, data, created_at) OVERRIDING SYSTEM VALUE VALUES (5, 'payment.paid', '{}', 1)`)
	exec(t, w.st, `INSERT INTO addon_event_deliveries (iid, event_id, scope, at) VALUES ('subs', 5, 'events.payments:read', 1)`)
	for _, c := range []struct {
		iid, key string
		want     time.Duration
	}{
		{"subs", "evt:20:0", v3auth.EventIdempotencyTTL},
		{"subs", "evt:11:3", v3auth.EventIdempotencyTTL},
		{"subs", "evt:5:0", v3auth.EventIdempotencyTTL}, // got before the cursor began anew
		{"subs", "evt:10:0", v3auth.IdempotencyTTL},     // before the installation's first
		{"subs", "evt:21:0", v3auth.IdempotencyTTL},     // yet to come
		{"subs", "evt:abc:0", v3auth.IdempotencyTTL},
		{"subs", "evt:020:0", v3auth.IdempotencyTTL}, // no id as the panel gives it
		{"subs", "evt:20", v3auth.IdempotencyTTL},
		{"subs", "evt:20:x", v3auth.IdempotencyTTL},
		{"subs", "job:20:0", v3auth.IdempotencyTTL},
		{"other", "evt:20:0", v3auth.IdempotencyTTL}, // another's event
		{"other", "evt:5:0", v3auth.IdempotencyTTL},
	} {
		w.reserve(keyed(c.iid, c.key, "body", keysAt))
		if rec, ok := w.stored(c.iid, c.key, keysAt); !ok || rec.ExpiresAt.Sub(keysAt) != c.want {
			t.Errorf("%s of %s: lives %v, want %v", c.key, c.iid, rec.ExpiresAt.Sub(keysAt), c.want)
		}
	}
}

// An action taken back frees its key; one whose answer is kept stands.
func TestIdempotencyRelease(t *testing.T) {
	w := newKeyWorld(t)
	for _, key := range []string{"undone", "answered"} {
		w.reserve(keyed("subs", key, "body", keysAt))
	}
	if err := w.finish("subs", "answered", 204, ""); err != nil {
		t.Fatal(err)
	}
	inTx(context.Background(), t, w.st, func(q *db.Queries) error {
		return errors.Join(w.keys.Release(context.Background(), q, "subs", "undone"), w.keys.Release(context.Background(), q, "subs", "answered"))
	})
	if _, ok := w.stored("subs", "undone", keysAt); ok {
		t.Error("the key of an action taken back is not free")
	}
	if rec, ok := w.stored("subs", "answered", keysAt); !ok || rec.Status != 204 {
		t.Errorf("the key of an answered action: %+v, %v", rec, ok)
	}
}

func TestIdempotencyKeptBytes(t *testing.T) {
	w := newKeyWorld(t)
	for iid, body := range map[string]string{"subs": "12345", "other": "123"} {
		for _, key := range []string{"a", "b"} {
			w.reserve(keyed(iid, key, "body", keysAt))
			if err := w.finish(iid, key, 200, body); err != nil {
				t.Fatal(err)
			}
		}
	}
	for iid, want := range map[string]int64{"subs": 10, "other": 6, "nobody": 0} {
		if n, err := w.keys.KeptBytes(context.Background(), iid); err != nil || n != want {
			t.Errorf("%s: %d bytes, %v, want %d", iid, n, err, want)
		}
	}
}

// The key is taken if and only if the action happens.
func TestIdempotencyRollsBackWithTheAction(t *testing.T) {
	w := newKeyWorld(t)
	ctx := context.Background()
	err := w.st.Tx(ctx, func(q *db.Queries) error {
		if _, err := w.keys.Reserve(ctx, q, keyed("subs", "k", "body", keysAt)); err != nil {
			return err
		}
		return context.Canceled
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if _, ok := w.stored("subs", "k", keysAt); ok {
		t.Fatal("the key of an action rolled back is taken")
	}
}
