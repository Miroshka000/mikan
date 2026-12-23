package feed

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"mikan/internal/panel/events"
	"mikan/internal/panel/model"
	"mikan/internal/panel/store/db"
)

// Subject is whom an event is about, with what its subscriptions looked like when it was read
// (SubjectOf). The zero Subject is no subscriber: a node's event.
type Subject struct {
	userID, tgID int64
	kept         *events.SubjectState // nil: no subscriber
}

// SubjectOf reads the subscriber of an event as the caller's transaction has it now: the
// subscription userID, or with 0 every subscription of the account tgID.
func SubjectOf(ctx context.Context, q *db.Queries, now time.Time, userID, tgID int64) (Subject, error) {
	s := []Subject{{userID: userID, tgID: tgID}}
	if err := readSubjects(ctx, q, now, s); err != nil {
		return Subject{}, err
	}
	return s[0], nil
}

// readSubjects reads what the subscriptions of each of subjects look like, by one statement.
func readSubjects(ctx context.Context, q *db.Queries, now time.Time, subjects []Subject) error {
	arg := db.ListEventSubjectsParams{Now: now.Unix(), UserIds: []int64{}, TgIds: []int64{}}
	for _, s := range subjects {
		switch {
		case s.userID != 0:
			arg.UserIds = append(arg.UserIds, s.userID)
		case s.tgID != 0:
			arg.TgIds = append(arg.TgIds, s.tgID)
		}
	}
	if len(arg.UserIds)+len(arg.TgIds) == 0 {
		return nil
	}
	rows, err := q.ListEventSubjects(ctx, arg)
	if err != nil {
		return fmt.Errorf("the subject of an event: %w", err)
	}
	ofUser, ofAccount := map[int64][]db.ListEventSubjectsRow{}, map[int64][]db.ListEventSubjectsRow{}
	for _, r := range rows {
		ofUser[r.ID] = append(ofUser[r.ID], r)
		ofAccount[r.TgID] = append(ofAccount[r.TgID], r)
	}
	for i := range subjects {
		switch s := &subjects[i]; {
		case s.userID != 0:
			s.keep(ofUser[s.userID], now)
		case s.tgID != 0:
			s.keep(ofAccount[s.tgID], now)
		}
	}
	return nil
}

// keep takes rows as the subscriptions of s, with the account they are linked to when s names none.
func (s *Subject) keep(rows []db.ListEventSubjectsRow, now time.Time) {
	s.kept = &events.SubjectState{Subscriptions: make([]events.SubscriptionState, 0, len(rows))}
	for _, r := range rows {
		s.kept.Subscriptions = append(s.kept.Subscriptions, SubscriptionState(r, now))
		if s.tgID == 0 {
			s.kept.TgID = r.TgID
		}
	}
}

// SubscriptionState is r as the state keeps it.
func SubscriptionState(r db.ListEventSubjectsRow, now time.Time) events.SubscriptionState {
	u := model.User{Status: r.Status, ExpiresAt: r.ExpiresAt, TrafficLimit: r.TrafficLimit, UsedUp: r.UsedUp, UsedDown: r.UsedDown}
	state := events.SubscriptionState{ID: r.ID, Name: r.Name, State: model.State(u, r.GrantsLeft, now), Tariff: r.TariffID, Group: r.GroupID,
		Folder: r.FolderID, Tags: withoutNUL(model.DecodeTags(r.Tags)), ExpiresAt: r.ExpiresAt.Int64,
		Annotations: r.Annotations}
	if r.TrafficLimit.Valid {
		state.TrafficLimit = &r.TrafficLimit.Int64
	}
	return state
}

// withoutNUL is tags without those that have a NUL in them: jsonb takes none, and the event
// would fail the change it tells of; no segment names such a tag either.
func withoutNUL(tags []string) []string {
	return slices.DeleteFunc(tags, func(t string) bool { return strings.ContainsRune(t, 0) })
}

// state is the column's value, NULL for no subscriber.
func (s Subject) state() (sql.NullString, error) {
	if s.kept == nil {
		return sql.NullString{}, nil
	}
	raw, err := json.Marshal(s.kept)
	if err != nil {
		return sql.NullString{}, fmt.Errorf("the subject of an event: %w", err)
	}
	return sql.NullString{String: string(raw), Valid: true}, nil
}
