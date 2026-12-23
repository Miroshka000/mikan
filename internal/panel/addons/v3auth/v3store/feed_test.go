package v3store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/events"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/storetest"
)

const (
	paid    = events.PaymentPaid
	created = events.UserCreated
	bound   = events.DeviceBound
	topup   = events.BalanceTopup
	down    = events.NodeDown
)

// An event passes by the way its type's permission opens the subject, and by no other: a type
// outside the filter, a subject out of the selector and a predicate that narrows nothing pass
// nothing, and the cursor goes on past what did not pass.
func TestFeedGivesByTheSelector(t *testing.T) {
	w := newFeedWorld(t)
	exec(t, w.st, `INSERT INTO tariffs (id, name, duration_days, created_at) VALUES (3, 'Month', 30, 1), (4, 'Year', 365, 1)`)
	exec(t, w.st, `INSERT INTO user_groups (id, name, created_at) VALUES (7, 'own', 1), (8, 'of the tariff', 1)`)
	exec(t, w.st, `INSERT INTO user_group_tariffs (tariff_id, group_id) VALUES (4, 8)`)
	exec(t, w.st, `INSERT INTO user_folders (id, name, created_at) VALUES (5, 'friends', 1)`)
	w.addUser(10, 100, `tariff_id = 3, tags = '["vip"]', folder_id = 5`)
	w.addUser(11, 101, `tariff_id = 4, status = 'disabled'`)
	w.addUser(12, 0, `tags = '["vip","new"]'`)
	exec(t, w.st, `INSERT INTO user_group_members (user_id, group_id) VALUES (10, 7)`)
	since := w.now.Add(-24 * time.Hour)
	exec(t, w.st, `INSERT INTO addon_contacts (iid, tg_id, first_at, last_at) VALUES ('subs', 100, 1, $1), ('subs', 101, 1, $1 - 1), ('other', 101, 1, $1)`, since.Unix())
	exec(t, w.st, `INSERT INTO addon_object_access (iid, kind, object_id, source, expires_at)
		VALUES ('subs', 'user', '12', 'own', NULL), ('subs', 'user', '11', 'interaction', $1), ('other', 'user', '10', 'own', NULL)`, w.now.Unix()+60)

	emitted := map[string]int64{
		"paid 10": w.emit(paid, 10, 100), "paid 11": w.emit(paid, 11, 101), "paid 12": w.emit(paid, 12, 0), "created 10": w.emit(created, 10, 100),
		"created 12": w.emit(created, 12, 0),
		"bound 10":   w.emit(bound, 10, 0), "bound 11": w.emit(bound, 11, 0), "topup 100": w.emit(topup, 0, 100), "topup 102": w.emit(topup, 0, 102),
		"down": w.emit(down, 0, 0),
	}
	exec(t, w.st, `INSERT INTO addon_events (type, user_id, tg_id, data, created_at) VALUES ('payment.paid', 10, 100, '{}', 1)`) // of before the state was kept
	end := int64(countRows(t, w.st, `SELECT max(id) FROM addon_events`))
	emitted["old 10"] = end

	contacts := func(types ...string) v3auth.EventFilter {
		return v3auth.EventFilter{Contacts: types, ContactsSince: since}
	}
	segment := func(s v3auth.Segment, types ...string) v3auth.EventFilter {
		return v3auth.EventFilter{Segments: []v3auth.EventSegment{{Types: types, Segment: s}}}
	}
	for _, c := range []struct {
		name   string
		filter v3auth.EventFilter
		want   []string
	}{
		{"all of a type", everything(paid), []string{"paid 10", "paid 11", "paid 12", "old 10"}},
		{"all of the types of no subject", everything(down), []string{"down"}},
		{"contacts within the window", contacts(paid, created, topup), []string{"paid 10", "created 10", "topup 100", "old 10"}},
		{"contacts by the account a device's event keeps", contacts(bound), []string{"bound 10"}},
		{"contacts of events of no subject", contacts(down), nil},
		{"own subscriptions: a payment for one is no own payment", v3auth.EventFilter{Own: []string{paid, created, bound, topup}}, []string{"created 12"}},
		{"a tariff", segment(v3auth.Segment{Tariffs: []int64{3, 9}}, paid, bound), []string{"paid 10", "bound 10"}},
		{"a tariff of the account's subscriptions", segment(v3auth.Segment{Tariffs: []int64{3}}, topup), []string{"topup 100"}},
		{"a group of its own over the tariff's", segment(v3auth.Segment{Groups: []int64{7}}, paid), []string{"paid 10"}},
		{"a group of the tariff", segment(v3auth.Segment{Groups: []int64{8}}, paid), []string{"paid 11"}},
		{"a folder", segment(v3auth.Segment{Folders: []int64{5}}, paid), []string{"paid 10"}},
		{"any of the tags", segment(v3auth.Segment{Tags: []string{"new", "vip"}}, paid), []string{"paid 10", "paid 12"}},
		{"a state", segment(v3auth.Segment{States: []string{"disabled"}}, paid), []string{"paid 11"}},
		{"every list holds", segment(v3auth.Segment{Tariffs: []int64{3}, States: []string{"disabled"}}, paid), nil},
		{"a segment of events of no subject", segment(v3auth.Segment{Tariffs: []int64{3}}, down), nil},
		{"an empty predicate", segment(v3auth.Segment{}, paid), nil},
		{"a predicate of empty lists", segment(v3auth.Segment{Tariffs: []int64{}, Tags: []string{}}, paid), nil},
		{"annotations the subscription has not", segment(v3auth.Segment{Annotations: map[string]string{"x.acme.vip": "1"}}, paid), nil},
		{"annotations beside a list that holds", segment(v3auth.Segment{Tariffs: []int64{3}, Annotations: map[string]string{"x.acme.vip": "1"}}, paid), nil},
		{"two permissions apart", v3auth.EventFilter{All: []string{down}, Segments: []v3auth.EventSegment{
			{Types: []string{paid}, Segment: v3auth.Segment{Tariffs: []int64{4}}}, {Types: []string{bound}, Segment: v3auth.Segment{Tariffs: []int64{3}}}}},
			[]string{"paid 11", "down", "bound 10"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			exec(t, w.st, `DELETE FROM addon_event_cursors`)
			exec(t, w.st, `INSERT INTO addon_event_cursors (iid, floor_id, acked_id, delivered_id, updated_at) VALUES ('subs', 0, 0, 0, 1)`)
			want := make([]int64, 0, len(c.want))
			for _, name := range c.want {
				want = append(want, emitted[name])
			}
			slices.Sort(want)
			batch := w.take(w.look(c.filter))
			wantBatch(t, "the look", batch, want...)
			if cur := w.cursor(); cur.DeliveredID != end || (len(want) == 0) != (cur.AckedID == end) {
				t.Errorf("the cursor is at %d of %d, delivered %d", cur.AckedID, end, cur.DeliveredID)
			}
		})
	}
}

