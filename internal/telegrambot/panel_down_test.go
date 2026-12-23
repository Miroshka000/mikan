package telegrambot

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"

	"mikan/internal/bottext"
)

// blinkingPanel is a panel that does not give its setup so many times.
type blinkingPanel struct {
	*moneyPanel
	down int
}

func (p *blinkingPanel) Config(ctx context.Context) (BotConfig, error) {
	p.mu.Lock()
	p.down--
	down := p.down >= 0
	p.mu.Unlock()
	if down {
		return BotConfig{}, errDown
	}
	return p.moneyPanel.Config(ctx)
}

// The panel is away while a message is read and is back for the screen: what the message was for is
// done or is told to have failed. A menu that looks as ever would pass for "taken".
func TestMessageWhileThePanelIsAway(t *testing.T) {
	const menu = "Mikan VPN · Anna"
	w := bottext.Words("ru")
	for _, c := range []struct {
		name  string
		send  func(*stage)
		want  string // the screen begins with it
		asked string
	}{
		{"the picture of a transfer", func(s *stage) { s.picture("") }, w.TryAgain + "\n\n" + menu, ""},
		{"an amount", func(s *stage) { s.say("500") }, w.TryAgain + "\n\n" + menu, ""},
		{"an ad's link", func(s *stage) { s.say("/start c_x") }, menu, "campaign c_x"},
		{"a code of nobody's", func(s *stage) { s.say("/start x") }, w.LinkInvalid + "\n\n" + menu, ""},
		{"any other", func(s *stage) { s.say("/start") }, menu, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, p := moneyStage(t)
			s.menu()
			p.set(func() { p.draft = &api.AccountTopup{Topup: 58, Amount: rub(50000)} })
			s.bot.d.API = &blinkingPanel{moneyPanel: p, down: 1}
			asked := len(p.made())
			if text, _ := s.shown("sendMessage", func() { c.send(s) }); !strings.HasPrefix(text, c.want) {
				t.Errorf("the screen is %q, want %q", text, c.want)
			}
			if c.asked != "" && !p.asked(asked, c.asked) {
				t.Errorf("%s is not asked: %v", c.asked, p.made()[asked:])
			}
		})
	}
}

// panickingPanel panics where it is asked about the service, down times.
type panickingPanel struct {
	*panel
	down atomic.Int32
}

func (p *panickingPanel) Service(ctx context.Context) (Service, error) {
	if p.down.Add(-1) >= 0 {
		panic("a field that is nil")
	}
	return p.panel.Service(ctx)
}

// A screen that panics is one that failed: the bot goes on, and the next one is drawn.
func TestScreenThatPanics(t *testing.T) {
	s := newStage(t)
	menu, from := s.menu(), s.tg.Count()
	p := &panickingPanel{panel: s.panel}
	p.down.Store(1)
	s.bot.d.API = p
	s.press(menu, "m")
	if got := s.done(from, "editMessageText", 1)[0].Str("text"); got != bottext.Words("ru").TryAgain {
		t.Errorf("the screen is %q", got)
	}
	s.settle()
	from = s.tg.Count()
	s.press(menu, "m")
	if got := s.done(from, "editMessageText", 1)[0].Str("text"); !strings.HasPrefix(got, "Mikan VPN") {
		t.Errorf("the next screen is %q", got)
	}
}
