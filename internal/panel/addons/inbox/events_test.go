package inbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/activity"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/events"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/store/storetest"
)

// fakeFeed is a v3auth.EventCursors that gives the batches the test puts into it, one a look.
type fakeFeed struct {
	mu      sync.Mutex
	looks   []v3auth.EventLook
	batches []v3auth.EventBatch
	err     error
	extends []v3auth.EventExtension
	until   time.Time
	ack     v3auth.EventAck
	onTake  func() // runs as a look starts
}

func (f *fakeFeed) Take(_ context.Context, look v3auth.EventLook) (v3auth.EventBatch, error) {
	if f.onTake != nil {
		f.onTake()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.looks = append(f.looks, look)
	if f.err != nil || len(f.batches) == 0 {
		return v3auth.EventBatch{}, f.err
	}
	batch := f.batches[0]
	f.batches = f.batches[1:]
	if len(batch.Events) > 0 || batch.Gap != nil {
		batch.Until = look.Now.Add(look.LeaseFor + 400*time.Millisecond) // as the database rounds it up
	}
	return batch, nil
}

func (f *fakeFeed) Extend(_ context.Context, x v3auth.EventExtension) (time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.extends = append(f.extends, x)
	return f.until, f.err
}

func (f *fakeFeed) Ack(context.Context, string, int64, time.Time) (v3auth.EventAck, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ack, f.err
}

// give puts batches in for the next looks.
func (f *fakeFeed) give(batches ...v3auth.EventBatch) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.batches = append(f.batches, batches...)
}

func (f *fakeFeed) lookCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.looks)
}

// subscriber is the test's installation that reads the payments of everyone.
func subscriber() Grantee {
	g := grantee(testIID, laneEvents)
	g.Principal.Events = []string{events.PaymentPaid}
	g.Principal.Grant = addonauth.Grant{"events.payments:read": objects(addonauth.SelectorAll)}
	return g
}

// paidEvent is the payment id of the feed.
func paidEvent(id int64) v3auth.FeedEvent {
	return v3auth.FeedEvent{ID: id, Type: events.PaymentPaid, At: filterNow, UserID: 7, Data: json.RawMessage(`{"payment_id": 1, "kind": "new"}`)}
}

func newLane(feed v3auth.EventCursors, clock Clock) *EventLane {
	return NewEventLane(feed, rulesOfLists(), clock, slog.New(slog.DiscardHandler))
}

// A batch goes out in the order of the feed under one lease, which the feed keeps by its hash
// alone, the gap first with the id just before the first event kept.
func TestEventLaneTake(t *testing.T) {
	feed, clock := &fakeFeed{}, newFakeClock()
	feed.give(v3auth.EventBatch{Gap: &v3auth.EventGap{After: 80, Resume: 101}, Events: []v3auth.FeedEvent{paidEvent(103), paidEvent(107)}})
	items, err := newLane(feed, clock).Take(t.Context(), subscriber(), 100)
	if err != nil || len(items) != 3 {
		t.Fatalf("%d items, %v", len(items), err)
	}
	look := feed.looks[0]
	for i, want := range []struct {
		id   string
		kind string
	}{{"100", "gap"}, {"103", "event"}, {"107", "event"}} {
		it := items[i]
		if it.ID.String() != want.id || it.Kind != want.kind || it.Lane != laneEvents || it.DeadlineMS != 60000 {
			t.Errorf("item %d is %+v", i, it)
		}
		if !isLease(it.Lease) || it.Lease != items[0].Lease || secure.SHA256Hex(it.Lease) != look.LeaseSHA256 {
			t.Errorf("item %d has the lease %q, and the feed keeps %q", i, it.Lease, look.LeaseSHA256)
		}
	}
	if got := string(items[0].Body); got != `{"after":80,"resume":101}` {
		t.Errorf("the gap says %s", got)
	}
	if raw, err := json.Marshal(items[1]); err != nil || !strings.HasPrefix(string(raw), `{"id":103,`) {
		t.Errorf("the id goes as %s, %v; ack takes a number", raw, err)
	}
	if look.IID != testIID || look.Room != 100 || look.LeaseFor != time.Minute || !look.Now.Equal(clock.Now()) || look.Deliveries {
		t.Errorf("the look is %+v", look)
	}
}

