package telegrambot

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/bot"

	"mikan/internal/bottext"
	"mikan/internal/tgapi"
	"mikan/test/fakes/telegram"
)

// noticePanel is a panel that takes the choice of the subscription to show.
type noticePanel struct {
	*panel
	refuses error
}

func (p *noticePanel) SetCurrent(_ context.Context, acc string, user int64) error {
	defer p.called("current " + acc + " " + strconv.FormatInt(user, 10))()
	return p.refuses
}

func noticeStage(t *testing.T) (*stage, *noticePanel) {
	t.Helper()
	s := newStage(t)
	p := &noticePanel{panel: s.panel}
	s.bot.d.API = p
	return s, p
}

// opened is what a notice has when it opens the account.
const opened = `"interaction": "itx_T", "account": "` + testAcc + `", `

func parseNotice(t *testing.T, body string) *bot.Notice {
	t.Helper()
	var n bot.Notice
	if err := json.Unmarshal([]byte(body), &n); err != nil {
		t.Fatal(err)
	}
	return &n
}

// tell has the bot tell the notice {"tg_id": …, <body>} and returns its messages.
func (s *stage) tell(id, body string) []telegram.Call {
	s.t.Helper()
	from := s.tg.Count()
	if err := s.bot.Notice(s.t.Context(), id, parseNotice(s.t, `{"tg_id": 555, `+body+`}`)); err != nil {
		s.t.Fatal(err)
	}
	s.settle()
	return s.done(from, "sendMessage", 0)
}

// goldenNotice finds what the bot of 2.x sent in the step with the text that begins so.
func goldenNotice(t *testing.T, file, step, begins string) (text, keyboard string) {
	t.Helper()
	raw, err := os.ReadFile("../../testdata/addons-v3/bot-golden/ru/" + file + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var scenario struct {
		Steps []struct {
			Name  string
			Calls []struct {
				Text     string
				Keyboard [][]tgapi.Button
			}
		}
	}
	if err := json.Unmarshal(raw, &scenario); err != nil {
		t.Fatal(err)
	}
	for _, s := range scenario.Steps {
		for _, c := range s.Calls {
			if s.Name == step && strings.HasPrefix(c.Text, begins) {
				return c.Text, buttons(t, telegram.Call{Body: map[string]any{"reply_markup": tgapi.Keyboard{InlineKeyboard: c.Keyboard}}})
			}
		}
	}
	t.Fatalf("no message %q… in step %q of %s", begins, step, file)
	return "", ""
}

// The notices are those of the bot of 2.x. One that opens nothing asks nothing of the account.
func TestNoticesAsBefore(t *testing.T) {
	const round = "the panel's round: each state its notice"
	rub := func(minor string) string { return `{"minor": ` + minor + `, "currency": "RUB", "exp": 2}` }
	for _, c := range []struct{ name, body, file, step, begins string }{
		{"expiring", `"type": "user.expiring", "user": 2, "vars": {"name": "Vera", "until": "16 января 2027", "days": "1 день"}`, "notices", round, "⏳ Подписка «Vera»"},
		{"expired", `"type": "user.expired", "user": 9, "vars": {"name": "Gleb"}`, "notices", round, "⛔️"},
		{"traffic 90", `"type": "traffic.90", "user": 5, "package_offers": true, "vars": {"name": "Dina", "left": "10 ГБ"}`, "notices", round, "📦 Израсходовано"},
		{"traffic 100", `"type": "traffic.100", "user": 6, "package_offers": true, "vars": {"name": "Egor", "reset": "14 февраля"}`, "notices", round, "📦 Трафик"},
		{"traffic 90, no packages", `"type": "traffic.90", "user": 11, "vars": {"name": "Lev's *parents*", "left": "102 МБ"}`, "notices", "traffic ran out and there is nothing to buy", "📦 Израсходовано"},
		{"traffic 100, no packages", `"type": "traffic.100", "user": 1, "vars": {"name": "Anna", "reset": "14 февраля"}`, "notices", "traffic ran out and there is nothing to buy", "📦 Трафик"},
		{"paid, new", `"type": "payment.paid", "user": 14, "created": true, "vars": {"kind": "new", "name": "@guest", "title": "Standard"}`, "buy", "paid", "✅"},
		{"paid, renewed", `"type": "payment.paid", "user": 1, "vars": {"kind": "renew", "name": "Anna", "title": "Standard", "until": "5 мая 2027"}`, "renew", "paid", "✅"},
		{"paid, a package", `"type": "payment.paid", "user": 1, "vars": {"kind": "package", "name": "Anna", "title": "+20 GB WL <period>"}`, "packages", "paid too", "✅"},
		{"paid, a device", `"type": "payment.paid", "user": 1, "vars": {"kind": "device", "name": "Anna", "device_limit": "4"}`, "extra-device", "paid", "✅"},
		{"back, new", `"type": "payment.refunded", "user": 14, "disabled": true, "vars": {"kind": "new", "name": "@guest", "title": "Standard"}`, "balance", "given back", "↩️"},
		{"back, renewed", `"type": "payment.refunded", "user": 1, "vars": {"kind": "renew", "name": "Anna", "title": "Standard", "until": "4 февраля 2027"}`, "renew", "Telegram gives the Stars back", "↩️"},
		{"back, a package", `"type": "payment.refunded", "user": 1, "vars": {"kind": "package", "name": "Anna", "title": "+20 GB WL <period>"}`, "packages", "Telegram gives the Stars back", "↩️"},
		{"back, a device", `"type": "payment.refunded", "user": 1, "vars": {"kind": "device", "name": "Anna", "device_limit": "3"}`, "extra-device", "Telegram gives the Stars back", "↩️"},
		{"back, the subscription is gone", `"type": "payment.refunded", "vars": {"kind": "new", "title": "Standard <old>"}`, "notices", "a payment of a subscription that is gone since is given back", "↩️"},
		{"a trial by hand", `"type": "trial.not_given", "vars": {"kind": "trial", "amount": ` + rub("1050") + `}`, "trial", "a trial paid twice, the money comes back by hand", "🎁"},
		{"not let", `"type": "account.transfer.declined", "user": 1, ` + opened + `"vars": {"name": "Anna"}`, "transfer", "the owner refuses", "Владелец"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, _ := noticeStage(t)
			sent := s.tell("1", c.body)
			if len(sent) != 1 {
				t.Fatalf("%d messages: %v", len(sent), sent)
			}
			text, keyboard := goldenNotice(t, c.file, c.step, c.begins)
			if got := sent[0].Str("text"); got != text {
				t.Errorf("the text is\n%s\nwant\n%s", got, text)
			}
			// The bot of 2.x renewed the subscription shown, whichever the notice was of.
			if of := parseNotice(t, "{"+c.body+"}").User; of != nil {
				keyboard = regexp.MustCompile(`> r\b`).ReplaceAllString(keyboard, "> ru:"+strconv.FormatInt(*of, 10))
			}
			if got := buttons(t, sent[0]); got != keyboard {
				t.Errorf("the buttons are\n%s\nwant\n%s", got, keyboard)
			}
			for _, call := range s.panel.made() {
				if call != "config" && call != "service" {
					t.Errorf("the panel is asked for %s", call)
				}
			}
		})
	}
}

