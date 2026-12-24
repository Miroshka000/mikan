package ask

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"mikan/internal/bottext"
	"mikan/internal/panel/addons/bot/echo"
	"mikan/internal/panel/addons/bot/holder"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/model"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/tgate"
	"mikan/test/fakes/telegram"
)

func wantErr(t *testing.T, what string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Errorf("%s: %v, want %v", what, err, want)
	}
}

// A subscription goes to the account that asks with its owner's yes and not before, in both languages:
// the owner reads whom it is for, and the holder of the bot is told once.
func TestTransferTakesTheOwnersYes(t *testing.T) {
	for _, lang := range []string{"ru", "en"} {
		w := newWorld(t)
		w.bot.lang = lang
		words := bottext.Words(lang)
		asked := w.asks(asker)
		if want := w.clock().Add(time.Hour); !asked.ExpiresAt.Equal(want) || asked.User != phone {
			t.Errorf("asked %+v, until %s", asked, want)
		}
		q := w.question(owner)
		if !strings.Contains(q.Text, "Дом") || !strings.Contains(q.Text, "@boris, Telegram ID 556") {
			t.Errorf("the question: %q", q.Text)
		}
		if w.ownerOf(phone) != owner.ID || w.told(phone, asker.ID) != "" {
			t.Fatal("it went without an answer")
		}
		w.press(owner, q.ID, q.yes())
		if got, want := w.becomes(owner, q.ID), strings.ReplaceAll(words.TransferDone, "%s", "Дом"); got != want {
			t.Errorf("the owner reads %q, want %q", got, want)
		}
		if w.ownerOf(phone) != asker.ID {
			t.Errorf("after the yes it is of %d", w.ownerOf(phone))
		}
		w.press(owner, q.ID, q.yes())
		if got := w.told(phone, asker.ID); got != "account.transfer.confirmed{}" {
			t.Errorf("told %q", got)
		}
		if n := len(w.messages(asker)); n != 0 {
			t.Errorf("the panel wrote to the asker %d times beside the holder", n)
		}
	}
}

// A no holds that account back for a day, and one question about a subscription is open at a time: the
// account that asks again waits for the same one, another is told to come later.
func TestTransferRefused(t *testing.T) {
	w := newWorld(t)
	first := w.asks(asker)
	q := w.question(owner)
	if again := w.asks(asker); again.ID != first.ID {
		t.Errorf("asked again as %d, the first is %d", again.ID, first.ID)
	}
	_, err := w.s.Transfer(w.ctx, iid, phone, second.ID)
	wantErr(t, "another account meanwhile", err, model.ErrOwnerBusy)
	w.press(owner, q.ID, q.no())
	if got := w.becomes(owner, q.ID); !strings.Contains(got, "осталась у вас") || w.ownerOf(phone) != owner.ID {
		t.Errorf("after the no it is of %d: %q", w.ownerOf(phone), got)
	}
	if got := w.told(phone, asker.ID); got != "account.transfer.declined{}" {
		t.Errorf("told %q", got)
	}
	w.pass(24*time.Hour - time.Second)
	_, err = w.s.Transfer(w.ctx, iid, phone, asker.ID)
	wantErr(t, "within a day", err, model.ErrOwnerDeclined)
	if n := len(w.messages(owner)); n != 1 {
		t.Errorf("the owner got %d messages", n)
	}
	w.pass(time.Second)
	w.asks(asker)
}

// A press counts from the owner's chat, under the question's own message, with its nonce and in its
// hour alone.
func TestPressesThatDoNotCount(t *testing.T) {
	w := newWorld(t)
	w.asks(asker)
	q := w.question(owner)
	other, err := w.bot.client.Send(w.ctx, owner.ID, "Получить бонус", nil, false)
	w.must(err)
	elsewhere, err := w.bot.client.Send(w.ctx, asker.ID, "меню", nil, false)
	w.must(err)
	for name, do := range map[string]func(){
		"from another chat":     func() { w.press(asker, elsewhere.MessageID, q.yes()) },
		"under another message": func() { w.press(owner, other.MessageID, q.yes()) },
		"of another nonce":      func() { w.press(owner, q.ID, pressPrefix+"y:"+strings.Repeat("a", nonceChars)) },
		"of no answer":          func() { w.press(owner, q.ID, strings.Replace(q.yes(), ":y:", ":z:", 1)) },
		"of no question":        func() { w.press(owner, q.ID, "~1:y") },
	} {
		do()
		if w.ownerOf(phone) != owner.ID || w.count(`SELECT count(*) FROM addon_questions`) != 1 {
			t.Fatalf("a press %s counted", name)
		}
	}
	// Before the panel has noted the message of the question the chat alone tells whose answer it is.
	noted := w.count(`SELECT message_id FROM addon_questions`)
	w.exec(`UPDATE addon_questions SET message_id = 0`)
	w.press(asker, elsewhere.MessageID, q.yes())
	if w.ownerOf(phone) != owner.ID || w.count(`SELECT count(*) FROM addon_questions`) != 1 {
		t.Fatal("a press from another chat counted while the message was not noted")
	}
	w.exec(`UPDATE addon_questions SET message_id = $1`, noted)
	w.pass(time.Hour)
	w.press(owner, q.ID, q.yes())
	if got := w.becomes(owner, q.ID); got != bottext.Words("ru").TransferStale || w.ownerOf(phone) != owner.ID || w.told(phone, asker.ID) != "" {
		t.Errorf("after its hour it is of %d: %q", w.ownerOf(phone), got)
	}
}

