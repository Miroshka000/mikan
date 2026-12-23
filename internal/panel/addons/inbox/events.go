package inbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"mikan/internal/pace"
	"mikan/internal/panel/addons/activity"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/events"
	"mikan/internal/panel/secure"
)

// laneEvents is the lane of the panel's feed of events (§7, §12.3).
const laneEvents = "events"

// The kinds of its items.
const (
	eventKind  = "event"
	noticeKind = "bot.notice" // to the holder of the bot, beside the event or without it (§7.5)
	gapKind    = "gap"
)

// EventLane is the source of the events lane: the feed of the panel as each installation's grant
// gives it, in the order of the feed, at least once, a batch at a time under one lease. The
// cursors and the leases are the database's (v3auth.EventCursors), so they outlive the panel's
// process; what an event looks like to the addon is worked out here.
type EventLane struct {
	feed    v3auth.EventCursors
	filters ListFilters
	clock   Clock
	log     *slog.Logger
	reads   *activity.Recorder
}

var _ AckSource = (*EventLane)(nil)

// NewEventLane is the events lane over feed; filters are the objects of the grants' permissions.
func NewEventLane(feed v3auth.EventCursors, filters ListFilters, clock Clock, log *slog.Logger) *EventLane {
	return &EventLane{feed: feed, filters: filters, clock: clock, log: log}
}

// CountReads has what the lane gives out of personal data counted by reads, from before the first poll
// on; without it nobody counts.
func (l *EventLane) CountReads(reads *activity.Recorder) { l.reads = reads }

// Take implements LaneSource.
func (l *EventLane) Take(ctx context.Context, g Grantee, room int) ([]Item, error) {
	p := g.Principal
	filter, err := eventFilter(ctx, l.filters, p)
	if err != nil {
		return nil, err
	}
	notices := v3auth.GivesNotices(p.Grant)
	if filter.Empty() && !notices {
		return nil, nil
	}
	lease, now := newLease(), l.clock.Now()
	batch, err := l.feed.Take(ctx, v3auth.EventLook{
		IID: p.IID, Filter: filter, Notices: notices, Digest: p.Digest, Room: min(room, spec.Lanes[laneEvents].InFlight), Deliveries: actsOnEvents(p.Grant),
		Earlier: func(earlier []v3auth.EventRights) (v3auth.EventFilter, error) {
			return eventFilter(ctx, l.filters, p.BoundBy(earlier))
		},
		LeaseSHA256: secure.SHA256Hex(lease), LeaseFor: millis(spec.Lanes[laneEvents].LeaseMS), Now: now,
	})
	if err != nil {
		return nil, err
	}
	if batch.More {
		return nil, ErrLookAgain
	}
	return l.items(p.BoundBy(batch.Earlier), batch, lease, timeLeft(batch.Until, l.clock.Now()))
}

// items are the items of batch for p under lease, which ends in left: the gap first, as it comes
// before every event the feed still has.
func (l *EventLane) items(p v3auth.Principal, batch v3auth.EventBatch, lease string, left time.Duration) ([]Item, error) {
	items := make([]Item, 0, len(batch.Events)+1)
	add := func(id int64, kind string, body any) error {
		raw, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("the body of %s %d: %w", kind, id, err)
		}
		items = append(items, Item{ID: FeedID(id), Lease: lease, Lane: laneEvents, Kind: kind, DeadlineMS: left.Milliseconds(), Body: raw})
		return nil
	}
	if gap := batch.Gap; gap != nil {
		if err := add(gap.Resume-1, gapKind, gapBody{After: gap.After, Resume: gap.Resume}); err != nil {
			return nil, err
		}
	}
	personal := map[string]int{} // by the scope that gave it
	for _, e := range batch.Events {
		if !e.NoticeOnly {
			body, err := envelopeOf(p, e)
			if err != nil {
				// The addon gets the event all the same: held back, it would hold the lane for good.
				l.log.Error("addons: an event goes without what does not read of its data", "event", e.ID, "type", e.Type, "err", err)
			}
			if err := add(e.ID, eventKind, body); err != nil {
				return nil, err
			}
			if body.personal {
				personal[spec.EventTypes[e.Type].Scope]++
			}
		}
		if e.Notice != nil {
			// One id with the event itself: one ack is of both.
			if err := add(e.ID, noticeKind, e.Notice); err != nil {
				return nil, err
			}
			personal[v3auth.ScopeBotNotices]++ // each names its account by tg_id
		}
	}
	for scope, n := range personal {
		l.reads.Read(p.IID, scope, activity.SelectorOf(p.Grant[scope].Objects, nil), n)
	}
	return items, nil
}

// Extend implements LaneSource.
func (l *EventLane) Extend(ctx context.Context, g Grantee, lease string, by time.Duration) (time.Duration, error) {
	now := l.clock.Now()
	until, err := l.feed.Extend(ctx, v3auth.EventExtension{IID: g.Principal.IID, LeaseSHA256: secure.SHA256Hex(lease), Until: now.Add(by),
		Longest: extendLimit(laneEvents), Now: now})
	if errors.Is(err, v3auth.ErrNotFound) {
		return 0, leaseUnknown()
	}
	if err != nil {
		return 0, err
	}
	return timeLeft(until, l.clock.Now()), nil
}

// timeLeft is how long is left of a lease that ends at until, in whole seconds as the database
// keeps it: never more than there is.
func timeLeft(until, now time.Time) time.Duration {
	return max(until.Sub(now), 0).Truncate(time.Second)
}

// Ack implements AckSource.
func (l *EventLane) Ack(ctx context.Context, g Grantee, upTo int64) (int64, bool, error) {
	ack, err := l.feed.Ack(ctx, g.Principal.IID, upTo, l.clock.Now())
	return ack.UpTo, ack.Free, err
}

// newsGap is how long the news of the feed gather before the polls hear of them: a burst of
// events costs every installation one look, and the transaction a kick announced has the time
// to commit.
const newsGap = 250 * time.Millisecond

// FollowEvents wakes the polls of d's events lane as hub tells of events in the feed, until ctx
// ends. An event another process writes, the CLI's, is told by no hub: the next poll finds it.
func FollowEvents(ctx context.Context, d *Dispatcher, hub *events.Hub) {
	kicked := hub.Wait()
	for {
		select {
		case <-ctx.Done():
			return
		case <-kicked:
		}
		if !pace.Sleep(ctx, newsGap) {
			return
		}
		kicked = hub.Wait() // before the wake: a kick from here on is the next round's
		d.Wake(laneEvents)
	}
}
