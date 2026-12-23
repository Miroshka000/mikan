// Package notices tells the panel's feed of events (internal/panel/events) that a subscription's
// term or traffic is running out or is over: of every subscription, linked to a Telegram account
// or not, and once for each term and traffic period (tg_notices). Whether the subscriber gets a
// message of it is up to the bot, by the admin's switches.
package notices

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"

	"mikan/internal/panel/events"
	"mikan/internal/panel/events/feed"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// The kinds of tg_notices.
const (
	expire3d   = "expire_3d"
	expire1d   = "expire_1d"
	expired    = "expired"
	traffic90  = "traffic_90"
	traffic100 = "traffic_100"
)

const (
	day = 24 * time.Hour
	// ahead is how long before its end a term is told of first, and behind how long after it an
	// end is still news, to a panel that was off when it came.
	ahead, behind = 3 * day, 3 * day
	// kept is how long a told notice is remembered.
	kept = 90 * day
	// pageSize is how many due notices are read at once, and batchSize how many are told in one
	// transaction, which holds the feed's lock.
	pageSize, batchSize = 500, 100
)

// Service tells the notices.
type Service struct {
	st  *store.Store
	hub *events.Hub
	now func() time.Time
}

func New(st *store.Store, hub *events.Hub, now func() time.Time) *Service {
	return &Service{st: st, hub: hub, now: now}
}

// notice is one of a subscription: period is the end of the term or the start of the traffic
// period it is about.
type notice struct {
	user   int64
	kind   string
	period int64
}

// Round tells what is due and was not told, and says how many events that made. A notice and its
// event are one transaction: what fails comes again at the next round.
func (s *Service) Round(ctx context.Context) (int, error) {
	now := s.now()
	terms, err := s.tellAll(ctx, now, s.dueTerms)
	if err != nil {
		err = fmt.Errorf("notices of terms: %w", err)
	}
	traffic, trafficErr := s.tellAll(ctx, now, s.dueTraffic)
	if trafficErr != nil {
		trafficErr = fmt.Errorf("notices of traffic: %w", trafficErr)
	}
	return terms + traffic, errors.Join(err, trafficErr)
}

// Prune forgets the notices told long ago.
func (s *Service) Prune(ctx context.Context) error {
	return s.st.Q.PruneTgNotices(ctx, s.now().Add(-kept).Unix())
}

// tellAll tells the notices page gives, a page after another: after is the last one of the page
// before, nil for the first.
func (s *Service) tellAll(ctx context.Context, now time.Time, page func(ctx context.Context, now time.Time, after *notice) ([]notice, error)) (int, error) {
	total := 0
	var after *notice
	for {
		due, err := page(ctx, now, after)
		if err != nil {
			return total, err
		}
		for batch := range slices.Chunk(due, batchSize) {
			told, err := s.tell(ctx, now, batch)
			if err != nil {
				return total, err
			}
			total += told
		}
		if len(due) < pageSize {
			return total, nil
		}
		after = &due[len(due)-1]
	}
}

func (s *Service) dueTerms(ctx context.Context, now time.Time, after *notice) ([]notice, error) {
	if after == nil {
		after = &notice{user: math.MaxInt64, period: now.Add(-behind).Unix()}
	}
	rows, err := s.st.Q.ListDueTermNotices(ctx, db.ListDueTermNoticesParams{Now: now.Unix(), InADay: now.Add(day).Unix(),
		InThreeDays: now.Add(ahead).Unix(), AfterPeriod: after.period, AfterID: after.user, Lim: pageSize})
	due := make([]notice, len(rows))
	for i, r := range rows {
		due[i] = notice{user: r.ID, kind: r.Kind, period: r.Period}
	}
	return due, err
}

func (s *Service) dueTraffic(ctx context.Context, now time.Time, after *notice) ([]notice, error) {
	if after == nil {
		after = &notice{}
	}
	rows, err := s.st.Q.ListDueTrafficNotices(ctx, db.ListDueTrafficNoticesParams{Now: now.Unix(), AfterID: after.user, Lim: pageSize})
	due := make([]notice, len(rows))
	for i, r := range rows {
		due[i] = notice{user: r.ID, kind: r.Kind, period: r.Period}
	}
	return due, err
}

// tell writes the events of those of batch that are still due and records them as told, in one
// transaction, and says how many they were. The feed's lock goes first: the subscriptions are
// then never held by one that waits for it.
func (s *Service) tell(ctx context.Context, now time.Time, batch []notice) (int, error) {
	arg := db.ClaimNoticesParams{Now: now.Unix()}
	for _, n := range batch {
		arg.UserIds, arg.Kinds, arg.Periods = append(arg.UserIds, n.user), append(arg.Kinds, n.kind), append(arg.Periods, n.period)
	}
	told := 0
	err := s.st.TxRC(ctx, func(q *db.Queries) error {
		if err := feed.Lock(ctx, q); err != nil {
			return err
		}
		rows, err := q.ClaimNotices(ctx, arg)
		if err != nil {
			return err
		}
		items := make([]feed.Item, len(rows))
		for i, r := range rows {
			items[i] = item(notice{user: r.UserID, kind: r.Kind, period: r.Period}, r.TgID)
		}
		told = len(items)
		return feed.EmitBatch(ctx, q, now, items)
	})
	if err != nil {
		return 0, err
	}
	if told > 0 {
		s.hub.Kick()
	}
	return told, nil
}

// item is the event of a notice; tgID is the account of its subscription, 0 for none.
func item(n notice, tgID int64) feed.Item {
	it := feed.Item{UserID: n.user, TgID: tgID,
		Dedupe: "notice:" + n.kind + ":" + strconv.FormatInt(n.user, 10) + ":" + strconv.FormatInt(n.period, 10)}
	switch n.kind {
	case expire3d:
		it.Type, it.Data = events.UserExpiring, events.Notice{Days: 3, ExpiresAt: n.period}
	case expire1d:
		it.Type, it.Data = events.UserExpiring, events.Notice{Days: 1, ExpiresAt: n.period}
	case expired:
		it.Type, it.Data = events.UserExpired, events.Notice{ExpiresAt: n.period}
	case traffic90:
		it.Type, it.Data = events.Traffic90, events.Notice{PeriodFrom: n.period}
	case traffic100:
		it.Type, it.Data = events.Traffic100, events.Notice{PeriodFrom: n.period}
	}
	return it
}
