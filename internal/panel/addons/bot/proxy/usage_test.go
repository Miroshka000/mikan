package proxy

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/bot/holder"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/test/fakes/telegram"
)

const sendText = `{"chat_id":%d,"text":"hi"}`

// metered puts the limits of the panel's own in the place of the usage a test counts, with messages a
// day for each scope. told are the budgets the admin heard of; the counts are written by done.
func (w *world) metered(messages int) (told *[]string, written func()) {
	w.t.Helper()
	w.exec(`UPDATE addon_grants_v3 SET permissions = $1::JSONB WHERE iid = 'subs'`,
		fmt.Sprintf(`{"bot:holder": {"limits": {"messages_per_day": %d}}, "bot:chats": {"limits": {"messages_per_day": %[1]d}}}`, messages))
	told = &[]string{}
	uses := holder.NewUses(w.st.Q, w.h.d.Log, w.clock)
	w.h.d.Usage = &Meter{Credits: w.bot.Credits(), Limits: v3auth.NewLimiter(), Budgets: v3store.Budgets{}, Q: w.st.Q, Uses: uses, Now: w.clock,
		Exhausted: func(_ context.Context, s v3auth.BudgetSpend) { *told = append(*told, s.Scope+" "+s.Budget) }}
	return told, func() {
		ended, cancel := context.WithCancel(w.ctx)
		cancel()
		uses.Run(ended)
	}
}

// writes has the subscriber write, or press the button of press, and the holder get it.
func (w *world) writes(id, press string) {
	w.t.Helper()
	_, err := w.bot.Issue(w.ctx, w.st.Q, "subs", v3auth.InteractionBot, []holder.Seed{{ID: id, TgID: account, Press: press}}, 30*time.Minute)
	w.must(err)
}

func (w *world) used(scope string) (n int) {
	w.t.Helper()
	w.must(w.st.DB.QueryRowContext(w.ctx, `SELECT COALESCE(sum(used), 0) FROM addon_budget_use WHERE scope = $1 AND budget = 'messages_per_day'`, scope).Scan(&n))
	return n
}

// refusedBy checks that a call is refused by a limit and Telegram does not hear of it.
func (w *world) refusedBy(name string, status int, code addonauth.Code, retry bool, method, body string, args ...any) {
	w.t.Helper()
	before := w.tg.Count()
	g := w.calls(method, body, args...)
	if g.status != status || !strings.HasPrefix(g.Description, string(code)+": ") || (g.Parameters.RetryAfter > 0) != retry || w.tg.Count() != before {
		w.t.Errorf("%s: %+v, want %d %s", name, g, status, code)
	}
}

// An update gives thirty calls and a notice thirty of its own, past the rate of the installation, which
// the next one goes by; an update given again gives none (Б17).
func TestAnUpdateGivesThirtyCalls(t *testing.T) {
	w := newWorld(t)
	w.metered(1000)
	for range 20 {
		w.done("getMe", "")
	}
	w.refusedBy("the 21st call of a second", 429, addonauth.CodeRateLimited, true, "getMe", "")
	thirty := func(what string) {
		t.Helper()
		for range 30 {
			w.done("sendMessage", sendText, account)
		}
		w.refusedBy("the 31st call of "+what, 429, addonauth.CodeRateLimited, true, "sendMessage", sendText, account)
	}
	w.writes("1", "")
	thirty("an update")
	w.writes("1", "")
	w.refusedBy("the update given again", 429, addonauth.CodeRateLimited, true, "sendMessage", sendText, account)
	w.bot.Notify("subs", []holder.Seed{{ID: "1", TgID: account}}, 10*time.Minute)
	thirty("a notice")
	w.writes("2", "press")
	w.done("answerCallbackQuery", `{"callback_query_id":"press"}`)
	w.refusedBy("a press nobody gave", 429, addonauth.CodeRateLimited, true, "answerCallbackQuery", `{"callback_query_id":"other"}`)
	if n := w.used("bot:holder"); n != 0 {
		t.Errorf("the answers cost %d of the messages of a day", n)
	}
	w.pass(31 * time.Minute)
	w.done("sendMessage", sendText, account)
	if n := w.used("bot:holder"); n != 1 {
		t.Errorf("a message past the interaction cost %d, want 1", n)
	}
}

