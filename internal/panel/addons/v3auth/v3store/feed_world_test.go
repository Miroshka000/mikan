package v3store

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/events"
	"mikan/internal/panel/events/feed"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// feedWorld is a panel whose feed the installation subs reads: what the test emits goes through
// the panel's own Emit, and the clock moves by the test alone.
type feedWorld struct {
	t    *testing.T
	st   *store.Store
	feed *Feed
	now  time.Time
	n    int // leases taken so far
}

const feedIID = "subs"

func newFeedWorld(t *testing.T) *feedWorld {
	t.Helper()
	w := &feedWorld{t: t, st: openStore(t), now: time.Unix(1_800_000_000, 0)}
	w.feed = NewFeed(w.st)
	addInstall(t, w.st, feedIID, 3)
	addInstall(t, w.st, "other", 3)
	return w
}

// start puts the cursor of the installation at the end of the feed as it is now.
func (w *feedWorld) start() {
	w.t.Helper()
	if err := StartEventCursor(context.Background(), w.st.Q, feedIID, w.now); err != nil {
		w.t.Fatal(err)
	}
}

// emit writes an event and gives its id.
func (w *feedWorld) emit(typ string, userID, tgID int64) int64 {
	w.t.Helper()
	return w.emitData(typ, userID, tgID, map[string]int64{"n": userID})
}

// emitData is emit of an event with the data its emitter writes.
func (w *feedWorld) emitData(typ string, userID, tgID int64, data any) int64 {
	w.t.Helper()
	if err := w.st.Tx(context.Background(), func(q *db.Queries) error {
		return feed.Emit(context.Background(), q, w.now, typ, userID, tgID, data, "")
	}); err != nil {
		w.t.Fatal(err)
	}
	return int64(countRows(w.t, w.st, `SELECT max(id) FROM addon_events`))
}

// foreign writes n events of another account's subscription, one statement.
func (w *feedWorld) foreign(n int) {
	w.t.Helper()
	exec(w.t, w.st, `INSERT INTO addon_events (type, user_id, tg_id, data, created_at, subject_state)
		SELECT 'payment.paid', 999, 999, '{}', $1, '{"subscriptions": [{"id": 999, "tags": []}]}' FROM generate_series(1, $2::INT)`, w.now.Unix(), n)
}

// addUser adds a subscription with what set gives its row, linked to the account tg (0: none).
func (w *feedWorld) addUser(id, tg int64, set string) {
	w.t.Helper()
	exec(w.t, w.st, `INSERT INTO users (id, name, sub_token, period_start, created_at, updated_at)
		VALUES ($1::BIGINT, 'user ' || $1::BIGINT, 'token ' || $1::BIGINT, 1, 1, 1)`, id)
	if set != "" {
		exec(w.t, w.st, `UPDATE users SET `+set+` WHERE id = $1`, id)
	}
	if tg != 0 {
		exec(w.t, w.st, `INSERT INTO tg_links (user_id, tg_id, created_at) VALUES ($1, $2, 1)`, id, tg)
	}
}

// everything is the filter of a permission with all over every type.
func everything(types ...string) v3auth.EventFilter { return v3auth.EventFilter{All: types} }

// look is a look of the installation by filter with room for a full batch.
func (w *feedWorld) look(filter v3auth.EventFilter) v3auth.EventLook {
	w.n++
	return v3auth.EventLook{IID: feedIID, Filter: filter, Room: 100, LeaseSHA256: leaseNo(w.n), LeaseFor: time.Minute, Now: w.now}
}

// leaseNo is the hash of the n-th lease of a test.
func leaseNo(n int) string { return hashOf("lease " + strconv.Itoa(n)) }

func (w *feedWorld) take(look v3auth.EventLook) v3auth.EventBatch {
	w.t.Helper()
	batch, err := w.feed.Take(context.Background(), look)
	if err != nil {
		w.t.Fatal(err)
	}
	return batch
}

func (w *feedWorld) ack(upTo int64) v3auth.EventAck {
	w.t.Helper()
	ack, err := w.feed.Ack(context.Background(), feedIID, upTo, w.now)
	if err != nil {
		w.t.Fatal(err)
	}
	return ack
}

func (w *feedWorld) prune(now time.Time) {
	w.t.Helper()
	if _, err := feed.Prune(context.Background(), w.st.Q, now); err != nil {
		w.t.Fatal(err)
	}
}

func (w *feedWorld) cursor() db.AddonEventCursor {
	w.t.Helper()
	c, err := w.st.Q.GetAddonEventCursor(context.Background(), feedIID)
	if err != nil {
		w.t.Fatal(err)
	}
	return c
}

// idsOf are the ids of a batch's events.
func idsOf(b v3auth.EventBatch) []int64 {
	ids := make([]int64, 0, len(b.Events))
	for _, e := range b.Events {
		ids = append(ids, e.ID)
	}
	return ids
}

// wantBatch fails t unless b holds the events ids and no gap.
func wantBatch(t *testing.T, what string, b v3auth.EventBatch, ids ...int64) {
	t.Helper()
	if got := idsOf(b); !slices.Equal(got, ids) || b.Gap != nil {
		t.Fatalf("%s: events %v and the gap %+v, want %v", what, got, b.Gap, ids)
	}
	if (len(ids) > 0) == b.Until.IsZero() {
		t.Fatalf("%s: %d events under a lease until %v", what, len(ids), b.Until)
	}
}

func stateOf(t *testing.T, e v3auth.FeedEvent) events.SubjectState {
	t.Helper()
	var state events.SubjectState
	if err := json.Unmarshal(e.Subject, &state); err != nil {
		t.Fatalf("event %d keeps %q: %v", e.ID, e.Subject, err)
	}
	return state
}

func itoa(id int64) string { return strconv.FormatInt(id, 10) }
