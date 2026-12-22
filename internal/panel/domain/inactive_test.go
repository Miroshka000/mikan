package domain

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"mikan/internal/panel/events"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// inactiveEnv makes subscriptions whose term ended and whose last connection were days ago,
// and what keeps them.
type inactiveEnv struct {
	t       *testing.T
	ctx     context.Context
	now     time.Time
	st      *store.Store
	users   *Users
	ch      *changes
	tariffs []db.Tariff
	ids     map[string]int64
}

func newInactiveEnv(t *testing.T) *inactiveEnv {
	e := &inactiveEnv{t: t, ctx: context.Background(), now: time.Unix(1_800_000_000, 0), ids: map[string]int64{}}
	e.st, e.users, e.ch = setup(t, &e.now)
	e.tariffs, _ = e.st.Q.ListTariffs(e.ctx)
	return e
}

func (e *inactiveEnv) at(daysAgo int64) sql.NullInt64 {
	return sql.NullInt64{Int64: e.now.Unix() - daysAgo*24*3600, Valid: true}
}

func (e *inactiveEnv) exec(query string, args ...any) {
	e.t.Helper()
	if _, err := e.st.DB.ExecContext(e.ctx, query, args...); err != nil {
		e.t.Fatalf("%s: %v", query, err)
	}
}

func (e *inactiveEnv) mk(name string, expires, online sql.NullInt64) int64 {
	e.t.Helper()
	u, err := e.users.Create(e.ctx, CreateInput{Name: name, TariffID: e.tariffs[1].ID})
	if err != nil {
		e.t.Fatal(err)
	}
	e.exec("UPDATE users SET expires_at = $1, online_at = $2 WHERE id = $3", expires, online, u.ID)
	e.ids[name] = u.ID
	return u.ID
}