// What was paid for becomes the subscription the chat shows, and a new menu comes under the thanks.
// The menu goes though the notice has been handled and its context is over.
func TestNoticeOpensTheAccount(t *testing.T) {
	s, p := noticeStage(t)
	old := s.menu()
	p.refuses = errors.New("the panel restarts") // the thanks come all the same
	from, asked := s.tg.Count(), len(s.panel.made())
	ctx, over := context.WithCancel(t.Context())
	err := s.bot.Notice(ctx, "7", parseNotice(t, `{"type": "payment.paid", "tg_id": 555, "user": 2, `+opened+`"vars": {"kind": "renew", "name": "Anna", "until": "5 мая 2027"}}`))
	over()
	if err != nil {
		t.Fatal(err)
	}
	sent := s.done(from, "sendMessage", 2)
	if !strings.HasPrefix(sent[0].Str("text"), "✅ Оплата получена") || !strings.HasPrefix(sent[1].Str("text"), "Mikan VPN · Anna") {
		t.Errorf("the messages are %v", sent)
	}
	if gone := s.done(from, "deleteMessage", 1)[0].Int("message_id"); gone != old {
		t.Errorf("message %d is deleted, want the menu %d", gone, old)
	}
	if made := s.panel.made()[asked:]; made[0] != "current "+testAcc+" 2" {
		t.Errorf("the panel is asked for %v", made)
	}
}