// A segment takes an event exactly when the operations' check takes its subject at that moment
// (AddonObjectInSegment), and what becomes of the subscription after it changes nothing.
func TestSegmentOfAnEventIsThatOfItsMoment(t *testing.T) {
	w := newFeedWorld(t)
	exec(t, w.st, `INSERT INTO tariffs (id, name, duration_days, created_at) VALUES (3, 'Month', 30, 1), (4, 'Year', 365, 1)`)
	exec(t, w.st, `INSERT INTO user_groups (id, name, created_at) VALUES (7, 'own', 1), (8, 'of the tariff', 1)`)
	exec(t, w.st, `INSERT INTO user_group_tariffs (tariff_id, group_id) VALUES (3, 8)`)
	exec(t, w.st, `INSERT INTO user_folders (id, name, created_at) VALUES (5, 'friends', 1)`)
	soon, past := "expires_at = 1800000000 + 86400", "expires_at = 1800000000 - 1"
	w.addUser(20, 200, `tariff_id = 3, `+soon)
	w.addUser(21, 200, `tariff_id = 4, tags = '["vip"]', `+past)
	w.addUser(22, 201, `folder_id = 5, traffic_limit = 100, used_up = 100`)
	w.addUser(23, 0, `tariff_id = 3, traffic_limit = 100, used_down = 100`)
	exec(t, w.st, `INSERT INTO user_group_members (user_id, group_id) VALUES (23, 7)`)
	exec(t, w.st, `INSERT INTO traffic_grants (user_id, bytes, remaining, lifetime, source, created_at) VALUES (23, 5, 5, 'used', 'admin', 1)`)
	exec(t, w.st, `INSERT INTO addon_annotations (iid, user_id, key, value, updated_at) VALUES
		('subs', 20, 'vip', '1', 1), ('subs', 20, 'tier', 'a=b', 1), ('other', 21, 'vip', '1', 1), ('subs', 22, 'vip', '2', 1), ('subs', 23, 'unasked', 'x', 1)`)
	addGrant(t, w.st, feedIID, nil)
	exec(t, w.st, `UPDATE addon_grants_v3 SET segments = '{"users:read": {"annotations": {"x.acme.vip": "1", "x.acme.tier": "a=b"}}}'`)

	type subject struct {
		kind     string
		user, tg int64
	}
	subjects := []subject{{"user", 20, 0}, {"user", 21, 0}, {"user", 22, 0}, {"user", 23, 0}, {"account", 0, 200}, {"account", 0, 201}, {"account", 0, 299}}
	segments := []v3auth.Segment{
		{Tariffs: []int64{3}}, {Tariffs: []int64{4}}, {Groups: []int64{7}}, {Groups: []int64{8}}, {Folders: []int64{5}}, {Tags: []string{"vip"}},
		{States: []string{"active"}}, {States: []string{"expiring"}}, {States: []string{"expired"}}, {States: []string{"limited"}},
		{Tariffs: []int64{3}, States: []string{"expiring"}}, {Tariffs: []int64{3}, Tags: []string{"vip"}},
		{Annotations: map[string]string{"x.acme.vip": "1"}}, {Annotations: map[string]string{"x.acme.vip": "1", "x.acme.tier": "a=b"}},
		{Annotations: map[string]string{"x.acme.vip": "2"}, Folders: []int64{5}}, {Annotations: map[string]string{"x.other.vip": "1"}},
	}
	subscriptions := NewSubscriptions(w.st.Q, func() time.Time { return w.now })
	ids, want := make([]int64, len(subjects)), make([][]bool, len(segments))
	for i, s := range subjects {
		ids[i] = w.emit(paid, s.user, s.tg)
	}
	for i, seg := range segments {
		want[i] = make([]bool, len(subjects))
		for j, s := range subjects {
			in, err := subscriptions.InSegment(context.Background(), feedIID, s.kind, max(s.user, s.tg), seg)
			if err != nil {
				t.Fatal(err)
			}
			want[i][j] = in
		}
	}
	if n := countRows(t, w.st, `SELECT count(*) FROM addon_events WHERE subject_state::TEXT LIKE '%unasked%'`); n != 0 {
		t.Errorf("%d events keep an annotation no segment asks for", n)
	}
	exec(t, w.st, `UPDATE addon_annotations SET value = '3'`)
	exec(t, w.st, `UPDATE users SET tariff_id = NULL, tags = '[]', folder_id = NULL, expires_at = NULL, traffic_limit = NULL`)
	exec(t, w.st, `DELETE FROM users WHERE id = 20`)

	for i, seg := range segments {
		exec(t, w.st, `DELETE FROM addon_event_cursors`)
		exec(t, w.st, `INSERT INTO addon_event_cursors (iid, floor_id, acked_id, delivered_id, updated_at) VALUES ('subs', 0, 0, 0, 1)`)
		got := idsOf(w.take(w.look(v3auth.EventFilter{Segments: []v3auth.EventSegment{{Types: []string{paid}, Segment: seg}}})))
		for j, id := range ids {
			if slices.Contains(got, id) != want[i][j] {
				t.Errorf("segment %+v: the event of %+v is given: %v, and the subject was in it: %v", seg, subjects[j], !want[i][j], want[i][j])
			}
		}
	}
}