// The right to ask ends the question with it: whatever took it away from the installation, the yes
// moves nothing, and neither does one after the installation came back.
func TestAnswerNeedsTheRightOfTheAsker(t *testing.T) {
	change := func(do func(w *world, q *db.Queries) error) func(w *world) {
		return func(w *world) {
			w.t.Helper()
			w.must(w.st.Tx(w.ctx, func(q *db.Queries) error { return do(w, q) }))
		}
	}
	suspend := change(func(w *world, q *db.Queries) error {
		_, err := w.grants.Suspend(w.ctx, q, iid, v3auth.SuspendAdmin, 0)
		return err
	})
	resume := change(func(w *world, q *db.Queries) error { _, err := w.grants.Resume(w.ctx, q, iid, 0); return err })
	stop := change(func(w *world, q *db.Queries) error { _, err := w.grants.Stop(w.ctx, q, iid, 0); return err })
	start := change(func(w *world, q *db.Queries) error { _, err := w.grants.Start(w.ctx, q, iid, 0); return err })
	remove := change(func(w *world, q *db.Queries) error { _, err := w.grants.Remove(w.ctx, q, iid, 0); return err })
	for name, steps := range map[string][]func(w *world){
		"suspended":             {suspend},
		"suspended and resumed": {suspend, resume},
		"stopped":               {stop},
		"stopped and started":   {stop, start},
		"removed":               {remove},
		"without the scope":     {func(w *world) { w.granted("bot:holder", "bot:notices") }},
		"suspended as it presses": {func(w *world) {
			w.exec(`UPDATE addon_grants_v3 SET state = 'suspended', suspend_reason = 'admin', suspended_at = 1`)
		}},
	} {
		w := newWorld(t)
		w.asks(asker)
		q := w.question(owner)
		for _, do := range steps {
			do(w)
		}
		from := w.tg.Count()
		w.press(owner, q.ID, q.yes())
		// In a message when the question was there still, else as what pops up over the button.
		if _, ok := w.tg.Until(from, wait, func(calls []telegram.Call) bool {
			for _, c := range calls {
				if c.Str("text") == bottext.Words("ru").TransferStale {
					return true
				}
			}
			return false
		}); !ok {
			t.Errorf("%s: the owner is not told that the request is over", name)
		}
		if w.ownerOf(phone) != owner.ID || w.told(phone, asker.ID) != "" || w.count(`SELECT count(*) FROM addon_questions`) != 0 {
			t.Errorf("%s: it is of %d, told %q", name, w.ownerOf(phone), w.told(phone, asker.ID))
		}
		if len(steps) == 1 { // it did not come back: a call of its under way asks nothing
			_, err := w.s.Transfer(w.ctx, iid, phone, asker.ID)
			wantErr(t, name, err, ErrMayNot)
		}
	}
}

// Nobody is asked about a subscription that is not there, has no owner, is the asker's own or whose
// owner the bot cannot write to: all are one error. An owner whom Telegram refuses the question is
// one of them from then on, and keeps the subscription.
func TestNobodyToAsk(t *testing.T) {
	w := newWorld(t)
	try := func(what string, user, to int64) {
		t.Helper()
		_, err := w.s.Transfer(w.ctx, iid, user, to)
		wantErr(t, what, err, model.ErrNotFound)
	}
	try("no subscription", 99999, asker.ID)
	try("no owner", free, asker.ID)
	try("the asker's own", phone, owner.ID)
	w.exec(`INSERT INTO tg_links (user_id, tg_id, created_at) VALUES (1043, $1, 1)`, silent.ID)
	try("an owner who never wrote", free, asker.ID)
	_, err := w.s.Unlink(w.ctx, iid, phone, asker.ID)
	wantErr(t, "an unlink of another's", err, model.ErrNotFound)

	w.tg.Block(owner.ID)
	w.asks(asker)
	w.until("the question is over", func() bool { return w.count(`SELECT count(*) FROM addon_questions`) == 0 })
	try("an owner who blocked the bot", phone, asker.ID)
	if w.ownerOf(phone) != owner.ID {
		t.Errorf("it went to %d", w.ownerOf(phone))
	}
	w.bot.outbox = nil
	for _, user := range []int64{phone, 99999} {
		_, err = w.s.Transfer(w.ctx, iid, user, asker.ID)
		wantErr(t, "a transfer with the bot off", err, tgate.ErrOff)
		_, err = w.s.Unlink(w.ctx, iid, user, asker.ID)
		wantErr(t, "an unlink with the bot off", err, tgate.ErrOff)
	}
}

