package v3store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"time"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/events"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// lookWindow is how many ids of the feed one look goes through: an installation whose grant gives
// it few of the events, or none, never has one statement read the feed whole.
const lookWindow = 10_000

// Feed is the panel's feed of events (internal/panel/events) as the installations read it: the
// cursor and the lease of each (v3auth.EventCursors) and the events each was given
// (v3auth.EventStore).
type Feed struct {
	st      *store.Store
	notices NoticeSource // nil: there are none
}

var (
	_ v3auth.EventCursors = (*Feed)(nil)
	_ v3auth.EventStore   = (*Feed)(nil)
)

// NewFeed reads the feed of st.
func NewFeed(st *store.Store) *Feed {
	return &Feed{st: st}
}

// StartEventCursor puts the cursor of iid at the end of the feed in the transaction q that gives
// its grant the first events it reads: an installation never gets what came before (§7.3). One
// that is there already moves, and the batch it had out is over.
func StartEventCursor(ctx context.Context, q *db.Queries, iid string, now time.Time) error {
	return startCursor(ctx, q, iid, now, true)
}

// startEvents puts grant, which comes into force, to the feed: what it gives that was, the grant in
// force before it (nil: none), did not, it gives from the end of the feed on (§7.3). With the first
// events the installation reads its cursor starts there. After a grant that gave some the cursor
// goes on, so an installation updated, suspended or stopped meanwhile gets what the feed still keeps,
// and when grant gives more, that part of the feed goes by the rights of was as well.
func startEvents(ctx context.Context, q *db.Queries, iid string, was *v3auth.GrantRecord, grant v3auth.GrantRecord, now time.Time) error {
	if !grant.ReadsEvents() {
		return nil
	}
	if was == nil || !was.ReadsEvents() {
		return StartEventCursor(ctx, q, iid, now)
	}
	grant.ContactsWindowDays = contactsWindow(grant.ContactsWindowDays) // as its slot keeps it
	before := was.EventRights()
	if !grant.EventRights().Wider(before) {
		return nil
	}
	rights, err := json.Marshal(before)
	if err == nil {
		err = q.BoundAddonEvents(ctx, db.BoundAddonEventsParams{Iid: iid, Rights: string(rights), Now: now.Unix()})
	}
	if err != nil {
		return fmt.Errorf("v3store: bound the events of %q so far: %w", iid, err)
	}
	return nil
}

func startCursor(ctx context.Context, q *db.Queries, iid string, now time.Time, restart bool) error {
	if err := q.StartAddonEventCursor(ctx, db.StartAddonEventCursorParams{Iid: iid, Now: now.Unix(), Restart: restart}); err != nil {
		return fmt.Errorf("v3store: start the event cursor of %q: %w", iid, err)
	}
	return nil
}

// errPruned: the housekeeping deleted events of the feed ahead of a look while it went on, so it
// may have missed them without a gap.
var errPruned = errors.New("v3store: the feed was pruned during the look")

// Take implements v3auth.EventCursors. Most looks find nothing new, and one statement tells it.
func (f *Feed) Take(ctx context.Context, look v3auth.EventLook) (v3auth.EventBatch, error) {
	if (look.Filter.Empty() && !look.Notices) || look.Room < 1 {
		return v3auth.EventBatch{}, nil
	}
	at, err := f.st.Q.LookAtAddonEvents(ctx, look.IID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return v3auth.EventBatch{}, nil // removed since the poll read its credential
	case err != nil:
		return v3auth.EventBatch{}, fmt.Errorf("v3store: look at the feed for %q: %w", look.IID, err)
	case !at.AckedID.Valid:
		return v3auth.EventBatch{}, startCursor(ctx, f.st.Q, look.IID, look.Now, false)
	case nothingNew(at, look.Now):
		return v3auth.EventBatch{}, nil
	}
	if !at.HasHandleKey {
		// Made outside the look's transaction, which holds the cursor.
		if _, err := handleKey(ctx, f.st.Q, look.IID); err != nil {
			return v3auth.EventBatch{}, err
		}
	}
	notices, err := f.openNotices(ctx, look)
	if err != nil {
		return v3auth.EventBatch{}, err
	}
	batch, err := f.lease(ctx, look, notices)
	if errors.Is(err, errPruned) {
		// The next round of the housekeeping is minutes away: the look that starts over meets none.
		batch, err = f.lease(ctx, look, notices)
	}
	if err != nil {
		return v3auth.EventBatch{}, fmt.Errorf("v3store: the next events of %q: %w", look.IID, err)
	}
	return batch, nil
}