// A batch is out under one lease: no other poll gets events until it is acked whole, and one not
// acked by the end of its lease comes again with the same ids. An ack moves the cursor forward
// alone, no further than the installation was given.
func TestFeedGivesABatchUntilItIsAcked(t *testing.T) {
	w := newFeedWorld(t)
	w.start()
	first, second, third := w.emit(paid, 0, 1), w.emit(paid, 0, 2), w.emit(paid, 0, 3)
	filter := everything(paid)
	batch := w.take(w.look(filter))
	wantBatch(t, "the first look", batch, first, second, third)
	if left := batch.Until.Sub(w.now); left != time.Minute {
		t.Fatalf("the lease holds for %v", left)
	}
	fourth := w.emit(paid, 0, 4)
	wantBatch(t, "a look while the batch is out", w.take(w.look(filter)))

	if ack := w.ack(first); ack.UpTo != first || ack.Free {
		t.Fatalf("a part acked: %+v", ack)
	}
	wantBatch(t, "a look after a part is acked", w.take(w.look(filter)))
	w.now = w.now.Add(59 * time.Second)
	wantBatch(t, "a look a second before the end of the lease", w.take(w.look(filter)))
	w.now = w.now.Add(time.Second)
	wantBatch(t, "a look at the end of the lease", w.take(w.look(filter)), second, third, fourth)
	if got := w.cursor(); got.Lease.String != leaseNo(w.n) {
		t.Fatalf("the batch came again under the lease %s, want a new one", got.Lease.String)
	}

	// The ack of the first delivery that comes late still counts, and never moves the cursor back.
	if ack := w.ack(third); ack.UpTo != third || ack.Free {
		t.Fatalf("a late ack: %+v", ack)
	}
	if ack := w.ack(first); ack.UpTo != third {
		t.Fatalf("an ack of what is acked already: %+v", ack)
	}
	if ack := w.ack(fourth + 1000); ack.UpTo != fourth || !ack.Free {
		t.Fatalf("an ack past what was given: %+v", ack)
	}
	if ack := w.ack(-5); ack.UpTo != fourth {
		t.Fatalf("an ack of nothing: %+v", ack)
	}
	wantBatch(t, "a look with all acked", w.take(w.look(filter)))
	fifth := w.emit(paid, 0, 5)
	wantBatch(t, "the next event", w.take(w.look(filter)), fifth)
}

