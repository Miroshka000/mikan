package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	accountPath = "GET /api/v1/accounts/acc_1"
	invoicePath = "POST /api/v1/accounts/acc_1/invoices"
	chatsPath   = "GET /api/v1/bot/chats"
	settingPath = "GET /api/v1/addon/settings"
	send        = "sendMessage"
)

func parsed(t *testing.T, raw string) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// account has two subscriptions with offers of one id, which only the subscription tells apart.
const account = `{"account": "acc_1", "current": 1042, "lang": "ru", "menu_message_id": null,
	"balance": {"enabled": true, "amount": {"minor": 5, "currency": "RUB", "exp": 2}},
	"subscriptions": [{"user": 1042, "tariff": "Месяц", "state": "active", "vars": {"until": "16 января 2027"}}],
	"offers": [
		{"id": "t_3_30", "kind": "renew", "user": 1042, "title": "Месяц", "summary": "30 дней", "prices": [
			{"method": "stars", "title": "Stars", "amount": {"minor": 150, "currency": "XTR", "exp": 0}},
			{"method": "yookassa", "title": "Карта", "amount": {"minor": 19900, "currency": "RUB", "exp": 2}}]},
		{"id": "t_3_30", "kind": "renew", "user": 1043, "title": "Месяц", "summary": "30 дней", "prices": []},
		{"id": "t_3_30", "kind": "new", "title": "Месяц", "summary": "30 дней", "prices": [
			{"method": "stars", "title": "Stars", "amount": {"minor": 150, "currency": "XTR", "exp": 0}}]}]}`

func said(id int, text, mikan string) string {
	return fmt.Sprintf(`{"update_id": %d, "message": {"message_id": 1, "chat": {"id": 555, "type": "private"}, "text": %q},
		"mikan": {"account": "acc_1", "interaction": "itx_%d"%s}}`, id, text, id, mikan)
}

func pressed(id int, data string) string {
	return fmt.Sprintf(`{"update_id": %d, "callback_query": {"id": "q", "from": {"id": 555}, "data": %q},
		"mikan": {"account": "acc_1", "interaction": "itx_same"}}`, id, data)
}

func TestMenu(t *testing.T) {
	p := startHolder(t, &panel{answers: map[string]any{accountPath: parsed(t, account),
		settingPath: parsed(t, `{"values": {"welcome": "Привет!", "status_url": "https://status.example.com"}, "secrets": {}}`)}})
	p.give("bot", said(1, "/start", ""))
	menu := p.wait(send, 1)[0]
	if want := "Привет!\n\n• №1042: Месяц, до 16 января 2027\nБаланс: 0.05 RUB\n"; menu.text() != want {
		t.Errorf("the menu is %q, want %q", menu.text(), want)
	}
	if want := map[string]string{"Ссылка: №1042": "link:1042", "Продлить №1042: Месяц, 30 дней": "buy:1042:t_3_30", "Продлить №1043: Месяц, 30 дней": "buy:1043:t_3_30",
		"Месяц, 30 дней": "buy:0:t_3_30", "Статус сервиса": "https://status.example.com"}; !maps.Equal(menu.buttons(), want) {
		t.Errorf("the buttons are %v, want %v", menu.buttons(), want)
	}
	if read := p.wait(accountPath, 1); len(read) != 1 || read[0].header.Get("Mikan-Interaction") != "itx_1" {
		t.Errorf("the menu takes %d requests, the first with the interaction %q", len(read), read[0].header.Get("Mikan-Interaction"))
	}
}

func TestLinkOutcome(t *testing.T) {
	p := startHolder(t, &panel{answers: map[string]any{accountPath: parsed(t, account)}})
	p.give("bot", said(1, "/start", `, "link": {"result": "linked", "user": 1042}`))
	p.give("bot", said(2, "/start", `, "link": {"result": "expired"}`))
	got := p.wait(send, 4) // each with the menu after it
	if got[0].text() != "Подписка привязана." || !strings.Contains(got[2].text(), "истёк") {
		t.Errorf("the outcomes read %q and %q", got[0].text(), got[2].text())
	}
}

func TestSubscriptionLink(t *testing.T) {
	p := startHolder(t, &panel{})
	p.give("bot", pressed(1, "link:1042"))
	got := p.wait(send, 1)[0]
	if !strings.HasSuffix(got.text(), "\n{{mikan:sub_link:1042}}") {
		t.Errorf("the placeholder does not stand apart: %q", got.text())
	}
	if want := map[string]string{"Скопировать": "{{mikan:sub_link:1042}}", "Подключить в Happ": "{{mikan:import:happ:1042}}"}; !maps.Equal(got.buttons(), want) {
		t.Errorf("the buttons are %v, want %v", got.buttons(), want)
	}
}

