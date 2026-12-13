package tgate

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mikan/internal/panel/settings"
	"mikan/internal/tgapi"
)

func TestInfrastructureAdminLinkIsOneTime(t *testing.T) {
	e := setup(t)
	link, err := e.gate.BeginInfrastructureAdminConnect(e.ctx)
	if err != nil || !strings.Contains(link, "https://t.me/mikan_test_bot?start=infra_") {
		t.Fatalf("admin connect link: %q %v", link, err)
	}
	code := strings.TrimPrefix(link, "https://t.me/mikan_test_bot?start=infra_")
	e.say(555, "/start infra_"+code)
	e.tg.until(t, 0, func(cs []call) bool {
		for _, c := range cs {
			if c.method == "sendMessage" && c.body["chat_id"] == float64(555) && strings.Contains(text(c), "подключён") {
				return true
			}
		}
		return false
	})
	if id, ok, err := e.gate.InfrastructureAdminChat(e.ctx); err != nil || !ok || id != 555 {
		t.Fatalf("connected admin: %d %v %v", id, ok, err)
	}
	e.say(777, "/start infra_"+code)
	time.Sleep(80 * time.Millisecond)
	if id, ok, err := e.gate.InfrastructureAdminChat(e.ctx); err != nil || !ok || id != 555 {
		t.Fatalf("one-time link was reused: %d %v %v", id, ok, err)
	}
}