// The notice of an event goes under the id and the lease of the event, right after it, or without it
// when the grant gives the notice alone; a poll with room for one gets the two of one event.
func TestEventLaneNotices(t *testing.T) {
	feed, clock := &fakeFeed{}, newFakeClock()
	both, alone := paidEvent(5), paidEvent(6)
	both.Notice, alone.Notice, alone.NoticeOnly = json.RawMessage(`{"type":"payment.paid"}`), json.RawMessage(`{"n":6}`), true
	feed.give(v3auth.EventBatch{Events: []v3auth.FeedEvent{both, alone}})
	g := subscriber()
	g.Principal.Events = nil
	g.Principal.Grant["bot:holder"], g.Principal.Grant["bot:notices"] = addonauth.Permission{}, addonauth.Permission{}
	if !GivesEvents(g.Principal) {
		t.Error("the holder of the bot has no events lane")
	}
	items, err := newLane(feed, clock).Take(t.Context(), g, 1)
	if err != nil || len(items) != 3 {
		t.Fatalf("%d items, %v", len(items), err)
	}
	for i, want := range []string{"5 event", "5 bot.notice", "6 bot.notice"} {
		if it := items[i]; it.ID.String()+" "+it.Kind != want || it.Lease != items[0].Lease {
			t.Errorf("item %d is %+v, want %s", i, it, want)
		}
	}
	if string(items[2].Body) != `{"n":6}` {
		t.Errorf("the notice says %s", items[2].Body)
	}
	if look := feed.looks[0]; !look.Notices || look.Digest != g.Principal.Digest {
		t.Errorf("the look is %+v", look)
	}
}