// A smaller look after a batch that was not acked gives its beginning, and an ack of the whole
// of it goes no further: what the first delivery had besides comes next.
func TestFeedComesBackInSmallerBatches(t *testing.T) {
	w := newFeedWorld(t)
	w.start()
	var ids []int64
	for range 5 {
		ids = append(ids, w.emit(paid, 0, 1))
	}
	wantBatch(t, "the first look", w.take(w.look(everything(paid))), ids...)
	w.now = w.now.Add(time.Minute)
	small := w.look(everything(paid))
	small.Room = 2
	wantBatch(t, "a look with room for two", w.take(small), ids[:2]...)
	if ack := w.ack(ids[1]); ack.UpTo != ids[1] || !ack.Free {
		t.Fatalf("the ack of the smaller batch: %+v", ack)
	}
	wantBatch(t, "the look after it", w.take(w.look(everything(paid))), ids[2:]...)
}

// A batch that comes again comes by the grant of now: what the admin took away meanwhile is not in
// it any more, and the cursor goes past it. A batch with nothing left is over.
func TestFeedComesBackByTheGrantOfNow(t *testing.T) {
	w := newFeedWorld(t)
	w.start()
	kept, taken := w.emit(paid, 0, 1), w.emit(created, 0, 2)
	wantBatch(t, "the first look", w.take(w.look(everything(paid, created))), kept, taken)
	w.now = w.now.Add(time.Minute)
	wantBatch(t, "a look with a type taken away", w.take(w.look(everything(paid))), kept)
	w.now = w.now.Add(time.Minute)
	wantBatch(t, "a look with both taken away", w.take(w.look(everything(topup))))
	if c := w.cursor(); c.Lease.Valid || c.AckedID != taken {
		t.Fatalf("the cursor after it is %+v, want past %d with no lease", c, taken)
	}
}

// The cursor of an installation starts at the end of the feed: what came before its grant it
// never gets, also in a feed pruned empty, where it finds no gap.
func TestFeedStartsAtItsEnd(t *testing.T) {
	t.Run("after events", func(t *testing.T) {
		w := newFeedWorld(t)
		last := max(w.emit(paid, 0, 1), w.emit(paid, 0, 2))
		w.start()
		if c := w.cursor(); c.FloorID != last || c.AckedID != last || c.DeliveredID != last {
			t.Fatalf("the cursor starts at %+v, want %d", c, last)
		}
		wantBatch(t, "the first look", w.take(w.look(everything(paid))))
		next := w.emit(paid, 0, 3)
		wantBatch(t, "an event after the start", w.take(w.look(everything(paid))), next)
	})
	t.Run("in a feed pruned empty", func(t *testing.T) {
		w := newFeedWorld(t)
		w.emit(paid, 0, 1)
		w.prune(w.now.Add(8 * 24 * time.Hour))
		w.start()
		wantBatch(t, "the first look", w.take(w.look(everything(paid))))
		next := w.emit(paid, 0, 2)
		wantBatch(t, "an event after the start", w.take(w.look(everything(paid))), next)
	})
	t.Run("by the first look, when nothing started it", func(t *testing.T) {
		w := newFeedWorld(t)
		w.emit(paid, 0, 1)
		wantBatch(t, "the look that starts it", w.take(w.look(everything(paid))))
		next := w.emit(paid, 0, 2)
		wantBatch(t, "an event after it", w.take(w.look(everything(paid))), next)
	})
	t.Run("again, with the batch it had out over", func(t *testing.T) {
		w := newFeedWorld(t)
		w.start()
		w.emit(paid, 0, 1)
		w.take(w.look(everything(paid)))
		w.start()
		if c := w.cursor(); c.Lease.Valid || c.AckedID != c.DeliveredID {
			t.Fatalf("the cursor started anew is %+v", c)
		}
		wantBatch(t, "a look after it", w.take(w.look(everything(paid))))
	})
}

