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

// ErrKeyTaken is a Save over a key whose answer is still live: the caller must have read it
// with Stored while holding the key and replayed it, so this is its error, never a 2xx.
var ErrKeyTaken = errors.New("v3store: idempotency key already has a live answer")

// Idempotency is v3auth.IdempotencyStore over addon_idempotency, through the caller's
// transaction.
type Idempotency struct{}

var _ v3auth.IdempotencyStore = Idempotency{}

// Stored answers false for an expired answer as for none: the key may be used anew.
func (Idempotency) Stored(ctx context.Context, q *db.Queries, iid, key string, now time.Time) (v3auth.IdempotencyRecord, bool, error) {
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

// Save keeps the answer of an action that happened (v3auth.KeptAnswer), over an expired one
// of the same key only.
func (Idempotency) Save(ctx context.Context, q *db.Queries, rec v3auth.IdempotencyRecord) error {
	if !v3auth.KeptAnswer(rec.Status) {
		return fmt.Errorf("v3store: answer of %q: status %d is not kept", rec.IID, rec.Status)
	}
	body := rec.Body
	if body == nil {
		body = []byte{} // an answer without a body is still an answer: the column is NOT NULL
	}
	n, err := q.SaveAddonIdempotency(ctx, db.SaveAddonIdempotencyParams{
		Iid: rec.IID, Key: rec.Key, RequestSha256: rec.RequestSHA256, Status: int32(rec.Status), Body: body,
		CreatedAt: rec.CreatedAt.Unix(), ExpiresAt: rec.ExpiresAt.Unix(),
	})
	if err != nil {
		return fmt.Errorf("v3store: save the answer of %q: %w", rec.IID, err)
	}
	if n == 0 {
		return ErrKeyTaken
	}
	return nil
}
