package app

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"mikan/internal/bottext"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
	"mikan/internal/tgapi"
	"mikan/test/fakes/telegram"
)

// tapped has an account write its first words and tap on the buttons after them, each once the one before
// is shown, and gives the last screen.
func (p *play) tapped(name, words string, buttons ...string) telegram.Call {
	p.t.Helper()
	who := p.person(name)
	from := p.tg.Count()
	p.tg.Say(who, words)
	shown := p.sees(from, "sendMessage", who.ID)
	for _, data := range buttons {
		from = p.tg.Count()
		_, err := p.tg.Press(who, p.menuOf(who.ID), data)
		p.must(err)
		shown = p.sees(from, "editMessageText", who.ID)
	}
	return shown
}

// sees waits for a call of method to a chat after the first from, and for the bot to be done.
func (p *play) sees(from int, method string, chat int64) telegram.Call {
	p.t.Helper()
	is := func(c telegram.Call) bool { return c.Method == method && c.Int("chat_id") == chat }
	calls, there := p.tg.Until(from, botPatience, func(calls []telegram.Call) bool { return slices.ContainsFunc(calls, is) })
	if !there {
		p.t.Fatalf("no %s to %d", method, chat)
	}
	p.await("the bot is not done", p.bot.idle)
	return calls[slices.IndexFunc(calls, is)]
}

// invoices are the calls of the bot for an invoice.
func (p *play) invoices() []*exchange {
	return slices.DeleteFunc(p.front.since(0), func(e *exchange) bool { return !strings.HasSuffix(e.Path, "/invoices") })
}

func (p *play) openInvoices(account string) (n int) {
	p.t.Helper()
	p.must(p.st.DB.QueryRowContext(p.ctx, "SELECT count(*) FROM payments WHERE tg_id = $1", p.account(account).ID).Scan(&n))
	return n
}

// Two taps on "pay" are two askings, each with a key of its own, and one invoice.
func TestBotTwoTapsOpenOneInvoice(t *testing.T) {
	p := newPlay(t, "ru")
	p.tapped("anna", "/start", "r", "t:2.30")
	anna := p.person("anna")
	for range 2 {
		_, err := p.tg.Press(anna, p.menuOf(anna.ID), "py:2.30:s")
		p.must(err)
	}
	p.await("two askings for an invoice", func() bool { return len(p.invoices()) == 2 && p.bot.idle() })
	asked := p.invoices()
	if asked[0].Key == "" || asked[0].Key == asked[1].Key {
		t.Errorf("the keys are %q and %q", asked[0].Key, asked[1].Key)
	}
	if n := p.openInvoices("anna"); n != 1 {
		t.Errorf("%d invoices are open", n)
	}
}

// A bot that dies before it confirms a tap gets it again, asks with the same key and opens nothing more.
func TestBotAsksAgainUnderTheSameKey(t *testing.T) {
	p := newPlay(t, "ru")
	p.tapped("anna", "/start", "r", "t:2.30")
	anna := p.person("anna")
	p.front.deaf.Store(true) // from the next getUpdates on: the one under way brings the tap
	from := p.tg.Count()
	_, err := p.tg.Press(anna, p.menuOf(anna.ID), "py:2.30:s")
	p.must(err)
	p.sees(from, "editMessageText", anna.ID)
	p.bot.end()
	p.front.deaf.Store(false)
	p.bot = p.startBot(p.front)
	p.await("the tap does not come again", func() bool { return len(p.invoices()) == 2 && p.bot.idle() })
	asked := p.invoices()
	if asked[0].Key == "" || asked[0].Key != asked[1].Key {
		t.Errorf("the keys are %q and %q", asked[0].Key, asked[1].Key)
	}
	if n := p.openInvoices("anna"); n != 1 {
		t.Errorf("%d invoices are open", n)
	}
}

// What is written while the panel restarts is answered once it is back, once.
func TestBotOutlivesARestartOfThePanel(t *testing.T) {
	p := newPlay(t, "ru")
	p.tapped("anna", "/start")
	p.front.down.Store(true)
	p.front.srv.CloseClientConnections()
	from := p.tg.Count()
	p.tg.Say(p.person("anna"), "menu")
	time.Sleep(200 * time.Millisecond) // the bot meets a closed door
	p.front.down.Store(false)
	p.sees(from, "sendMessage", p.account("anna").ID)
	menus := 0
	for _, c := range p.tg.Calls(from) {
		if c.Method == "sendMessage" {
			menus++
		}
	}
	if menus != 1 {
		t.Errorf("%d menus are sent", menus)
	}
}

