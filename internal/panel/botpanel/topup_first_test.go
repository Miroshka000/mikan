package botpanel

import (
	"strings"
	"testing"

	"mikan/internal/panel/billing"
	"mikan/internal/panel/settings"
	"mikan/internal/tgapi"
)

// A screenshot of a transfer sent before a top-up is started is not dropped without a word
// (the clean chat removes it): the bot shows the balance with its top-up button and says to
// start there. With the balance off a picture is any other message.
func TestScreenshotBeforeTopup(t *testing.T) {
	e := setup(t)
	const anna = 555
	picture := func() []call {
		t.Helper()
		e.later()
		n := e.tg.count()
		e.msgID++
		e.tg.push(tgapi.Update{Message: &tgapi.Message{MessageID: e.msgID, From: &tgapi.User{ID: anna, FirstName: "Anna"},
			Chat: tgapi.Chat{ID: anna, Type: "private"}, Photo: []tgapi.PhotoSize{{FileID: "receipt", Width: 800, Height: 600}}}})
		return e.tg.wait(t, n, "sendMessage")
	}

	send, _ := find(picture(), "sendMessage")
	if strings.Contains(text(send), "Пополнить") {
		t.Fatalf("the balance is off, yet a picture is answered about top-ups: %q", text(send))
	}

	c := e.local.Billing.Config(e.ctx)
	c.Balance = billing.BalanceConfig{Enabled: true, Currency: "RUB", Details: "Карта 2200 0000 0000 0000"}
	if err := settings.Set(e.ctx, e.set, billing.KeyConfig, c); err != nil {
		t.Fatal(err)
	}
	send, _ = find(picture(), "sendMessage")
	if !strings.Contains(text(send), "сначала нажмите «➕ Пополнить»") || buttons(send)["➕ Пополнить"] != "bt" {
		t.Fatalf("a screenshot with no top-up open: %q %v", text(send), buttons(send))
	}
	if n, err := e.st.Q.PendingTopupsOf(e.ctx, anna); err != nil || n != 0 {
		t.Fatalf("a picture with no top-up open made %d requests (%v)", n, err)
	}
}
