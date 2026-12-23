package v3store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

// errKeyGone is a Finish of a key no action holds without its answer: the installation was
// removed meanwhile, or the answer is there already.
var errKeyGone = errors.New("no action waits for its answer under the key")

// Idempotency is v3auth.IdempotencyStore over addon_idempotency, through the caller's
// transaction.
type Idempotency struct {
	q *db.Queries
}

var _ v3auth.IdempotencyStore = (*Idempotency)(nil)

// NewIdempotency counts the kept answers through q; the rest goes through the transactions of the
// callers.
func NewIdempotency(q *db.Queries) *Idempotency {
	return &Idempotency{q: q}
}

// Stored answers false for an expired answer as for none: the key may be used anew.
func (*Idempotency) Stored(ctx context.Context, q *db.Queries, iid, key string, now time.Time) (v3auth.IdempotencyRecord, bool, error) {
	row, err := q.GetAddonIdempotency(ctx, db.GetAddonIdempotencyParams{Iid: iid, Key: key, Now: now.Unix()})
	if errors.Is(err, sql.ErrNoRows) {
		return v3auth.IdempotencyRecord{}, false, nil
	}
	if err != nil {
		return v3auth.IdempotencyRecord{}, false, fmt.Errorf("v3store: answer of the key of %q: %w", iid, err)
	}
	return v3auth.IdempotencyRecord{
		IID: row.Iid, Key: row.Key, RequestSHA256: row.RequestSha256, Status: int(row.Status), Body: row.Body,
		CreatedAt: time.Unix(row.CreatedAt, 0), ExpiresAt: time.Unix(row.ExpiresAt, 0),
	}, true, nil
}

// Reserve takes a free key, or one past its term that the sweep has not deleted yet. The term is
// v3auth.EventIdempotencyTTL for the key of an event the installation got, which the statement
// itself looks up, and v3auth.IdempotencyTTL for any other.
func (*Idempotency) Reserve(ctx context.Context, q *db.Queries, rec v3auth.IdempotencyRecord) (bool, error) {
	eventID, named := v3auth.EventIDOfKey(rec.Key)
	n, err := q.ReserveAddonIdempotency(ctx, db.ReserveAddonIdempotencyParams{
		Iid: rec.IID, Key: rec.Key, RequestSha256: rec.RequestSHA256, CreatedAt: rec.CreatedAt.Unix(),
		EventID:        sql.NullInt64{Int64: eventID, Valid: named},
		EventExpiresAt: rec.CreatedAt.Add(v3auth.EventIdempotencyTTL).Unix(), ExpiresAt: rec.CreatedAt.Add(v3auth.IdempotencyTTL).Unix(),
	})
	if err != nil {
		return false, fmt.Errorf("v3store: take a key of %q: %w", rec.IID, err)
	}
	return n == 1, nil
}

// Finish implements v3auth.IdempotencyStore. An answer once kept stays.
func (*Idempotency) Finish(ctx context.Context, q *db.Queries, iid, key string, status int, body []byte) error {
	if !v3auth.KeptAnswer(status) {
		return fmt.Errorf("v3store: answer of %q: status %d is not kept", iid, status)
	}
	if body == nil {
		body = []byte{} // an answer without a body is still an answer: the column is NOT NULL
	}
	n, err := q.FinishAddonIdempotency(ctx, db.FinishAddonIdempotencyParams{Iid: iid, Key: key, Status: int32(status), Body: body})
	if err == nil && n == 0 {
		err = errKeyGone
	}
	if err != nil {
		return fmt.Errorf("v3store: keep the answer of %q: %w", iid, err)
	}
	return nil
}

// Release implements v3auth.IdempotencyStore. A key whose answer is kept stays: its action stands.
func (*Idempotency) Release(ctx context.Context, q *db.Queries, iid, key string) error {
	if err := q.ReleaseAddonIdempotency(ctx, db.ReleaseAddonIdempotencyParams{Iid: iid, Key: key}); err != nil {
		return fmt.Errorf("v3store: free a key of %q: %w", iid, err)
	}
	return nil
}

// KeptBytes implements v3auth.IdempotencyStore.
func (s *Idempotency) KeptBytes(ctx context.Context, iid string) (int64, error) {
	n, err := s.q.AddonAnswerBytes(ctx, iid)
	if err != nil {
		return 0, fmt.Errorf("v3store: the kept answers of %q: %w", iid, err)
	}
	return n, nil
}
