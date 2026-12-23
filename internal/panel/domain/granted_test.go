package domain

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	"mikan/internal/panel/action"
	"mikan/internal/panel/events"
	"mikan/internal/panel/store/db"
)

const grantRef = "acme/bot"

// What an addon gives spends the budgets by what the subscription gets of it, and is told by one
// user.granted with the addon's ref and nothing beside it; what no budget measures it does not
// give, and the subscription stays as it was (§4.6).
func TestAddonGrantsSpendWhatTheyGive(t *testing.T) {
	now := time.Unix(1_800_000_000, 0) // 15 January 2027
	st, users, _ := setup(t, &now)
	background := context.Background()
	const gib = int64(1) << 30
	tariff := func(days int64, billingDay sql.NullInt64) int64 {
		var id int64
		if err := st.DB.QueryRow(`INSERT INTO tariffs (name, duration_days, billing_day, created_at) VALUES ('t', $1, $2, 1) RETURNING id`, days, billingDay).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	month, endless, billed := tariff(30, sql.NullInt64{}), tariff(0, sql.NullInt64{}), tariff(30, sql.NullInt64{Int64: 1, Valid: true})
	mustExec(t, st, `INSERT INTO traffic_pools (id, name, created_at) VALUES (1, 'a', 1), (2, 'b', 1), (3, 'c', 1), (4, 'd', 1)`)
	unbounded := func(field string, b action.Budget) error { return &UnboundedError{Field: field, Budget: b} }
	extend := func(days int64) func(context.Context, int64) error {
		return func(ctx context.Context, id int64) error { _, err := users.Extend(ctx, id, days); return err }
	}
	months := func(ctx context.Context, id int64) error { _, err := users.ExtendMonths(ctx, id, 1); return err }
	next := func(tariff int64, term sql.NullInt64) func(context.Context, int64) error {
		return func(ctx context.Context, id int64) error {
			_, _, err := users.SetNextTariff(ctx, id, NextTariff{TariffID: tariff, TermDays: term})
			return err
		}
	}
	boost := func(in BoostGrantInput) func(context.Context, int64) error {
		return func(ctx context.Context, id int64) error { _, err := users.GrantBoost(ctx, id, in); return err }
	}
	reset := func(ctx context.Context, id int64) error { _, err := users.ResetTraffic(ctx, id); return err }
	pools := func(sets ...db.SetUserPoolParams) func(context.Context, int64) error {
		return func(ctx context.Context, id int64) error {
			return st.Tx(ctx, func(q *db.Queries) error { return users.SetPoolsOn(ctx, q, id, sets) })
		}
	}
	set := func(pool int64, mode string, limit int64) db.SetUserPoolParams {
		return db.SetUserPoolParams{PoolID: pool, Mode: mode, TrafficLimit: sql.NullInt64{Int64: limit, Valid: limit != 0}}
	}
	type spent = map[action.Budget]int64
	const held = `INSERT INTO user_pools (user_id, pool_id, mode, traffic_limit, used_up, used_down) VALUES
		($1, 1, 'own', 5368709120, 300, 200), ($1, 2, 'closed', NULL, 0, 0), ($1, 3, 'unlimited', NULL, 0, 0)`
	const noLimit = `UPDATE users SET traffic_limit = NULL WHERE id = $1`
	for _, c := range []struct {
		name  string
		given []string // what the subscription is before, by its id
		do    func(ctx context.Context, id int64) error
		spent spent
		told  events.Granted
		err   error
	}{
		{name: "days", do: extend(10), spent: spent{action.Days: 10}, told: events.Granted{Days: 10}},
		{name: "a month from 10 February", given: []string{`UPDATE users SET expires_at = 1802246400 WHERE id = $1`}, do: months,
			spent: spent{action.Days: 28}, told: events.Granted{Days: 28}},
		{name: "a month to the billing day", given: []string{`UPDATE users SET expires_at = 1802246400, billing_day = 1 WHERE id = $1`}, do: months,
			spent: spent{action.Days: 19}, told: events.Granted{Days: 19}},
		{name: "days after the term", given: []string{`UPDATE users SET expires_at = 1799000000 WHERE id = $1`}, do: extend(5),
			spent: spent{action.Days: 5}, told: events.Granted{Days: 5}},
		{name: "days to an endless one", given: []string{`UPDATE users SET expires_at = NULL WHERE id = $1`}, do: extend(5), err: ErrNoTermEnd},
		{name: "days to one turned off", given: []string{`UPDATE users SET status = 'disabled' WHERE id = $1`}, do: months, err: ErrUserDisabled},
		{name: "traffic of a group", given: []string{held}, do: func(ctx context.Context, id int64) error {
			_, err := users.Grant(ctx, id, GrantInput{PoolID: 1, Bytes: 5 * gib, Lifetime: LifetimeUsed})
			return err
		}, spent: spent{action.Bytes: 5 * gib}, told: events.Granted{Bytes: 5 * gib, PoolID: 1}},
		{name: "the next tariff", do: next(month, sql.NullInt64{Int64: 7, Valid: true}),
			spent: spent{action.Switches: 1, action.Days: 7}, told: events.Granted{Days: 7}},
		{name: "the next tariff by its own term", do: next(month, sql.NullInt64{}),
			spent: spent{action.Switches: 1, action.Days: 30}, told: events.Granted{Days: 30}},
		{name: "the next tariff to its billing day", given: []string{`UPDATE users SET expires_at = 1802246400 WHERE id = $1`},
			do: next(billed, sql.NullInt64{Int64: 1, Valid: true}), spent: spent{action.Switches: 1, action.Days: 19}, told: events.Granted{Days: 19}},
		{name: "an endless next tariff", do: next(endless, sql.NullInt64{}), err: unbounded("term_days", action.Days)},
		{name: "an endless term of the next tariff", do: next(month, sql.NullInt64{Valid: true}), err: unbounded("term_days", action.Days)},
		{name: "limits of groups", given: []string{held}, do: pools(set(1, PoolOwn, 8*gib), set(2, PoolOwn, 2*gib), set(3, PoolOwn, gib), set(4, PoolClosed, 0)),
			spent: spent{action.Bytes: 5 * gib}, told: events.Granted{Bytes: 5 * gib}},
		{name: "the limit of a group", given: []string{held}, do: pools(set(1, PoolOwn, 6*gib)),
			spent: spent{action.Bytes: gib}, told: events.Granted{Bytes: gib, PoolID: 1}},
		{name: "a lower limit", given: []string{held}, do: pools(set(1, PoolOwn, gib))},
		{name: "no groups", do: pools()},
		{name: "a group without a limit", given: []string{held}, do: pools(set(1, PoolUnlimited, 0)), err: unbounded("pools", action.Bytes)},
		{name: "a group to the main traffic without a limit", given: []string{held, noLimit}, do: pools(set(2, PoolMain, 0)), err: unbounded("pools", action.Bytes)},
		{name: "a boost of a volume", do: boost(BoostGrantInput{SpeedMbps: 100000, VolumeBytes: ptr(gib)}),
			spent: spent{action.Bytes: gib}, told: events.Granted{Bytes: gib}},
		{name: "a boost of a time", do: boost(BoostGrantInput{SpeedMbps: 100000, DurationMinutes: ptr(int64(60))}), err: unbounded("volume_bytes", action.Bytes)},
		{name: "a boost without a limit of speed", do: boost(BoostGrantInput{Unlimited: true, VolumeBytes: ptr(gib)}), err: unbounded("unlimited", action.Bytes)},
		{name: "a reset", given: []string{held, `UPDATE users SET used_up = 1000, used_down = 2000 WHERE id = $1`}, do: reset,
			spent: spent{action.Bytes: 3500}, told: events.Granted{Bytes: 3500}},
		{name: "a reset of nothing", do: reset},
	} {
		t.Run(c.name, func(t *testing.T) {
			u, err := users.Create(background, CreateInput{Name: "u", TariffID: month})
			if err != nil {
				t.Fatal(err)
			}
			mustExec(t, st, `UPDATE users SET traffic_limit = $2, speed_limit = 50 WHERE id = $1`, u.ID, gib)
			for _, query := range c.given {
				mustExec(t, st, query, u.ID)
			}
			before, _ := st.Q.GetUser(background, u.ID)
			ledger := new(action.Ledger)
			ctx := action.With(background, action.Call{Actor: action.Addon, AddonRef: grantRef, Ledger: ledger})
			told := newEvents(t, st, func() error {
				if err := c.do(ctx, u.ID); c.err == nil && err != nil || c.err != nil && (err == nil || err.Error() != c.err.Error()) {
					t.Errorf("err %v, want %v", err, c.err)
				}
				return nil
			})
			if c.err != nil {
				after, _ := st.Q.GetUser(background, u.ID)
				if after != before || len(told) != 0 {
					t.Errorf("refused, it changed the subscription to %+v and told %v", after, typesOf(told))
				}
				return
			}
			got := ledger.Spent()
			maps.DeleteFunc(got, func(_ action.Budget, n int64) bool { return n == 0 })
			if !ledger.Reckoned() || !maps.Equal(got, c.spent) {
				t.Errorf("spent %v (reckoned %t), want %v", got, ledger.Reckoned(), c.spent)
			}
			if c.told == (events.Granted{}) {
				if len(told) != 0 {
					t.Errorf("a grant of nothing told %v", typesOf(told))
				}
				return
			}
			c.told.Addon = grantRef
			if len(told) != 1 || told[0].Type != events.UserGranted || told[0].UserID.Int64 != u.ID {
				t.Fatalf("told %v", typesOf(told))
			}
			if got := dataAs[events.Granted](t, told[0]); got != c.told {
				t.Errorf("told %+v, want %+v", got, c.told)
			}
		})
	}
}

// A reset by an addon gives back the traffic it spent the budget for and nothing else: the boost of the
// tariff is not given anew, and the traffic somebody paid for until the end of the period is not ended.
func TestAddonResetGivesBackTrafficAlone(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, users, _ := setup(t, &now)
	background := context.Background()
	raw, err := EncodeTariffBoost(&TariffBoostConfig{SpeedMbps: 200, VolumeBytes: GiB, Triggers: BoostTriggers{OnReset: true}})
	if err != nil {
		t.Fatal(err)
	}
	tariffs, _ := st.Q.ListTariffs(background)
	mustExec(t, st, `UPDATE tariffs SET boost = $1`, raw)
	const (
		used    = `UPDATE users SET used_down = 1000 WHERE id = $1`
		period  = `INSERT INTO traffic_grants (user_id, bytes, remaining, lifetime, source, created_at) VALUES ($1, 500, 500, 'period', 'purchase', 1)`
		over    = `UPDATE traffic_grants SET expires_at = 2 WHERE user_id = $1`
		spent   = `UPDATE traffic_grants SET remaining = 0 WHERE user_id = $1`
		forever = `UPDATE traffic_grants SET lifetime = 'used' WHERE user_id = $1`
	)
	for _, c := range []struct {
		name  string
		given []string
		spent int64
		err   error
	}{
		{name: "nothing used", given: []string{period}},
		{name: "traffic of the period", given: []string{used, period}, err: ErrPeriodTraffic},
		{name: "traffic of a period that ended", given: []string{used, period, over}, spent: 1000},
		{name: "traffic of the period used up", given: []string{used, period, spent}, spent: 1000},
		{name: "traffic without an end", given: []string{used, period, forever}, spent: 1000},
	} {
		t.Run(c.name, func(t *testing.T) {
			u, err := users.Create(background, CreateInput{Name: "u", TariffID: tariffs[0].ID})
			if err != nil {
				t.Fatal(err)
			}
			mustExec(t, st, `UPDATE users SET speed_limit = 50 WHERE id = $1`, u.ID)
			for _, query := range c.given {
				mustExec(t, st, query, u.ID)
			}
			held, _ := st.Q.ListUserGrants(background, u.ID)
			before, _ := st.Q.GetUser(background, u.ID)
			ledger := new(action.Ledger)
			_, err = users.ResetTraffic(action.With(background, action.Call{Actor: action.Addon, AddonRef: grantRef, Ledger: ledger}), u.ID)
			if !errors.Is(err, c.err) {
				t.Fatalf("err %v, want %v", err, c.err)
			}
			if got := ledger.Spent()[action.Bytes]; c.err == nil && (!ledger.Reckoned() || got != c.spent) {
				t.Errorf("spent %d (reckoned %t), want %d", got, ledger.Reckoned(), c.spent)
			}
			if after, _ := st.Q.GetUser(background, u.ID); c.spent == 0 && after != before || c.spent != 0 && after.UsedDown != 0 {
				t.Errorf("the subscription is %+v, was %+v", after, before)
			}
			if after, _ := st.Q.ListUserGrants(background, u.ID); !slices.Equal(after, held) {
				t.Errorf("the traffic held is %+v, was %+v", after, held)
			}
			if b, err := st.Q.GetUserBoost(background, u.ID); !errors.Is(err, sql.ErrNoRows) {
				t.Errorf("it gave the boost %+v (%v)", b, err)
			}
		})
	}
}

// A term that ends on a billing day gives no more days than were spent on it, though the switch has moved
// since and the nearest such day is too close by then.
func TestAddonNextTariffGivesWhatItSpent(t *testing.T) {
	now := time.Date(2027, time.January, 10, 0, 0, 0, 0, time.UTC)
	st, users, _ := setup(t, &now)
	ledger := new(action.Ledger)
	ctx := action.With(context.Background(), action.Call{Actor: action.Addon, AddonRef: grantRef, Ledger: ledger})
	tariffs, _ := st.Q.ListTariffs(ctx)
	u, err := users.Create(ctx, CreateInput{Name: "u", TariffID: tariffs[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	ends := time.Date(2027, time.January, 17, 0, 0, 0, 0, time.UTC)
	mustExec(t, st, `UPDATE users SET expires_at = $2 WHERE id = $1`, u.ID, ends.Unix())
	mustExec(t, st, `UPDATE tariffs SET billing_day = 1, duration_days = 30 WHERE id = $1`, tariffs[2].ID)
	if _, _, err := users.SetNextTariff(ctx, u.ID, NextTariff{TariffID: tariffs[2].ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := users.Extend(ctx, u.ID, 1); err != nil {
		t.Fatal(err)
	}
	now = ends.AddDate(0, 0, 1)
	if n, err := users.SwitchDue(context.Background()); err != nil || n != 1 {
		t.Fatalf("%d switched, %v", n, err)
	}
	if u, err = st.Q.GetUser(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	if got, want := time.Unix(u.ExpiresAt.Int64, 0).UTC(), time.Date(2027, time.February, 2, 0, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Errorf("the term ends on %s, want %s: 15 days for the tariff and one for the extension", got, want)
	}
}

// The next tariff an addon sets has the days it was spent for, whatever becomes of the tariff, and
// one that takes over at once is told as both.
func TestAddonNextTariffKeepsItsTerm(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, users, _ := setup(t, &now)
	ctx := action.With(context.Background(), action.Call{Actor: action.Addon, AddonRef: grantRef, Ledger: new(action.Ledger)})
	tariffs, _ := st.Q.ListTariffs(ctx)
	u, err := users.Create(ctx, CreateInput{Name: "u", TariffID: tariffs[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	next := NextTariff{TariffID: tariffs[2].ID}
	if _, _, err := users.SetNextTariff(ctx, u.ID, next); err != nil {
		t.Fatal(err)
	}
	if n, _, err := NextTariffOf(ctx, st.Q, u.ID); err != nil || n.TermDays != (sql.NullInt64{Int64: tariffs[2].DurationDays, Valid: true}) {
		t.Errorf("the term is %+v, %v, want %d days", n.TermDays, err, tariffs[2].DurationDays)
	}
	mustExec(t, st, `UPDATE users SET expires_at = $2 WHERE id = $1`, u.ID, now.Unix()-1)
	told := newEvents(t, st, func() error {
		_, switched, err := users.SetNextTariff(ctx, u.ID, next)
		if !switched {
			t.Error("a term that is over does not switch")
		}
		return err
	})
	if !slices.Equal(typesOf(told), []string{events.UserSwitched, events.UserGranted}) {
		t.Errorf("told %v", typesOf(told))
	}
}