// A batch counts as a read of the scope of its events when they carry tg_id, and of the notices, which
// always do; events without pii are none.
func TestEventLaneCountsReads(t *testing.T) {
	st, err := storetest.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.DB.ExecContext(t.Context(), `INSERT INTO addon_installs (iid, ref, publisher_fp, tier, protocol, version, digest, manifest_sha256, source_kind, state, created_at, updated_at)
		VALUES ($1, 'local/subs', '', 'local', 2, '1.0.0', '', NULL, 'local', 'running', 1, 1)`, testIID); err != nil {
		t.Fatal(err)
	}
	reads := activity.NewRecorder(st.Q, slog.New(slog.DiscardHandler), time.Now)
	paid := func(id, tg int64) v3auth.FeedEvent {
		e := paidEvent(id)
		e.TgID = tg
		return e
	}
	noticed := paid(9, 42)
	noticed.Notice, noticed.NoticeOnly = json.RawMessage(`{"tg_id": 42}`), true
	feed := &fakeFeed{}
	feed.give(v3auth.EventBatch{Events: []v3auth.FeedEvent{paid(5, 42)}},
		v3auth.EventBatch{Events: []v3auth.FeedEvent{paid(6, 42), paid(7, 43), paid(8, 0), noticed}})
	lane := newLane(feed, newFakeClock())
	lane.CountReads(reads)
	blind, seeing := subscriber(), subscriber()
	seeing.Principal.Grant = addonauth.Grant{"bot:holder": {}, "bot:notices": objects(addonauth.SelectorBotContacts),
		"events.payments:read": {Objects: []addonauth.Selector{addonauth.SelectorAll}, Fields: []addonauth.FieldClass{addonauth.ClassPII}}}
	for _, g := range []Grantee{blind, seeing} {
		if _, err := lane.Take(t.Context(), g, 100); err != nil {
			t.Fatal(err)
		}
	}
	reads.Flush()
	var got string
	if err := st.DB.QueryRowContext(t.Context(), `SELECT COALESCE(string_agg(concat_ws(' ', kind, what, detail, calls, objects), '; ' ORDER BY what), '') FROM addon_activity`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if want := "read bot:notices bot_contacts 1 1; read events.payments:read all 1 2"; got != want {
		t.Errorf("counted %q, want %q", got, want)
	}
}

// What the installation had not read when its grant came to give more goes out by the rights of before
// as well: by them the feed asks which events pass, and by them their fields are cut.
func TestEventLaneGoesByTheRightsOfBefore(t *testing.T) {
	const payments = "events.payments:read"
	g := subscriber()
	g.Principal.ContactsWindow = 90 * 24 * time.Hour
	g.Principal.Grant[payments] = addonauth.Permission{Objects: []addonauth.Selector{addonauth.SelectorAll}, Fields: []addonauth.FieldClass{addonauth.ClassPII}}
	before := []v3auth.EventRights{v3auth.GrantRecord{Events: g.Principal.Events, ContactsWindowDays: 30,
		Permissions: addonauth.Grant{payments: objects(addonauth.SelectorContacts)}}.EventRights()}
	linked := paidEvent(5)
	linked.TgID, linked.Account = 555, "acc_x"
	feed := &fakeFeed{}
	feed.give(v3auth.EventBatch{Events: []v3auth.FeedEvent{linked}, Earlier: before}, v3auth.EventBatch{Events: []v3auth.FeedEvent{linked}})
	lane := newLane(feed, newFakeClock())
	for _, c := range []struct {
		name string
		tgID bool
	}{{"an event of before", false}, {"an event of now", true}} {
		items, err := lane.Take(t.Context(), g, 10)
		if err != nil || len(items) != 1 || !strings.Contains(string(items[0].Body), `"account":"acc_x"`) {
			t.Fatalf("%s: %+v, %v", c.name, items, err)
		}
		if got := strings.Contains(string(items[0].Body), `"tg_id":555`); got != c.tgID {
			t.Errorf("%s goes as %s", c.name, items[0].Body)
		}
	}
	look := feed.looks[0]
	filter, err := look.Earlier(before)
	want := v3auth.EventFilter{Contacts: []string{events.PaymentPaid}, ContactsSince: filterNow.Add(-30 * 24 * time.Hour)}
	if err != nil || !reflect.DeepEqual(filter, want) {
		t.Errorf("the events of before go by %+v, %v; want %+v", filter, err, want)
	}
	if want := (v3auth.EventFilter{All: []string{events.PaymentPaid}}); !reflect.DeepEqual(look.Filter, want) {
		t.Errorf("those of now go by %+v, want %+v", look.Filter, want)
	}
}

func TestEventLaneAsksWhatTheGrantGives(t *testing.T) {
	feed, clock := &fakeFeed{}, newFakeClock()
	lane := newLane(feed, clock)
	none := subscriber()
	none.Principal.Events = nil
	if items, err := lane.Take(t.Context(), none, 10); err != nil || len(items) != 0 || len(feed.looks) != 0 {
		t.Fatalf("a grant of no events: %d items after %d looks, %v", len(items), len(feed.looks), err)
	}
	acts := subscriber()
	acts.Principal.Grant["users:grant"] = objects(addonauth.SelectorEvent)
	if _, err := lane.Take(t.Context(), acts, 500); err != nil {
		t.Fatal(err)
	}
	if look := feed.looks[0]; !look.Deliveries || look.Room != spec.Lanes[laneEvents].InFlight {
		t.Errorf("a grant that acts by the selector event looks by %+v", look)
	}
	feed.err = errors.New("boom")
	if items, err := lane.Take(t.Context(), subscriber(), 10); !errors.Is(err, feed.err) || len(items) != 0 {
		t.Errorf("a look that failed: %d items, %v", len(items), err)
	}
}

// An event that does not read is told to the log by its number and type, and its addon gets it.
func TestEventLaneLogsWhatDoesNotRead(t *testing.T) {
	var log bytes.Buffer
	feed := &fakeFeed{}
	broken := paidEvent(5)
	broken.Data = json.RawMessage(`"secret words"`)
	feed.give(v3auth.EventBatch{Events: []v3auth.FeedEvent{broken, paidEvent(6)}})
	lane := NewEventLane(feed, rulesOfLists(), newFakeClock(), slog.New(slog.NewTextHandler(&log, nil)))
	items, err := lane.Take(t.Context(), subscriber(), 10)
	if err != nil || len(items) != 2 || !strings.Contains(string(items[0].Body), `"data":{}`) {
		t.Fatalf("items %+v, %v", items, err)
	}
	if got := log.String(); !strings.Contains(got, "event=5") || !strings.Contains(got, "type=payment.paid") || strings.Contains(got, "secret words") {
		t.Errorf("the log says %q", got)
	}
}

func TestEventLaneExtendAndAck(t *testing.T) {
	feed, clock := &fakeFeed{}, newFakeClock()
	lane, lease := newLane(feed, clock), newLease()
	feed.until = clock.Now().Add(30*time.Second + 700*time.Millisecond)
	if left, err := lane.Extend(t.Context(), subscriber(), lease, 30*time.Second); err != nil || left != 30*time.Second {
		t.Errorf("an extension leaves %v, %v", left, err)
	}
	if x := feed.extends[0]; x.IID != testIID || x.LeaseSHA256 != secure.SHA256Hex(lease) || !x.Until.Equal(clock.Now().Add(30*time.Second)) || x.Longest != 10*time.Minute {
		t.Errorf("the extension is %+v", x)
	}
	feed.err = v3auth.ErrNotFound
	_, err := lane.Extend(t.Context(), subscriber(), lease, time.Minute)
	wantProblem(t, err, addonauth.CodeLeaseUnknown, "")
	feed.err = errors.New("boom")
	if _, err := lane.Extend(t.Context(), subscriber(), lease, time.Minute); !errors.Is(err, feed.err) {
		t.Errorf("an extension that failed: %v", err)
	}
	if _, _, err := lane.Ack(t.Context(), subscriber(), 5); !errors.Is(err, feed.err) {
		t.Errorf("an ack that failed: %v", err)
	}
	feed.err, feed.ack = nil, v3auth.EventAck{UpTo: 4, Free: true}
	if at, free, err := lane.Ack(t.Context(), subscriber(), 5); at != 4 || !free || err != nil {
		t.Errorf("an ack: %d, %v, %v", at, free, err)
	}
}

// eventHarness is the harness with the panel's events lane over a feed of the test.
func eventHarness(t *testing.T) (*harness, *fakeFeed) {
	h, feed := newHarness(t), &fakeFeed{}
	h.g = subscriber()
	h.grantees.set(h.g, nil)
	h.d = New(h.clock, h.grantees, map[string]LaneSource{laneEvents: newLane(feed, h.clock)})
	t.Cleanup(h.d.Close)
	return h, feed
}

// A poll whose look did not get to the end of the feed looks again at once, its credential read
// anew each time, rather than wait for the next event.
func TestPollGoesOnThroughTheFeed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, feed := eventHarness(t)
		feed.give(v3auth.EventBatch{More: true}, v3auth.EventBatch{More: true}, v3auth.EventBatch{Events: []v3auth.FeedEvent{paidEvent(9)}})
		got := ended(t, h.poll(t.Context(), h.g, []string{laneEvents}, 10, 25*time.Second))
		if got.err != nil || len(got.items) != 1 || got.items[0].ID.String() != "9" {
			t.Fatalf("the poll got %+v", got)
		}
		if reads := h.grantees.count(); feed.lookCount() != 3 || reads != 2 {
			t.Errorf("%d looks and %d reads of the credential, want 3 and 2", feed.lookCount(), reads)
		}
	})
}

