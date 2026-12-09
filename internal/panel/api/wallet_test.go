package api

import (
	"context"
	"testing"

	"mikan/internal/panel/store/storetest"
)

// The top-ups' page names each account as Telegram knows it ("" before the bot saw its chat)
// and gives its balance now (0 without one), newest first, drafts left out.
func TestTopupsCarryTheirAccounts(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	for _, q := range []string{
		"INSERT INTO tg_chats (tg_id, username, created_at, updated_at) VALUES (101, 'anna', 1, 1), (102, 'boris', 1, 1)",
		"INSERT INTO balances (tg_id, amount, updated_at) VALUES (101, 500, 1), (103, 70, 1)",
		`INSERT INTO topups (id, tg_id, amount, currency, status, created_at) VALUES
			(1, 101, 100, 'RUB', 'approved', 1), (2, 102, 200, 'RUB', 'pending', 2), (3, 103, 300, 'RUB', 'rejected', 3),
			(4, 104, 400, 'RUB', 'pending', 4), (5, 101, 0, 'RUB', 'draft', 5)`,
	} {
		if _, err := st.DB.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	h := &handlers{d: Deps{Store: st}}
	out, err := h.listTopups(ctx, &listTopupsInput{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	type account struct {
		id       int64
		username string
		balance  int64
	}
	want := []account{{4, "", 0}, {3, "", 70}, {2, "boris", 0}, {1, "anna", 500}}
	if len(out.Body.Items) != len(want) || out.Body.Pending != 2 {
		t.Fatalf("items %+v, pending %d", out.Body.Items, out.Body.Pending)
	}
	for i, w := range want {
		if got := out.Body.Items[i]; got.ID != w.id || got.TgUsername != w.username || got.Balance != w.balance {
			t.Errorf("item %d: %+v, want %+v", i, got, w)
		}
	}
}