func TestPurchase(t *testing.T) {
	pending := `{"payment": 7, "title": "Месяц", "status": "pending", "pay_url": "https://pay.example.com/7", "amount": {"minor": 19900, "currency": "RUB", "exp": 2}}`
	p := startHolder(t, &panel{answers: map[string]any{accountPath: parsed(t, account), invoicePath: parsed(t, pending)}})
	p.give("bot", pressed(1, "buy:1042:t_3_30"))
	if want, got := map[string]string{"Stars: 150 XTR": "pay:1042:t_3_30:stars", "Карта: 199.00 RUB": "pay:1042:t_3_30:yookassa"}, p.wait(send, 1)[0].buttons(); !maps.Equal(got, want) {
		t.Errorf("the ways to pay are %v, want %v", got, want)
	}
	p.give("bot", pressed(2, "pay:1042:t_3_30:yookassa"))
	p.give("bot", pressed(3, "pay:0:t_3_30:stars"))
	if want, got := map[string]string{"Оплатить 199.00 RUB": "https://pay.example.com/7"}, p.wait(send, 3)[1].buttons(); !maps.Equal(got, want) {
		t.Errorf("the invoice has the buttons %v, want %v", got, want)
	}
	for i, want := range []struct {
		key  string
		body map[string]any
	}{
		{"upd:2:0", map[string]any{"kind": "renew", "offer": "t_3_30", "user": 1042.0, "method": "yookassa"}},
		{"upd:3:0", map[string]any{"kind": "new", "offer": "t_3_30", "method": "stars"}},
	} {
		if got := p.wait(invoicePath, 2)[i]; got.header.Get("Idempotency-Key") != want.key || !maps.Equal(got.body, want.body) {
			t.Errorf("the invoice %v has the key %q, want %v and %q", got.body, got.header.Get("Idempotency-Key"), want.body, want.key)
		}
	}
	p.give("bot", pressed(4, "buy:1042:t_9_9"))
	if got := p.wait(send, 4)[3]; got.text() != offerGone {
		t.Errorf("an offer that has gone reads %q", got.text())
	}
}

func TestPurchaseFromBalance(t *testing.T) {
	for status, want := range map[string]string{"confirmation_pending": "Подтвердите", "paid": "Оплачено"} {
		t.Run(status, func(t *testing.T) {
			p := startHolder(t, &panel{answers: map[string]any{accountPath: parsed(t, account),
				invoicePath: parsed(t, `{"title": "Месяц", "status": "`+status+`", "amount": {"minor": 19900, "currency": "RUB", "exp": 2}}`)}})
			p.give("bot", pressed(1, "pay:1042:t_3_30:balance"))
			if got := p.wait(send, 1)[0]; !strings.HasPrefix(got.text(), want) || len(got.buttons()) > 0 {
				t.Errorf("the subscriber reads %q with the buttons %v", got.text(), got.buttons())
			}
		})
	}
}

// An update begun when the addon is told to stop is brought to its end and confirmed.
func TestStop(t *testing.T) {
	p := &panel{}
	p.onCall = func(method string) {
		if method == "answerCallbackQuery" {
			p.stop()
		}
	}
	startHolder(t, p).give("bot", pressed(1, "link:1042"))
	<-p.done
	p.wait(send, 1)
	polls := p.wait("getUpdates", 1)
	if last := polls[len(polls)-1].body; last["offset"] != 2.0 || last["timeout"] != 0.0 {
		t.Errorf("the last request is %v", last)
	}
}

func noticeItem(id int, body string) string {
	return fmt.Sprintf(`{"id": %d, "lease": "l_%d", "lane": "events", "kind": "bot.notice", "deadline_ms": 60000, "body": %s}`, id, id, body)
}

const paidNotice = `{"type": "payment.paid", "tg_id": 555, "user": 1042, "created": true, "account": "acc_1", "interaction": "itx_n", "state": "active",
	"vars": {"name": "Телефон", "title": "Месяц", "until": "16 января 2027", "amount": {"minor": 19900, "currency": "RUB", "exp": 2}}}`

// A payment is told to the subscriber and to the staff, and the menu comes after it.
func TestPaymentAndStaffPost(t *testing.T) {
	p := startHolder(t, &panel{answers: map[string]any{accountPath: parsed(t, account),
		chatsPath: parsed(t, `{"items": [{"id": -100, "type": "supergroup", "title": "Заказы", "thread_id": 12, "granted_at": "2026-12-10T09:00:00Z"}]}`)}})
	p.give("events", noticeItem(80, paidNotice))
	got := p.wait(send, 3)
	if want := "Оплата 199.00 RUB прошла: Месяц. Подписка «Телефон» действует до 16 января 2027.\n\nСсылка подписки:\n{{mikan:sub_link:1042}}"; got[0].text() != want {
		t.Errorf("the notice is %q, want %q", got[0].text(), want)
	}
	if want := map[string]any{"chat_id": -100.0, "message_thread_id": 12.0, "text": "Оплата 199.00 RUB: Месяц."}; !maps.Equal(got[1].body, want) {
		t.Errorf("the staff gets %v, want %v", got[1].body, want)
	}
	if read := p.wait(accountPath, 1)[0]; got[2].body["chat_id"] != 555.0 || read.header.Get("Mikan-Interaction") != "itx_n" {
		t.Error("the menu does not come by the interaction of the notice")
	}
	if ack := p.wait("POST /api/v1/addon/inbox/ack", 1)[0]; ack.body["upto"] != 80.0 {
		t.Errorf("the ack is %v", ack.body)
	}
}

