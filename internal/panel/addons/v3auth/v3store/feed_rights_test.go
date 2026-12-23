package v3store

import (
	"context"
	"encoding/json"
	"math"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/events"
	"mikan/internal/panel/events/feed"
	"mikan/internal/panel/store/db"
)

const (
	paymentsRead = "events.payments:read"
	nodesRead    = "events.nodes:read"
)

// opens is a permission of one selector, with the classes of fields above the scope's own.
func opens(s addonauth.Selector, fields ...addonauth.FieldClass) addonauth.Permission {
	return addonauth.Permission{Objects: []addonauth.Selector{s}, Fields: fields}
}

// readsPayments is a grant of the payments of the feed by p alone.
func readsPayments(p addonauth.Permission) v3auth.GrantRecord {
	return v3auth.GrantRecord{Permissions: addonauth.Grant{paymentsRead: p}, Events: []string{events.PaymentPaid}}
}

// regrant narrows (raise false) or raises the grant in force to what g gives.
func (w *grantWorld) regrant(raise bool, g v3auth.GrantRecord) {
	w.t.Helper()
	if err := w.tx(func(q *db.Queries) error { return w.changeIn(q, raise, g) }); err != nil {
		w.t.Fatal(err)
	}
}

// changeIn is regrant in the transaction q.
func (w *grantWorld) changeIn(q *db.Queries, raise bool, g v3auth.GrantRecord) error {
	change := w.grants.Narrow
	if raise {
		change = w.grants.Raise
	}
	_, err := change(context.Background(), q, worldIID, v3auth.Change{BaseRev: w.slots()[v3auth.SlotCurrent].Rev, Permissions: g.Permissions,
		Segments: g.Segments, ContactsWindowDays: g.ContactsWindowDays, Events: g.Events, By: 1})
	return err
}

// emit writes an event of the subscription userID and the account tgID, 0 for none, and gives its id.
func (w *laneWorld) emit(typ string, userID, tgID int64) int64 {
	w.t.Helper()
	if err := w.tx(func(q *db.Queries) error {
		// Payments have the number of their subscription: the selector own goes by the payment.
		return feed.Emit(w.ctx, q, w.clock(), typ, userID, tgID, map[string]int64{"n": 1, "payment_id": userID}, "")
	}); err != nil {
		w.t.Fatal(err)
	}
	return w.feedEnd()
}

// feedEnd is the id of the newest event.
func (w *laneWorld) feedEnd() int64 {
	w.t.Helper()
	return int64(countRows(w.t, w.st, `SELECT COALESCE(max(id), 0) FROM addon_events`))
}

// bounds is how many rights of before the cursor of the installation keeps.
func (w *laneWorld) bounds() int {
	w.t.Helper()
	return countRows(w.t, w.st, `SELECT jsonb_array_length(earlier) FROM addon_event_cursors WHERE iid = $1`, worldIID)
}

// gotEvent is an event as the addon got it: TgID is 0 without one in the envelope.
type gotEvent struct{ ID, TgID int64 }