// nothingNew: the installation holds a batch, or there is no event past its cursor and it missed
// none. A lease that ran out is news: its batch comes again.
func nothingNew(at db.LookAtAddonEventsRow, now time.Time) bool {
	if at.LeaseExpiresAt.Valid {
		return leaseLives(at.LeaseExpiresAt, now)
	}
	return max(at.EndID, at.PrunedUpto) <= at.AckedID.Int64
}

func leaseLives(expiresAt sql.NullInt64, now time.Time) bool {
	return expiresAt.Valid && now.Before(time.Unix(expiresAt.Int64, 0))
}

// lease goes through the next part of the feed under the lock of the cursor and leases what it
// finds, all in one short transaction.
func (f *Feed) lease(ctx context.Context, look v3auth.EventLook, notices Notices) (v3auth.EventBatch, error) {
	var batch v3auth.EventBatch
	err := f.st.TxRC(ctx, func(q *db.Queries) error {
		batch = v3auth.EventBatch{} // a retried transaction starts clean
		if notices != nil {
			if held, err := holdNotices(ctx, q, look); err != nil || !held {
				return err // suspended meanwhile: what it did not get waits
			}
		}
		cursor, err := q.LockAddonEventCursor(ctx, look.IID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil // removed meanwhile
		}
		if err != nil || leaseLives(cursor.LeaseExpiresAt, look.Now) { // another poll took the batch first
			return err
		}
		batch, err = takeBatch(ctx, q, look, notices, cursor)
		return err
	})
	return batch, err
}

// takeBatch is the batch of look from cursor, whose row q holds: a gap when the feed no longer has
// what comes next, then the events of the part of the feed looked through. It moves the cursor.
func takeBatch(ctx context.Context, q *db.Queries, look v3auth.EventLook, notices Notices, cursor db.LockAddonEventCursorRow) (v3auth.EventBatch, error) {
	var batch v3auth.EventBatch
	start, room := cursor.AckedID, look.Room
	if cursor.PrunedUpto > start {
		batch.Gap = &v3auth.EventGap{After: start, Resume: cursor.PrunedUpto + 1}
		start, room = cursor.PrunedUpto, room-1
	}
	part, err := partAfter(start, look, cursor)
	if err != nil {
		return v3auth.EventBatch{}, err
	}
	if !part.noticed {
		notices = nil
	}
	rows, err := scanFeed(ctx, q, look.IID, part, notices, room)
	if err != nil {
		return v3auth.EventBatch{}, err
	}
	batch.Earlier = part.earlier
	// passed is how far the look got: with the room taken, what follows the last row it has not seen.
	passed, scanned := part.upto, len(rows)
	rows = fitting(rows, room)
	if scanned == room || len(rows) < scanned {
		passed = start
		if len(rows) > 0 {
			passed = rows[len(rows)-1].ID
		}
	}
	if batch.Events, err = feedEvents(ctx, q, look, cursor.HandleKey, rows); err != nil {
		return v3auth.EventBatch{}, err
	}
	if notices != nil {
		if batch.Events, err = withNotices(ctx, q, notices, batch.Events, rows, cursor.DeliveredID); err != nil {
			return v3auth.EventBatch{}, err
		}
	}
	last := start // the id of the batch's last item
	if len(batch.Events) > 0 {
		last = batch.Events[len(batch.Events)-1].ID
	}
	move := db.MoveAddonEventCursorParams{Iid: look.IID, Start: start, AckedID: cursor.AckedID, DeliveredID: passed, Now: look.Now.Unix()}
	if batch.Gap == nil && len(batch.Events) == 0 {
		move.AckedID = passed
		batch.More = passed < cursor.EndID
	} else {
		batch.Until = lendUntil(&move, look, last)
	}
	moved, err := q.MoveAddonEventCursor(ctx, move)
	if err != nil {
		return v3auth.EventBatch{}, err
	}
	if moved == 0 {
		return v3auth.EventBatch{}, errPruned
	}
	return batch, nil
}

