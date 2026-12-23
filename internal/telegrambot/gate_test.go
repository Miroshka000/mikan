package telegrambot

import (
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"
)

// The channel in front of the menu, and its check, which goes past the panel's cache.
func TestChannelAsBefore(t *testing.T) {
	yes, no := true, false
	s, p := moneyStage(t)
	menu := s.menu()
	p.set(func() {
		p.cfg.Channel = &Channel{Required: true, URL: "https://t.me/mikan_news"}
		p.account.Membership = &api.Membership{Required: true, Member: &no}
		p.member = &no
	})
	text, keyboard := s.tapped(menu, "m")
	asBefore(t, "channel", "a subscriber is not in the channel", text, keyboard)
	text, keyboard = s.tapped(menu, "gc")
	asBefore(t, "channel", "not seen in it yet", text, keyboard)

	for _, c := range []struct {
		name   string
		member *bool
		err    error
	}{{"joined", &yes, nil}, {"nobody can ask", nil, nil}, {"the panel fails", &no, errDown}} {
		// The account's own section still has the old answer: only the check knows better.
		p.set(func() { p.member, p.memberErr = c.member, c.err })
		asked := len(p.made())
		if text, _ := s.tapped(menu, "gc"); !strings.HasPrefix(text, "Mikan VPN · Anna") {
			t.Errorf("%s: %q", c.name, text)
		}
		if !p.asked(asked, "membership fresh=true") {
			t.Errorf("%s: the channel is not asked anew: %v", c.name, p.made()[asked:])
		}
		s.tapped(menu, "m")
	}
}

func TestFreePlanAsBefore(t *testing.T) {
	for _, c := range []struct {
		step string
		err  error
	}{
		{"the free plan is given", nil},
		{"the free plan asks for the channel", refusedBy("free_channel")},
		{"one at a time", refusedBy("free_active")},
		{"off", refusedBy("free_off")},
		{"an account that is full", refusedBy("too_many_subs")},
		{"the panel fails", errDown},
	} {
		s, p := moneyStage(t)
		menu := s.menu()
		p.set(func() { p.freeErr, p.cfg.Channel = c.err, &Channel{URL: "https://t.me/mikan_news"} })
		text, keyboard := s.tapped(menu, "fp")
		asBefore(t, "channel", c.step, text, keyboard)
	}
}
