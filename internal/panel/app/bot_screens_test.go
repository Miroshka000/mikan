package app

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"mikan/internal/bottext"
	"mikan/internal/panel/store/db"
	"mikan/internal/tgapi"
)

// The screens of the bot of 3.x against the panel itself: what a subscriber sees of the menu, the
// subscription, its devices and link, the channel and the linking is what the bot of protocol 2 showed
// (testdata/addons-v3/bot-golden), but for what differs says. The shop, the money and the notices are
// in the files beside this one.
func TestBotScreens(t *testing.T) {
	playAll(t, "menu", "start", "devices", "new-link", "transfer", "dates", "channel", "custom-menu", "texts")
}

// elsewhere are the steps with a refusal that comes otherwise now: the tariffs come with the account, and
// one that is not read is told by the unit tests of the bot; the code of a page is the panel's to look at,
// and one of nobody's is a step of start.
var elsewhere = map[string]bool{"Shop.Offers: error": true, "UserOfCode: link_invalid": true, "UserOfCode: link_expired": true}

// playAll plays the scenarios in both languages.
func playAll(t *testing.T, scenarios ...string) {
	for _, lang := range []string{"ru", "en"} {
		for _, name := range scenarios {
			t.Run(lang+"/"+name, func(t *testing.T) {
				p := newPlay(t, lang)
				sc := readScenario(t, lang, name)
				for i := range sc.Steps {
					st := &sc.Steps[i]
					if elsewhere[st.Name] {
						continue
					}
					st.Calls = p.differs(&sc, st)
					sameCalls(t, st.Name, p.step(st), st.Calls)
				}
			})
		}
	}
}

var (
	// linkInCode is the address of a subscription on the screen to connect with it.
	linkInCode = regexp.MustCompile(`<code>(\{\{mikan:sub_link:\d+\}\})</code>`)
	// oldAnswer is a button of a question the bot of protocol 2 asked an owner: its account is who asks.
	oldAnswer = regexp.MustCompile(`^t[ax]:\d+:(\d+)$`)
)

// differs is what the bot of 3.x is to answer a step with: the calls of the one before it with the
// differences that are meant.
func (p *play) differs(sc *goldenScenario, st *goldenStep) []goldenCall {
	w := bottext.Words(p.lang)
	calls := slices.Clone(st.Calls)
	for i := range calls {
		c := &calls[i]
		// The link of the screen to connect is copied by a button too.
		if link := linkInCode.FindStringSubmatch(c.Text); link != nil && strings.Contains(c.Text, "<b>"+w.ConnectTitle+"</b>") {
			c.Keyboard = slices.Insert(slices.Clone(c.Keyboard), 0, []map[string]any{{"text": w.CopyLink, "copy_text": map[string]any{"text": link[1]}}})
		}
		// The owner is asked by the panel, which names who asks by the number too.
		if asks := asksOwner(c); asks != "" {
			name := "Telegram ID " + asks
			if strings.Contains(c.Text, "("+asks+")") {
				c.Text = strings.Replace(c.Text, "("+asks+")", "("+name+")", 1)
			} else {
				c.Text = strings.Replace(c.Text, "). ", ", "+name+"). ", 1)
			}
			c.Keyboard = [][]map[string]any{{{"text": w.TransferAllow, "callback_data": panelYes}, {"text": w.TransferDeny, "callback_data": panelNo}}}
		}
	}
	switch st.Name {
	case "the new link":
		// The panel sends the link itself whoever asked for it, as when the admin did; by day it is heard.
		at := slices.IndexFunc(sc.Steps, func(s goldenStep) bool { return s.Name == "the admin gives a link and tells of it" })
		told := sc.Steps[at].Calls[0]
		told.Silent = false
		calls = append(calls, told)
	case "no address of the support, renewing":
		// The button is a notice's: it becomes the menu, and the one there was goes.
		calls = append(calls, goldenCall{Method: "deleteMessage", Chat: "anna", Message: "menu"})
	case "without the Mini App":
		// The button of the chats goes at once, not at the next start of the bot.
		calls = append(calls,
			goldenCall{Method: "setChatMenuButton", Other: map[string]any{"menu_button": map[string]any{"type": "commands"}}},
			goldenCall{Method: "setMyCommands", Other: map[string]any{"commands": []any{map[string]any{"command": "start", "description": w.Commands}}}})
	}
	sortCalls(calls)
	return calls
}

// asksOwner is the account a question to an owner is about, "" for any other call.
func asksOwner(c *goldenCall) string {
	if len(c.Keyboard) != 1 || len(c.Keyboard[0]) != 2 {
		return ""
	}
	data, _ := c.Keyboard[0][0]["callback_data"].(string)
	if m := oldAnswer.FindStringSubmatch(data); m != nil {
		return m[1]
	}
	return ""
}

