package account_test

import (
	"context"
	"log/slog"
	"maps"
	"testing"

	"mikan/internal/bottext"
	"mikan/internal/panel/addons/account"
	"mikan/internal/panel/botpanel"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/model"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
	"mikan/internal/panel/tgbot"
)

// A subscription is told of in the same words as by the bot of the panel, and any number of them is
// read in two queries.
func TestLoadTellsWhatTheBotDoes(t *testing.T) {
	w := newWorld(t)
	plain, used := w.subscription(buyer, w.plan), w.subscription(buyer, w.other)
	_, err := w.st.DB.ExecContext(w.ctx, `UPDATE users SET used_down = traffic_limit + 5, reset_strategy = 'month_start' WHERE id = $1`, used.ID)
	must(t, err)
	_, err = w.st.DB.ExecContext(w.ctx, `INSERT INTO bound_devices (user_id, hwid, slot_id, created_at, last_seen) VALUES ($1, 'a', $2, 1, 1), ($1, 'b', $2, 1, 1)`, used.ID, used.SlotID)
	must(t, err)
	must(t, w.st.Tx(w.ctx, func(q *db.Queries) error {
		_, err := domain.GrantTx(w.ctx, q, used, domain.GrantOf(w.pack, 0), w.now)
		return err
	}))

	traced, trace, err := storetest.WithTrace(w.ctx, w.st)
	must(t, err)
	t.Cleanup(func() { traced.Close() })
	got, err := account.Load(w.ctx, traced.Q, []int64{plain.ID, used.ID, 1 << 40}, w.now)
	must(t, err)
	if _, queries := trace.Take(); len(queries) != 2 || len(got) != 2 {
		t.Fatalf("%d subscriptions in %d queries", len(got), len(queries))
	}
	local := &botpanel.Local{Store: w.st, Settings: w.set, SubBase: func(context.Context) string { return "" }}
	words := bottext.Words("ru")
	for _, id := range []int64{plain.ID, used.ID} {
		u, err := w.st.Q.GetUser(w.ctx, id)
		must(t, err)
		mine := words.Vars(got[id], w.now)
		if mine["tariff"] == "" {
			t.Errorf("subscription %d has no name of its tariff", id)
		}
		delete(mine, "tariff")
		bots := w.botVars(local, words, model.User(u))
		if !maps.Equal(mine, bots) {
			t.Errorf("subscription %d: %v, the bot has %v", id, mine, bots)
		}
	}
}

// botVars are the variables of the bot of the panel but the caller's own ones.
func (w *world) botVars(local *botpanel.Local, words *bottext.WordTable, u model.User) map[string]string {
	v := tgbot.VarsOf(w.ctx, local, slog.New(slog.DiscardHandler), words, u, w.now)
	delete(v, "brand")
	delete(v, "link")
	return v
}
