package v3store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/model"
	"mikan/internal/panel/store/db"
)

// Subscriptions is v3auth.SubscriptionStore over the panel's own tables: tg_links for the
// owner, users with their groups and grants for the segment.
type Subscriptions struct {
	q   *db.Queries
	now func() time.Time
}

var _ v3auth.SubscriptionStore = (*Subscriptions)(nil)

// NewSubscriptions reads through q; now is the clock a segment's states are worked out by.
func NewSubscriptions(q *db.Queries, now func() time.Time) *Subscriptions {
	return &Subscriptions{q: q, now: now}
}

func (s *Subscriptions) OwnerOf(ctx context.Context, userID int64) (int64, error) {
	link, err := s.q.GetTgLink(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, v3auth.ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("v3store: owner of subscription %d: %w", userID, err)
	}
	return link.TgID, nil
}

// InSegment checks a segment with annotations by its other lists only: the resolver never
// asks for one (segmentCheckable), as the panel has no annotations yet.
func (s *Subscriptions) InSegment(ctx context.Context, kind string, id int64, seg v3auth.Segment) (bool, error) {
	in, err := s.q.AddonObjectInSegment(ctx, db.AddonObjectInSegmentParams{
		Kind: kind, ID: id, Tariffs: orEmpty(seg.Tariffs), Groups: orEmpty(seg.Groups), Folders: orEmpty(seg.Folders),
		Tags: orEmpty(seg.Tags), States: orEmpty(seg.States),
		Now: s.now().Unix(), ExpiringWithin: int64(model.ExpiringWindow / time.Second),
	})
	if err != nil {
		return false, fmt.Errorf("v3store: %s %d in a segment: %w", kind, id, err)
	}
	return in, nil
}

func (s *Subscriptions) ReportUser(ctx context.Context, reportID int64) (int64, error) {
	userID, err := s.q.GetAppReportUser(ctx, reportID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, v3auth.ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("v3store: subscription of report %d: %w", reportID, err)
	}
	return userID, nil
}

// orEmpty is list, or an empty one for nil: a NULL array has no cardinality 0.
func orEmpty[T any](list []T) []T {
	if list == nil {
		return []T{}
	}
	return list
}

// ClosedChats is the chats of bot:chats until their table comes with the bot's step (§8.9): no
// chat is given, so the selector granted opens nothing rather than everything.
type ClosedChats struct{}

var _ v3auth.ChatGrantStore = ClosedChats{}

func (ClosedChats) ChatGranted(context.Context, string, int64) (bool, error) { return false, nil }