// A question outlives a restart of the panel, and one the panel stopped with before Telegram took it is
// asked anew rather than waited for.
func TestQuestionsOutliveARestart(t *testing.T) {
	w := newWorld(t)
	w.asks(asker)
	q := w.question(owner)
	w.starts()
	w.press(owner, q.ID, q.yes())
	if w.ownerOf(phone) != asker.ID {
		t.Fatalf("after a restart the yes left it with %d", w.ownerOf(phone))
	}
	w.exec(`INSERT INTO addon_questions (nonce_sha256, kind, iid, user_id, chat_id, to_tg_id, created_at, expires_at)
		VALUES (repeat('a', 64), 'transfer', $1, 1042, $2, $3, $4::BIGINT, $4::BIGINT + 3600)`, iid, asker.ID, owner.ID, w.clock().Unix())
	w.asks(owner)
	again := w.question(asker)
	w.press(asker, again.ID, again.yes())
	if w.ownerOf(phone) != owner.ID {
		t.Errorf("asked anew, it is of %d", w.ownerOf(phone))
	}
}

// A yes of who is no owner any more moves nothing, and the new owner is asked in turn; a yes to an
// account that has as many as it may leaves the subscription too, and that account is told why.
func TestYesThatComesTooLate(t *testing.T) {
	w := newWorld(t)
	w.asks(asker)
	q := w.question(owner)
	w.exec(`UPDATE tg_links SET tg_id = $1 WHERE user_id = 1042`, second.ID)
	w.press(owner, q.ID, q.yes())
	if got := w.becomes(owner, q.ID); got != bottext.Words("ru").TransferStale || w.ownerOf(phone) != second.ID {
		t.Errorf("of another owner: %d, %q", w.ownerOf(phone), got)
	}
	w.asks(asker)
	q = w.question(second)
	w.exec(`INSERT INTO users (id, name, sub_token, period_start, created_at, updated_at) SELECT n, 'u', 'token' || n, 0, 0, 0 FROM generate_series(1, 5) n`)
	w.exec(`INSERT INTO tg_links (user_id, tg_id, created_at) SELECT n, $1, 1 FROM generate_series(1, 5) n`, asker.ID)
	w.press(second, q.ID, q.yes())
	w.until("the asker is told of the limit", func() bool {
		all := w.messages(asker)
		return len(all) == 1 && strings.Contains(all[0].Text, "не больше 5")
	})
	if w.ownerOf(phone) != second.ID || w.told(phone, asker.ID) != "" {
		t.Errorf("past the limit it is of %d", w.ownerOf(phone))
	}
	_, err := w.s.Transfer(w.ctx, iid, phone, asker.ID)
	wantErr(t, "at the limit", err, model.ErrLinkLimit)
}

// An unlink takes the owner's yes as well; a no holds nobody back.
func TestUnlink(t *testing.T) {
	w := newWorld(t)
	for _, c := range []struct {
		press func(shown) string
		says  string
		event string
		owner int64
	}{
		{shown.no, "Подписка «Дом» осталась в боте.", `account.transfer.declined{"unlink": true}`, owner.ID},
		{shown.yes, "✅ Подписка «Дом» убрана из бота.", `account.transfer.declined{"unlink": true} account.transfer.confirmed{"unlink": true}`, 0},
	} {
		_, err := w.s.Unlink(w.ctx, iid, phone, owner.ID)
		w.must(err)
		q := w.question(owner)
		w.press(owner, q.ID, c.press(q))
		if got := w.becomes(owner, q.ID); got != c.says || w.ownerOf(phone) != c.owner {
			t.Errorf("it is of %d: %q", w.ownerOf(phone), got)
		}
		if got := strings.ReplaceAll(w.told(phone, owner.ID), `":t`, `": t`); got != c.event {
			t.Errorf("told %s, want %s", got, c.event)
		}
	}
}

