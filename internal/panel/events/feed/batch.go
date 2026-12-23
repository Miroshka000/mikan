package feed

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"mikan/internal/panel/store/db"
)

// Item is one event of a batch: what Emit takes of it.
type Item struct {
	Type         string
	UserID, TgID int64
	Data         any
	Dedupe       string
}

// Lock takes the lock of the feed till the end of the transaction before its first event does: for
// a writer that also locks rows an emitter may hold while it waits for the feed.
func Lock(ctx context.Context, q *db.Queries) error { return q.LockAddonEvents(ctx, emitLock) }

// EmitBatch is Emit of several events, in their order, for a pass over many rows: their
// subscribers are read by one statement, the lock of the feed is taken once and one statement
// writes them.
func EmitBatch(ctx context.Context, q *db.Queries, now time.Time, items []Item) error {
	if len(items) == 0 {
		return nil
	}
	subjects := make([]Subject, len(items))
	for i, item := range items {
		subjects[i] = Subject{userID: item.UserID, tgID: item.TgID}
	}
	if err := readSubjects(ctx, q, now, subjects); err != nil {
		return err
	}
	arg := db.AddAddonEventsParams{CreatedAt: now.Unix()}
	for i, item := range items {
		data, err := json.Marshal(item.Data)
		if err != nil {
			return fmt.Errorf("the data of %s: %w", item.Type, err)
		}
		state, err := subjects[i].state()
		if err != nil {
			return err
		}
		arg.Types, arg.UserIds, arg.TgIds = append(arg.Types, item.Type), append(arg.UserIds, item.UserID), append(arg.TgIds, item.TgID)
		arg.Data, arg.DedupeKeys = append(arg.Data, string(data)), append(arg.DedupeKeys, item.Dedupe)
		arg.SubjectStates = append(arg.SubjectStates, state.String)
	}
	if err := Lock(ctx, q); err != nil {
		return err
	}
	return q.AddAddonEvents(ctx, arg)
}
