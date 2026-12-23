package domain

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	"mikan/internal/panel/audit"
	"mikan/internal/panel/events"
	"mikan/internal/panel/events/feed"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// The removal of inactive subscriptions: by the admin's RemovalRules, a subscription goes
// so many days after its term ended and after its last connection, both. Never one that
// still holds something of its subscriber's (Keep*), one whose term waits for its first
// connection, or one a next tariff follows. The admin sees the list before turning it on
// (Inactive); each removal has its line in the journal and its event.

// Why an inactive subscription stays (InactiveUser.Keep).
const (
	KeepBalance = "balance" // money on the balance of the account linked to it
	KeepPayment = "payment" // a payment of it not applied yet, or a top-up of the account waiting for the admin
	KeepGrant   = "grant"   // traffic packages still running
)

// InactiveUser is a subscription the removal rules reach: removed by the next round, or kept
// for Keep ("": not kept).
type InactiveUser struct {
	ID        int64
	Name      string
	TariffID  sql.NullInt64
	ExpiresAt time.Time
	OnlineAt  sql.NullInt64
	TgID      int64 // the account linked to it; 0: none
	Keep      string
}

func inactiveOf(r db.ListInactiveUsersRow) InactiveUser {
	u := InactiveUser{ID: r.ID, Name: r.Name, TariffID: r.TariffID, ExpiresAt: store.Time(r.ExpiresAt), OnlineAt: r.OnlineAt, TgID: r.TgID}
	switch {
	case r.HasBalance:
		u.Keep = KeepBalance
	case r.Paying || r.ToppingUp:
		u.Keep = KeepPayment
	case r.Granted:
		u.Keep = KeepGrant
	}
	return u
}

// removalBefore is the moment both the end of a term and the last connection must be at or
// before for the rules to reach the subscription now.
func removalBefore(rules RemovalRules, now time.Time) int64 {
	return now.Add(-time.Duration(rules.Days) * 24 * time.Hour).Unix()
}

// Inactive lists the subscriptions the rules reach now, the longest over first: those the
// next round removes and those it keeps, alike, whether the rules are on or not, so that the
// admin sees who would go before letting anyone go.
func (s *Users) Inactive(ctx context.Context, rules RemovalRules) ([]InactiveUser, error) {
	now := s.now()
	rows, err := s.st.Q.ListInactiveUsers(ctx, db.ListInactiveUsersParams{Now: now.Unix(), Before: removalBefore(rules, now)})
	if err != nil {
		return nil, err
	}
	out := make([]InactiveUser, len(rows))
	for i, r := range rows {
		out[i] = inactiveOf(r)
	}
	return out, nil
}

// RemoveInactive removes up to limit of the subscriptions the rules reach and nothing keeps,
// the longest over first; none while the rules are off. Each goes in a transaction of its
// own (removeInactive). It returns how many went.
func (s *Users) RemoveInactive(ctx context.Context, rules RemovalRules, limit int) (int, error) {
	if !rules.On || limit <= 0 {
		return 0, nil
	}
	now := s.now()
	rows, err := s.st.Q.ListInactiveUsers(ctx, db.ListInactiveUsersParams{Now: now.Unix(), Before: removalBefore(rules, now), Removable: true,
		Lim: sql.NullInt32{Int32: int32(limit), Valid: true}})
	if err != nil {
		return 0, err
	}
	n := 0
	for _, r := range rows {
		var removed bool
		if removed, err = s.removeInactive(ctx, rules, now, r.ID); err != nil {
			break
		}
		if removed {
			n++
		}
	}
	// The ones gone before a failure are gone all the same: the nodes drop them now.
	if n > 0 {
		s.hub.Kick()
		s.changes.PoliciesChanged()
	}
	return n, err
}

// removeInactive removes the subscription id if the rules still reach it and nothing keeps
// it, as its transaction sees it under its lock (a payment may have come since the list),
// with its line in the journal and its event (events.UserRemoved). It says whether it went.
func (s *Users) removeInactive(ctx context.Context, rules RemovalRules, now time.Time, id int64) (bool, error) {
	removed := false
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		removed = false
		if _, err := q.LockUserRowsForDelete(ctx, []int64{id}); err != nil {
			return err
		}
		row, err := q.GetInactiveUser(ctx, db.GetInactiveUserParams{Now: now.Unix(), Before: removalBefore(rules, now), UserID: id})
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		u := inactiveOf(db.ListInactiveUsersRow(row))
		if u.Keep != "" {
			return nil
		}
		// Read before the deletion: the event tells what the subscription was.
		subject, err := feed.SubjectOf(ctx, q, now, u.ID, u.TgID)
		if err != nil {
			return err
		}
		if err := deleteUsers(ctx, q, []int64{u.ID}, now.Unix()); err != nil {
			return err
		}
		// The line names the subscription: it is gone, and the journal is where the admin
		// finds who it was.
		details := map[string]any{"name": u.Name, "expired_at": u.ExpiresAt.Unix(), "days": rules.Days}
		if u.OnlineAt.Valid {
			details["online_at"] = u.OnlineAt.Int64
		}
		if err := audit.Write(ctx, q, now, audit.Entry{Action: "user.remove_inactive", TargetType: "user", TargetID: strconv.FormatInt(u.ID, 10), Details: details}); err != nil {
			return err
		}
		removed = true
		return subject.Emit(ctx, q, now, events.UserRemoved,
			events.Removed{By: events.RemovedInactive, ExpiredAt: u.ExpiresAt.Unix(), OnlineAt: u.OnlineAt.Int64, Days: rules.Days}, "")
	})
	return removed, err
}