// An installation that fell behind the feed hears of the gap before the events after it, again
// until it acks the gap; its id is just before the first event the feed may still hold.
func TestFeedTellsOfTheGap(t *testing.T) {
	w := newFeedWorld(t)
	w.start()
	read := w.emit(paid, 0, 1)
	w.take(w.look(everything(paid)))
	w.ack(read)
	w.emit(paid, 0, 2)
	lost := w.emit(created, 0, 3)
	w.now = w.now.Add(6 * 24 * time.Hour)
	kept := w.emit(paid, 0, 4)
	w.now = w.now.Add(2 * 24 * time.Hour)
	w.prune(w.now)

	gap := v3auth.EventGap{After: read, Resume: lost + 1}
	batch := w.take(w.look(everything(paid)))
	if batch.Gap == nil || *batch.Gap != gap || !slices.Equal(idsOf(batch), []int64{kept}) {
		t.Fatalf("the look gives the gap %+v and %v, want %+v and the event %d", batch.Gap, idsOf(batch), gap, kept)
	}
	w.now = w.now.Add(time.Minute)
	alone := w.look(everything(paid))
	alone.Room = 1
	batch = w.take(alone)
	if batch.Gap == nil || *batch.Gap != gap || len(batch.Events) != 0 || batch.Until.IsZero() {
		t.Fatalf("a look with room for one gives the gap %+v and %v", batch.Gap, idsOf(batch))
	}
	if ack := w.ack(gap.Resume - 1); ack.UpTo != lost || !ack.Free {
		t.Fatalf("the ack of the gap: %+v", ack)
	}
	wantBatch(t, "the look after the gap", w.take(w.look(everything(paid))), kept)
}

// An installation that keeps up has no gap when what it read is pruned, whether the events were
// its own or passed over.
func TestFeedHasNoGapForOneThatKeepsUp(t *testing.T) {
	w := newFeedWorld(t)
	w.start()
	w.emit(created, 0, 1)
	wantBatch(t, "a look past another's event", w.take(w.look(everything(paid))))
	w.now = w.now.Add(8 * 24 * time.Hour)
	w.prune(w.now)
	wantBatch(t, "a look after the pruning", w.take(w.look(everything(paid))))
	next := w.emit(paid, 0, 2)
	wantBatch(t, "the next event", w.take(w.look(everything(paid))), next)
}

