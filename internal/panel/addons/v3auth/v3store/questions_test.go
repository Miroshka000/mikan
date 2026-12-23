package v3store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3auth"
)

// A subscription has one open question of a kind. What an installation asked goes with its
// interactions, the panel's own questions and those of others stay, and the sweep takes the rest an
// hour past their end, with the refusals out of time.
func TestQuestions(t *testing.T) {
	st, ctx := openStore(t), context.Background()
	addInstall(t, st, "subs", 3)
	addInstall(t, st, "crm", 3)
	exec(t, st, `INSERT INTO users (id, name, sub_token, period_start, created_at, updated_at) SELECT n, 'u', 'token' || n, 0, 0, 0 FROM generate_series(1, 3) n`)
	now := time.Unix(1_800_000_000, 0)
	hash := func(letter string) string { return strings.Repeat(letter, 64) }
	add := func(letter string, asked Question) bool {
		t.Helper()
		asked.NonceSHA256, asked.Chat, asked.CreatedAt, asked.ExpiresAt = hash(letter), 555, now, now.Add(time.Hour)
		_, added, err := AddQuestion(ctx, st.Q, asked)
		if err != nil {
			t.Fatal(err)
		}
		return added
	}
	for _, c := range []struct {
		letter string
		asked  Question
		added  bool
	}{
		{"a", Question{Kind: QuestionTransfer, IID: "subs", User: 1, To: 556}, true},
		{"b", Question{Kind: QuestionTransfer, User: 1, To: 557}, false},
		{"c", Question{Kind: QuestionUnlink, IID: "subs", User: 1}, true},
		{"d", Question{Kind: QuestionTransfer, User: 2, To: 556}, true},
		{"e", Question{Kind: QuestionTransfer, IID: "crm", User: 3, To: 556}, true},
		{"f", Question{Kind: QuestionBalance, IID: "subs", Request: json.RawMessage(`{"offer": "t_1_30"}`)}, true},
	} {
		if got := add(c.letter, c.asked); got != c.added {
			t.Errorf("the question %s was added: %v, want %v", c.letter, got, c.added)
		}
	}
	got, err := QuestionOfNonce(ctx, st.Q, hash("f"))
	if err != nil || got.Kind != QuestionBalance || got.IID != "subs" || got.User != 0 || got.Message != 0 || string(got.Request) != `{"offer": "t_1_30"}` ||
		!got.ExpiresAt.Equal(now.Add(time.Hour)) {
		t.Errorf("read as %+v, %v", got, err)
	}
	if _, err := st.Q.DeleteAddonInteractions(ctx, "subs"); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenQuestion(ctx, st.Q, Question{User: 1, Kind: QuestionTransfer}); !errors.Is(err, v3auth.ErrNotFound) {
		t.Errorf("the question of an installation outlives its interactions: %v", err)
	}
	left := func() int64 { return int64(countRows(t, st, `SELECT count(*) FROM addon_questions`)) }
	if n := left(); n != 2 {
		t.Errorf("%d questions are left, want those of the panel and of another", n)
	}
	exec(t, st, `INSERT INTO addon_refusals (user_id, tg_id, until) VALUES (1, 556, $1), (2, 556, $1 + 7200)`, now.Unix())
	for _, c := range []struct {
		past time.Duration
		want int64
	}{{2*time.Hour - time.Second, 2}, {2 * time.Hour, 0}} {
		if err := Sweep(ctx, st.Q, now.Add(c.past)); err != nil {
			t.Fatal(err)
		}
		if n := left(); n != c.want {
			t.Errorf("%s after they were asked %d questions are left, want %d", c.past, n, c.want)
		}
		if n := countRows(t, st, `SELECT count(*) FROM addon_refusals`); int64(n) != c.want/2 {
			t.Errorf("%s: %d refusals", c.past, n)
		}
	}
}
