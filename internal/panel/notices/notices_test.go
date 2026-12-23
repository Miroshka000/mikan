package notices

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"mikan/internal/panel/events"
	"mikan/internal/panel/events/feed"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
	"mikan/internal/panel/tgate"
)

const gib = int64(1) << 30

type env struct {
	*testing.T
	ctx context.Context
	st  *store.Store
	now time.Time
	s   *Service
}

func setup(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e := &env{T: t, ctx: ctx, st: st, now: time.Unix(1_800_000_000, 0)}
	e.s = New(st, events.NewHub(), func() time.Time { return e.now })
	return e
}

func (e *env) exec(query string, args ...any) {
	e.Helper()
	if _, err := e.st.DB.ExecContext(e.ctx, query, args...); err != nil {
		e.Fatal(err)
	}
}

// user is an active subscription whose term ends in left (0: it has no end), with used of a limit
// of 100 GiB.
func (e *env) user(id int64, left time.Duration, used int64) {
	e.Helper()
	var ends any
	if left != 0 {
		ends = e.now.Add(left).Unix()
	}
	e.exec(`INSERT INTO users (id, name, sub_token, expires_at, traffic_limit, used_down, period_start, created_at, updated_at)
		VALUES ($1::BIGINT, 'u' || $1::BIGINT, 'token' || $1::BIGINT, $2, $3, $4, 77, 1, 1)`, id, ends, 100*gib, used)
}

// round is a round of notices: "user type data" of the events it wrote, in their order.
func (e *env) round() []string {
	e.Helper()
	before := e.lastEvent()
	told, err := e.s.Round(e.ctx)
	if err != nil {
		e.Fatal(err)
	}
	got := e.eventsAfter(before)
	if told != len(got) {
		e.Fatalf("the round says %d, wrote %d", told, len(got))
	}
	return got
}

func (e *env) lastEvent() (id int64) {
	e.Helper()
	if err := e.st.DB.QueryRowContext(e.ctx, "SELECT COALESCE(max(id), 0) FROM addon_events").Scan(&id); err != nil {
		e.Fatal(err)
	}
	return id
}

func (e *env) eventsAfter(id int64) []string {
	e.Helper()
	rows, err := e.st.Q.ListAddonEvents(e.ctx, db.ListAddonEventsParams{After: id, Types: []string{}, Lim: 10_000})
	if err != nil {
		e.Fatal(err)
	}
	got := make([]string, len(rows))
	for i, r := range rows {
		got[i] = fmt.Sprintf("%d %s %s", r.UserID.Int64, r.Type, r.Data)
	}
	return got
}

func (e *env) want(got []string, want ...string) {
	e.Helper()
	if !slices.Equal(got, want) {
		e.Fatalf("got  %q\nwant %q", got, want)
	}
}

// A subscription linked to no account is told of 3 days and 1 day before its end, at the end, at
// 90% of the traffic and at all of it, once each, whatever the reminders' switches say.
func TestEachNoticeComesOnceToAnySubscription(t *testing.T) {
	e := setup(t)
	if err := settings.Set(e.ctx, settings.New(e.st.Q), tgate.KeyConfig, map[string]any{"notify": map[string]bool{
		"expire_3d": false, "expire_1d": false, "expired": false, "traffic_90": false, "traffic_100": false}}); err != nil {
		t.Fatal(err)
	}
	e.user(1, 4*day, 0)
	ends := e.now.Add(4 * day).Unix()
	e.want(e.round())
	for _, step := range []struct {
		pass time.Duration
		used int64
		want string
	}{
		{day, 0, fmt.Sprintf(`1 user.expiring {"days":3,"expires_at":%d}`, ends)},
		{2 * day, 0, fmt.Sprintf(`1 user.expiring {"days":1,"expires_at":%d}`, ends)},
		{0, 90 * gib, `1 traffic.90 {"period_from":77}`},
		{0, 100 * gib, `1 traffic.100 {"period_from":77}`},
		{day, 100 * gib, fmt.Sprintf(`1 user.expired {"expires_at":%d}`, ends)},
	} {
		e.now = e.now.Add(step.pass)
		e.exec("UPDATE users SET used_down = $1", step.used)
		e.want(e.round(), step.want)
		e.want(e.round())
	}
}

// The event of a linked subscription names its account.
func TestNoticeNamesTheAccount(t *testing.T) {
	e := setup(t)
	e.user(1, day, 0)
	e.exec("INSERT INTO tg_links (user_id, tg_id, created_at) VALUES (1, 555, 1)")
	e.round()
	var tg int64
	if err := e.st.DB.QueryRowContext(e.ctx, "SELECT tg_id FROM addon_events").Scan(&tg); err != nil || tg != 555 {
		t.Fatalf("account %d, %v", tg, err)
	}
}

func TestWhatIsNotTold(t *testing.T) {
	e := setup(t)
	e.user(1, day, 100*gib) // disabled
	e.exec("UPDATE users SET status = 'disabled'")
	e.user(2, day, 100*gib) // its term waits for the first connection
	e.exec("INSERT INTO user_starts (user_id, frozen_at) VALUES (2, 86400)")
	e.user(3, -4*day, 0)            // over too long ago to be news
	e.user(4, 0, 90*gib-1)          // under 90%
	e.user(5, 0, 100*gib)           // has a package left
	e.user(6, 0, 100*gib)           // has no limit
	e.user(7, 3*day+time.Second, 0) // ends later
	e.exec("INSERT INTO traffic_grants (user_id, bytes, remaining, lifetime, source, created_at) VALUES (5, 10, 1, 'used', 'admin', 1)")
	e.exec("UPDATE users SET traffic_limit = NULL WHERE id = 6")
	e.want(e.round())
}