// feedPart is the part of the feed one look goes through, the events of (after, upto], and which of
// them pass: all of it goes by the same rights, so it ends where some of before end to bound it.
type feedPart struct {
	after, upto int64
	filter      v3auth.EventFilter
	earlier     []v3auth.EventRights
	noticed     bool // each of earlier gave the notices of the bot's holder
}

// eventBound is an element of addon_event_cursors.earlier: the rights that bound the events up to
// UpTo beside those of the grant.
type eventBound struct {
	UpTo   int64              `json:"upto"`
	Rights v3auth.EventRights `json:"rights"`
}

// partAfter is the part of the feed after after that look goes through from cursor.
func partAfter(after int64, look v3auth.EventLook, cursor db.LockAddonEventCursorRow) (feedPart, error) {
	part := feedPart{after: after, upto: max(after, min(after+lookWindow, cursor.EndID)), filter: look.Filter, noticed: true}
	var bounds []eventBound
	if err := json.Unmarshal(cursor.Earlier, &bounds); err != nil {
		return feedPart{}, fmt.Errorf("the rights of before: %w", err)
	}
	for _, b := range bounds {
		if b.UpTo > after {
			part.upto, part.earlier = min(part.upto, b.UpTo), append(part.earlier, b.Rights)
			part.noticed = part.noticed && b.Rights.GiveNotices()
		}
	}
	if len(part.earlier) == 0 {
		return part, nil
	}
	var err error
	part.filter, err = look.Earlier(part.earlier)
	return part, err
}

// lendUntil puts the lease of look for a batch that ends with the item last into move, and gives
// when it ends.
func lendUntil(move *db.MoveAddonEventCursorParams, look v3auth.EventLook, last int64) time.Time {
	end := ceilUnix(look.Now.Add(look.LeaseFor))
	move.Lease = sql.NullString{String: look.LeaseSHA256, Valid: true}
	move.LeaseUpto = sql.NullInt64{Int64: last, Valid: true}
	move.LeasedAt = sql.NullInt64{Int64: look.Now.Unix(), Valid: true}
	move.LeaseExpiresAt = sql.NullInt64{Int64: end, Valid: true}
	return time.Unix(end, 0)
}

// ceilUnix is t in unix seconds, rounded up: a lease never ends before the addon is told it does.
func ceilUnix(t time.Time) int64 {
	sec := t.Unix()
	if t.Nanosecond() > 0 {
		sec++
	}
	return sec
}

// scanFeed reads the events of part that pass to iid and those notices may tell of, room of them at most.
func scanFeed(ctx context.Context, q *db.Queries, iid string, part feedPart, notices Notices, room int) ([]db.ScanAddonEventsRow, error) {
	f := part.filter
	if room < 1 || part.upto <= part.after || f.Empty() && notices == nil {
		return nil, nil
	}
	segments, err := json.Marshal(storedSegments(iid, f.Segments))
	if err != nil {
		return nil, err
	}
	var noticed []string
	if notices != nil {
		noticed = notices.Types()
	}
	return q.ScanAddonEvents(ctx, db.ScanAddonEventsParams{
		After: part.after, Upto: part.upto, Iid: iid, AllTypes: orEmpty(f.All), ContactTypes: orEmpty(f.Contacts), ContactsSince: f.ContactsSince.Unix(),
		OwnTypes: orEmpty(f.Own), Segments: string(segments), NoticeTypes: orEmpty(noticed), Lim: int32(min(room, math.MaxInt32)),
	})
}