// A grant suspended while a screen is being drawn: the screen does not reach the chat, and the bot goes on
// once the admin resumes it.
func TestBotSuspendedWhileItDraws(t *testing.T) {
	p := newPlay(t, "ru")
	p.tapped("anna", "/start")
	grants, anna := p.p.AddonGrants, p.person("anna")
	suspended := make(chan error, 1)
	p.front.first("editMessageText", func() {
		err := p.st.Tx(p.ctx, func(q *db.Queries) error {
			_, err := grants.Suspend(p.ctx, q, officialBot, v3auth.SuspendAdmin, 1)
			return err
		})
		grants.AfterChange()
		suspended <- err
	})
	from := p.tg.Count()
	_, err := p.tg.Press(anna, p.menuOf(anna.ID), "s")
	p.must(err)
	p.must(<-suspended)
	p.await("the bot is not done", p.bot.idle)
	for _, c := range p.tg.Calls(from) {
		if c.Method == "editMessageText" {
			t.Errorf("a suspended bot shows %q", c.Str("text"))
		}
	}

	p.bot.end() // as the host does
	p.must(p.st.Tx(p.ctx, func(q *db.Queries) error {
		_, err := grants.Resume(p.ctx, q, officialBot, 1)
		return err
	}))
	grants.AfterChange()
	p.bot = p.startBot(p.front)
	p.tapped("anna", "menu", "s")
}

// runClock has the panel's clock go on with the real one until stop: its limits of a second are by it.
func (w *botWorld) runClock() (stop func()) {
	ctx, cancel := context.WithCancel(w.ctx)
	stopped := make(chan struct{})
	began, from := time.Now(), w.clock()
	go func() {
		defer close(stopped)
		for ctx.Err() == nil {
			w.setNow(from.Add(time.Since(began)))
			time.Sleep(5 * time.Millisecond)
		}
	}()
	return func() { cancel(); <-stopped }
}

// 200 taps in a burst from 100 chats: each is answered, and each chat has the screen of its last one within
// the time the taps would take of themselves. What the panel's limit of a second holds back the bot asks for
// again, and no subscriber hears of it.
func TestBotTakesABurstOfTaps(t *testing.T) {
	const chats, first, window = 100, 700_000, 10 * time.Second
	p := newPlay(t, "ru")
	menus := map[int64]int64{}
	for id := int64(first); id < first+chats; id++ {
		p.must(p.st.Q.UpsertTgChat(p.ctx, db.UpsertTgChatParams{TgID: id, FirstName: "Guest", CreatedAt: p.clock().Unix(), UpdatedAt: p.clock().Unix()}))
		sent, err := p.p.Gateway.Client().Send(p.ctx, id, "the menu", &tgapi.Keyboard{InlineKeyboard: [][]tgapi.Button{{{Text: "b", CallbackData: "b"}}}}, false)
		p.must(err)
		p.must(p.st.Q.SetTgMenu(p.ctx, db.SetTgMenuParams{MenuMsgID: sent.MessageID, TgID: id}))
		menus[id] = sent.MessageID
	}
	defer p.runClock()()
	from := p.tg.Count()
	for _, data := range []string{"b", "tn:2"} {
		for id, menu := range menus {
			_, err := p.tg.Press(telegram.Person{ID: id, FirstName: "Guest"}, menu, data)
			p.must(err)
		}
	}
	calls, all := p.tg.Until(from, window, func(calls []telegram.Call) bool {
		answered, drawn := 0, map[int64]bool{}
		for _, c := range calls {
			switch {
			case c.Method == "answerCallbackQuery":
				answered++
			case hasButton(c.Body, "tn:2.30"):
				drawn[c.Int("chat_id")] = true
			}
		}
		return answered == 2*chats && len(drawn) == chats
	})
	if !all {
		t.Errorf("not every tap is answered: %d calls", len(calls))
	}
	p.await("the bot is not done", p.bot.idle)
	sorry := bottext.Words(p.lang).TryAgain
	for _, c := range p.tg.Calls(from) {
		if c.Refused != nil || strings.Contains(c.Str("text"), sorry) {
			t.Errorf("%s to %d: %q, refused: %+v", c.Method, c.Int("chat_id"), c.Str("text"), c.Refused)
		}
	}
}

func hasButton(message map[string]any, data string) bool {
	return slices.ContainsFunc(keyboardOf(message), func(row []map[string]any) bool {
		return slices.ContainsFunc(row, func(b map[string]any) bool { return b["callback_data"] == data })
	})
}