// What changed between the reading of a page and the telling is not told by the page: a term
// extended, one disabled, one that waits for its first connection now, a traffic period begun anew,
// a package given.
func TestChangeMidRoundIsNotToldOf(t *testing.T) {
	e := setup(t)
	for id := int64(1); id <= 3; id++ {
		e.user(id, -time.Hour, 0)
	}
	for id := int64(4); id <= 6; id++ {
		e.user(id, 0, 95*gib)
	}
	e.user(7, -time.Hour, 0)
	terms, err := e.s.dueTerms(e.ctx, e.now, nil)
	if err != nil {
		t.Fatal(err)
	}
	traffic, err := e.s.dueTraffic(e.ctx, e.now, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.exec("UPDATE users SET expires_at = expires_at + 30 * 86400 WHERE id = 1")
	e.exec("UPDATE users SET status = 'disabled' WHERE id = 2")
	e.exec("INSERT INTO user_starts (user_id, frozen_at) VALUES (7, 86400)")
	e.exec("UPDATE users SET used_down = 0, period_start = 78 WHERE id = 4")
	e.exec("INSERT INTO traffic_grants (user_id, bytes, remaining, lifetime, source, created_at) VALUES (5, 10, 10, 'used', 'admin', 1)")
	if len(terms) != 4 || len(traffic) != 3 {
		t.Fatalf("due: %+v, %+v", terms, traffic)
	}
	for _, batch := range [][]notice{terms, traffic} {
		if told, err := e.s.tell(e.ctx, e.now, batch); err != nil || told != 1 {
			t.Fatalf("told %d, %v", told, err)
		}
	}
	e.want(e.eventsAfter(0), fmt.Sprintf(`3 user.expired {"expires_at":%d}`, e.now.Add(-time.Hour).Unix()), `6 traffic.90 {"period_from":77}`)
}

// A subscription someone is changing is not waited for: the round tells the others, and the next
// one tells of it.
func TestHeldSubscriptionWaitsForTheNextRound(t *testing.T) {
	e := setup(t)
	e.user(1, -time.Hour, 0)
	e.user(2, -time.Hour, 0)
	tx, err := e.st.DB.BeginTx(e.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(e.ctx, "UPDATE users SET note = 'x' WHERE id = 1"); err != nil {
		t.Fatal(err)
	}
	ended := fmt.Sprintf(` user.expired {"expires_at":%d}`, e.now.Add(-time.Hour).Unix())
	e.want(e.round(), "2"+ended)
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	e.want(e.round(), "1"+ended)
}

// A round that fails halfway through a page loses nothing and tells nothing twice.
func TestFailedRoundIsMadeUpFor(t *testing.T) {
	e := setup(t)
	const users = pageSize + 2*batchSize
	e.exec(`INSERT INTO users (id, name, sub_token, expires_at, period_start, created_at, updated_at)
		SELECT n, 'u' || n, 't' || n, $1::BIGINT + n, 1, 1, 1 FROM generate_series(1, $2::BIGINT) n`, e.now.Add(-time.Hour).Unix(), users)
	e.exec(fmt.Sprintf("ALTER TABLE addon_events ADD CONSTRAINT broken CHECK (user_id <> %d)", batchSize+batchSize/2))
	if told, err := e.s.Round(e.ctx); err == nil || told != batchSize {
		t.Fatalf("told %d, %v: want the first batch and the failure of the second", told, err)
	}
	e.exec("ALTER TABLE addon_events DROP CONSTRAINT broken")
	if got := e.round(); len(got) != users-batchSize {
		t.Fatalf("the next round told %d", len(got))
	}
	var subscriptions int
	if err := e.st.DB.QueryRowContext(e.ctx, "SELECT count(DISTINCT user_id) FROM addon_events").Scan(&subscriptions); err != nil || subscriptions != users {
		t.Fatalf("%d subscriptions told of, %v", subscriptions, err)
	}
}

// Notices told long ago are forgotten, but not that of a traffic period that still runs, which
// would come again.
func TestPrune(t *testing.T) {
	e := setup(t)
	e.user(1, 0, 100*gib)
	e.round()
	e.exec("INSERT INTO tg_notices (user_id, kind, period, sent_at) VALUES (1, 'expired', 5, $1), (1, 'traffic_90', 5, $1), (1, 'expire_1d', 5, $2)",
		e.now.Unix(), e.now.Add(20*day).Unix())
	e.now = e.now.Add(100 * day)
	if err := e.s.Prune(e.ctx); err != nil {
		t.Fatal(err)
	}
	var left string
	if err := e.st.DB.QueryRowContext(e.ctx, "SELECT string_agg(kind || ' ' || period, ', ' ORDER BY kind) FROM tg_notices").Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != "expire_1d 5, traffic_100 77" {
		t.Fatalf("remembered: %s", left)
	}
	if _, err := feed.Prune(e.ctx, e.st.Q, e.now); err != nil {
		t.Fatal(err)
	}
	e.want(e.round())
}