// messages_per_day is spent by the messages of the addon's own idea, of a granted chat by a budget of its
// own; what Telegram refuses is given back (Б17).
func TestMessagesOfADay(t *testing.T) {
	w := newWorld(t)
	told, _ := w.metered(3)
	w.grants.topics[group] = []int64{0}
	w.tg.AddChat(telegram.Chat{ID: group, Kind: "group", Title: "g"})
	w.done("sendMessage", sendText, group)
	id := w.done("sendMessage", sendText, account).message(t)
	w.done("editMessageText", `{"chat_id":%d,"message_id":%d,"text":"a"}`, account, id)
	w.tg.Refuse("sendMessage", telegram.Refusal{Code: 400, Description: "Bad Request: x"}, 1)
	if g := w.calls("sendMessage", sendText, account); g.status != 400 {
		t.Fatalf("Telegram refuses: %+v", g)
	}
	if own, chats := w.used("bot:holder"), w.used("bot:chats"); own != 1 || chats != 1 {
		t.Errorf("spent %d of bot:holder and %d of bot:chats, want 1 and 1", own, chats)
	}
	// After an error of Telegram's own nobody knows whether the message has gone: it stays spent.
	w.tg.Refuse("sendMessage", telegram.Refusal{Code: 500, Description: "Internal Server Error"}, 1)
	if g := w.calls("sendMessage", sendText, account); g.status != 500 || w.used("bot:holder") != 2 {
		t.Fatalf("Telegram fails: %+v, spent %d", g, w.used("bot:holder"))
	}
	w.done("sendMessage", sendText, account)
	w.refusedBy("past the budget", 429, addonauth.CodeBudgetExhausted, true, "sendMessage", sendText, account)
	if !slices.Equal(*told, []string{"bot:holder messages_per_day"}) {
		t.Errorf("the admin is told of %q", *told)
	}
	w.writes("1", "")
	w.done("sendMessage", sendText, account)
	w.metered(0)
	w.pass(31 * time.Minute)
	w.refusedBy("a budget the admin closed", 403, addonauth.CodeBudgetExhausted, false, "sendMessage", sendText, account)
}

// What the holder did is counted by the hour, and written as the panel stops.
func TestWhatTheHolderDidIsCounted(t *testing.T) {
	w := newWorld(t)
	_, written := w.metered(1000)
	first := w.done("sendMessage", sendText, account).message(t)
	second := w.done("sendMessage", sendText, account).message(t)
	w.done("editMessageText", `{"chat_id":%d,"message_id":%d,"text":"a"}`, account, first)
	w.done("deleteMessages", `{"chat_id":%d,"message_ids":[%d,%d]}`, account, first, second)
	w.calls("sendMessage", sendText, stranger)
	w.tg.Refuse("getMe", telegram.Refusal{Code: 400, Description: "Bad Request: x"}, 1)
	w.calls("getMe", "")
	written()
	w.done("sendMessage", sendText, account)
	written()
	rows, err := w.st.DB.QueryContext(w.ctx, `SELECT kind || ' ' || n FROM addon_bot_use WHERE iid = 'subs' AND hour = $1 ORDER BY kind`, w.clock().Unix()/3600*3600)
	w.must(err)
	defer rows.Close()
	var got []string
	for rows.Next() {
		var row string
		w.must(rows.Scan(&row))
		got = append(got, row)
	}
	w.must(rows.Err())
	if want := []string{"deleted 2", "edited 1", "refused:400 1", "refused:chat_denied 1", "sent 3"}; !slices.Equal(got, want) {
		t.Errorf("counted %q, want %q", got, want)
	}
}
