package v3auth

import (
	"context"
	"encoding/json"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/spec"
)

// SubscribedEvents are the types of subscribed that grant gives, by the scope of their group,
// which reads them (§7.1). A type of a group the grant does not hold is left out, and so is
// one the panel does not emit to addons by itself: unknown, of a later phase, another addon's.
func SubscribedEvents(subscribed []string, grant addonauth.Grant) map[string][]string {
	byScope := map[string][]string{}
	for _, name := range subscribed {
		event, known := spec.EventTypes[name]
		if !known || event.Phase > spec.OpenPhase {
			continue
		}
		if _, held := grant[event.Scope]; held {
			byScope[event.Scope] = append(byScope[event.Scope], name)
		}
	}
	return byScope
}

// The scopes of the holder of the bot: what it writes through, and the notices it gets to write
// out (§7.5), which are nobody else's.
const (
	scopeBotHolder  = "bot:holder"
	ScopeBotNotices = "bot:notices"
)

// GivesNotices: grant gives the notices of the bot's holder, which come from the feed as well.
func GivesNotices(grant addonauth.Grant) bool {
	_, holds := grant[scopeBotHolder]
	_, noticed := grant[ScopeBotNotices]
	return holds && noticed
}

// ReadsEvents: the grant gives events of the feed or notices of them, so its installation has a
// cursor in it.
func (g GrantRecord) ReadsEvents() bool {
	return len(SubscribedEvents(g.Events, g.Permissions)) > 0 || GivesNotices(g.Permissions)
}

// EventFilter is which events of the feed an installation gets (§7.3): the types it subscribes
// to, by the way the permission of their group opens the subject. An event passes by any one
// way; the zero filter passes none.
type EventFilter struct {
	// All are the types whose every event passes, one of no subject included.
	All []string
	// Contacts are those of the accounts that wrote to the addon since ContactsSince.
	Contacts      []string
	ContactsSince time.Time
	// Own are those of the subscriptions and the accounts the installation made, whatever the event is
	// about: a payment of its own for a stranger's subscription is none of them.
	Own []string
	// Segments are those of subjects in the admin's predicate as the event was written.
	Segments []EventSegment
}

// EventSegment is the predicate of one permission and the types of events it is for.
type EventSegment struct {
	Types   []string
	Segment Segment
}

// Empty: no event passes the filter.
func (f EventFilter) Empty() bool {
	return len(f.All) == 0 && len(f.Contacts) == 0 && len(f.Own) == 0 && len(f.Segments) == 0
}

// EventLook is one look of an installation at the feed, for a poll of its events lane.
type EventLook struct {
	IID    string
	Filter EventFilter
	// Notices: the grant gives the notices of the bot's holder (GivesNotices), for the build of
	// Digest.
	Notices bool
	Digest  string
	// Earlier is the filter of events that earlier bounds beside the grant (Principal.BoundBy): those
	// the installation had not read when its grant came to give more.
	Earlier func(earlier []EventRights) (EventFilter, error)
	// Room is how many items the batch may hold, its gap included. An event that is a notice too
	// is two, which go together: with room for one alone they go all the same.
	Room int
	// LeaseSHA256 is the hex sha256 of the lease the batch goes out under, which holds for
	// LeaseFor from Now.
	LeaseSHA256 string
	LeaseFor    time.Duration
	// Deliveries: the grant has a permission that acts on the object of an event (the selector
	// event), so the feed keeps which events the installation got (EventStore).
	Deliveries bool
	Now        time.Time
}

// EventBatch is what a look gives: the events of the installation next in the feed, under one
// lease. The zero batch is nothing new, or a batch another poll holds.
type EventBatch struct {
	// Gap comes before Events: the installation fell behind the feed. nil: it did not.
	Gap    *EventGap
	Events []FeedEvent
	// Earlier are the rights that bound Events beside the grant, nil for none: what the addon sees of
	// them goes by these as well.
	Earlier []EventRights
	// Until is when the lease ends; zero with nothing given.
	Until time.Time
	// More: the look gave nothing but did not get to the end of the feed.
	More bool
}

// EventGap is what the feed no longer has of what an installation did not read: the events
// after After, the last it handled, and before Resume, the first the feed may still hold.
type EventGap struct{ After, Resume int64 }

// FeedEvent is an event of the feed on its way to an installation, in the form the feed keeps
// (events.Docs): what of it the addon sees, the lane projects.
type FeedEvent struct {
	ID   int64
	Type string
	At   time.Time
	// UserID is the subscription and TgID the account it names; 0: none.
	UserID, TgID int64
	// Account is the installation's handle of TgID (AccountHandle); "" without one.
	Account string
	// FromAccount is its handle of the account the data of events.AccountLinked name; "" for none.
	FromAccount string
	Data        json.RawMessage
	// Subject is what its subscriber looked like as it was written, an events.SubjectState; nil:
	// the feed kept nothing.
	Subject json.RawMessage
	// Notice is the body of the notice of it (events.yaml, notices) for the holder of the bot;
	// nil: there is none. NoticeOnly: the grant does not give the event itself.
	Notice     json.RawMessage
	NoticeOnly bool
}

// EventExtension moves the end of the live lease an installation holds to Until, never closer and
// never past Longest from when the lease went out.
type EventExtension struct {
	IID         string
	LeaseSHA256 string
	Until       time.Time
	Longest     time.Duration
	Now         time.Time
}

// EventAck is where an ack left an installation's cursor: UpTo is the last event it counts as
// handled, and Free that no batch is out, so the next may go.
type EventAck struct {
	UpTo int64
	Free bool
}

// EventCursors is the feed as each installation reads it (§7.3, §12.3): in order, at least
// once, a batch at a time.
type EventCursors interface {
	// Take leases the next batch of the installation: its events after the last it acked, by
	// look.Filter, with those of a batch whose lease ran out again. What it had not read when its
	// grant came to give more it gets by the rights of before as well (look.Earlier), in batches of
	// their own. One look goes through a part of the feed at most and passes over what is not the
	// installation's for good.
	Take(ctx context.Context, look EventLook) (EventBatch, error)
	// Extend gives the end of the lease now; ErrNotFound: the installation holds no such lease.
	Extend(ctx context.Context, x EventExtension) (time.Time, error)
	// Ack counts everything up to upTo as handled. The cursor never goes back, and no further
	// than the installation was given.
	Ack(ctx context.Context, iid string, upTo int64, now time.Time) (EventAck, error)
}
