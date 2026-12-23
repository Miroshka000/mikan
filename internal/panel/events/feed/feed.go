// Package feed writes the panel's feed of events (package events) in the caller's
// transaction and prunes it.
package feed

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"mikan/internal/panel/events"
	"mikan/internal/panel/store/db"
)

// emitLock is the advisory lock emitters take till their commit: ids are then committed in
// the order they were given, and a reader that saw id N never finds N-1 later.
const emitLock = 0x6d696b616e657631 // "mikanev1"

// Emit writes an event in the caller's transaction, with the state of its subscriber as the
// transaction has it now (SubjectOf); dedupe, when given, makes a second emit of the same
// thing (a retried transaction, a notice scheduler run twice) a no-op.
func Emit(ctx context.Context, q *db.Queries, now time.Time, typ string, userID, tgID int64, data any, dedupe string) error {
	subject, err := SubjectOf(ctx, q, now, userID, tgID)
	if err != nil {
		return err
	}
	return subject.Emit(ctx, q, now, typ, data, dedupe)
}

// EmitTo is Emit of what concerns the installation iid of protocol v3 alone, as the outcome of a
// transfer it asked for (§8.5): no other addon reads it, and no webhook is told.
func EmitTo(ctx context.Context, q *db.Queries, iid string, now time.Time, typ string, userID, tgID int64, data any, dedupe string) error {
	subject, err := SubjectOf(ctx, q, now, userID, tgID)
	if err != nil {
		return err
	}
	return subject.emit(ctx, q, iid, now, typ, data, dedupe)
}

// Emit is Emit of the package for a subject read before: a subscription is deleted by the time
// its removal is told.
func (s Subject) Emit(ctx context.Context, q *db.Queries, now time.Time, typ string, data any, dedupe string) error {
	return s.emit(ctx, q, "", now, typ, data, dedupe)
}

// emit writes the event for the installation iid alone; "": for every reader.
func (s Subject) emit(ctx context.Context, q *db.Queries, iid string, now time.Time, typ string, data any, dedupe string) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	state, err := s.state()
	if err != nil {
		return err
	}
	if err := Lock(ctx, q); err != nil {
		return err
	}
	return q.AddAddonEvent(ctx, db.AddAddonEventParams{Type: typ, UserID: nullID(s.userID), TgID: nullID(s.tgID), Data: string(raw),
		DedupeKey: sql.NullString{String: dedupe, Valid: dedupe != ""}, CreatedAt: now.Unix(), SubjectState: state,
		Iid: sql.NullString{String: iid, Valid: iid != ""}})
}

func nullID(id int64) sql.NullInt64 { return sql.NullInt64{Int64: id, Valid: id != 0} }

// Prune drops what is older than events.Retention and keeps how far the feed is gone, which
// tells an addon of v3 that fell behind of the gap.
func Prune(ctx context.Context, q *db.Queries, now time.Time) (int64, error) {
	return q.PruneAddonEvents(ctx, now.Add(-events.Retention).Unix())
}