// At the end of the feed the poll waits; a suspension between two looks ends it with the refusal.
func TestPollStopsGoingThroughTheFeed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, feed := eventHarness(t)
		feed.give(v3auth.EventBatch{More: true})
		p := h.poll(t.Context(), h.g, []string{laneEvents}, 10, 25*time.Second)
		pending(t, p)
		if n := feed.lookCount(); n != 2 {
			t.Fatalf("%d looks before the wait, want 2", n)
		}
		feed.give(v3auth.EventBatch{More: true}, v3auth.EventBatch{Events: []v3auth.FeedEvent{paidEvent(9)}})
		h.grantees.set(Grantee{}, refuse(addonauth.CodeGrantSuspended, "admin"))
		h.d.Wake(laneEvents)
		got := ended(t, p)
		wantProblem(t, got.err, addonauth.CodeGrantSuspended, "admin")
		if n := feed.lookCount(); n != 2 {
			t.Errorf("a suspended installation looked at the feed: %d looks", n)
		}
	})
}

// A feed with more and more to look through does not hold a poll past its wait: the rest is the
// next poll's.
func TestPollGoesThroughTheFeedNoLongerThanItWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, feed := eventHarness(t)
		feed.onTake = func() { h.clock.Advance(time.Second) }
		for range 100 {
			feed.give(v3auth.EventBatch{More: true})
		}
		if got := ended(t, h.poll(t.Context(), h.g, []string{laneEvents}, 10, 5*time.Second)); got.err != nil || len(got.items) != 0 {
			t.Fatalf("the poll got %+v", got)
		}
		if n := feed.lookCount(); n < 5 || n > 7 {
			t.Errorf("%d looks a second each in a wait of five seconds", n)
		}
		feed.batches = []v3auth.EventBatch{{Events: []v3auth.FeedEvent{paidEvent(9)}}}
		if items := h.pollNow(t, laneEvents); len(items) != 1 {
			t.Errorf("the next poll got %+v", items)
		}
	})
}

