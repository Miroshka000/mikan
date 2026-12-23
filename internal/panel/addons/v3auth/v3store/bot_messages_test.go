package v3store

import (
	"context"
	"testing"
	"time"

	"mikan/internal/panel/addons/bot/rules"
)

// The sweep takes the incoming messages past 48 hours, and of an installation's own past 90 days all
// but the last of each chat: a hundred in a private one, ten thousand in a granted one.
func TestSweepBotMessages(t *testing.T) {
	st := openStore(t)
	now := time.Unix(1_800_000_000, 0)
	addInstall(t, st, "subs", 3)
	old, late := now.Add(-rules.Limits.OwnKeep).Unix(), now.Add(-rules.Limits.OwnKeep+time.Second).Unix()
	add := func(kind string, chat, from, to, at int64) {
		t.Helper()
		exec(t, st, `INSERT INTO addon_bot_messages (iid, chat_id, message_id, kind, at) SELECT 'subs', $1, n, $2, $3 FROM generate_series($4::BIGINT, $5) n`,
			chat, kind, at, from, to)
	}
	add("own", 1, 1, 130, old)
	add("own", 2, 1, 100, old)
	add("own", 3, 1, 130, late)
	add("own", -4, 1, 10_003, old)
	add("incoming", 5, 1, 1, now.Add(-rules.Limits.IncomingKeep).Unix())
	add("incoming", 5, 2, 2, now.Add(-rules.Limits.IncomingKeep+time.Second).Unix())
	if err := sweepBotMessages(context.Background(), st.Q, now); err != nil {
		t.Fatal(err)
	}
	for chat, want := range map[int64][2]int{1: {100, 31}, 2: {100, 1}, 3: {130, 1}, -4: {10_000, 4}, 5: {1, 2}} {
		n := countRows(t, st, `SELECT count(*) FROM addon_bot_messages WHERE chat_id = $1`, chat)
		first := countRows(t, st, `SELECT min(message_id) FROM addon_bot_messages WHERE chat_id = $1`, chat)
		if n != want[0] || first != want[1] {
			t.Errorf("chat %d: %d messages from %d, want %d from %d", chat, n, first, want[0], want[1])
		}
	}
}
