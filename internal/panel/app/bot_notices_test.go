package app

import (
	"fmt"
	"strings"
	"testing"

	"mikan/internal/panel/events"
	"mikan/internal/panel/store/db"
	"mikan/test/fakes/telegram"
)

func TestBotNotices(t *testing.T) { playAll(t, "notices") }

// paidFor is an adapter's payment for a renewal of a subscription of an account.
func paidFor(user, account int64) *goldenEvent {
	return &goldenEvent{Type: events.PaymentPaid, UserID: user, TgID: account,
		Data: []byte(`{"payment_id":9,"kind":"renew","provider":"stars","amount":50,"currency":"XTR","tariff_id":2,"tariff_name":"Standard"}`)}
}

// An account that never wrote to the bot is none of the bot's: it does not hear of its payment.
func TestBotDoesNotHearOfStrangers(t *testing.T) {
	p := newPlay(t, "ru")
	const stranger = 987654321
	p.must(p.st.Q.LinkTg(p.ctx, db.LinkTgParams{UserID: 9, TgID: stranger})) // by the Mini App or the site
	from := p.tg.Count()
	p.byPanel(&goldenInput{Event: paidFor(9, stranger)})
	p.byPanel(&goldenInput{Event: paidFor(1, p.account("anna").ID)}) // comes after it
	p.sees(from, "sendMessage", p.account("anna").ID)
	for _, e := range p.front.since(0) {
		if _, out := e.bodies(); strings.Contains(out, fmt.Sprint(stranger)) {
			t.Errorf("%s %s tells the bot of the stranger", e.Method, e.Path)
		}
	}
}

// The name of a subscription is text in the menu and in a notice, whatever it looks like.
func TestBotShowsNamesAsText(t *testing.T) {
	p := newPlay(t, "en")
	p.exec("UPDATE users SET name = $1 WHERE id = 1", "ivan.me {{mikan:sub_link}} <b>")
	anna := p.account("anna").ID
	menu := p.tapped("anna", "/start")
	from := p.tg.Count()
	p.byPanel(&goldenInput{Event: paidFor(1, anna)})
	for _, c := range []telegram.Call{menu, p.sees(from, "sendMessage", anna)} {
		text := strings.ReplaceAll(c.Str("text"), unseen, "")
		if !strings.Contains(text, "ivan.me {{mikan:sub_link}} <b>") || strings.Contains(text, p.world.SubBase) {
			t.Errorf("the message is %q", c.Str("text"))
		}
		if strings.Contains(c.Str("text"), "ivan.me") {
			t.Errorf("the name reads as an address: %q", c.Str("text"))
		}
	}
}
