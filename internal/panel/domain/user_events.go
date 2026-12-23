package domain

import (
	"context"
	"slices"
	"time"

	"mikan/internal/panel/action"
	"mikan/internal/panel/events"
	"mikan/internal/panel/events/feed"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// events.UserUpdated: a change of subscriptions no event of its own tells. Whoever makes one looks
// at them before it (LookAtUsers) and tells what came of it as the last step of the transaction
// (UsersBefore.Tell), so the event names what the rows say, not what was asked.

// UsersBefore is what subscriptions were before a change.
type UsersBefore struct {
	now  time.Time
	ids  []int64
	rows map[int64]db.ListEventSubjectsRow
}

// LookAtUsers keeps what the subscriptions ids are on q's transaction as of now; one that is not
// there is left out.
func LookAtUsers(ctx context.Context, q *db.Queries, now time.Time, ids []int64) (UsersBefore, error) {
	b := UsersBefore{now: now, ids: ids, rows: map[int64]db.ListEventSubjectsRow{}}
	rows, err := eventSubjects(ctx, q, now, ids)
	for _, r := range rows {
		b.rows[r.ID] = r
	}
	return b, err
}

func eventSubjects(ctx context.Context, q *db.Queries, now time.Time, ids []int64) ([]db.ListEventSubjectsRow, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	return q.ListEventSubjects(ctx, db.ListEventSubjectsParams{Now: now.Unix(), UserIds: ids, TgIds: []int64{}})
}

// Tell writes an event for each subscription that is not what it was, in id order by one
// statement; by is who changed them. told are the names another event of the transaction has told
// already. It takes the lock of the feed: what the transaction locks of the users comes before.
func (b UsersBefore) Tell(ctx context.Context, q *db.Queries, by action.Actor, told ...string) error {
	rows, err := eventSubjects(ctx, q, b.now, b.ids)
	if err != nil {
		return err
	}
	var items []feed.Item
	for _, after := range rows {
		before, was := b.rows[after.ID]
		if !was {
			continue
		}
		changed := slices.DeleteFunc(userChanges(before, after, b.now), func(name string) bool { return slices.Contains(told, name) })
		if len(changed) > 0 {
			items = append(items, feed.Item{Type: events.UserUpdated, UserID: after.ID, TgID: after.TgID, Data: events.Updated{Changed: changed, By: string(by)}})
		}
	}
	return feed.EmitBatch(ctx, q, b.now, items)
}

// Names of events.Updated.Changed the wait's end tells of itself (events.UserStarted).
const (
	changedState  = "state"
	changedExpiry = "expires_at"
)

// userChanges names what differs between two looks at a subscription, in the words of the contract
// (user.updated in spec/addons/events.yaml). What it has no word for is not told: the note and the
// contact are the admin's own, the counters move all the time.
func userChanges(before, after db.ListEventSubjectsRow, now time.Time) []string {
	a, b := feed.SubscriptionState(before, now), feed.SubscriptionState(after, now)
	return changedNames([]change{
		{changedState, a.State != b.State},
		{"tariff", a.Tariff != b.Tariff},
		{changedExpiry, a.ExpiresAt != b.ExpiresAt},
		{"traffic_limit", before.TrafficLimit != after.TrafficLimit},
		{"name", a.Name != b.Name},
		{"tags", !slices.Equal(a.Tags, b.Tags)},
		{"folder", a.Folder != b.Folder},
		{"groups", a.Group != b.Group},
		{"device_limit", before.DeviceLimit != after.DeviceLimit},
	})
}

// change is a name an event may tell and whether it is to.
type change struct {
	name    string
	changed bool
}

func changedNames(all []change) []string {
	var names []string
	for _, c := range all {
		if c.changed {
			names = append(names, c.name)
		}
	}
	return names
}

// toldReissued tells the addons userID has a new link, in the transaction that gave it.
func toldReissued(ctx context.Context, q *db.Queries, userID, now int64, by action.Actor) error {
	tg, err := linkedAccount(ctx, q, userID)
	if err != nil {
		return err
	}
	return feed.Emit(ctx, q, store.Time(now), events.UserReissued, userID, tg, events.Reissued{By: string(by)}, "")
}
