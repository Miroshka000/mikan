package domain

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"mikan/internal/panel/action"
	"mikan/internal/panel/events"
	"mikan/internal/panel/events/feed"
	"mikan/internal/panel/model"
	"mikan/internal/panel/store/db"
)

// What an addon gives a subscription (users:grant): the domain tells how much of the addon's
// budgets it spends (action.Spend), as only it knows a month in days and the traffic a reset gives
// back, and tells the addons of it by user.granted, both in the transaction that gives. Whatever a
// budget does not measure an addon does not give. The admin's own grants are as they were.

// Why an addon gives a subscription no days.
var (
	// ErrUserDisabled: days turn a subscription on, and turning on is another scope's.
	ErrUserDisabled = errors.New("user_disabled")
	// ErrNoTermEnd: days would give one that never ends an end.
	ErrNoTermEnd = errors.New("no_term_end")
)

// ErrPeriodTraffic: an addon does not reset the traffic of a subscription that holds some until the end
// of the period, as a reset ends it.
var ErrPeriodTraffic = errors.New("period_traffic")

// UnboundedError is a grant without an amount its budget could be spent by: no end, no limit.
type UnboundedError struct {
	Field  string // of the request's body
	Budget action.Budget
}

func (e *UnboundedError) Error() string { return e.Field + ": no amount in " + string(e.Budget) }

func byAddon(ctx context.Context) bool { return action.By(ctx) == action.Addon }

// toldGranted tells the addons what the addon that acts gave userID, as the last step of the
// transaction that gave it. Nobody else's grant is such an event, and one of nothing is none.
func toldGranted(ctx context.Context, q *db.Queries, now time.Time, userID int64, g events.Granted) error {
	if !byAddon(ctx) || g.Days == 0 && g.Bytes == 0 {
		return nil
	}
	tg, err := linkedAccount(ctx, q, userID)
	if err != nil {
		return err
	}
	g.Addon = action.AddonRef(ctx)
	return feed.Emit(ctx, q, now, events.UserGranted, userID, tg, g, "")
}

// daysBetween is the time from from to to (unix seconds) in days, a part of one for a whole.
func daysBetween(from, to int64) int64 { return max(to-from+day-1, 0) / day }

// extend adds e to the term of id: the extension of the admin, or an addon's.
func (s *Users) extend(ctx context.Context, id int64, e Extension) (db.User, error) {
	if !byAddon(ctx) {
		return s.Update(ctx, id, Patch{Extend: &e})
	}
	var out db.User
	err := s.st.Tx(ctx, func(q *db.Queries) (err error) {
		out, err = s.extendGranted(ctx, q, id, e)
		return err
	})
	if err == nil {
		s.Changed()
	}
	return out, err
}

func (s *Users) extendGranted(ctx context.Context, q *db.Queries, id int64, e Extension) (db.User, error) {
	u, err := q.GetUser(ctx, id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return u, ErrNotFound
	case err != nil:
		return u, err
	case u.Status == model.StateDisabled:
		return u, ErrUserDisabled
	case !u.ExpiresAt.Valid:
		return u, ErrNoTermEnd
	}
	out, err := s.updateOn(ctx, q, id, Patch{Extend: &e})
	if err != nil {
		return out, err
	}
	// Read after the extension: a clock read before it would make a day of a second gone since.
	now := s.now()
	days := daysBetween(max(now.Unix(), u.ExpiresAt.Int64), out.ExpiresAt.Int64)
	action.Spend(ctx, action.Days, days)
	return out, toldGranted(ctx, q, now, id, events.Granted{Days: days})
}

// nextTermGranted is the term an addon gives u on its next tariff t, and the days it comes to from
// the end of the one u is on, up to the billing day. The term is fixed as of now: left to the
// tariff, it would be whatever the tariff's is by the switch, and not what was spent.
func nextTermGranted(ctx context.Context, u db.User, t db.Tariff, term sql.NullInt64, now time.Time) (sql.NullInt64, int64, error) {
	days := termDays(t, term)
	if days <= 0 {
		return term, 0, &UnboundedError{Field: "term_days", Budget: action.Days}
	}
	billingDay := t.BillingDay
	if !billingDay.Valid {
		billingDay = u.BillingDay
	}
	from := max(now.Unix(), u.ExpiresAt.Int64)
	given := daysBetween(from, tariffExpiry(time.Unix(from, 0).UTC(), durationTariff{days, billingDay}).Int64)
	action.Spend(ctx, action.Switches, 1)
	action.Spend(ctx, action.Days, given)
	return sql.NullInt64{Int64: days, Valid: true}, given, nil
}

