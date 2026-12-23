package feed_test

import (
	"context"
	"testing"
	"time"

	"mikan/internal/panel/events"
	"mikan/internal/panel/events/feed"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
)

// A batch writes what Emit of each of its events writes, in their order, and the same key once.
func TestEmitBatchIsEmitOfEach(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	for _, stmt := range []string{
		`INSERT INTO users (id, name, sub_token, period_start, created_at, updated_at) VALUES (11, 'one', 'a', 1, 1, 1), (12, 'two', 'b', 1, 1, 1), (13, 'three', 'c', 1, 1, 1)`,
		`INSERT INTO tg_links (user_id, tg_id, created_at) VALUES (11, 100, 1), (12, 100, 1), (13, 101, 1)`,
	} {
		if _, err := st.DB.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Unix(1_800_000_000, 0)
	items := []feed.Item{
		{Type: events.PaymentExpired, UserID: 11, TgID: 100, Data: events.Payment{PaymentID: 3}, Dedupe: "one"},
		{Type: events.PaymentExpired, TgID: 100, Data: events.Payment{PaymentID: 2}, Dedupe: "account"},
		{Type: events.DeviceBound, UserID: 13, Data: events.Device{DeviceID: 1}},
		{Type: events.PaymentExpired, UserID: 99, TgID: 555, Data: events.Payment{PaymentID: 4}, Dedupe: "gone"},
		{Type: events.NodeDown, Data: events.Node{NodeID: 2}, Dedupe: "node"},
	}
	written := func(write func(q *db.Queries) error) []db.AddonEvent {
		t.Helper()
		if _, err := st.DB.ExecContext(ctx, `DELETE FROM addon_events`); err != nil {
			t.Fatal(err)
		}
		if err := st.Tx(ctx, write); err != nil {
			t.Fatal(err)
		}
		evs, err := st.Q.ListAddonEvents(ctx, db.ListAddonEventsParams{Types: []string{}, Lim: 100})
		if err != nil {
			t.Fatal(err)
		}
		for i := range evs {
			evs[i].ID = 0
		}
		return evs
	}
	want := written(func(q *db.Queries) error {
		for _, x := range items {
			if err := feed.Emit(ctx, q, now, x.Type, x.UserID, x.TgID, x.Data, x.Dedupe); err != nil {
				return err
			}
		}
		return nil
	})
	got := written(func(q *db.Queries) error {
		return feed.EmitBatch(ctx, q, now, append(append([]feed.Item{}, items...), items[0]))
	})
	if len(want) != len(items) || len(got) != len(want) {
		t.Fatalf("%d events of a batch, %d one by one", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("event %d\ngot  %+v\nwant %+v", i, got[i], want[i])
		}
	}
}