// golden is the call of method in a step of the snapshots.
func golden(t *testing.T, lang, scenario, step, method string) goldenCall {
	t.Helper()
	for _, st := range readScenario(t, lang, scenario).Steps {
		for _, c := range st.Calls {
			if st.Name == step && c.Method == method {
				return c
			}
		}
	}
	t.Fatalf("%s has no %s in the step %q", scenario, method, step)
	return goldenCall{}
}

// A subscription goes off its account by the answer to the panel's question alone. Both the button of
// today and the yes of the bot of protocol 2 ask it; one of another account does nothing.
func TestBotAsksBeforeUnlink(t *testing.T) {
	for _, lang := range []string{"ru", "en"} {
		t.Run(lang, func(t *testing.T) {
			p := newPlay(t, lang)
			w := bottext.Words(lang)
			const home = "Lev at home"
			answered := goldenCall{Method: "answerCallbackQuery"}
			menu := golden(t, lang, "remove", "the menu", "sendMessage")
			screen := golden(t, lang, "remove", "the subscription", "editMessageText")
			asked := screen
			asked.Text = sameHTML(t, fmt.Sprintf(w.RemoveAsked, home)) + "\n\n" + screen.Text
			question := goldenCall{Method: "sendMessage", Chat: "lev", Text: sameHTML(t, fmt.Sprintf(w.ConfirmRemove, home)),
				Keyboard: [][]map[string]any{{{"text": w.YesRemove, "callback_data": panelYes}, {"text": w.Cancel, "callback_data": panelNo}}}}
			settled := func(text, name string) goldenCall {
				return goldenCall{Method: "editMessageText", Chat: "lev", Message: "pressed", Text: sameHTML(t, fmt.Sprintf(text, name))}
			}
			unlinked := golden(t, lang, "remove", "somebody else's", "editMessageText") // refused: the new menu has it all
			next := goldenCall{Method: "sendMessage", Chat: "lev", Text: unlinked.Text, Keyboard: unlinked.Keyboard}
			owns := func(want ...int64) {
				t.Helper()
				users, err := p.st.Q.ListTgLinksOf(p.ctx, p.account("lev").ID)
				p.must(err)
				var got []int64
				for _, u := range users {
					got = append(got, u.ID)
				}
				if !slices.Equal(got, want) {
					t.Errorf("the account has the subscriptions %v, want %v", got, want)
				}
			}
			play := func(name string, in goldenInput, want ...goldenCall) {
				t.Helper()
				in.From = "lev"
				sortCalls(want)
				sameCalls(t, name, p.step(&goldenStep{Name: name, In: in, Calls: want}), want)
			}

			play("the menu", goldenInput{Text: "/start"}, goldenCall{Method: "deleteMessage", Chat: "lev", Message: "incoming"}, menu)
			play("the subscription", goldenInput{Press: "s"}, answered, screen)
			play("removing asks", goldenInput{Press: "rm"}, answered, asked, question)
			play("no", goldenInput{Press: panelNo}, answered, settled(w.RemoveKept, home))
			owns(10, 11)
			play("the yes of the bot before asks again", goldenInput{Press: "rd:10"}, answered, question, refusedAsSame(asked))
			owns(10, 11)
			play("yes, and the menu goes on without it", goldenInput{Press: panelYes}, answered, settled(w.Removed, home),
				goldenCall{Method: "deleteMessage", Chat: "lev", Message: "menu"}, next)
			owns(11)
			play("somebody else's", goldenInput{Press: "rd:1"}, answered, unlinked)
			owns(11)
		})
	}
}

// refusedAsSame is an edit Telegram refuses, as the message has it all already.
func refusedAsSame(c goldenCall) goldenCall {
	c.Refused = "Bad Request: message is not modified: specified new message content and reply markup are exactly the same as a current content and reply markup of the message"
	return c
}

// A press under a menu the service bot had sent before the addon held it is drawn in that very message.
func TestBotTakesOverTheMenuOfTheOneBefore(t *testing.T) {
	p := newPlay(t, "ru")
	anna := p.person("anna")
	old, err := p.p.Gateway.Client().Send(p.ctx, anna.ID, "the menu of the bot of protocol 2",
		&tgapi.Keyboard{InlineKeyboard: [][]tgapi.Button{{{Text: "Подписка", CallbackData: "s"}}}}, false)
	p.must(err)
	p.must(p.st.Q.SetTgMenu(p.ctx, db.SetTgMenuParams{MenuMsgID: old.MessageID, TgID: anna.ID}))
	want := []goldenCall{{Method: "answerCallbackQuery"}, golden(t, "ru", "menu", "active: the subscription", "editMessageText")}
	sameCalls(t, "a press", p.step(&goldenStep{Name: "a press", In: goldenInput{From: "anna", Press: "s"}, Calls: want}), want)
	if menu := p.menuOf(anna.ID); menu != old.MessageID {
		t.Errorf("the menu is message %d, want %d", menu, old.MessageID)
	}
}
