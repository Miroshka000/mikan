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
	s := Subject{userID: userID, tgID: tgID}
	arg := db.ListEventSubjectsParams{Now: now.Unix(), UserIds: []int64{}, TgIds: []int64{}}
	switch {
	case userID != 0:
		arg.UserIds = append(arg.UserIds, userID)
	case tgID != 0:
		arg.TgIds = append(arg.TgIds, tgID)
	default:
		return s, nil
	}
	rows, err := q.ListEventSubjects(ctx, arg)
	if err != nil {
		return Subject{}, fmt.Errorf("the subject of an event: %w", err)
	}
	s.kept = &events.SubjectState{Subscriptions: make([]events.SubscriptionState, 0, len(rows))}
	for _, r := range rows {
		s.kept.Subscriptions = append(s.kept.Subscriptions, subscriptionState(r, now))
		if tgID == 0 {
			s.kept.TgID = r.TgID
		}
	}
	return s, nil
}

// subscriptionState is r as the state keeps it.
func subscriptionState(r db.ListEventSubjectsRow, now time.Time) events.SubscriptionState {
	u := model.User{Status: r.Status, ExpiresAt: r.ExpiresAt, TrafficLimit: r.TrafficLimit, UsedUp: r.UsedUp, UsedDown: r.UsedDown}
	state := events.SubscriptionState{ID: r.ID, Name: r.Name, State: model.State(u, r.GrantsLeft, now), Tariff: r.TariffID, Group: r.GroupID,
		Folder: r.FolderID, Tags: tagsOf(r.Tags), ExpiresAt: r.ExpiresAt.Int64}
	if r.TrafficLimit.Valid {
		state.TrafficLimit = &r.TrafficLimit.Int64
	}
	return state
}

// tagsOf are the tags of a users row. One with a NUL in it is left out: jsonb takes none, and
// the event would fail the change it tells of; no segment names such a tag either.
func tagsOf(raw string) []string {
	var tags []string
	if err := json.Unmarshal([]byte(raw), &tags); err != nil || tags == nil {
		return []string{}
	}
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