// A poll that may not wait leaves the rest of the feed to one that does.
func TestAPollThatDoesNotWaitLeavesTheNews(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, feed := eventHarness(t)
		waiting := h.poll(t.Context(), h.g, []string{laneEvents}, 10, 25*time.Second)
		pending(t, waiting)
		feed.give(v3auth.EventBatch{More: true}, v3auth.EventBatch{Events: []v3auth.FeedEvent{paidEvent(9)}})
		if items := h.pollNow(t, laneEvents); len(items) != 0 {
			t.Fatalf("the poll got %+v", items)
		}
		if got := ended(t, waiting); got.err != nil || len(got.items) != 1 {
			t.Fatalf("the waiting poll got %+v", got)
		}
	})
}

// An ack of the whole batch lets a waiting poll of the installation look for the next one, and of
// no other; an ack of a part, whose batch is still out, wakes nobody.
func TestAckWakesTheInstallation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, feed := eventHarness(t)
		p := h.poll(t.Context(), h.g, []string{laneEvents}, 10, 25*time.Second)
		pending(t, p)
		other := h.g
		other.Principal.IID = otherIID
		looks := feed.lookCount()
		for _, ack := range []struct {
			by   Grantee
			free bool
		}{{h.g, false}, {other, true}} {
			feed.ack = v3auth.EventAck{UpTo: 5, Free: ack.free}
			if at, err := h.d.Ack(t.Context(), ack.by, laneEvents, 9); at != 5 || err != nil {
				t.Fatalf("ack: %d, %v", at, err)
			}
			pending(t, p)
		}
		if n := feed.lookCount(); n != looks {
			t.Fatalf("%d looks more", n-looks)
		}
		feed.give(v3auth.EventBatch{Events: []v3auth.FeedEvent{paidEvent(9)}})
		feed.ack = v3auth.EventAck{UpTo: 5, Free: true}
		if _, err := h.d.Ack(t.Context(), h.g, laneEvents, 5); err != nil {
			t.Fatal(err)
		}
		if got := ended(t, p); got.err != nil || len(got.items) != 1 {
			t.Fatalf("the waiting poll got %+v", got)
		}
		feed.err = errors.New("boom")
		if _, err := h.d.Ack(t.Context(), h.g, laneEvents, 5); !errors.Is(err, feed.err) {
			t.Errorf("an ack that failed: %v", err)
		}
	})
}