// Without the optional scope, or with the posts off, a payment goes to the subscriber alone: the
// stub fails the test on a call for the chats.
func TestNoStaffPost(t *testing.T) {
	for name, p := range map[string]*panel{
		"no scope": {scopes: []string{"bot:holder", "bot:notices", "accounts:read"}},
		"off":      {answers: map[string]any{settingPath: parsed(t, `{"values": {"staff_posts": false}, "secrets": {}}`)}},
	} {
		t.Run(name, func(t *testing.T) {
			if p.answers == nil {
				p.answers = map[string]any{}
			}
			p.answers[accountPath] = parsed(t, account)
			startHolder(t, p).give("events", noticeItem(80, paidNotice))
			if got := p.wait(send, 2)[1]; got.body["chat_id"] != 555.0 {
				t.Errorf("the second message goes to %v", got.body["chat_id"])
			}
		})
	}
}

func TestNoticeTexts(t *testing.T) {
	p := startHolder(t, &panel{refuse: map[string]any{send: map[string]any{"ok": false, "error_code": 403, "description": "Forbidden: bot was blocked by the user"}}})
	notices := []struct{ body, want string }{
		{`"type": "user.expired", "vars": {"name": "А"}`, "Подписка «А» закончилась."}, // refused, and passed over
		{`"type": "account.transfer.confirmed", "state": "active", "vars": {"name": "А"}`, "Подписка «А» теперь ваша."},
		{`"type": "account.transfer.confirmed", "vars": {"name": "А"}`, "Подписка «А» отвязана."},
		{`"type": "account.transfer.declined", "state": "active", "vars": {"name": "А"}`, "Подписка «А» осталась у вас."},
		{`"type": "of.a_later_panel", "vars": {}`, ""},
		{`"type": "balance.topup", "vars": {"status": "rejected", "reason": "Нет чека", "amount": {"minor": 100, "currency": "RUB", "exp": 2}}`, "Пополнение на 1.00 RUB отклонено. Нет чека"},
	}
	var want []string
	for i, n := range notices {
		p.give("events", noticeItem(80+i, `{"tg_id": 555, `+n.body+`}`))
		if n.want != "" {
			want = append(want, n.want)
		}
	}
	var got []string
	for _, c := range p.wait(send, len(want)) {
		got = append(got, c.text())
	}
	if !slices.Equal(got, want) {
		t.Errorf("the subscriber reads %q, want %q", got, want)
	}
}

func controlItem(id, kind, body string) string {
	return fmt.Sprintf(`{"id": %q, "lease": "l_%s", "lane": "control", "kind": %q, "deadline_ms": 30000, "body": %s}`, id, id, kind, body)
}

func TestSettings(t *testing.T) {
	p := startHolder(t, &panel{answers: map[string]any{chatsPath: parsed(t, `{"items": []}`)}})
	for _, test := range []struct{ id, kind, body, want string }{
		{"good", "configure", `{"settings": {"welcome": "Привет", "status_url": "https://status.example.com"}}`, ``},
		{"bad", "configure", `{"settings": {"welcome": "` + strings.Repeat("я", welcomeMax+1) + `", "status_url": "http://status.example.com"}}`, `welcome/too_long status_url/not_https`},
		{"check", "check", `{}`, `staff_posts/no_chat`},
	} {
		p.give("control", controlItem(test.id, test.kind, test.body))
		result, _ := p.wait("POST /api/v1/addon/inbox/l_"+test.id, 1)[0].body["result"].(map[string]any)
		var found []string
		problems, _ := result["problems"].([]any)
		for _, problem := range problems {
			problem := problem.(map[string]any)
			found = append(found, fmt.Sprintf("%s/%s", problem["field"], problem["code"]))
		}
		if got := strings.Join(found, " "); got != test.want || result == nil {
			t.Errorf("%s: the problems are %q, want %q", test.id, got, test.want)
		}
	}
}

// The keys of the changes are the SDK's: one made by hand would be of an interaction, and two
// presses in it would make one invoice.
func TestNoKeyByHand(t *testing.T) {
	sources, err := filepath.Glob("*.go")
	if err != nil || len(sources) == 0 {
		t.Fatal("no sources", err)
	}
	for _, name := range sources {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(name, "_test.go") && strings.Contains(string(raw), "Idempotency-Key") {
			t.Errorf("%s makes a key by hand", name)
		}
	}
}