// Asked by the panel itself, for a code or an address, a question needs no right of an addon, and
// without an addon that gives the notices the panel says what came of it.
func TestOwnersOfCodesAndAddresses(t *testing.T) {
	w := newWorld(t)
	w.granted("bot:holder")
	asks := func(p telegram.Person, want holder.LinkResult) {
		t.Helper()
		if got, err := (Owners{w.s}).Ask(w.ctx, phone, w.ownerOf(phone), p.ID); err != nil || got != want {
			t.Fatalf("%d asks: %q, %v, want %q", p.ID, got, err, want)
		}
	}
	says := func(p telegram.Person, want string) {
		t.Helper()
		w.until("the panel tells "+p.FirstName, func() bool {
			all := w.messages(p)
			return len(all) > 0 && all[len(all)-1].Text == want
		})
	}
	words := bottext.Words("ru")
	asks(second, holder.Asked)
	asks(asker, holder.Busy)
	q := w.question(owner)
	if !strings.Contains(q.Text, "Telegram ID 557") || strings.Contains(q.Text, "://") || strings.Contains(q.Text, "@support") {
		t.Errorf("the name of the account is a link in %q", q.Text)
	}
	w.press(owner, q.ID, q.no())
	says(second, words.TransferDeniedNew)
	asks(second, holder.Declined)
	asks(asker, holder.Asked)
	q = w.question(owner)
	w.must(w.st.Tx(w.ctx, func(dq *db.Queries) error { _, err := w.grants.Stop(w.ctx, dq, iid, 0); return err }))
	w.press(owner, q.ID, q.yes())
	says(asker, strings.ReplaceAll(words.TransferNotice, "%s", "Дом"))
	if w.ownerOf(phone) != asker.ID || w.count(`SELECT count(*) FROM addon_events WHERE iid IS NOT NULL`) != 0 {
		t.Errorf("it is of %d", w.ownerOf(phone))
	}
}

// The name of a subscription puts no markup, no link and no mention into the panel's words.
func TestNameIsHarmless(t *testing.T) {
	w := newWorld(t)
	w.exec(`UPDATE users SET name = '<b>Дом</b> @anna https://evil.example ivan.ru' WHERE id = 1042`)
	w.asks(asker)
	q := w.question(owner)
	if !strings.Contains(q.Text, "<b>Дом</b>") {
		t.Errorf("the name is markup: %q", q.Text)
	}
	for _, link := range []string{"@anna", "://", "evil.example", "ivan.ru"} {
		if strings.Contains(q.Text, link) {
			t.Errorf("%s is a link in %q", link, q.Text)
		}
	}
}

// The holder sees nothing of a question: not its press, nor its nonce in a reply to it, and it may not
// name the message.
func TestHolderSeesNoQuestion(t *testing.T) {
	w := newWorld(t)
	w.asks(asker)
	q := w.question(owner)
	reply, err := json.Marshal(map[string]any{"message": map[string]any{"text": "это я", "from": map[string]any{"id": owner.ID, "first_name": "Анна"},
		"chat":             map[string]any{"id": owner.ID, "type": "private"},
		"reply_to_message": lastOf(w.tg.Messages(owner.ID))}})
	w.must(err)
	sent, err := w.tg.Push(json.RawMessage(reply))
	w.must(err)
	if !strings.Contains(string(sent.Raw), q.yes()) {
		t.Fatalf("the reply does not carry the question: %s", sent.Raw)
	}
	w.comes(sent)
	w.press(owner, q.ID, q.no())
	got, err := w.holder.Poll(w.ctx, v3auth.Principal{IID: iid, Digest: "sha256:build"}, holder.PollQuery{})
	if err != nil || len(got) != 1 {
		t.Fatalf("%d updates, %v", len(got), err)
	}
	if raw := string(got[0]); strings.Contains(raw, pressPrefix) || strings.Contains(raw, "reply_to_message") {
		t.Errorf("the holder gets %s", raw)
	}
	known, err := w.holder.Ledger().Known(w.ctx, iid, []echo.Message{{Chat: owner.ID, ID: q.ID}})
	if err != nil || len(known) != 0 {
		t.Errorf("the holder may name the question: %v, %v", known, err)
	}
}

func lastOf(all []map[string]any) map[string]any { return all[len(all)-1] }

// The panel's buttons are the panel's in every chat: the admin's own, which no holder gets, and
// while nobody of protocol 3 holds the bot.
func TestPressReachesThePanelWhoeverHoldsTheBot(t *testing.T) {
	w := newWorld(t)
	w.admin(owner)
	w.setting(holder.SlotKey, "")
	if got, err := (Owners{w.s}).Ask(context.Background(), phone, owner.ID, asker.ID); err != nil || got != holder.Asked {
		t.Fatalf("%q, %v", got, err)
	}
	q := w.question(owner)
	w.press(owner, q.ID, q.yes())
	if w.ownerOf(phone) != asker.ID || w.before.got != 0 {
		t.Errorf("it is of %d, %d updates went on", w.ownerOf(phone), w.before.got)
	}
}