// eventSegment is a predicate as ScanAddonEvents reads it: every list is there, empty when it
// narrows nothing.
type eventSegment struct {
	Types   []string `json:"types"`
	Tariffs []int64  `json:"tariffs"`
	Groups  []int64  `json:"groups"`
	Folders []int64  `json:"folders"`
	Tags    []string `json:"tags"`
	States  []string `json:"states"`
	// Annotations are those of carriedOf, as events.SubscriptionState keeps them.
	Annotations []string `json:"annotations"`
}

// storedSegments are the predicates of iid the query checks. An empty one is left out: it takes nothing
// rather than everything (§4.1).
func storedSegments(iid string, segments []v3auth.EventSegment) []eventSegment {
	out := make([]eventSegment, 0, len(segments))
	for _, s := range segments {
		if s.Segment.Empty() {
			continue
		}
		out = append(out, eventSegment{Types: orEmpty(s.Types), Tariffs: orEmpty(s.Segment.Tariffs), Groups: orEmpty(s.Segment.Groups),
			Folders: orEmpty(s.Segment.Folders), Tags: orEmpty(s.Segment.Tags), States: orEmpty(s.Segment.States), Annotations: carriedOf(iid, s.Segment)})
	}
	return out
}

// feedEvents are rows on their way to look's installation, with its handles of the accounts of those
// its grant gives; what it may act on by them is kept as delivered.
func feedEvents(ctx context.Context, q *db.Queries, look v3auth.EventLook, key []byte, rows []db.ScanAddonEventsRow) ([]v3auth.FeedEvent, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	var accounts []int64
	from := make([]int64, len(rows))
	for i, r := range rows {
		if !r.Given {
			continue // a notice opens no account by itself
		}
		if r.TgID.Valid {
			accounts = append(accounts, r.TgID.Int64)
		}
		if from[i] = linkedFrom(r); from[i] != 0 {
			accounts = append(accounts, from[i])
		}
	}
	handles, err := giveHandles(ctx, q, look.IID, key, accounts)
	if err != nil {
		return nil, err
	}
	given := make([]v3auth.FeedEvent, len(rows))
	for i, r := range rows {
		given[i] = v3auth.FeedEvent{ID: r.ID, Type: r.Type, At: time.Unix(r.CreatedAt, 0), UserID: r.UserID.Int64, TgID: r.TgID.Int64,
			Account: handles[r.TgID.Int64], FromAccount: handles[from[i]], Data: json.RawMessage(r.Data), NoticeOnly: !r.Given}
		if r.SubjectState.Valid {
			given[i].Subject = json.RawMessage(r.SubjectState.String)
		}
	}
	if !look.Deliveries {
		return given, nil
	}
	return given, keepDeliveries(ctx, q, look, given)
}

// linkedFrom is the account the subscription of an events.AccountLinked was linked to before; 0
// for none, and for data that do not read, which the lane reports as it projects them.
func linkedFrom(r db.ScanAddonEventsRow) int64 {
	if r.Type != events.AccountLinked {
		return 0
	}
	var linked events.Linked
	if err := json.Unmarshal([]byte(r.Data), &linked); err != nil {
		return 0
	}
	return linked.FromTgID
}

