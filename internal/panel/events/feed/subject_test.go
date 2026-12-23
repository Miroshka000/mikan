package feed_test

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"mikan/internal/panel/events"
	"mikan/internal/panel/events/feed"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
)

var feedNow = time.Unix(1_800_000_000, 0)

const feedDay = int64(24 * 60 * 60)

func openFeed(t *testing.T) *store.Store {
	t.Helper()
	st, err := storetest.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func exec(t *testing.T, st *store.Store, query string, args ...any) {
	t.Helper()
	if _, err := st.DB.ExecContext(context.Background(), query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

// addUser adds the subscription id of tariff; the rest of its row a test sets itself.
func addUser(t *testing.T, st *store.Store, id, tariff int64) {
	t.Helper()
	exec(t, st, `INSERT INTO users (id, name, sub_token, tariff_id, period_start, created_at, updated_at)
		VALUES ($1::BIGINT, 'user ' || $1::BIGINT, 'token ' || $1::BIGINT, NULLIF($2::BIGINT, 0), 1, 1, 1)`, id, tariff)
}

func emit(t *testing.T, st *store.Store, now time.Time, typ string, userID, tgID int64, dedupe string) {
	t.Helper()
	if err := st.Tx(context.Background(), func(q *db.Queries) error {
		return feed.Emit(context.Background(), q, now, typ, userID, tgID, map[string]int{}, dedupe)
	}); err != nil {
		t.Fatal(err)
	}
}

// lastState is what the newest event keeps of its subject; nil for NULL.
func lastState(t *testing.T, st *store.Store) *events.SubjectState {
	t.Helper()
	evs, err := st.Q.ListAddonEvents(context.Background(), db.ListAddonEventsParams{Types: []string{}, Lim: 1000})
	if err != nil || len(evs) == 0 {
		t.Fatalf("%d events, %v", len(evs), err)
	}
	last := evs[len(evs)-1].SubjectState
	if !last.Valid {
		return nil
	}
	var state events.SubjectState
	if err := json.Unmarshal([]byte(last.String), &state); err != nil {
		t.Fatalf("state %s: %v", last.String, err)
	}
	return &state
}

// An event keeps its subscription as it is right then: the group its own card gives over the
// tariff's, the folder, the tags, the state its term and traffic put it in.
func TestEmitKeepsTheStateOfItsSubscription(t *testing.T) {
	st := openFeed(t)
	exec(t, st, `INSERT INTO tariffs (id, name, duration_days, created_at) VALUES (3, 'Month', 30, 1), (4, 'Year', 365, 1)`)
	exec(t, st, `INSERT INTO user_groups (id, name, created_at) VALUES (7, 'own', 1), (8, 'of the tariff', 1)`)
	exec(t, st, `INSERT INTO user_group_tariffs (tariff_id, group_id) VALUES (3, 8)`)
	exec(t, st, `INSERT INTO user_folders (id, name, created_at) VALUES (5, 'friends', 1)`)
	limit := int64(100)
	for _, c := range []struct {
		name   string
		tariff int64
		set    string // what the test changes in the row
		want   events.SubscriptionState
	}{
		{"of the tariff's group", 3, `traffic_limit = 100, tags = '["vip","new"]', folder_id = 5`,
			events.SubscriptionState{State: "active", Tariff: 3, Group: 8, Folder: 5, Tags: []string{"vip", "new"}, TrafficLimit: &limit}},
		{"with no tariff and no limit", 0, `expires_at = NULL`, events.SubscriptionState{State: "active", Tags: []string{}}},
		{"expiring", 4, `expires_at = 1800000000 + 86400`, events.SubscriptionState{State: "expiring", Tariff: 4, Tags: []string{}, ExpiresAt: feedNow.Unix() + feedDay}},
		{"expired", 4, `expires_at = 1800000000`, events.SubscriptionState{State: "expired", Tariff: 4, Tags: []string{}, ExpiresAt: feedNow.Unix()}},
		{"out of traffic", 4, `traffic_limit = 100, used_up = 60, used_down = 40`,
			events.SubscriptionState{State: "limited", Tariff: 4, Tags: []string{}, TrafficLimit: &limit}},
		{"off", 4, `status = 'disabled'`, events.SubscriptionState{State: "disabled", Tariff: 4, Tags: []string{}}},
		{"with a tag no jsonb takes", 4, `tags = '["a\u0000b","ok"]'`, events.SubscriptionState{State: "active", Tariff: 4, Tags: []string{"ok"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			exec(t, st, `DELETE FROM users`)
			addUser(t, st, 41, c.tariff)
			exec(t, st, `UPDATE users SET `+c.set)
			emit(t, st, feedNow, events.UserStarted, 41, 0, "")
			c.want.ID, c.want.Name = 41, "user 41"
			if got := lastState(t, st); !reflect.DeepEqual(got, &events.SubjectState{Subscriptions: []events.SubscriptionState{c.want}}) {
				t.Errorf("got  %+v\nwant %+v", got, c.want)
			}
		})
	}

	addUser(t, st, 42, 3)
	exec(t, st, `INSERT INTO user_group_members (user_id, group_id) VALUES (42, 7)`)
	exec(t, st, `UPDATE users SET traffic_limit = 100, used_up = 100 WHERE id = 42`)
	exec(t, st, `INSERT INTO traffic_grants (user_id, bytes, remaining, lifetime, expires_at, source, created_at)
		VALUES (42, 50, 10, 'used', NULL, 'admin', 1), (42, 50, 50, 'days', 1800000000, 'admin', 1)`)
	emit(t, st, feedNow, events.UserGranted, 42, 0, "")
	if got := lastState(t, st).Subscriptions[0]; got.Group != 7 || got.State != "active" {
		t.Errorf("a subscription of a group of its own with a grant left: %+v", got)
	}
}

// An event of an account alone keeps every subscription of it, and an event of a subscription
// alone the account it is linked to; one of no subscriber keeps nothing.
func TestEmitKeepsWhoTheEventIsAbout(t *testing.T) {
	st := openFeed(t)
	for id := range int64(4) {
		addUser(t, st, 41+id, 0)
	}
	exec(t, st, `INSERT INTO tg_links (user_id, tg_id, created_at) VALUES (41, 555, 1), (43, 555, 1), (44, 777, 1)`)
	ids := func(s *events.SubjectState) []int64 {
		out := []int64{}
		for _, sub := range s.Subscriptions {
			out = append(out, sub.ID)
		}
		return out
	}
	for _, c := range []struct {
		name         string
		user, tg     int64
		account      int64
		subscription []int64
	}{
		{"an account", 0, 555, 0, []int64{41, 43}},
		{"an account without a subscription", 0, 999, 0, []int64{}},
		{"a subscription alone", 41, 0, 555, []int64{41}},
		{"a subscription no account has", 42, 0, 0, []int64{42}},
		{"a subscription and its account", 41, 555, 0, []int64{41}},
		{"a subscription that is gone", 99, 555, 0, []int64{}},
	} {
		emit(t, st, feedNow, events.BalanceTopup, c.user, c.tg, "")
		got := lastState(t, st)
		if got == nil || got.TgID != c.account || !reflect.DeepEqual(ids(got), c.subscription) {
			t.Errorf("%s: %+v, want the account %d and the subscriptions %v", c.name, got, c.account, c.subscription)
		}
	}
	emit(t, st, feedNow, events.NodeDown, 0, 0, "")
	if got := lastState(t, st); got != nil {
		t.Errorf("a node's event keeps %+v", got)
	}
}

// A subject read before its subscription is deleted is told with what it was.
func TestASubjectOutlivesItsSubscription(t *testing.T) {
	st := openFeed(t)
	addUser(t, st, 41, 0)
	if err := st.Tx(context.Background(), func(q *db.Queries) error {
		subject, err := feed.SubjectOf(context.Background(), q, feedNow, 41, 555)
		if err != nil {
			return err
		}
		if err := q.DeleteUsers(context.Background(), []int64{41}); err != nil {
			return err
		}
		return subject.Emit(context.Background(), q, feedNow, events.UserRemoved, events.Removed{By: events.RemovedInactive}, "")
	}); err != nil {
		t.Fatal(err)
	}
	if got := lastState(t, st); len(got.Subscriptions) != 1 || got.Subscriptions[0].Name != "user 41" {
		t.Errorf("the removed subscription is kept as %+v", got)
	}
}

// The housekeeping deletes what is older than a week and marks how far the feed is gone; the
// mark only moves forward, and a round that deletes nothing leaves it.
func TestPruneMarksHowFarTheFeedIsGone(t *testing.T) {
	st := openFeed(t)
	mark := func() (upto int64) {
		t.Helper()
		if err := st.DB.QueryRowContext(context.Background(), `SELECT pruned_upto FROM addon_feed_state`).Scan(&upto); err != nil {
			t.Fatal(err)
		}
		return upto
	}
	prune := func(now time.Time, want int64) {
		t.Helper()
		n, err := feed.Prune(context.Background(), st.Q, now)
		if err != nil || n != want {
			t.Fatalf("pruned %d, %v; want %d", n, err, want)
		}
	}
	for i := range int64(3) {
		emit(t, st, feedNow.Add(time.Duration(i)*time.Hour), events.NodeUp, 0, 0, "")
	}
	first := lastEventID(t, st) - 2
	prune(feedNow.Add(events.Retention), 0)
	if got := mark(); got != 0 {
		t.Fatalf("the mark is %d with nothing pruned", got)
	}
	prune(feedNow.Add(events.Retention+90*time.Minute), 2)
	if got := mark(); got != first+1 {
		t.Fatalf("the mark is %d, want the newest event pruned, %d", got, first+1)
	}
	prune(feedNow.Add(events.Retention+90*time.Minute), 0)
	if got := mark(); got != first+1 {
		t.Fatalf("a round with nothing to prune moved the mark to %d", got)
	}
	exec(t, st, `UPDATE addon_feed_state SET pruned_upto = 1000`)
	prune(feedNow.Add(events.Retention+3*time.Hour), 1)
	if got := mark(); got != 1000 {
		t.Fatalf("the mark went back to %d", got)
	}
}

func lastEventID(t *testing.T, st *store.Store) (id int64) {
	t.Helper()
	if err := st.DB.QueryRowContext(context.Background(), `SELECT max(id) FROM addon_events`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}