func (e *inactiveEnv) link(id, tg int64) {
	e.t.Helper()
	if err := e.st.Q.LinkTg(e.ctx, db.LinkTgParams{UserID: id, TgID: tg, CreatedAt: e.now.Unix()}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *inactiveEnv) payment(id int64, status string) {
	e.t.Helper()
	e.exec(`INSERT INTO payments (provider, payload, tg_id, kind, user_id, tariff_id, tariff_name, amount, currency, status, created_at)
		VALUES ('stars', $1, 555, 'renew', $2, $3, 'Standard', 100, 'XTR', $4, $5)`, "payload-"+strconv.FormatInt(id, 10), id, e.tariffs[1].ID, status, e.now.Unix())
}

func (e *inactiveEnv) gone(id int64) bool {
	_, err := e.users.Get(e.ctx, id)
	return err != nil
}

// The removal reaches a subscription the rules' days after both its end and its last
// connection, and keeps one that holds something of its subscriber's: money on the linked
// account's balance, a payment not applied yet, a top-up waiting for the admin, traffic
// packages still running. One whose term waits, one a next tariff follows and one without
// an end are not inactive at all. The list is the same whether the rules are on or not;
// only on do they remove, oldest first, at most so many a round, each with its line in the
// journal and its event.
func TestRemoveInactive(t *testing.T) {
	e := newInactiveEnv(t)
	st, users, ch, ctx, now, tariffs, ids := e.st, e.users, e.ch, e.ctx, e.now, e.tariffs, e.ids
	day := int64(24 * 3600)
	at, exec, mk, link, payment := e.at, e.exec, e.mk, e.link, e.payment

	mk("due", at(40), sql.NullInt64{})
	mk("seen long ago", at(40), at(35))
	mk("seen lately", at(40), at(10))
	mk("ended lately", at(20), sql.NullInt64{})
	link(mk("with money", at(41), sql.NullInt64{}), 101)
	exec("INSERT INTO balances (tg_id, amount, updated_at) VALUES (101, 500, $1)", now.Unix())
	link(mk("with an empty balance", at(41), sql.NullInt64{}), 102)
	exec("INSERT INTO balances (tg_id, amount, updated_at) VALUES (102, 0, $1)", now.Unix())
	payment(mk("with an invoice open", at(42), sql.NullInt64{}), "pending")
	payment(mk("paid, not applied", at(42), sql.NullInt64{}), "paid")
	payment(mk("paid and applied", at(42), sql.NullInt64{}), "applied")
	link(mk("with a top-up waiting", at(43), sql.NullInt64{}), 103)
	exec("INSERT INTO topups (tg_id, amount, currency, status, created_at) VALUES (103, 50000, 'RUB', 'pending', $1)", now.Unix())
	granted := mk("with a package running", at(44), sql.NullInt64{})
	u, _ := users.Get(ctx, granted)
	if _, err := GrantTx(ctx, st.Q, u, GrantSpec{Bytes: GiB, Lifetime: LifetimeUsed, Source: SourceAdmin}, now); err != nil {
		t.Fatal(err)
	}
	spent := mk("with a package over", at(44), sql.NullInt64{})
	u, _ = users.Get(ctx, spent)
	if _, err := GrantTx(ctx, st.Q, u, GrantSpec{Bytes: GiB, Lifetime: LifetimeDays, Days: 1, Source: SourceAdmin}, now.Add(-30*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	mk("endless", sql.NullInt64{}, sql.NullInt64{})
	waits := mk("waits", at(45), sql.NullInt64{})
	if err := waitForConnection(ctx, st.Q, waits, now); err != nil {
		t.Fatal(err)
	}
	followed := mk("followed", at(45), sql.NullInt64{})
	if err := st.Q.SetNextTariff(ctx, db.SetNextTariffParams{UserID: followed, TariffID: tariffs[2].ID, CreatedAt: now.Unix()}); err != nil {
		t.Fatal(err)
	}

	rules := RemovalRules{Days: 30}
	list, err := users.Inactive(ctx, rules)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"due": "", "seen long ago": "", "with an empty balance": "", "paid and applied": "", "with a package over": "",
		"with money": KeepBalance, "with an invoice open": KeepPayment, "paid, not applied": KeepPayment,
		"with a top-up waiting": KeepPayment, "with a package running": KeepGrant,
	}
	got := map[string]string{}
	for i, iu := range list {
		got[iu.Name] = iu.Keep
		if i > 0 && iu.ExpiresAt.Before(list[i-1].ExpiresAt) {
			t.Errorf("%s comes after a later end", iu.Name)
		}
	}
	if len(got) != len(want) {
		t.Errorf("listed %v, want %v", got, want)
	}
	for name, keep := range want {
		if k, ok := got[name]; !ok || k != keep {
			t.Errorf("%s: listed %v, kept for %q, want %q", name, ok, k, keep)
		}
	}

	// Off, nothing goes.
	if n, err := users.RemoveInactive(ctx, rules, 100); err != nil || n != 0 {
		t.Fatalf("off: removed %d %v", n, err)
	}
	rules.On = true
	pushes := ch.policies
	if n, err := users.RemoveInactive(ctx, rules, 2); err != nil || n != 2 {
		t.Fatalf("a round of two: %d %v", n, err)
	}
	if n, err := users.RemoveInactive(ctx, rules, 100); err != nil || n != 3 {
		t.Fatalf("the rest: %d %v", n, err)
	}
	if ch.policies != pushes+2 {
		t.Fatalf("the nodes were told %d times, want once a round", ch.policies-pushes)
	}
	for name, id := range ids {
		_, err := users.Get(ctx, id)
		keep, listed := want[name]
		if gone := err != nil; gone != (listed && keep == "") {
			t.Errorf("%s: gone %v (%v)", name, gone, err)
		}
	}
	var lines int
	if err := st.DB.QueryRowContext(ctx, "SELECT count(*) FROM audit_log WHERE action = 'user.remove_inactive' AND admin_id IS NULL").Scan(&lines); err != nil || lines != 5 {
		t.Fatalf("journal lines %d %v", lines, err)
	}
	var removed []db.AddonEvent
	for _, e := range feedOf(t, st) {
		if e.Type == events.UserRemoved {
			removed = append(removed, e)
		}
	}
	if len(removed) != 5 {
		t.Fatalf("told %d removals", len(removed))
	}
	for _, e := range removed {
		var r events.Removed
		if err := json.Unmarshal([]byte(e.Data), &r); err != nil || r.By != events.RemovedInactive || r.Days != 30 || r.ExpiredAt >= now.Unix()-30*day {
			t.Errorf("removal told %s: %+v %v", e.Data, r, err)
		}
		if e.UserID.Int64 == ids["with an empty balance"] && e.TgID.Int64 != 102 {
			t.Errorf("the linked account is not told: %+v", e)
		}
		if e.UserID.Int64 == ids["seen long ago"] && r.OnlineAt != now.Unix()-35*day {
			t.Errorf("the last connection is not told: %+v", r)
		}
		if kept := stateOf(t, e).Subscriptions; len(kept) != 1 || kept[0].ID != e.UserID.Int64 || kept[0].State != StateExpired || kept[0].Tariff == 0 {
			t.Errorf("the event keeps %+v of the subscription removed", kept)
		}
	}
	// What is kept stays kept round after round.
	if n, err := users.RemoveInactive(ctx, rules, 100); err != nil || n != 0 {
		t.Fatalf("again: %d %v", n, err)
	}
}

// A round removes the subscriptions nothing keeps, so many at most: the kept ones before
// them, however many, do not take the round's places.
func TestKeptSubscriptionsDoNotHoldTheRemovalBack(t *testing.T) {
	e := newInactiveEnv(t)
	for i := range 3 {
		e.payment(e.mk("kept "+strconv.Itoa(i), e.at(60), sql.NullInt64{}), "pending")
	}
	first, second := e.mk("due first", e.at(50), sql.NullInt64{}), e.mk("due second", e.at(45), sql.NullInt64{})
	e.mk("due third", e.at(40), sql.NullInt64{})
	rules := RemovalRules{On: true, Days: 30}
	if n, err := e.users.RemoveInactive(e.ctx, rules, 2); err != nil || n != 2 {
		t.Fatalf("a round of two: %d %v", n, err)
	}
	for name, id := range e.ids {
		if want := id == first || id == second; e.gone(id) != want {
			t.Errorf("%s: gone %v, want %v", name, e.gone(id), want)
		}
	}
}

// The removal's own transaction looks at the subscription again: one that came to be kept,
// or renewed, since the round listed it stays.
func TestRemovalChecksTheSubscriptionAgain(t *testing.T) {
	e := newInactiveEnv(t)
	rules := RemovalRules{On: true, Days: 30}
	paid := e.mk("paid meanwhile", e.at(40), sql.NullInt64{})
	renewed := e.mk("renewed meanwhile", e.at(40), sql.NullInt64{})
	due := e.mk("due", e.at(40), sql.NullInt64{})
	listed, err := e.users.Inactive(e.ctx, rules)
	if err != nil || len(listed) != 3 {
		t.Fatalf("listed %+v %v", listed, err)
	}
	e.payment(paid, "pending")
	e.exec("UPDATE users SET expires_at = $1 WHERE id = $2", e.now.Add(30*24*time.Hour).Unix(), renewed)
	for id, want := range map[int64]bool{paid: false, renewed: false, due: true} {
		removed, err := e.users.removeInactive(e.ctx, rules, e.now, id)
		if err != nil || removed != want || e.gone(id) != want {
			t.Errorf("%d: removed %v (gone %v) %v, want %v", id, removed, e.gone(id), err, want)
		}
	}
}