// keepDeliveries keeps the events of a batch as delivered, with the scope each came by. One that
// comes as a notice alone opens nothing.
func keepDeliveries(ctx context.Context, q *db.Queries, look v3auth.EventLook, given []v3auth.FeedEvent) error {
	arg := db.AddAddonEventDeliveriesParams{Iid: look.IID, At: look.Now.Unix(), EventIds: make([]int64, 0, len(given)), Scopes: make([]string, 0, len(given))}
	for _, e := range given {
		if !e.NoticeOnly {
			arg.EventIds, arg.Scopes = append(arg.EventIds, e.ID), append(arg.Scopes, spec.EventTypes[e.Type].Scope)
		}
	}
	return q.AddAddonEventDeliveries(ctx, arg)
}

// Extend implements v3auth.EventCursors.
func (f *Feed) Extend(ctx context.Context, x v3auth.EventExtension) (time.Time, error) {
	end, err := f.st.Q.ExtendAddonEventLease(ctx, db.ExtendAddonEventLeaseParams{
		Iid: x.IID, Lease: sql.NullString{String: x.LeaseSHA256, Valid: true}, Until: ceilUnix(x.Until),
		Longest: int64(x.Longest / time.Second), Now: x.Now.Unix(),
	})
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, v3auth.ErrNotFound
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("v3store: extend the lease of %q: %w", x.IID, err)
	}
	return time.Unix(end, 0), nil
}

// Ack implements v3auth.EventCursors.
func (f *Feed) Ack(ctx context.Context, iid string, upTo int64, now time.Time) (v3auth.EventAck, error) {
	moved, err := f.st.Q.AckAddonEventBatch(ctx, db.AckAddonEventBatchParams{Iid: iid, Upto: upTo, Now: now.Unix()})
	if err == nil {
		return v3auth.EventAck{UpTo: moved.AckedID, Free: moved.Free}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return v3auth.EventAck{}, fmt.Errorf("v3store: ack of %q: %w", iid, err)
	}
	// The cursor is there already or past it; one that has not started gave nothing to ack.
	cursor, err := f.st.Q.GetAddonEventCursor(ctx, iid)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return v3auth.EventAck{}, fmt.Errorf("v3store: the event cursor of %q: %w", iid, err)
	}
	return v3auth.EventAck{UpTo: cursor.AckedID}, nil
}

// DeliveredEvent implements v3auth.EventStore. eventID is the decimal id the lane gave, in that
// very form: 7, 07 and +7 would be three idempotency keys of one event, so three actions on it.
func (f *Feed) DeliveredEvent(ctx context.Context, iid, eventID string, now time.Time) (v3auth.DeliveredEvent, error) {
	id, err := strconv.ParseInt(eventID, 10, 64)
	if err != nil || strconv.FormatInt(id, 10) != eventID {
		return v3auth.DeliveredEvent{}, v3auth.ErrNotFound
	}
	row, err := f.st.Q.GetDeliveredAddonEvent(ctx, db.GetDeliveredAddonEventParams{Iid: iid, EventID: id, Since: now.Add(-events.Retention).Unix()})
	if errors.Is(err, sql.ErrNoRows) {
		return v3auth.DeliveredEvent{}, v3auth.ErrNotFound
	}
	if err != nil {
		return v3auth.DeliveredEvent{}, fmt.Errorf("v3store: event %d delivered to %q: %w", id, iid, err)
	}
	return v3auth.DeliveredEvent{Scope: row.Scope, Objects: eventObjects(row)}, nil
}

// eventObjects are the subscribers the envelope of the event names by its type (§7.2). What an addon gave
// opens nobody: each grant would open the next one, by the event of itself.
func eventObjects(row db.GetDeliveredAddonEventRow) []v3auth.ObjectKey {
	if row.Type == events.UserGranted {
		return nil
	}
	ids := map[string]sql.NullInt64{v3auth.ResourceUser: row.UserID, v3auth.ResourceAccount: row.TgID}
	var objects []v3auth.ObjectKey
	for _, kind := range spec.EventTypes[row.Type].Subject {
		if id := ids[kind]; id.Valid {
			objects = append(objects, v3auth.ObjectKey{Kind: kind, ID: strconv.FormatInt(id.Int64, 10)})
		}
	}
	return objects
}
