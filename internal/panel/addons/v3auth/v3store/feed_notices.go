package v3store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

// NoticeSource makes the notices for the holder of the bot of the events of the feed (§7.5).
type NoticeSource interface {
	// Open reads, outside any transaction, what of the panel's setup the notices to iid go by for
	// one look; nil when iid does not hold the bot.
	Open(ctx context.Context, iid string) (Notices, error)
}

// Notices are those of one look.
type Notices interface {
	// Types are the types of events there may be a notice of.
	Types() []string
	// Bodies are the bodies of the notices of events, by the event's id, as the subscribers are now
	// in the transaction q, which holds the installation; an event without one is left out. The
	// installation was given the events up to delivered before.
	Bodies(ctx context.Context, q *db.Queries, events []v3auth.FeedEvent, delivered int64) (map[int64]json.RawMessage, error)
}

// SetNotices plugs in what makes the notices, before the first look; without it there are none.
func (f *Feed) SetNotices(n NoticeSource) { f.notices = n }

// openNotices are the notices of look; nil: it gets none.
func (f *Feed) openNotices(ctx context.Context, look v3auth.EventLook) (Notices, error) {
	if !look.Notices || f.notices == nil {
		return nil, nil
	}
	notices, err := f.notices.Open(ctx, look.IID)
	if err != nil {
		return nil, fmt.Errorf("v3store: the notices to %q: %w", look.IID, err)
	}
	return notices, nil
}

// holdNotices holds the installation of look until q ends, so nothing its notices open outlives a
// suspension; false: its grant does not give them any more.
func holdNotices(ctx context.Context, q *db.Queries, look v3auth.EventLook) (bool, error) {
	_, err := q.LockAddonNoticeHolder(ctx, db.LockAddonNoticeHolderParams{Iid: look.IID, Digest: look.Digest})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// fitting are the first of rows whose items fit into room: a row that is given and may be a notice
// too counts as two. The first one always goes, or a poll with room for one item would never get past it.
func fitting(rows []db.ScanAddonEventsRow, room int) []db.ScanAddonEventsRow {
	items := 0
	for i, r := range rows {
		if items++; r.Given && r.Noticed {
			items++
		}
		if i > 0 && items > room {
			return rows[:i]
		}
	}
	return rows
}

// withNotices are events, those of rows, with their notices; one that is neither given nor has a
// notice after all is left out.
func withNotices(ctx context.Context, q *db.Queries, notices Notices, events []v3auth.FeedEvent, rows []db.ScanAddonEventsRow, delivered int64) ([]v3auth.FeedEvent, error) {
	var noticed []v3auth.FeedEvent
	for i, r := range rows {
		if r.Noticed {
			noticed = append(noticed, events[i])
		}
	}
	if len(noticed) == 0 {
		return events, nil
	}
	bodies, err := notices.Bodies(ctx, q, noticed, delivered)
	if err != nil {
		return nil, err
	}
	kept := events[:0]
	for _, e := range events {
		if e.Notice = bodies[e.ID]; e.Notice != nil || !e.NoticeOnly {
			kept = append(kept, e)
		}
	}
	return kept, nil
}
