package telegrambot

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"

	"mikan/internal/bottext"
	"mikan/internal/tgapi"
	"mikan/test/fakes/telegram"
)

// snapshot is a screen of the bot of 2.x (testdata/addons-v3/bot-golden) with the Mini App's
// address as the bot of 3.x has it.
func snapshot(t *testing.T, file, step string) (text, keyboard string) {
	t.Helper()
	raw, err := os.ReadFile("../../testdata/addons-v3/bot-golden/ru/" + file + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var scenario struct {
		Steps []struct {
			Name  string
			Calls []struct {
				Method, Text string
				Keyboard     [][]tgapi.Button
			}
		}
	}
	if err := json.Unmarshal(raw, &scenario); err != nil {
		t.Fatal(err)
	}
	for _, s := range scenario.Steps {
		for _, c := range s.Calls {
			if s.Name != step || c.Text == "" {
				continue
			}
			shown := buttons(t, telegram.Call{Body: map[string]any{"reply_markup": tgapi.Keyboard{InlineKeyboard: c.Keyboard}}})
			return c.Text, strings.NewReplacer("https://vpn.example.com:21355/sub/tg#promocodes", promoCodesURL,
				"https://vpn.example.com:21355/sub/tg", miniAppURL).Replace(shown)
		}
	}
	t.Fatalf("no step %q in %s", step, file)
	return "", ""
}

// The menu and the welcome are those of the bot of 2.x, and an update costs up to ten calls.
func TestMenuAsBefore(t *testing.T) {
	for _, c := range []struct {
		name, file, step string
		given            func(*panel)
	}{
		{"menu", "menu", "active: the menu", func(*panel) {}},
		{"welcome", "start", "a stranger writes", func(p *panel) { p.account.Subscriptions, p.account.Current = nil, nil }},
		{"free plan", "channel", "without the channel", func(p *panel) {
			p.account.Subscriptions, p.account.Current = nil, nil
			p.offers[offerFree] = []api.Offer{{Kind: offerFree}}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newStage(t)
			c.given(s.panel)
			s.menu()
			from, asked := s.tg.Count(), len(s.panel.made())
			s.say("hello")
			sent := s.done(from, "sendMessage", 1)[0]
			s.settle()
			text, keyboard := snapshot(t, c.file, c.step)
			if got := sent.Str("text"); got != text {
				t.Errorf("the text is\n%s\nwant\n%s", got, text)
			}
			if got := buttons(t, sent); got != keyboard {
				t.Errorf("the buttons are\n%s\nwant\n%s", got, keyboard)
			}
			// The message of the person and the menu before are gone.
			s.done(from, "deleteMessage", 2)
			if n := s.tg.Count() - from + len(s.panel.made()) - asked; n > 10 {
				t.Errorf("%d calls for an update: %v, %v", n, s.tg.Calls(from), s.panel.made()[asked:])
			}
		})
	}
}

// A panel that does not answer is told of: neither silence nor a menu with nothing in it.
func TestPanelDoesNotAnswer(t *testing.T) {
	s := newStage(t)
	menu := s.menu()
	s.panel.set(func() { s.panel.accountErr = errors.New("the panel restarts") })
	from := s.tg.Count()
	for _, data := range []string{"m", "u:1"} { // a screen, and an action before one
		s.press(menu, data)
	}
	for _, c := range s.done(from, "editMessageText", 1) {
		if c.Str("text") != bottext.Words("ru").TryAgain || buttons(t, c) != "⬅️ Назад > m" {
			t.Errorf("the screen is %s with %s", c, buttons(t, c))
		}
	}
}

// A text the panel refuses for its link gives way to the built-in one. The card names it once,
// until it goes through.
func TestRefusedText(t *testing.T) {
	s := newStage(t)
	menu := s.menu()
	builtin := s.panel.cfg.Texts.Main
	s.panel.set(func() { s.panel.cfg.Texts.Main = "Наш сайт https://evil.dev" })
	for range 2 {
		from := s.tg.Count()
		s.tg.Refuse("editMessageText", linkDenied, 1)
		s.press(menu, "m")
		if got := s.done(from, "editMessageText", 1)[0].Str("text"); !strings.HasPrefix(got, "Mikan VPN · Anna") {
			t.Errorf("the menu is %q", got)
		}
		s.settle()
	}
	if got := s.card.is(); got != "degraded bot_text.main" {
		t.Errorf("the card has %s", got)
	}
	s.panel.set(func() { s.panel.cfg.Texts.Main = "Наш сайт example.com" })
	s.press(menu, "m")
	s.settle()
	if got := s.card.is(); got != "degraded bot_text.main, recovered bot_text.main" {
		t.Errorf("the card has %s", got)
	}

	// With none of the admin's words to leave out the refusal is told as any failure.
	s.panel.set(func() { s.panel.cfg.Texts.Main = builtin })
	from := s.tg.Count()
	s.tg.Refuse("editMessageText", linkDenied, 1)
	s.press(menu, "m")
	if got := s.done(from, "editMessageText", 1)[0].Str("text"); got != bottext.Words("ru").TryAgain {
		t.Errorf("the screen is %q", got)
	}
}

// The complaint goes with the words: a text that is the built-in one again, a page that is off, a link that
// is gone.
func TestRefusedWordsTakenOut(t *testing.T) {
	s := newStage(t)
	menu := s.menu()
	builtin, buttons := s.panel.cfg.Texts.Main, s.panel.cfg.Menu
	page := MenuButton{ID: "c3", Action: "page", Text: "Rules", On: true, Page: "https://evil.dev"}
	off := page
	off.On = false
	for name, c := range map[string]struct {
		text      string
		has, then []MenuButton
		data      string
		denied    telegram.Refusal
	}{
		"main":      {"https://evil.dev", buttons, buttons, "m", linkDenied},
		"page.c3":   {builtin, append(slices.Clone(buttons), page), append(slices.Clone(buttons), off), "p:c3", linkDenied},
		"button.c4": {builtin, append(slices.Clone(buttons), MenuButton{ID: "c4", Action: "url", Text: "Site", On: true, URL: "https://evil.dev"}), buttons, "m", linkDeniedInButton},
	} {
		before := s.card.is()
		if before != "" {
			before += ", "
		}
		s.panel.set(func() { s.panel.cfg.Texts.Main, s.panel.cfg.Menu = c.text, c.has })
		s.tg.Refuse("editMessageText", c.denied, 1)
		s.press(menu, c.data)
		s.settle()
		s.panel.set(func() { s.panel.cfg.Texts.Main, s.panel.cfg.Menu = builtin, c.then })
		s.press(menu, "m")
		s.settle()
		if got, want := s.card.is(), before+"degraded bot_text."+name+", recovered bot_text."+name; got != want {
			t.Errorf("%s: the card has %s, want %s", name, got, want)
		}
	}
}

// An answer to a press the proxy refuses for its pace goes again: the button would spin on.
func TestAnswerAfterABurst(t *testing.T) {
	s := newStage(t)
	menu, from := s.menu(), s.tg.Count()
	s.tg.Refuse("answerCallbackQuery", refusal(http.StatusTooManyRequests, "Too Many Requests: retry after 0"), 1)
	s.press(menu, "m")
	s.done(from, "answerCallbackQuery", 1)
}

// The proxy does not reach Telegram for a moment: the same screen goes again, in its place.
func TestScreenAfterNoAnswer(t *testing.T) {
	s := newStage(t)
	noAnswer := refusal(http.StatusBadGateway, "Bad Gateway: Telegram did not answer")
	s.tg.Refuse("sendMessage", noAnswer, 1)
	s.say("/start")
	s.done(0, "sendMessage", 1)
	s.settle()
	s.panel.mu.Lock()
	menu, from := *s.panel.account.MenuMessageID, s.tg.Count()
	s.panel.mu.Unlock()
	s.tg.Refuse("editMessageText", noAnswer, 1)
	s.press(menu, "m")
	s.done(from, "editMessageText", 1)
	s.settle()
	for _, c := range s.tg.Calls(from) {
		if c.Method == "sendMessage" || c.Method == "deleteMessage" {
			t.Errorf("the menu is not edited alone: %s", c)
		}
	}
}

// Telegram asks to wait: the same screen goes after that, drawn once.
func TestWaitsAsAsked(t *testing.T) {
	s := newStage(t)
	menu := s.menu()
	from, asked := s.tg.Count(), len(s.panel.made())
	s.tg.Refuse("editMessageText", telegram.TooMany(1), 1)
	s.press(menu, "m")
	s.done(from, "editMessageText", 1)
	accounts := slices.DeleteFunc(s.panel.made()[asked:], func(c string) bool { return !strings.HasPrefix(c, "account ") })
	if len(accounts) != 1 {
		t.Errorf("the account is read %d times", len(accounts))
	}
}

// A message that can no longer be edited gives way to a new menu, and only the new one stays.
func TestNewMenuForAnOldMessage(t *testing.T) {
	for _, why := range []telegram.Refusal{refusal(http.StatusBadRequest, "Bad Request: message can't be edited"),
		refusal(http.StatusBadRequest, "Bad Request: message to edit not found"), refusal(http.StatusForbidden, "bot_method_denied: message_id: not a message of this addon")} {
		s := newStage(t)
		menu := s.menu()
		from := s.tg.Count()
		s.tg.Refuse("editMessageText", why, 1)
		s.press(menu, "m")
		s.done(from, "sendMessage", 1)
		if gone := s.done(from, "deleteMessage", 1)[0].Int("message_id"); gone != menu {
			t.Errorf("%s: message %d is deleted, want the menu %d", why.Description, gone, menu)
		}
	}
}

// Taps in a row on one message get one screen, the last one's.
func TestTapsInARow(t *testing.T) {
	s := heldStage(t)
	s.press(7, "ta:1:2")
	s.press(7, "m")
	s.tg.Answer("editMessageText", func(telegram.Call) (any, *telegram.Refusal) { return true, nil })
	s.run()
	s.settle()
	edits := s.done(0, "editMessageText", 1)
	if len(edits) != 1 || !strings.HasPrefix(edits[0].Str("text"), "Mikan VPN") {
		t.Errorf("the edits are %v", edits)
	}
}

// The commands and the button of the chats are set once, and again once the language changes.
func TestChatsFollowTheSetup(t *testing.T) {
	s := newStage(t)
	menu := s.menu()
	set := func(commands string, n int) {
		t.Helper()
		calls := s.done(0, "setChatMenuButton", n)
		names, _ := json.Marshal(s.done(0, "setMyCommands", n)[n-1].Body["commands"])
		if len(calls) != n || !strings.Contains(string(names), commands) {
			t.Errorf("set up %d times, the last with %s, want %d with %s", len(calls), names, n, commands)
		}
		for deadline := time.Now().Add(patience); s.bot.settingUp(); time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("the setup does not end")
			}
		}
	}
	s.press(menu, "m")
	s.settle()
	set("Главное меню", 1)
	if err := s.bot.SetUp(t.Context(), s.panel.cfg); err != nil {
		t.Fatal(err)
	}
	set("Главное меню", 1)
	s.panel.set(func() { s.panel.cfg.Lang = "en" })
	s.press(menu, "m")
	s.settle()
	set(bottext.Words("en").Commands, 2)
}

