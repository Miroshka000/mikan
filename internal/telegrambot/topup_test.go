package telegrambot

import (
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"

	"mikan/internal/bottext"
)

func TestParseAmount(t *testing.T) {
	const spaced = " 1 000 "
	for text, want := range map[string]int64{"500": 50000, spaced: 100000, "1\u00a0000": 100000, "500,5": 50050, "500.50": 50050, "0.01": 1,
		"999999999": 99999999900, "500.505": 0, "-1": 0, "1e9": 0, "1234567890": 0, "0": 0, "": 0, ".5": 0, "+5": 0, "1.-5": 0, "1.2.3": 0, "done": 0, "٥": 0} {
		if got, ok := parseAmount(text); got != want || ok != (want != 0) {
			t.Errorf("%q is %d, %v, want %d", text, got, ok, want)
		}
	}
}

// A top-up from its first tap to the screenshot, by the snapshots of the bot of 2.x.
func TestTopupAsBefore(t *testing.T) {
	s, p := moneyStage(t)
	menu := s.menu()
	menuNow := func() { p.set(func() { menu = *p.account.MenuMessageID }) }
	tap := func(data, step string) {
		t.Helper()
		text, keyboard := s.tapped(menu, data)
		asBefore(t, "balance", step, text, keyboard)
	}
	say := func(text, step string) {
		t.Helper()
		from, asked := s.tg.Count(), len(p.made())
		text, keyboard := s.shown("sendMessage", func() { s.say(text) })
		asBefore(t, "balance", step, text, keyboard)
		menuNow()
		// One over the ten of any other update: the amount goes in the currency of the balance.
		if n := s.tg.Count() - from + len(p.made()) - asked; n > 11 {
			t.Errorf("%s: %d calls: %v", step, n, p.made()[asked:])
		}
	}
	picture := func(step string) {
		t.Helper()
		text, keyboard := s.shown("sendMessage", func() { s.picture("") })
		asBefore(t, "balance", step, text, keyboard)
		menuNow()
	}

	picture("a picture before a top-up")
	tap("bt", "a top-up asks for the amount")
	say("50", "less than the least")
	tap("bt", "back to the amount")
	say("750,5", "the amount in a message")
	if !p.asked(0, "amount 58 75050 RUB") {
		t.Errorf("the amount is not told: %v", p.made())
	}
	picture("the picture")
	if !p.asked(0, "submit 58 777") {
		t.Errorf("the picture is not told by its message: %v", p.made())
	}

	p.set(func() {
		p.account.Balance.Amount = rub(75050)
		p.history = []api.BalanceEntry{{Kind: entryTopup, Amount: *rub(75050)}}
	})
	tap("bl", "the history")
	tap("bt", "another top-up")
	tap("ba:30000", "the amount by a button")
	tap("bx", "dropped")
	tap("ba:50000", "an amount without a top-up starts one")
	p.set(func() { p.draft = nil })
	tap("ba:900000", "an amount over the most")
	p.set(func() { p.topupErr = refusedBy("topup_many") })
	tap("bt", "no fourth")
	p.set(func() {
		p.account.Balance.Amount = rub(74050)
		p.history = []api.BalanceEntry{{Kind: "adjust", Amount: *rub(-1000), Note: "by <hand>"}, {Kind: entryTopup, Amount: *rub(75050)}}
	})
	tap("bl", "the admin's hand in the history")
}

// The bounds of a top-up: in words, and among the amounts of the buttons.
func TestTopupBounds(t *testing.T) {
	s, p := moneyStage(t)
	menu := s.menu()
	for _, c := range []struct {
		step      string
		low, high *api.Money
	}{{"no most", rub(10000), nil}, {"no least", nil, rub(500000)}, {"no bounds", nil, nil}, {"no button fits the bounds", rub(200000), rub(250000)}} {
		p.set(func() { p.account.Balance.TopupMin, p.account.Balance.TopupMax = c.low, c.high })
		text, keyboard := s.tapped(menu, "bt")
		asBefore(t, "balance", c.step, text, keyboard)
		s.tapped(menu, "m")
	}
}

// A balance that is off says so on every button of an old message, and a picture is but a message.
func TestBalanceOff(t *testing.T) {
	s, p := moneyStage(t)
	p.account.Balance = &api.AccountBalance{}
	p.topupErr = refusedBy("balance_off")
	menu := s.menu()
	for _, data := range []string{"bl", "bt", "ba:10000", "bx"} {
		text, keyboard := s.tapped(menu, data)
		asBefore(t, "balance", "off: an old button", text, keyboard)
		s.tapped(menu, "m")
	}
	if text, _ := s.shown("sendMessage", func() { s.picture("") }); !strings.HasPrefix(text, "Mikan VPN · Anna") {
		t.Errorf("a picture is answered with %q", text)
	}
}