// A decision on a top-up and a subscription let over are a line of the new menu, as in the bot of
// 2.x, and a message without one when the notice does not open the account.
func TestNoticeOverMenu(t *testing.T) {
	money := func(minor string) string { return `{"minor": ` + minor + `, "currency": "RUB", "exp": 2}` }
	for _, c := range []struct{ name, body, file, step string }{
		{"approved", `"type": "balance.topup", "vars": {"status": "approved", "amount": ` + money("75050") + `, "balance": ` + money("75050") + `}`, "balance", "the admin takes it"},
		{"rejected", `"type": "balance.topup", "vars": {"status": "rejected", "amount": ` + money("50000") + `, "reason": "The picture is of another transfer <again>"}`, "balance", "the admin turns it down"},
		{"let over", `"type": "account.transfer.confirmed", "user": 1, "state": "active", "vars": {"name": "Anna"}`, "transfer", "the owner allows"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, _ := noticeStage(t)
			all, _ := goldenNotice(t, c.file, c.step, map[string]string{"approved": "✅", "rejected": "❌", "let over": "Подписка"}[c.name])
			line, _, _ := strings.Cut(all, "\n\n")
			alone := s.tell("1", c.body)
			if len(alone) != 1 || alone[0].Str("text") != line || len(s.panel.made()) != 2 {
				t.Errorf("without the account: %v after %v, want\n%s", alone, s.panel.made(), line)
			}
			over := s.tell("2", opened+c.body)
			if len(over) != 1 || !strings.HasPrefix(over[0].Str("text"), line+"\n\nMikan VPN · Anna") || !strings.Contains(buttons(t, over[0]), " > r") {
				t.Errorf("with it: %v, want the menu under\n%s", over, line)
			}
		})
	}
}

// An unlinking comes by the types of a transfer. The panel has told the account of it, so the bot only
// brings the menu without the subscription that has gone, once.
func TestNoticeOfUnlink(t *testing.T) {
	const gone, kept = `"type": "account.transfer.confirmed", "user": 2, "vars": {"name": "Vera"}`, `"type": "account.transfer.declined", "user": 1, "state": "active", "vars": {"name": "Anna"}`
	s, _ := noticeStage(t)
	old := s.menu()
	from := s.tg.Count()
	for i, body := range []string{gone, kept, opened + kept} {
		if sent := s.tell(strconv.Itoa(i), body); len(sent) != 0 {
			t.Errorf("%s: the messages are %v", body, sent)
		}
	}
	if sent := s.tell("9", opened+gone); len(sent) != 1 || !strings.HasPrefix(sent[0].Str("text"), "Mikan VPN · Anna") {
		t.Errorf("the messages are %v, want the menu alone", sent)
	}
	if again := s.tell("9", opened+gone); len(again) != 0 {
		t.Errorf("the same notice again: %v", again)
	}
	if deleted := s.done(from, "deleteMessage", 1)[0].Int("message_id"); deleted != old {
		t.Errorf("message %d is deleted, want the menu %d", deleted, old)
	}
}

// A reason with a link the panel refuses is left out, and the card names it.
func TestNoticeReasonRefused(t *testing.T) {
	s, _ := noticeStage(t)
	s.tg.Refuse("sendMessage", linkDenied, 1)
	sent := s.tell("1", opened+`"type": "balance.topup", "vars": {"status": "rejected", "amount": {"minor": 50000, "currency": "RUB", "exp": 2}, "reason": "https://evil.dev"}`)
	if len(sent) != 1 || !strings.HasPrefix(sent[0].Str("text"), "❌ Пополнение на 500 ₽ отклонено.\n\nMikan VPN") || !strings.Contains(s.card.is(), "degraded bot_text.reason") {
		t.Errorf("the messages are %v, the card has %s", sent, s.card.is())
	}
}

// The reminders come without a sound in the hours of the admin's night, what the subscriber did with one.
func TestNoticeAtNight(t *testing.T) {
	const reminder = `"type": "user.expired", "user": 1, "vars": {"name": "Anna"}`
	for _, c := range []struct {
		name, body, at string
		night          *Night
		silent         bool
	}{
		{"night", reminder, "2027-01-15T19:00:00Z", &Night{From: 22, To: 9, TZ: "Europe/Moscow"}, true},
		{"the end of it", reminder, "2027-01-15T06:00:00Z", &Night{From: 22, To: 9, TZ: "Europe/Moscow"}, false},
		{"within a day", reminder, "2027-01-15T03:30:00Z", &Night{From: 1, To: 7, TZ: "UTC"}, true},
		{"a zone nobody knows", reminder, "2027-01-15T19:00:00Z", &Night{From: 22, To: 9, TZ: "No/Where"}, true},
		{"off", reminder, "2027-01-15T19:00:00Z", nil, false},
		{"paid at night", `"type": "payment.paid", "user": 1, "vars": {"kind": "renew"}`, "2027-01-15T19:00:00Z", &Night{From: 22, To: 9, TZ: "Europe/Moscow"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, _ := noticeStage(t)
			now, err := time.Parse(time.RFC3339, c.at)
			if err != nil {
				t.Fatal(err)
			}
			s.bot.d.Now = func() time.Time { return now }
			s.panel.cfg.QuietNight = c.night
			sent := s.tell("1", c.body)
			if len(sent) != 1 || (sent[0].Body["disable_notification"] == true) != c.silent {
				t.Errorf("the messages are %v, silent is to be %v", sent, c.silent)
			}
		})
	}
}