func gotOf(t *testing.T, items []inbox.Item) []gotEvent {
	t.Helper()
	got := make([]gotEvent, len(items))
	for i, it := range items {
		id, err := strconv.ParseInt(it.ID.String(), 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		var body struct {
			Subject struct {
				TgID int64 `json:"tg_id"`
			} `json:"subject"`
		}
		if err := json.Unmarshal(it.Body, &body); err != nil {
			t.Fatal(err)
		}
		got[i] = gotEvent{ID: id, TgID: body.Subject.TgID}
	}
	return got
}

// signIn opens a session of the build of epoch for the polls.
func (w *laneWorld) signIn(epoch int) {
	w.t.Helper()
	w.credential.Token = w.session(epoch).Token
}

// readFeed is all the installation gets until it has read the feed to its end: it polls without a
// wait and acks each batch whole.
func (w *laneWorld) readFeed() []gotEvent {
	w.t.Helper()
	var read []gotEvent
	for polls := 0; w.cursorAt() < w.feedEnd(); polls++ {
		if polls > 10 {
			w.t.Fatalf("ten polls did not get to the end of the feed; they gave %v", read)
		}
		p := w.poll(0)
		if p.err != nil {
			w.t.Fatal(p.err)
		}
		if len(p.items) == 0 {
			continue
		}
		read = append(read, gotOf(w.t, p.items)...)
		w.ackEvents(read[len(read)-1].ID)
	}
	return read
}

func (w *laneWorld) ackEvents(upTo int64) {
	w.t.Helper()
	g, err := w.Grantee(w.ctx, w.credential)
	if err != nil {
		w.t.Fatal(err)
	}
	if _, err := w.inbox.Ack(w.ctx, g, "events", upTo); err != nil {
		w.t.Fatal(err)
	}
}

func (w *laneWorld) wantRead(when string, want ...gotEvent) {
	w.t.Helper()
	if read := w.readFeed(); !slices.Equal(read, want) {
		w.t.Fatalf("%s the installation reads %v, want %v", when, read, want)
	}
}

// What happened while the admin had a right to events taken away stays closed when he gives it back,
// and so does what the installation had not read before that. The rest of the feed it reads as ever.
func TestARightGivenBackOpensNothingOfTheTimeWithoutIt(t *testing.T) {
	w := newLaneWorld(t)
	both := readsPayments(opens(addonauth.SelectorAll))
	both.Permissions[nodesRead], both.Events = opens(addonauth.SelectorAll), append(both.Events, events.NodeDown)
	w.regrant(true, both)
	w.emit(events.PaymentPaid, 7, 555)
	w.regrant(false, v3auth.GrantRecord{Permissions: addonauth.Grant{nodesRead: opens(addonauth.SelectorAll)}, Events: []string{events.NodeDown}})
	w.emit(events.PaymentPaid, 7, 555)
	down := w.emit(events.NodeDown, 0, 0)
	w.emit(events.PaymentPaid, 8, 777)
	w.wait(48 * time.Hour)
	w.regrant(true, both)
	after := w.emit(events.PaymentPaid, 8, 777)
	w.signIn(1)
	w.wantRead("with the payments given back", gotEvent{ID: down}, gotEvent{ID: after})
}

// A right that becomes wider in any way opens nothing that happened before: not the subscribers, the
// types and the groups it adds, nor the fields. What the installation had not read by then it gets as
// it would have got it before, unless the change took it away.
func TestAWiderRightOpensNothingOfBefore(t *testing.T) {
	w := newLaneWorld(t) // 555 of the subscription 7 is a contact, 777 of 8 is none
	exec(t, w.st, `INSERT INTO tariffs (id, name, duration_days, created_at) VALUES (3, 'Month', 30, 1), (4, 'Year', 365, 1)`)
	exec(t, w.st, `UPDATE users SET tariff_id = id - 4 WHERE id IN (7, 8)`)
	exec(t, w.st, `INSERT INTO addon_contacts (iid, tg_id, first_at, last_at) VALUES ($1, 999, 1, $2)`, worldIID, worldStart.Add(-20*24*time.Hour).Unix())
	exec(t, w.st, `INSERT INTO addon_object_access (iid, kind, object_id, source) VALUES ($1, 'payment', '7', 'own'), ($1, 'payment', '8', 'own')`, worldIID)
	contacts, all := readsPayments(opens(addonauth.SelectorContacts)), readsPayments(opens(addonauth.SelectorAll))
	withPii := func(s addonauth.Selector) v3auth.GrantRecord { return readsPayments(opens(s, addonauth.ClassPII)) }
	segment := func(tariffs ...int64) v3auth.GrantRecord {
		g := readsPayments(opens(addonauth.SelectorSegment))
		g.Segments = map[string]v3auth.Segment{paymentsRead: {Tariffs: tariffs}}
		return g
	}
	window := func(days int, s addonauth.Selector) v3auth.GrantRecord {
		g := readsPayments(opens(s))
		g.ContactsWindowDays = days
		return g
	}
	withRefunds, withNodes := readsPayments(opens(addonauth.SelectorAll)), readsPayments(opens(addonauth.SelectorAll))
	withRefunds.Events = append(withRefunds.Events, events.PaymentRefunded)
	withNodes.Permissions[nodesRead], withNodes.Events = opens(addonauth.SelectorAll), append(withNodes.Events, events.NodeDown)

	type event struct {
		typ      string
		user, tg int64
	}
	contact, other, old := event{events.PaymentPaid, 7, 555}, event{events.PaymentPaid, 8, 777}, event{events.PaymentPaid, 0, 999}
	refund, down := event{events.PaymentRefunded, 8, 777}, event{events.NodeDown, 0, 0}
	for _, c := range []struct {
		name        string
		before, now v3auth.GrantRecord
		// event happens before the change and after it. unread and fresh say whether the installation
		// gets each, unreadTg and freshTg with which tg_id.
		event             event
		unread, fresh     bool
		unreadTg, freshTg int64
	}{
		{"no change, the events of before", all, all, other, true, true, 0, 0},
		{"all for contacts, a contact", contacts, all, contact, true, true, 0, 0},
		{"all for contacts, another", contacts, all, other, false, true, 0, 0},
		{"all with pii for contacts, a contact", contacts, withPii(addonauth.SelectorAll), contact, true, true, 0, 555},
		{"all with pii for contacts, another", contacts, withPii(addonauth.SelectorAll), other, false, true, 0, 777},
		{"pii", contacts, withPii(addonauth.SelectorContacts), contact, true, true, 0, 555},
		{"all without pii for contacts with it, a contact", withPii(addonauth.SelectorContacts), all, contact, true, true, 0, 0},
		{"own for contacts, one of its own", contacts, readsPayments(opens(addonauth.SelectorOwn)), other, false, true, 0, 0},
		{"own for contacts, one that is both: neither right covers the other", contacts, readsPayments(opens(addonauth.SelectorOwn)), contact, false, true, 0, 0},
		{"a longer window, a contact it adds", window(7, addonauth.SelectorContacts), window(30, addonauth.SelectorContacts), old, false, true, 0, 0},
		{"a longer window, a contact of before", window(7, addonauth.SelectorContacts), window(30, addonauth.SelectorContacts), contact, true, true, 0, 0},
		{"all for contacts, with a shorter window that all has no use of", window(30, addonauth.SelectorContacts), window(7, addonauth.SelectorAll), old, true, true, 0, 0},
		{"one tariff more, a subscriber of it", segment(3), segment(3, 4), other, false, true, 0, 0},
		{"one tariff more, a subscriber of before", segment(3), segment(3, 4), contact, true, true, 0, 0},
		{"another tariff, a subscriber of it", segment(3), segment(4), other, false, true, 0, 0},
		{"another tariff, a subscriber of before", segment(3), segment(4), contact, false, false, 0, 0},
		{"a type more", all, withRefunds, refund, false, true, 0, 0},
		{"a type more, one of before", all, withRefunds, other, true, true, 0, 0},
		{"a group more", all, withNodes, down, false, true, 0, 0},
		{"less, one it takes away", all, contacts, other, false, false, 0, 0},
		{"less, one it leaves", all, contacts, contact, true, true, 0, 0},
	} {
		w.regrant(true, c.before) // with nothing unread, as the cases before read the feed to its end
		var want []gotEvent
		if id := w.emit(c.event.typ, c.event.user, c.event.tg); c.unread {
			want = append(want, gotEvent{ID: id, TgID: c.unreadTg})
		}
		w.regrant(true, c.now)
		if id := w.emit(c.event.typ, c.event.user, c.event.tg); c.fresh {
			want = append(want, gotEvent{ID: id, TgID: c.freshTg})
		}
		if read := w.readFeed(); !slices.Equal(read, want) {
			t.Errorf("%s: the installation reads %v, want %v", c.name, read, want)
		}
	}
}

// An update that asks for more reads more from its handshake on, not from its approval. What the
// build before had not read comes to it by the grant of that build.
func TestAnUpdateReadsMoreFromItsHandshakeOn(t *testing.T) {
	w := newLaneWorld(t)
	exec(t, w.st, `INSERT INTO addon_object_access (iid, kind, object_id, source) VALUES ($1, 'payment', '7', 'own')`, worldIID)
	w.regrant(true, readsPayments(opens(addonauth.SelectorOwn)))
	w.emit(events.PaymentPaid, 8, 777)
	next := readsPayments(opens(addonauth.SelectorAll))
	next.Digest, next.ManifestSHA256, next.ConsentSHA256 = "sha256:next", addManifest(t, w.st, worldRef, "1.5.0"), hashOf("consent")
	w.approveGrant(v3auth.SlotNext, next)
	own := w.emit(events.PaymentPaid, 7, 555)
	w.emit(events.PaymentPaid, 8, 777)
	w.run(2, "sha256:next")
	w.signIn(2)
	after := w.emit(events.PaymentPaid, 8, 777)
	w.wantRead("once the update runs", gotEvent{ID: own}, gotEvent{ID: after})
}

// A window of contacts the approval leaves to the panel is as long as the one its slot keeps, so it
// may be longer than the one before.
func TestAnApprovalWithTheWindowOfThePanel(t *testing.T) {
	w := newLaneWorld(t)
	exec(t, w.st, `INSERT INTO addon_contacts (iid, tg_id, first_at, last_at) VALUES ($1, 999, 1, $2)`, worldIID, worldStart.Add(-20*24*time.Hour).Unix())
	week := readsPayments(opens(addonauth.SelectorContacts))
	week.ContactsWindowDays = 7
	w.regrant(true, week)
	w.emit(events.PaymentPaid, 0, 999)
	again := readsPayments(opens(addonauth.SelectorContacts))
	again.Digest, again.ManifestSHA256, again.ConsentSHA256 = worldBuild, addManifest(t, w.st, worldRef, "1.4.0"), hashOf("consent")
	w.approveGrant(v3auth.SlotCurrent, again)
	after := w.emit(events.PaymentPaid, 0, 999)
	w.wantRead("with the window left to the panel", gotEvent{ID: after})
}

// Each change bounds what is unread by then, so an event goes by every grant since it happened, the
// one of now included: a narrowing takes the events of before as well.
func TestUnreadEventsGoByEveryGrantSince(t *testing.T) {
	w := newLaneWorld(t) // the payments of the contacts
	all, allWithPii := readsPayments(opens(addonauth.SelectorAll)), readsPayments(opens(addonauth.SelectorAll, addonauth.ClassPII))
	w.emit(events.PaymentPaid, 8, 777)
	contact := w.emit(events.PaymentPaid, 7, 555)
	w.regrant(true, all)
	second := w.emit(events.PaymentPaid, 8, 777)
	w.regrant(true, allWithPii)
	third := w.emit(events.PaymentPaid, 8, 777)
	if n := w.bounds(); n != 2 {
		t.Fatalf("%d rights of before after two changes", n)
	}
	w.wantRead("after two changes", gotEvent{ID: contact}, gotEvent{ID: second}, gotEvent{ID: third, TgID: 777})

	w.regrant(true, all)
	w.emit(events.PaymentPaid, 8, 777)
	contact = w.emit(events.PaymentPaid, 7, 555)
	w.regrant(true, allWithPii)
	if n := w.bounds(); n != 1 {
		t.Errorf("%d rights of before, those of the events read among them", n)
	}
	w.regrant(false, readsPayments(opens(addonauth.SelectorContacts, addonauth.ClassPII)))
	w.wantRead("with less than before the change", gotEvent{ID: contact})

	// With every event taken away and given again the cursor starts anew, and nothing of before is left.
	w.emit(events.PaymentPaid, 7, 555)
	w.regrant(true, allWithPii)
	w.regrant(false, v3auth.GrantRecord{Permissions: addonauth.Grant{}, Events: []string{}})
	w.regrant(true, all)
	if n := w.bounds(); n != 0 || w.cursorAt() != w.feedEnd() {
		t.Errorf("the cursor starts anew at %d of %d with %d rights of before", w.cursorAt(), w.feedEnd(), n)
	}
}

// A batch that was out as the grant came to give more comes again as it was, the ids and what they
// say: the process that had it may have gone with an update.
func TestABatchThatWasOutComesAgainAsItWas(t *testing.T) {
	w := newLaneWorld(t)
	w.emit(events.PaymentPaid, 8, 777)
	contact := w.emit(events.PaymentPaid, 7, 555)
	first := w.poll(0)
	if first.err != nil || !slices.Equal(gotOf(t, first.items), []gotEvent{{ID: contact}}) {
		t.Fatalf("the first delivery: %+v", first)
	}
	w.regrant(true, readsPayments(opens(addonauth.SelectorAll, addonauth.ClassPII)))
	if got := w.poll(0); got.err != nil || len(got.items) != 0 {
		t.Fatalf("while the batch is out the lane gives %+v", got)
	}
	exec(t, w.st, `UPDATE addon_event_cursors SET leased_at = 1, lease_expires_at = 2`)
	again := w.poll(0)
	if again.err != nil || len(again.items) != 1 || string(again.items[0].Body) != string(first.items[0].Body) || again.items[0].Lease == first.items[0].Lease {
		t.Fatalf("after its lease the batch comes as %+v, and it was %+v", again, first)
	}
	w.ackEvents(contact)
	after := w.emit(events.PaymentPaid, 8, 777)
	w.wantRead("after the batch", gotEvent{ID: after, TgID: 777})
}

// A poll that waits goes on past the unread events that are not the installation's to those of the
// grant of now, rather than wait for the next event.
func TestAWaitingPollGoesPastTheRightsOfBefore(t *testing.T) {
	w := newLaneWorld(t)
	w.emit(events.PaymentPaid, 8, 777)
	w.regrant(true, readsPayments(opens(addonauth.SelectorAll)))
	after := w.emit(events.PaymentPaid, 8, 777)
	if got := w.end(w.waiting()); got.err != nil || !slices.Equal(gotOf(t, got.items), []gotEvent{{ID: after}}) {
		t.Fatalf("the poll got %+v", got)
	}
}

// One look stays within the part of the feed that goes by the same rights: up to where the next of
// before end, by all of those still in force there, and by the grant alone after them.
func TestThePartOfALook(t *testing.T) {
	bound := func(upto int64, scope string) eventBound {
		return eventBound{UpTo: upto, Rights: v3auth.EventRights{scope: {}}}
	}
	earlier, err := json.Marshal([]eventBound{bound(20, "first"), bound(50, "second")})
	if err != nil {
		t.Fatal(err)
	}
	now, before := everything(paid), everything(topup)
	var asked [][]v3auth.EventRights
	look := v3auth.EventLook{Filter: now, Earlier: func(e []v3auth.EventRights) (v3auth.EventFilter, error) {
		asked = append(asked, e)
		return before, nil
	}}
	first, second := v3auth.EventRights{"first": {}}, v3auth.EventRights{"second": {}}
	for _, c := range []struct {
		after, end, upto int64
		earlier          []v3auth.EventRights
	}{
		{0, 90, 20, []v3auth.EventRights{first, second}},
		{0, 10, 10, []v3auth.EventRights{first, second}},
		{19, 90, 20, []v3auth.EventRights{first, second}},
		{20, 90, 50, []v3auth.EventRights{second}},
		{50, 90, 90, nil},
		{70, 60, 70, nil}, // the end of the feed is pruned: nothing to look through
		{50, math.MaxInt64, 50 + lookWindow, nil},
	} {
		asked = nil
		part, err := partAfter(c.after, look, db.LockAddonEventCursorRow{EndID: c.end, Earlier: earlier})
		filter := now
		if c.earlier != nil {
			filter = before
		}
		if err != nil || part.after != c.after || part.upto != c.upto || !reflect.DeepEqual(part.earlier, c.earlier) || !reflect.DeepEqual(part.filter, filter) {
			t.Errorf("after %d of %d: %+v, %v; want up to %d by %v", c.after, c.end, part, err, c.upto, c.earlier)
		}
		if (len(asked) != 0) != (c.earlier != nil) || len(asked) > 0 && !reflect.DeepEqual(asked[0], c.earlier) {
			t.Errorf("after %d: the filter is asked for %v", c.after, asked)
		}
	}
	if _, err := partAfter(0, look, db.LockAddonEventCursorRow{EndID: 90, Earlier: json.RawMessage(`[{"upto": "x"}]`)}); err == nil {
		t.Error("rights of before that do not read bound nothing")
	}
}