// Another program on the token: the status names the conflict rather than Telegram's
// English, and once it lasts the admin's chat is told, once; polling again clears it.
func TestBotTokenConflict(t *testing.T) {
	defer func(d time.Duration) { conflictLasting = d }(conflictLasting)
	conflictLasting = 0
	e := setup(t)
	if err := settings.Set(e.ctx, e.set, KeyInfraAdminChat, int64(4242)); err != nil {
		t.Fatal(err)
	}
	from := len(e.tg.calls)
	e.tg.mu.Lock()
	e.tg.conflict = true
	e.tg.mu.Unlock()
	sent := e.tg.wait(t, from, "sendMessage")
	if c := sent[len(sent)-1]; c.body["chat_id"] != float64(4242) || !strings.Contains(c.body["text"].(string), "BotFather") {
		t.Fatalf("the admin was told %+v", c.body)
	}
	deadline := time.Now().Add(3 * time.Second)
	for e.gate.Status().Error != "token_conflict" {
		if time.Now().After(deadline) {
			t.Fatalf("status %+v", e.gate.Status())
		}
		time.Sleep(10 * time.Millisecond)
	}
	e.tg.mu.Lock()
	e.tg.conflict = false
	e.tg.mu.Unlock()
	deadline = time.Now().Add(5 * time.Second)
	for e.gate.Status().Error != "" {
		if time.Now().After(deadline) {
			t.Fatalf("the conflict stays after it ended: %+v", e.gate.Status())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// The gateway needs none of the bot's screens: without them it still runs, connects the
// infrastructure admin's chat, takes a Stars payment, makes the accounts that write known,
// moves past what nobody answers, and gives the alerts and the backups a client that sends.
func TestGatewayWithoutScreens(t *testing.T) {
	var paid atomic.Int32
	e := start(t, false, func(e *env, d *Deps) {
		d.stars = func(context.Context, int64, string, string, string, int64) error {
			paid.Add(1)
			return nil
		}
	})
	link, err := e.gate.BeginInfrastructureAdminConnect(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	e.say(555, "/start infra_"+strings.TrimPrefix(link, "https://t.me/mikan_test_bot?start=infra_"))
	e.tg.until(t, 0, func(cs []call) bool {
		for _, c := range cs {
			if c.method == "sendMessage" && c.body["chat_id"] == float64(555) && strings.Contains(text(c), "подключён") {
				return true
			}
		}
		return false
	})
	e.say(777, "привет")
	e.tg.push(tgapi.Update{Message: &tgapi.Message{MessageID: 9, From: &tgapi.User{ID: 777}, Chat: tgapi.Chat{ID: 777, Type: "private"},
		SuccessfulPayment: &tgapi.SuccessfulPayment{Currency: "XTR", TotalAmount: 10, InvoicePayload: "p", ChargeID: "ch1"}}})
	until(t, "the payment is taken", func() bool { return paid.Load() == 1 })
	until(t, "every update is acknowledged", func() bool {
		rec, ok, _ := settings.Get[offsetRecord](e.ctx, e.set, KeyOffset)
		return ok && rec.Offset == 1004
	})
	if _, err := e.st.Q.GetTgChat(e.ctx, 777); err != nil {
		t.Fatalf("the account that wrote is not known: %v", err)
	}

	if id, ok, err := e.gate.InfrastructureAdminChat(e.ctx); err != nil || !ok || id != 555 {
		t.Fatalf("admin chat: %d %v %v", id, ok, err)
	}
	if !e.gate.InfrastructureEnabled(e.ctx) || !e.gate.PolledInfrastructure(e.ctx) || e.gate.PolledLang(e.ctx) != "ru" {
		t.Fatal("the alerts are off")
	}
	c, err := e.gate.InfrastructureClient(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	n := e.tg.count()
	if _, err := c.Send(e.ctx, 555, "alert", nil, false); err != nil {
		t.Fatal(err)
	}
	if send, _ := find(e.tg.wait(t, n, "sendMessage"), "sendMessage"); text(send) != "alert" {
		t.Fatalf("sent %q", text(send))
	}
}

// The Mini App button follows the subscriptions to a new address; a button that opens
// something else, and a path that only begins like the old one, stay as they are.
func TestMoveMenuButton(t *testing.T) {
	e := setup(t)
	from, to := "https://old.example.com:2053/s3cret", "https://new.example.com:2053/s3cret"
	e.tg.mu.Lock()
	e.tg.menu = map[string]any{"type": "web_app", "text": "Open", "web_app": map[string]any{"url": from + "/app?start=1"}}
	e.tg.mu.Unlock()
	if moved, err := e.gate.MoveMenuButton(e.ctx, from, to); err != nil || !moved {
		t.Fatalf("moved %v: %v", moved, err)
	}
	e.tg.mu.Lock()
	menu, _ := e.tg.menu.(map[string]any)
	e.tg.mu.Unlock()
	app, _ := menu["web_app"].(map[string]any)
	if menu["text"] != "Open" || app["url"] != to+"/app?start=1" {
		t.Fatalf("the button: %+v", menu)
	}
	for _, url := range []string{"https://shop.example.com/app", from + "x/app"} {
		e.tg.mu.Lock()
		e.tg.menu = map[string]any{"type": "web_app", "text": "Open", "web_app": map[string]any{"url": url}}
		e.tg.mu.Unlock()
		if moved, err := e.gate.MoveMenuButton(e.ctx, from, to); err != nil || moved {
			t.Fatalf("%s: moved %v, %v", url, moved, err)
		}
	}
	e.tg.mu.Lock()
	e.tg.menu = nil
	e.tg.mu.Unlock()
	if moved, err := e.gate.MoveMenuButton(e.ctx, from, to); err != nil || moved {
		t.Fatalf("the command list: moved %v, %v", moved, err)
	}
}

func TestMoveMenuButtonRecognizesExplicitDefaultPort(t *testing.T) {
	e := setup(t)
	e.tg.mu.Lock()
	e.tg.menu = map[string]any{"type": "web_app", "text": "Open", "web_app": map[string]any{"url": "https://sub.example:443/secret/tg?start=1"}}
	e.tg.mu.Unlock()
	if moved, err := e.gate.MoveMenuButton(e.ctx, "https://sub.example/secret", "https://sub.example:2054/secret"); err != nil || !moved {
		t.Fatalf("port move: %v %v", moved, err)
	}
	e.tg.mu.Lock()
	defer e.tg.mu.Unlock()
	menu := e.tg.menu.(map[string]any)
	app := menu["web_app"].(map[string]any)
	if app["url"] != "https://sub.example:2054/secret/tg?start=1" {
		t.Fatal(app)
	}
}

// /emoji in the admin's chat answers with the codes of the premium emoji sent along, for the
// texts and the buttons; without any, with how to ask. Another chat's /emoji, and a command
// that only begins the same, go to the bot as any message does.
func TestEmojiCodes(t *testing.T) {
	e := setup(t)
	if err := settings.Set(e.ctx, e.set, KeyInfraAdminChat, int64(555)); err != nil {
		t.Fatal(err)
	}
	answer := func(chat int64, from int) string {
		t.Helper()
		var got string
		e.tg.until(t, from, func(cs []call) bool {
			for _, c := range cs {
				if c.method == "sendMessage" && c.body["chat_id"] == float64(chat) {
					got = text(c)
					return true
				}
			}
			return false
		})
		return got
	}
	n := e.tg.count()
	e.tg.push(tgapi.Update{Message: &tgapi.Message{MessageID: 41, From: &tgapi.User{ID: 555}, Chat: tgapi.Chat{ID: 555, Type: "private"}, Text: "/emoji 👍 🔥",
		Entities: []tgapi.MessageEntity{{Type: "bot_command", Length: 6}, {Type: "custom_emoji", Offset: 7, Length: 2, CustomEmojiID: "5368324170671202286"},
			{Type: "custom_emoji", Offset: 10, Length: 2, CustomEmojiID: "5379748062124056162"}}}})
	got := answer(555, n)
	for _, want := range []string{
		`<tg-emoji emoji-id="5368324170671202286">👍</tg-emoji> <code>![👍](tg://emoji?id=5368324170671202286)</code> <code>5368324170671202286</code>`,
		`<code>![🔥](tg://emoji?id=5379748062124056162)</code>`,
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("the codes %q, want %q in them", got, want)
		}
	}
	n = e.tg.count()
	e.say(555, "/emoji@mikan_test_bot")
	if got := answer(555, n); !strings.Contains(got, "Пришлите /emoji") {
		t.Fatalf("no emoji: %q", got)
	}
	n = e.tg.count()
	e.say(777, "/emoji")
	if got := answer(777, n); got != "menu" {
		t.Fatalf("a subscriber's /emoji: %q", got)
	}
	n = e.tg.count()
	e.say(555, "/emojis")
	if got := answer(555, n); got != "menu" {
		t.Fatalf("another command: %q", got)
	}
}