// The channel stands in front of the menu, not of paying; one nobody can ask lets everyone in.
func TestChannelInFront(t *testing.T) {
	s := newStage(t)
	menu := s.menu()
	yes, no := true, false
	for _, c := range []struct {
		data   string
		member *bool
		closed bool
	}{{"m", &no, true}, {"bl", &no, false}, {"m", &yes, false}, {"m", nil, false}} {
		s.panel.set(func() {
			s.panel.cfg.Channel = &Channel{Required: true}
			s.panel.account.Membership = &api.Membership{Required: true, Member: c.member}
		})
		from := s.tg.Count()
		s.press(menu, c.data)
		got := s.done(from, "editMessageText", 1)[0].Str("text")
		if closed := strings.HasPrefix(got, "Чтобы пользоваться ботом Mikan VPN"); closed != c.closed {
			t.Errorf("%s, member %v: %q", c.data, c.member, got)
		}
	}
}

// What is no tap on the menu: the owner's answer to the question of 2.x, an ad's link, one with a code of
// nobody's, a chat of many.
func TestOtherUpdates(t *testing.T) {
	s := newStage(t)
	menu := s.menu()
	from := s.tg.Count()
	s.press(menu, "ta:1:556")
	if got := s.done(from, "editMessageText", 1)[0]; got.Str("text") != bottext.Words("ru").TransferStale || buttons(t, got) != "" {
		t.Errorf("the answer is %s", got)
	}
	s.say("/start c_ad-2027")
	if !slices.Contains(s.panel.made(), "campaign c_ad-2027") {
		t.Errorf("the campaign is not told: %v", s.panel.made())
	}
	s.settle()
	from = s.tg.Count()
	s.say("/start nonsense")
	if got := s.done(from, "sendMessage", 1)[0].Str("text"); !strings.HasPrefix(got, bottext.Words("ru").LinkInvalid+"\n\n") {
		t.Errorf("a code of nobody's: %q", got)
	}
	s.settle()
	from, asked := s.tg.Count(), len(s.panel.made())
	if err := s.bot.Update(t.Context(), tgapi.Update{Message: &tgapi.Message{From: &tgapi.User{ID: 1}, Text: "hi"}}, "", nil); err != nil {
		t.Fatal(err)
	}
	s.settle()
	if s.tg.Count() != from || len(s.panel.made()) != asked {
		t.Error("a message of a group is answered")
	}
}

// Tell sends what is no menu, without the admin's words when they are refused, and says when it did not.
func TestTell(t *testing.T) {
	s := newStage(t)
	s.menu()
	s.panel.set(func() { s.panel.cfg.Texts.Expired = "Конец: https://evil.dev" })
	draw := func(t *Turn) (Screen, error) {
		return Screen{HTML: t.Text(TextExpired, 1, map[string]string{"name": "Anna"})}, nil
	}
	from := s.tg.Count()
	s.tg.Refuse("sendMessage", linkDenied, 1)
	if err := s.bot.Tell(t.Context(), anna.ID, true, draw); err != nil {
		t.Fatal(err)
	}
	if sent := s.done(from, "sendMessage", 1)[0]; !strings.HasPrefix(sent.Str("text"), "⛔️ Подписка «Anna» закончилась") || sent.Body["disable_notification"] != true {
		t.Errorf("the notice is %s", sent)
	}
	s.tg.Block(anna.ID)
	var refused *tgapi.APIError
	if err := s.bot.Tell(t.Context(), anna.ID, false, draw); !errors.As(err, &refused) || refused.Code != http.StatusForbidden {
		t.Errorf("the error is %v", err)
	}
}