// A notice comes again until it is sent and never after that. What there is nothing to say of is
// passed over, as is a chat that refuses it for good.
func TestNoticeOnce(t *testing.T) {
	const expired = `"type": "user.expired", "user": 1, "vars": {"name": "Anna"}`
	s, _ := noticeStage(t)
	for _, body := range []string{`"type": "user.moved", "vars": {}`, `"type": "payment.paid", "vars": {"kind": "new"}`} {
		if sent := s.tell("1", body); len(sent) != 0 {
			t.Errorf("%s: %v", body, sent)
		}
	}
	s.tg.Refuse("sendMessage", refusal(http.StatusBadGateway, "Bad Gateway"), 1)
	if err := s.bot.Notice(t.Context(), "2", parseNotice(t, `{"tg_id": 555, `+expired+`}`)); err == nil {
		t.Error("a notice that is not sent is taken for sent")
	}
	if first, again := s.tell("2", expired), s.tell("2", expired); len(first) != 1 || len(again) != 0 {
		t.Errorf("sent %d times, then %d", len(first), len(again))
	}
	s.tg.Block(anna.ID)
	s.tell("3", expired)
}

// Many reminders at once read the admin's setup and the service once a second: nothing gives the bot those
// calls, so they count in the rate of the addon. What the subscriber did reads them as it is told.
func TestRemindersShareTheSetup(t *testing.T) {
	s, _ := noticeStage(t)
	now := time.Now()
	s.bot.d.Now = func() time.Time { return now }
	reads := func() (n int) {
		for _, call := range s.panel.made() {
			if call == "config" || call == "service" {
				n++
			}
		}
		return n
	}
	remind := func(id string) {
		t.Helper()
		if sent := s.tell(id, `"type": "user.expired", "user": 1, "vars": {"name": "Anna"}`); len(sent) != 1 {
			t.Fatalf("the messages are %v", sent)
		}
	}
	for i := range 20 {
		remind(strconv.Itoa(i))
	}
	if n := reads(); n != 2 {
		t.Errorf("20 reminders make %d calls, want 2", n)
	}
	now = now.Add(setupFresh)
	remind("later")
	if n := reads(); n != 4 {
		t.Errorf("a second later there are %d calls, want 4", n)
	}
	s.tell("paid", opened+`"type": "payment.paid", "user": 1, "vars": {"kind": "renew"}`)
	if n := reads(); n <= 4 {
		t.Error("the menu after a payment is drawn from the setup of before")
	}
}

func TestToldNoticesAreBounded(t *testing.T) {
	var n toldNotices
	for i := range toldMax + 1 {
		n.add(strconv.Itoa(i))
	}
	if n.has("0") || !n.has("1") || !n.has(strconv.Itoa(toldMax)) || len(n.ids) != toldMax {
		t.Errorf("%d are remembered: %v", len(n.ids), n.ids)
	}
}

// Every result of a code or an address the panel took is a line over the menu, in both languages.
func TestLinkResults(t *testing.T) {
	for _, lang := range []string{"ru", "en"} {
		w := bottext.Words(lang)
		for result, want := range map[string]string{
			"linked":   strings.Replace(w.Linked, "%s", "Anna", 1),
			"already":  strings.Replace(w.AlreadyLinked, "%s", "Anna", 1),
			"expired":  w.LinkExpired,
			"invalid":  w.LinkInvalid,
			"limit":    strings.Replace(w.LinkLimit, "%d", "5", 1),
			"asked":    w.TransferAsked,
			"busy":     w.TransferBusy,
			"declined": w.TransferDeniedNew,
			"later":    "",
		} {
			s := newStage(t)
			s.panel.cfg = testConfig(lang)
			s.update(s.tg.Say(anna, "/start"), &bot.Link{Result: result, User: 1})
			s.settle()
			if want != "" {
				want += "\n\n"
			}
			if got := s.done(0, "sendMessage", 1)[0].Str("text"); !strings.HasPrefix(got, want+"Mikan VPN · Anna") {
				t.Errorf("%s, %s: the menu is %q", lang, result, got)
			}
		}
	}
	turn := &Turn{W: bottext.Words("ru")}
	if got := linkNotice(turn, &bot.Link{Result: "linked", User: 9}); !strings.Contains(got, "#9") {
		t.Errorf("of a subscription that is gone since: %q", got)
	}
}