func TestAckOfALaneWithoutAcks(t *testing.T) {
	h := newHarness(t)
	for _, lane := range []string{laneControl, laneJobs, "x.unknown", laneEvents} { // the harness's own source takes no ack
		if _, err := h.d.Ack(t.Context(), h.g, lane, 5); err == nil {
			t.Errorf("the %s lane takes an ack", lane)
		}
	}
}

// The lease of the events lane goes to its source by the dispatcher, and a poll that does not
// have the lane any more gets no answer from it.
func TestExtendGoesToTheEventsLane(t *testing.T) {
	h, feed := eventHarness(t)
	feed.until = h.clock.Now().Add(time.Minute)
	if left, err := h.d.Extend(t.Context(), h.g, newLease(), time.Minute); err != nil || left != time.Minute {
		t.Errorf("an extension: %v, %v", left, err)
	}
	narrowed := h.g
	narrowed.Lanes = nil
	_, err := h.d.Extend(t.Context(), narrowed, newLease(), time.Minute)
	wantProblem(t, err, addonauth.CodeLeaseUnknown, "")
}

// The kicks of a burst wake the polls once, those that come after the wake once more, and none
// is lost.
func TestFollowEventsGathersTheNews(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, feed := eventHarness(t)
		hub := events.NewHub()
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { FollowEvents(ctx, h.d, hub); close(done) }()
		p := h.poll(t.Context(), h.g, []string{laneEvents}, 10, 25*time.Second)
		pending(t, p)
		looks := func(want int, when string) {
			t.Helper()
			synctest.Wait()
			if got := feed.lookCount(); got != want {
				t.Fatalf("%s: %d looks, want %d", when, got, want)
			}
		}
		looks(1, "before any event")
		for range 5 {
			hub.Kick()
			time.Sleep(newsGap / 10)
		}
		looks(1, "while the news gather")
		time.Sleep(newsGap)
		looks(2, "after a burst")
		time.Sleep(time.Minute)
		looks(2, "with nothing new")
		hub.Kick()
		time.Sleep(newsGap)
		looks(3, "after one more event")
		cancel()
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("the follower outlives its context")
		}
	})
}

// clockWatch is a clock that tells the test when it is read.
type clockWatch struct {
	*fakeClock
	onNow func()
}

func (c *clockWatch) Now() time.Time {
	if c.onNow != nil {
		c.onNow()
	}
	return c.fakeClock.Now()
}

// An event that comes while the polls are being woken for the ones before it wakes them once more.
func TestFollowEventsHearsOfAnEventDuringTheWake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		clock, g := &clockWatch{fakeClock: newFakeClock()}, subscriber()
		d := New(clock, &fakeGrantees{g: g}, map[string]LaneSource{laneEvents: newLane(&fakeFeed{}, clock)})
		t.Cleanup(d.Close)
		// An installation whose poll just ended is still remembered: each wake reads the clock for it.
		if _, err := d.Poll(t.Context(), PollRequest{Grantee: g, ReadAt: clock.Now(), Credential: testCredential, Lanes: []string{laneEvents}, Max: 1}); err != nil {
			t.Fatal(err)
		}
		hub, wakes := events.NewHub(), 0
		clock.onNow = func() {
			if wakes++; wakes == 1 {
				hub.Kick()
			}
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { FollowEvents(ctx, d, hub); close(done) }()
		synctest.Wait()
		hub.Kick()
		time.Sleep(3 * newsGap)
		cancel()
		<-done
		if wakes != 2 {
			t.Errorf("%d wakes for two events, the second during the first wake", wakes)
		}
	})
}

// A panel with no hub, or one that stops while the news gather, leaves the follower to end.
func TestFollowEventsEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, feed := eventHarness(t)
		for _, hub := range []*events.Hub{nil, events.NewHub()} {
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})
			go func() { FollowEvents(ctx, h.d, hub); close(done) }()
			synctest.Wait()
			hub.Kick()
			synctest.Wait()
			cancel()
			<-done
		}
		if n := feed.lookCount(); n != 0 {
			t.Errorf("%d looks", n)
		}
	})
}