// The housekeeping that prunes the feed while a look goes through it, before the look reads the
// events or after, costs the installation no event without a word: the look starts over and
// tells of the gap.
func TestFeedPrunedUnderALook(t *testing.T) {
	for _, statement := range []string{"ScanAddonEvents", "MoveAddonEventCursor"} {
		t.Run("before "+statement, func(t *testing.T) {
			w := newFeedWorld(t)
			w.start()
			lost := w.emit(paid, 0, 1)
			w.now = w.now.Add(8 * 24 * time.Hour)
			var once sync.Once
			st, err := storetest.WithFault(context.Background(), w.st, func(query string) error {
				if strings.Contains(query, "name: "+statement+" ") {
					once.Do(func() { w.prune(w.now) })
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { st.Close() })
			batch, err := NewFeed(st).Take(context.Background(), w.look(everything(paid)))
			if err != nil {
				t.Fatal(err)
			}
			if batch.Gap == nil || batch.Gap.Resume != lost+1 || len(batch.Events) != 0 {
				t.Fatalf("the look gives the gap %+v and %v, want one up to %d", batch.Gap, idsOf(batch), lost)
			}
		})
	}
}

// tenThousand is the part of the feed one look goes through (Р39), whatever lookWindow says.
const tenThousand = 10_000

// An installation behind ten thousand events of others gets its own by its second look, and no
// statement of a look goes through more of the feed than its part.
func TestFeedGoesPastOthersEventsInParts(t *testing.T) {
	w := newFeedWorld(t)
	exec(t, w.st, `INSERT INTO addon_contacts (iid, tg_id, first_at, last_at) VALUES ('subs', 100, 1, 2)`)
	w.start()
	w.foreign(tenThousand)
	own := w.emit(paid, 0, 100)
	w.foreign(2 * tenThousand)
	exec(t, w.st, `ANALYZE addon_events`)
	filter := v3auth.EventFilter{Contacts: []string{paid}, ContactsSince: time.Unix(1, 0)}

	plans := plansOf(t, w)
	first, err := plans.feed.Take(context.Background(), w.look(filter))
	if err != nil {
		t.Fatal(err)
	}
	wantBatch(t, "the first look", first)
	if !first.More {
		t.Error("the first look does not say there is more of the feed")
	}
	second, err := plans.feed.Take(context.Background(), w.look(filter))
	if err != nil {
		t.Fatal(err)
	}
	wantBatch(t, "the second look", second, own)
	plans.check(own)

	// Behind the last of its own the installation goes on to the end of the feed.
	w.ack(own)
	looks := 0
	for ; w.take(w.look(filter)).More; looks++ {
		if looks > 3 {
			t.Fatal("the looks do not get to the end of the feed")
		}
	}
	if c := w.cursor(); c.AckedID != int64(countRows(t, w.st, `SELECT max(id) FROM addon_events`)) {
		t.Errorf("the cursor stops at %d", c.AckedID)
	}
}

// planWatch is a feed whose statements the test sees, to ask PostgreSQL how it runs them.
type planWatch struct {
	w       *feedWorld
	feed    *Feed
	mu      sync.Mutex
	queries map[string]string // by sqlc's name
}

func plansOf(t *testing.T, w *feedWorld) *planWatch {
	t.Helper()
	p := &planWatch{w: w, queries: map[string]string{}}
	st, err := storetest.WithFault(context.Background(), w.st, func(query string) error {
		if name, _, ok := strings.Cut(strings.TrimPrefix(query, "-- name: "), " "); ok {
			p.mu.Lock()
			defer p.mu.Unlock()
			p.queries[name] = query
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	p.feed = NewFeed(st)
	return p
}

// check runs the statements of a look over the part of the feed up to the event own and fails
// when one reads the table of events whole.
func (p *planWatch) check(own int64) {
	p.w.t.Helper()
	for _, c := range []struct {
		name string
		args []any
		cond string // how the statement goes to the table of events
	}{
		{"LookAtAddonEvents", []any{feedIID}, "Index Only Scan Backward using addon_events_pkey"},
		{"LockAddonEventCursor", []any{feedIID}, "Index Only Scan Backward using addon_events_pkey"},
		{"ScanAddonEvents", []any{[]string{}, []string{paid}, feedIID, 1, []string{}, "[]", []string{paid}, own - lookWindow - 1, own - 1, 100},
			"Index Cond: ((id > '" + itoa(own-lookWindow-1) + "'::bigint) AND (id <= '" + itoa(own-1) + "'::bigint))"},
	} {
		query, ran := p.queries[c.name]
		if !ran {
			p.w.t.Fatalf("no look ran %s", c.name)
		}
		plan := explain(p.w.t, p.w.st, query, c.args...)
		if strings.Contains(plan, "Seq Scan on addon_events") || !strings.Contains(plan, c.cond) {
			p.w.t.Errorf("%s goes through the feed otherwise than by %q:\n%s", c.name, c.cond, plan)
		}
	}
}

// explain is how PostgreSQL runs query, by running it.
func explain(t *testing.T, st *store.Store, query string, args ...any) string {
	t.Helper()
	tx, err := st.DB.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(context.Background(), "EXPLAIN (ANALYZE, COSTS OFF, TIMING OFF) "+query, args...)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(plan, "\n")
}

// Many polls at once: one of them gets the batch, the rest nothing.
func TestTwoPollsNeverShareABatch(t *testing.T) {
	w := newFeedWorld(t)
	w.start()
	ids := []int64{w.emit(paid, 0, 1), w.emit(paid, 0, 2)}
	const polls = 8
	looks := make([]v3auth.EventLook, polls)
	for i := range looks {
		looks[i] = w.look(everything(paid))
	}
	batches, errs := make([]v3auth.EventBatch, polls), make([]error, polls)
	var wg sync.WaitGroup
	for i := range polls {
		wg.Go(func() { batches[i], errs[i] = w.feed.Take(context.Background(), looks[i]) })
	}
	wg.Wait()
	got := 0
	for i, b := range batches {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		if len(b.Events) > 0 {
			wantBatch(t, "the poll that got the batch", b, ids...)
			got++
		}
	}
	if got != 1 {
		t.Fatalf("%d polls got the batch", got)
	}
}

// A delivery opens nothing (И5): neither a contact nor an object of the installation comes of it.
// What it keeps is whose the handles are that it gave.
func TestADeliveryOpensNothing(t *testing.T) {
	w := newFeedWorld(t)
	w.addUser(10, 100, "")
	w.start()
	w.emit(paid, 10, 100)
	w.emit(bound, 10, 0)
	look := w.look(everything(paid, bound))
	look.Deliveries = true
	batch := w.take(look)
	if len(batch.Events) != 2 {
		t.Fatalf("events %v", idsOf(batch))
	}
	for _, table := range []string{"addon_contacts", "addon_object_access", "addon_interactions"} {
		if n := countRows(t, w.st, `SELECT count(*) FROM `+table); n != 0 {
			t.Errorf("a delivery wrote %d rows of %s", n, table)
		}
	}
	e := batch.Events[0]
	if account, err := NewHandles(w.st.Q).Account(context.Background(), feedIID, e.Account); err != nil || account != 100 {
		t.Errorf("the handle %q of the event is of the account %d, %v", e.Account, account, err)
	}
	if other := batch.Events[1]; other.Account != "" || other.TgID != 0 {
		t.Errorf("an event of no account has the handle %q and the account %d", other.Account, other.TgID)
	}
	if kept := stateOf(t, e).Subscriptions; len(kept) != 1 || kept[0].ID != 10 {
		t.Errorf("the event comes with the state %+v", kept)
	}
}

// The events of an installation are kept as delivered only when its grant acts by the selector
// event, and one opens its subject only as long as the feed keeps it, to the installation that
// got it, by the very id the lane gave.
func TestDeliveredEvent(t *testing.T) {
	w := newFeedWorld(t)
	w.start()
	ctx := context.Background()
	plain := w.emit(paid, 10, 100)
	w.take(w.look(everything(paid)))
	w.ack(plain)
	if n := countRows(t, w.st, `SELECT count(*) FROM addon_event_deliveries`); n != 0 {
		t.Fatalf("%d deliveries kept with no permission that acts by them", n)
	}
	id, account, granted := w.emit(created, 11, 101), w.emit(topup, 0, 102), w.emit(events.UserGranted, 11, 101)
	look := w.look(everything(created, topup, events.UserGranted))
	look.Deliveries = true
	w.take(look)
	w.now = w.now.Add(time.Minute)
	look.LeaseSHA256, look.Now = leaseNo(99), w.now
	w.take(look) // the batch comes again: its rows stay
	if n := countRows(t, w.st, `SELECT count(*) FROM addon_event_deliveries`); n != 3 {
		t.Fatalf("%d deliveries kept of three events given twice", n)
	}

	user, tg := v3auth.ObjectKey{Kind: "user", ID: "11"}, v3auth.ObjectKey{Kind: "account", ID: "101"}
	got, err := w.feed.DeliveredEvent(ctx, feedIID, itoa(id), w.now)
	if err != nil || got.Scope != "events.users:read" || !slices.Equal(got.Objects, []v3auth.ObjectKey{user, tg}) {
		t.Fatalf("the event delivered: %+v, %v", got, err)
	}
	if got, err := w.feed.DeliveredEvent(ctx, feedIID, itoa(account), w.now); err != nil || got.Scope != "events.payments:read" ||
		!slices.Equal(got.Objects, []v3auth.ObjectKey{{Kind: "account", ID: "102"}}) {
		t.Fatalf("the event of an account: %+v, %v", got, err)
	}
	if got, err := w.feed.DeliveredEvent(ctx, feedIID, itoa(granted), w.now); err != nil || len(got.Objects) != 0 {
		t.Fatalf("what an addon gave opens %+v, %v", got, err)
	}
	late := w.now.Add(events.Retention)
	for _, c := range []struct {
		name, iid, id string
		now           time.Time
	}{
		{"one given while nothing acted by it", feedIID, itoa(plain), w.now},
		{"another installation", "other", itoa(id), w.now},
		{"an event past the week", feedIID, itoa(id), late},
		{"zeros before the id, another key of the event", feedIID, "0" + itoa(id), w.now},
		{"a sign before the id", feedIID, "+" + itoa(id), w.now},
		{"no number", feedIID, "ev-1", w.now},
		{"nothing", feedIID, "", w.now},
		{"an event no one emitted", feedIID, "4611686018427387904", w.now},
	} {
		if got, err := w.feed.DeliveredEvent(ctx, c.iid, c.id, c.now); !errors.Is(err, v3auth.ErrNotFound) {
			t.Errorf("%s: %+v, %v", c.name, got, err)
		}
	}

	w.prune(late.Add(time.Minute))
	if n := countRows(t, w.st, `SELECT count(*) FROM addon_event_deliveries`); n != 0 {
		t.Errorf("%d deliveries outlive their events", n)
	}
}

// Rights to events taken and given back open nothing of before: the key of such an event lives a day,
// so its object would open to it anew every day (§4.1).
func TestDeliveriesEndWithTheCursor(t *testing.T) {
	w := newFeedWorld(t)
	w.start()
	ctx := context.Background()
	id := w.emit(topup, 0, 102)
	look := w.look(everything(topup))
	look.Deliveries = true
	w.take(look)
	if err := startCursor(ctx, w.st.Q, feedIID, w.now, false); err != nil {
		t.Fatal(err)
	}
	if _, err := w.feed.DeliveredEvent(ctx, feedIID, itoa(id), w.now); err != nil {
		t.Fatalf("a cursor that stays: %v", err)
	}
	if err := StartEventCursor(ctx, w.st.Q, feedIID, w.now); err != nil {
		t.Fatal(err)
	}
	if got, err := w.feed.DeliveredEvent(ctx, feedIID, itoa(id), w.now); !errors.Is(err, v3auth.ErrNotFound) {
		t.Errorf("a cursor started anew: %+v, %v", got, err)
	}
}

// A lease moves its end only while it lives, only for the installation that holds it, never
// closer and never past ten minutes from the delivery.
func TestExtendAnEventLease(t *testing.T) {
	w := newFeedWorld(t)
	w.start()
	w.emit(paid, 0, 1)
	look := w.look(everything(paid))
	until := w.take(look).Until
	leasedAt := w.now
	extend := func(iid, lease string, by time.Duration) (time.Time, error) {
		return w.feed.Extend(context.Background(), v3auth.EventExtension{IID: iid, LeaseSHA256: lease, Until: w.now.Add(by), Longest: 10 * time.Minute, Now: w.now})
	}
	if got, err := extend(feedIID, look.LeaseSHA256, 30*time.Second); err != nil || !got.Equal(until) {
		t.Fatalf("an extension by less than is left: %v, %v; want %v", got, err, until)
	}
	w.now = w.now.Add(50 * time.Second)
	if got, err := extend(feedIID, look.LeaseSHA256, 30*time.Second); err != nil || !got.Equal(w.now.Add(30*time.Second)) {
		t.Fatalf("an extension: %v, %v", got, err)
	}
	for _, c := range []struct{ name, iid, lease string }{{"another lease", feedIID, leaseNo(1000)}, {"another installation", "other", look.LeaseSHA256}} {
		if got, err := extend(c.iid, c.lease, time.Minute); !errors.Is(err, v3auth.ErrNotFound) {
			t.Errorf("%s: %v, %v", c.name, got, err)
		}
	}
	if got, err := extend(feedIID, look.LeaseSHA256, time.Hour); err != nil || !got.Equal(leasedAt.Add(10*time.Minute)) {
		t.Fatalf("an extension past the longest: %v, %v", got, err)
	}
	w.now = leasedAt.Add(10 * time.Minute)
	if got, err := extend(feedIID, look.LeaseSHA256, time.Minute); !errors.Is(err, v3auth.ErrNotFound) {
		t.Fatalf("a lease that ended is extended to %v, %v", got, err)
	}
	wantBatch(t, "the batch after its lease", w.take(w.look(everything(paid))), w.cursor().LeaseUpto.Int64)
	w.ack(w.cursor().LeaseUpto.Int64)
	if got, err := extend(feedIID, leaseNo(w.n), time.Minute); !errors.Is(err, v3auth.ErrNotFound) {
		t.Fatalf("a lease acked is extended to %v, %v", got, err)
	}
}

// A removed installation gets no events and no cursor, and its ack finds none.
func TestFeedOfARemovedInstallation(t *testing.T) {
	w := newFeedWorld(t)
	w.emit(paid, 0, 1)
	exec(t, w.st, `UPDATE addon_installs SET state = 'removed', removed_at = 1 WHERE iid = 'subs'`)
	wantBatch(t, "a look", w.take(w.look(everything(paid))))
	w.start()
	if n := countRows(t, w.st, `SELECT count(*) FROM addon_event_cursors`); n != 0 {
		t.Errorf("a removed installation has %d cursors", n)
	}
	if ack := w.ack(5); ack != (v3auth.EventAck{}) {
		t.Errorf("its ack: %+v", ack)
	}
}

// A look whose poll ended stops in the database: Revoke and the panel's stop end its context.
func TestALookEndsWithItsPoll(t *testing.T) {
	w := newFeedWorld(t)
	w.start()
	w.emit(paid, 0, 1)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := w.feed.Take(ctx, w.look(everything(paid))); !errors.Is(err, context.Canceled) {
		t.Fatalf("a look of an ended poll: %v", err)
	}
	if c := w.cursor(); c.Lease.Valid {
		t.Error("it leased a batch")
	}
	wantBatch(t, "the next look", w.take(w.look(everything(paid))), w.cursor().AckedID+1)
}