// boostGranted spends the volume of a boost an addon gives; one bound by time alone, or of no speed
// limit, has no volume to go by.
func boostGranted(ctx context.Context, in BoostGrantInput) (int64, error) {
	switch {
	case in.Unlimited:
		return 0, &UnboundedError{Field: "unlimited", Budget: action.Bytes}
	case in.VolumeBytes == nil || *in.VolumeBytes <= 0:
		return 0, &UnboundedError{Field: "volume_bytes", Budget: action.Bytes}
	}
	action.Spend(ctx, action.Bytes, *in.VolumeBytes)
	return *in.VolumeBytes, nil
}

// resetGranted is the reset of u by an addon: it gives back, and spends, what the main traffic and
// every server group have counted, and changes nothing when that is nothing. It is no new period to
// all it means otherwise (StartPeriod): the boost the tariff gives on one is no budget's, and traffic
// held until the end of the period is not the addon's to end, so there is no reset then.
func resetGranted(ctx context.Context, q *db.Queries, u db.User, now time.Time) (int64, error) {
	pools, err := q.ListUserPools(ctx, u.ID)
	if err != nil {
		return 0, err
	}
	used := u.UsedUp + u.UsedDown
	for _, p := range pools {
		used += p.UsedUp + p.UsedDown
	}
	action.Spend(ctx, action.Bytes, used)
	if used == 0 {
		return 0, nil
	}
	held, err := q.HasPeriodGrants(ctx, db.HasPeriodGrantsParams{UserID: u.ID, Now: now.Unix()})
	if err != nil {
		return 0, err
	}
	if held {
		return 0, ErrPeriodTraffic
	}
	return used, dropCounters(ctx, q, u.ID, now.Unix(), now)
}

// poolsGranted spends what the limits of sets add to those userID has (UserPool rows), read under
// the lock of the user. A group without a limit of its own had none to add to; a lower limit, or a
// closed group, spends nothing and gives nothing back.
func poolsGranted(ctx context.Context, q *db.Queries, u db.User, sets []db.SetUserPoolParams) (events.Granted, error) {
	rows, err := q.ListUserPools(ctx, u.ID)
	if err != nil {
		return events.Granted{}, err
	}
	action.Checked(ctx) // a list that raises nothing is reckoned too
	var given events.Granted
	raised := 0
	for _, set := range sets {
		was, mode := UserPoolOf(rows, set.PoolID)
		if set.Mode == PoolUnlimited || opensUnlimited(u, mode, set.Mode) {
			return events.Granted{}, &UnboundedError{Field: "pools", Budget: action.Bytes}
		}
		if set.Mode != PoolOwn || mode == PoolUnlimited {
			continue
		}
		if more := set.TrafficLimit.Int64 - was.TrafficLimit.Int64; more > 0 {
			action.Spend(ctx, action.Bytes, more)
			given.Bytes += more
			given.PoolID = set.PoolID
			raised++
		}
	}
	if raised > 1 {
		given.PoolID = 0 // the sum is of no one group
	}
	return given, nil
}

// opensUnlimited: a group limited or closed so far goes to the main traffic of a subscription
// whose main traffic has no limit, which is the mode unlimited by another name.
func opensUnlimited(u db.User, was, mode string) bool {
	return mode == PoolMain && (was == PoolOwn || was == PoolClosed) && !u.TrafficLimit.Valid
}

// SetPoolsOn sets how userID holds the server groups of sets, on q's transaction; the caller tells
// the nodes and the addons (Changed).
func (s *Users) SetPoolsOn(ctx context.Context, q *db.Queries, userID int64, sets []db.SetUserPoolParams) error {
	if _, err := q.LockUser(ctx, userID); errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	var given events.Granted
	if byAddon(ctx) {
		u, err := q.GetUser(ctx, userID)
		if err != nil {
			return err
		}
		if given, err = poolsGranted(ctx, q, u, sets); err != nil {
			return err
		}
	}
	for _, set := range sets {
		set.UserID = userID
		if err := q.SetUserPool(ctx, set); err != nil {
			return err
		}
	}
	if err := GroupGrantsToMain(ctx, q, userID); err != nil {
		return err
	}
	return toldGranted(ctx, q, s.now(), userID, given)
}
