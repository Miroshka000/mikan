package v3store

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/events"
	"mikan/internal/panel/store/db"
)

// fakeNotices has a notice of each payment but those of skip, and keeps what it was asked.
type fakeNotices struct {
	skip  int64
	asked []int64
	upto  int64
}

func (n *fakeNotices) Open(context.Context, string) (Notices, error) { return n, nil }
func (n *fakeNotices) Types() []string                               { return []string{events.PaymentPaid, events.TransferConfirmed} }

func (n *fakeNotices) Bodies(_ context.Context, _ *db.Queries, feed []v3auth.FeedEvent, delivered int64) (map[int64]json.RawMessage, error) {
	n.asked, n.upto = nil, delivered
	out := map[int64]json.RawMessage{}
	for _, e := range feed {
		n.asked = append(n.asked, e.ID)
		if e.ID != n.skip {
			out[e.ID] = json.RawMessage(`{}`)
		}
	}
	return out, nil
}

// noticeWorld is a feedWorld whose installation holds the bot; the account 100 wrote to it.
func noticeWorld(t *testing.T) (*feedWorld, *fakeNotices) {
	t.Helper()
	w, n := newFeedWorld(t), &fakeNotices{}
	addGrant(t, w.st, feedIID, map[string]StoredPermission{"bot:holder": {}, "bot:notices": {}})
	exec(t, w.st, `INSERT INTO tg_chats (tg_id, created_at, updated_at) VALUES (100, 1, 1)`)
	w.feed.SetNotices(n)
	w.start()
	return w, n
}

func (w *feedWorld) noticeLook(filter v3auth.EventFilter, room int) v3auth.EventLook {
	w.t.Helper()
	look := w.look(filter)
	look.Notices, look.Room = true, room
	if err := w.st.DB.QueryRowContext(context.Background(), `SELECT digest FROM addon_grants_v3 WHERE iid = $1`, feedIID).Scan(&look.Digest); err != nil {
		w.t.Fatal(err)
	}
	return look
}

// An event the grant gives and the notice of it are two items under one id: both fit or neither goes,
// but the first, which one ack closes; what comes as a notice alone is not kept as delivered.
func TestFeedGivesNoticesBesideEvents(t *testing.T) {
	w, n := noticeWorld(t)
	first, second := w.emit(paid, 0, 100), w.emit(paid, 0, 100)
	quiet := w.emit(paid, 0, 200) // never wrote to the bot
	look := w.noticeLook(everything(paid), 3)
	look.Deliveries = true
	batch := w.take(look)
	wantBatch(t, "with room for three items", batch, first)
	if e := batch.Events[0]; e.Notice == nil || e.NoticeOnly {
		t.Errorf("the event comes as %+v", e)
	}
	w.ack(first)
	wantBatch(t, "with room for one", w.take(w.noticeLook(everything(paid), 1)), second)
	w.ack(second)
	if batch = w.take(w.noticeLook(everything(paid), 100)); !slices.Equal(idsOf(batch), []int64{quiet}) || batch.Events[0].Notice != nil {
		t.Errorf("an event of an account the bot cannot write to: %+v", batch.Events)
	}
	w.ack(quiet)

	alone := w.noticeLook(v3auth.EventFilter{}, 100)
	alone.Deliveries = true
	third := w.emit(paid, 0, 100)
	if batch = w.take(alone); !slices.Equal(idsOf(batch), []int64{third}) || !batch.Events[0].NoticeOnly || batch.Events[0].Account != "" {
		t.Errorf("a notice alone: %+v", batch.Events)
	}
	if got := countRows(t, w.st, `SELECT count(*) FROM addon_event_deliveries WHERE event_id = $1`, third); got != 0 {
		t.Error("a notice opens the object of its event")
	}
	w.now = w.now.Add(2 * time.Minute)
	if w.take(w.noticeLook(v3auth.EventFilter{}, 100)); n.upto != third {
		t.Errorf("what came again is told apart up to %d, want %d", n.upto, third)
	}
}

// An event with no notice after all leaves the cursor past it, and an event for one installation comes
// to no other, whatever its grant.
func TestFeedPassesOverWhatHasNoNotice(t *testing.T) {
	w, n := noticeWorld(t)
	n.skip = w.emit(paid, 0, 100)
	wantBatch(t, "no notice after all", w.take(w.noticeLook(v3auth.EventFilter{}, 100)))
	if c := w.cursor(); c.AckedID != n.skip {
		t.Errorf("the cursor is at %d, want %d", c.AckedID, n.skip)
	}
	exec(t, w.st, `INSERT INTO addon_events (type, tg_id, data, created_at, iid) VALUES ('account.transfer.confirmed', 100, '{}', 1, 'other'),
		('account.transfer.confirmed', 100, '{}', 1, $1)`, feedIID)
	own := int64(countRows(t, w.st, `SELECT max(id) FROM addon_events`))
	wantBatch(t, "the events for one", w.take(w.noticeLook(everything(events.TransferConfirmed), 100)), own)
	if !slices.Equal(n.asked, []int64{own}) {
		t.Errorf("notices were asked of %v", n.asked)
	}
	w.ack(own)
	wantBatch(t, "the same to a grant of the events alone", w.take(w.look(everything(events.TransferConfirmed))))
}