// What a message is to an open top-up.
func TestTopupMessage(t *testing.T) {
	w := bottext.Words("ru")
	const menu = "Mikan VPN · Anna"
	named := &api.AccountTopup{Topup: 58, Amount: rub(50000), Details: "Card"}
	for _, c := range []struct {
		name  string
		draft *api.AccountTopup
		send  func(*stage)
		err   error
		want  string // the screen begins with it
		call  string // that reaches the panel, "" for no step of a top-up
	}{
		{"no top-up, a number", nil, func(s *stage) { s.say("500") }, nil, menu, ""},
		{"no amount yet, a picture", &api.AccountTopup{Topup: 58}, func(s *stage) { s.picture("") }, nil, w.TopupFirst + "\n\n<b>" + w.TopupTitle, ""},
		{"no amount yet, words", &api.AccountTopup{Topup: 58}, func(s *stage) { s.say("how do I pay?") }, nil, menu, ""},
		{"a picture as a file", named, func(s *stage) { s.picture("image/png") }, nil, "📨 Заявка на 500 ₽", "submit 58 777"},
		{"a file that is no picture", named, func(s *stage) { s.picture("application/pdf") }, nil, menu, ""},
		{"a number instead of the picture", named, func(s *stage) { s.say("500") }, nil, menu, ""},
		{"a picture sent before", named, func(s *stage) { s.picture("") }, refusedBy("photo_used"), w.TopupPhotoUsed + "\n\n<b>Переведите 500 ₽", "submit 58 777"},
		{"a top-up gone meanwhile", named, func(s *stage) { s.picture("") }, refusedBy("topup_gone"), w.TopupNone, "submit 58 777"},
		{"the panel fails", named, func(s *stage) { s.picture("") }, errDown, w.PayUnavailable, "submit 58 777"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, p := moneyStage(t)
			s.menu()
			p.set(func() { p.draft, p.topupErr = c.draft, c.err })
			asked := len(p.made())
			if text, _ := s.shown("sendMessage", func() { c.send(s) }); !strings.HasPrefix(text, c.want) {
				t.Errorf("the screen is %q, want %q", text, c.want)
			}
			for _, step := range []string{"submit", "amount", "start"} {
				if got, want := p.asked(asked, step), strings.HasPrefix(c.call, step); got != want {
					t.Errorf("%s is asked: %v, want %v", step, got, want)
				}
			}
			if c.call != "" && !p.asked(asked, c.call) {
				t.Errorf("%s is not asked: %v", c.call, p.made()[asked:])
			}
		})
	}
}

// Details with a link the panel refuses: the rest of the screen stays, with the way to the support.
func TestTopupDetailsRefused(t *testing.T) {
	s, p := moneyStage(t)
	menu := s.menu()
	p.set(func() { p.draft = &api.AccountTopup{Topup: 58, Amount: rub(50000), Details: "https://evil.dev/pay"} })
	s.tg.Refuse("editMessageText", linkDenied, 1)
	text, keyboard := s.tapped(menu, "ba:50000")
	if strings.Contains(text, "evil.dev") || !strings.HasPrefix(text, "<b>Переведите 500 ₽</b>") || !strings.Contains(keyboard, "https://t.me/mikan_support") {
		t.Errorf("the screen is %q with %s", text, keyboard)
	}
	if got := s.card.is(); got != "degraded bot_text.details" {
		t.Errorf("the card has %s", got)
	}
	p.set(func() { p.draft = &api.AccountTopup{Topup: 58, Amount: rub(50000)} })
	s.tapped(menu, "ba:50000")
	if got := s.card.is(); got != "degraded bot_text.details, recovered bot_text.details" {
		t.Errorf("without details the card has %s", got)
	}
}

// A top-up that was submitted meanwhile is not said to be cancelled.
func TestCancelRefused(t *testing.T) {
	s, p := moneyStage(t)
	menu := s.menu()
	for reason, want := range map[string]string{"topup_gone": bottext.Words("ru").TopupNone, "topup_none": bottext.Words("ru").TopupCancelled} {
		p.set(func() { p.draft, p.topupErr = &api.AccountTopup{Topup: 58}, refusedBy(reason) })
		if text, _ := s.tapped(menu, "bx"); !strings.HasPrefix(text, want) {
			t.Errorf("%s: %q", reason, text)
		}
	}
}
