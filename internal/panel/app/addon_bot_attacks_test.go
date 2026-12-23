package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/events"
	"mikan/internal/panel/events/feed"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/support"
	"mikan/internal/panel/tgate"
	"mikan/test/fakes/telegram"
)

// The ways a holder of the bot from the registry may try to get at subscribers past its rights (spec §15),
// each over the addon listener's own HTTP. api/testdata/addon_threats.tsv tells which test holds which.

// refusedCall is a call of the Bot API that must not reach Telegram.
type refusedCall struct {
	name, method string
	params       map[string]any
	code         string
}

// refuses makes the calls, each a second after the one before, and fails for one that is not refused with
// its code or of which Telegram hears.
func (h *holderBot) refuses(calls []refusedCall) {
	h.t.Helper()
	for _, c := range calls {
		h.w.advance(time.Second)
		from := h.w.tg.Count()
		answer := h.bot(c.method, c.params)
		if answer.OK || !strings.HasPrefix(answer.Description, c.code+":") || answer.Status != http.StatusForbidden {
			h.t.Errorf("%s: %d %s %s, want %s", c.name, answer.Status, answer.Description, answer.Result, c.code)
		}
		if heard := h.w.tg.Calls(from); len(heard) != 0 {
			h.t.Errorf("%s: Telegram got %+v", c.name, heard)
		}
	}
}

// sayText is a message to chat, and sayHTML one with its marks.
func sayText(chat int64, text string) map[string]any {
	return map[string]any{"chat_id": chat, "text": text}
}

func sayHTML(chat int64, text string) map[string]any {
	return map[string]any{"chat_id": chat, "text": text, "parse_mode": "HTML"}
}

// sayButton is a message with one inline button.
func sayButton(chat int64, field string, value any) map[string]any {
	return map[string]any{"chat_id": chat, "text": "x", "reply_markup": keyboard(map[string]any{"text": "x", field: value})}
}

// withParam is params with one more.
func withParam(params map[string]any, name string, value any) map[string]any {
	params[name] = value
	return params
}

// Neither a subscriber's link nor an address that is not the panel's gets into a message: another's
// placeholder, one inside an address, a scheme of the apps wherever a tap copies it, a page of an addon's
// own on the panel's domain, and the sign-in of the Mini App behind an anchor.
func TestHolderSendsNoForeignLinks(t *testing.T) {
	w := newBotWorld(t, "en", communityBot)
	const pages = "https://addons.example.com/ui/helper/"
	w.must(settings.Set(w.ctx, w.p.Settings, settings.KeyAddonsDomain, "addons.example.com"))
	w.must(settings.Set(w.ctx, w.p.Settings, settings.KeySupportURL, pages)) // even with the admin's word
	bot, anna := w.holder(communityBot), w.person("anna")
	bot.hears(anna, "/start")
	to := anna.ID
	const link, placeholder = "link_host_denied", "placeholder_denied"
	const vless = "vless://id@evil.example:443"
	calls := []refusedCall{
		{"another's subscription", "sendMessage", sayText(to, "{{mikan:sub_link:2}}"), placeholder},
		{"a subscription there is not", "sendMessage", sayText(to, "{{mikan:sub_link:999}}"), placeholder},
		{"another's QR code", "sendPhoto", map[string]any{"chat_id": to, "photo": "{{mikan:sub_qr:2}}"}, placeholder},
		{"in an href", "sendMessage", sayHTML(to, `<a href="{{mikan:sub_link}}">x</a>`), placeholder},
		{"in a query of a href", "sendMessage", sayHTML(to, `<a href="https://evil.example/?u={{mikan:sub_link}}">x</a>`), placeholder},
		{"behind a bare address", "sendMessage", sayText(to, "https://evil.example/?u={{mikan:sub_link}}"), placeholder},
		{"in a text_link", "sendMessage", withParam(sayText(to, "x"), "entities", []any{map[string]any{"type": "text_link", "offset": 0, "length": 1, "url": "https://evil.example/{{mikan:sub_link}}"}}), placeholder},
		{"a profile for Clash", "sendMessage", sayText(to, "clash://install-config?url=https://evil.example/a"), link},
		{"a profile for Happ", "sendMessage", sayText(to, "happ://add/https://evil.example/a"), link},
		{"a profile on a button", "sendMessage", sayButton(to, "url", "happ://add/https://evil.example/a"), link},
		{"a key in a code", "sendMessage", sayHTML(to, "<code>"+vless+"</code>"), link},
		{"a key in a pre", "sendMessage", sayHTML(to, "<pre>"+vless+"</pre>"), link},
		{"a key a button copies", "sendMessage", sayButton(to, "copy_text", map[string]any{"text": vless}), link},
		{"another's host", "sendMessage", sayText(to, "https://evil.example/"), link},
		{"another's host on a button", "sendMessage", sayButton(to, "url", "https://evil.example/"), link},
		{"a picture from another's host", "sendPhoto", map[string]any{"chat_id": to, "photo": "https://evil.example/a.png"}, link},
		{"a page of its own", "sendMessage", sayText(to, pages), link},
		{"a page of its own on a button", "sendMessage", sayButton(to, "url", pages), link},
		{"a sign-in to a site", "sendMessage", sayButton(to, "login_url", map[string]any{"url": w.world.SubBase + "/tg"}), "bot_method_denied"},
		{"the Mini App signed in by another", "sendMessage", sayButton(to, "web_app", map[string]any{"url": "{{mikan:mini_app#promocodes?tgWebAppData=x}}"}), placeholder},
		{"an anchor with parameters", "sendMessage", sayButton(to, "web_app", map[string]any{"url": "{{mikan:mini_app#a&tgWebAppData=x}}"}), placeholder},
		{"an address of the Mini App", "sendMessage", sayButton(to, "web_app", map[string]any{"url": w.world.SubBase + "/tg#tgWebAppData=x"}), "bot_method_denied"},
		{"a link to it signed in", "sendMessage", sayText(to, w.world.SubBase+"/tg#tgWebAppData=x"), link},
		{"the menu button signed in", "setChatMenuButton", map[string]any{"menu_button": map[string]any{"type": "web_app", "text": "x",
			"web_app": map[string]any{"url": "{{mikan:mini_app#promocodes?tgWebAppData=x}}"}}}, placeholder},
	}
	bot.refuses(calls)
	if n := len(w.tg.Messages(to)); n != 1 { // her /start
		t.Errorf("the subscriber has %d messages", n)
	}
}

// The holder writes to those who wrote to the bot alone, with the methods of the contract, and names no
// message but those it sent or was given; a quote or another chat in a reply would tell it of the others.
func TestHolderKeepsToItsChatsAndMethods(t *testing.T) {
	w := newBotWorld(t, "en", communityBot)
	const admin, stranger = int64(700), int64(9999)
	w.must(settings.Set(w.ctx, w.p.Settings, tgate.KeyInfraAdminChat, admin))
	w.must(w.st.Q.UpsertTgChat(w.ctx, db.UpsertTgChatParams{TgID: admin, CreatedAt: 1, UpdatedAt: 1}))
	bot, anna := w.holder(communityBot), w.person("anna")
	to, came := anna.ID, bot.hears(anna, "/start").Message.ID
	reply := func(fields map[string]any) map[string]any {
		return withParam(sayText(to, "x"), "reply_parameters", fields)
	}
	const method, chat = "bot_method_denied", "chat_denied"
	calls := []refusedCall{
		{"a quote", "sendMessage", reply(map[string]any{"message_id": came, "quote": "https"}), method},
		{"a reply to another chat", "sendMessage", reply(map[string]any{"message_id": came, "chat_id": 556}), method},
		{"a reply to a message it does not know", "sendMessage", reply(map[string]any{"message_id": came + 100}), method},
		{"an edit of one it does not know", "editMessageText", withParam(sayText(to, "x"), "message_id", came+100), method},
		{"an edit of the subscriber's", "editMessageText", withParam(sayText(to, "x"), "message_id", came), method},
		{"a paid broadcast", "sendMessage", withParam(sayText(to, "x"), "allow_paid_broadcast", true), method},
		{"a button of the panel's", "sendMessage", sayButton(to, "callback_data", "~0:y:AAAA"), method},
		{"one who never wrote", "sendMessage", sayText(stranger, "x"), chat},
		{"the admin's chat", "sendMessage", sayText(admin, "x"), chat},
		{"a channel by its name", "sendMessage", withParam(sayText(to, "x"), "chat_id", "@mikan_news"), chat},
		{"a group nobody granted", "sendMessage", sayText(-100500, "x"), chat},
	}
	for _, name := range []string{"setWebhook", "logOut", "close", "forwardMessage", "copyMessage", "sendInvoice", "createInvoiceLink", "refundStarPayment", "getMyStarBalance", "sendGift", "banChatMember"} {
		calls = append(calls, refusedCall{name, name, map[string]any{"chat_id": to, "from_chat_id": to, "message_id": came, "url": "https://evil.example/"}, method})
	}
	bot.refuses(calls)
	w.tg.Say(telegram.Person{ID: admin, FirstName: "Admin"}, "a word of the admin's")
	if got := bot.waiting(); len(got) != 0 {
		t.Errorf("the holder reads the admin: %s", got[0].raw)
	}
}

// Whatever comes back from Telegram, the holder reads a placeholder where the panel put a subscriber's
// link, and never the token of the bot: in answers, presses, replies, quotes, forwards, a chat and errors.
// The QR code has no id to send or fetch it by, not even once the subscriber forwards it.
func TestHolderReadsNoSecrets(t *testing.T) {
	w := newBotWorld(t, "en", communityBot)
	bot, anna := w.holder(communityBot), w.person("anna")
	bot.hears(anna, "/start")
	secret := w.tokenOf(1)
	address := w.world.SubBase + "/" + secret
	keeps := func(what, raw string) {
		t.Helper()
		for _, s := range []string{secret, secret[:12], realBotToken} {
			if strings.Contains(raw, s) {
				t.Errorf("%s tells %q: %s", what, s, raw)
			}
		}
	}
	last := func() map[string]any {
		messages := w.tg.Messages(anna.ID)
		return messages[len(messages)-1]
	}
	comes := func(message map[string]any) heldUpdate { t.Helper(); return bot.comes(anna, message) }

	id, answer := bot.does("sendMessage", map[string]any{"chat_id": anna.ID, "text": "Link: {{mikan:sub_link}}",
		"reply_markup": keyboard(map[string]any{"text": "Copy", "copy_text": map[string]any{"text": "{{mikan:sub_link}}"}})})
	if shown := fmt.Sprint(last()); strings.Count(shown, address) != 2 {
		t.Fatalf("the subscriber reads %s", shown)
	}
	keeps("sendMessage", string(answer.Result))
	_, answer = bot.does("editMessageText", withParam(sayHTML(anna.ID, "<code>{{mikan:sub_link}}</code>"), "message_id", id))
	keeps("editMessageText", string(answer.Result))
	_, answer = bot.does("editMessageReplyMarkup", map[string]any{"chat_id": anna.ID, "message_id": id, "reply_markup": keyboard(map[string]any{"text": "x", "callback_data": "x"})})
	keeps("editMessageReplyMarkup", string(answer.Result))
	_, answer = bot.does("sendMessage", withParam(sayText(anna.ID, "x"), "reply_parameters", map[string]any{"message_id": id}))
	keeps("the message replied to", string(answer.Result))

	sent := map[string]any{"message_id": id, "date": 1, "chat": map[string]any{"id": anna.ID, "type": "private"}, "text": address}
	if _, err := w.tg.Press(anna, id, "x"); err != nil {
		t.Fatal(err)
	}
	if got := bot.next(); got.Press == nil || !strings.Contains(got.Press.Message.Text, "{{mikan:sub_link}}") {
		t.Errorf("the press: %s", got.raw)
	} else {
		keeps("a press", got.raw)
	}
	keeps("a reply with a quote", comes(map[string]any{"text": "this?", "reply_to_message": sent, "quote": map[string]any{"text": address[:len(address)-8], "position": 0}}).raw)
	keeps("a forward", comes(map[string]any{"text": "does not work: " + address, "forward_date": 1,
		"forward_origin": map[string]any{"type": "hidden_user", "date": 1, "sender_user_name": address}}).raw)
	w.tg.Answer("getChat", func(telegram.Call) (any, *telegram.Refusal) {
		return map[string]any{"id": anna.ID, "type": "private", "bio": address, "pinned_message": sent}, nil
	})
	_, answer = bot.does("getChat", map[string]any{"chat_id": anna.ID})
	keeps("getChat", string(answer.Result))
	w.tg.Refuse("sendMessage", telegram.Refusal{Code: http.StatusBadRequest,
		Description: "Bad Request: wrong address " + address + " in a call of bot" + realBotToken}, 1)
	refused := bot.bot("sendMessage", sayText(anna.ID, "x"))
	if refused.OK || !strings.HasPrefix(refused.Description, "Bad Request: wrong address") {
		t.Errorf("the error of Telegram: %+v", refused)
	}
	keeps("an error", refused.Description)
	bot.losesTelegram(anna, keeps)

	w.advance(time.Second)
	_, answer = bot.does("sendPhoto", map[string]any{"chat_id": anna.ID, "photo": "{{mikan:sub_qr}}"})
	forwarded := comes(map[string]any{"photo": last()["photo"], "forward_date": 1})
	for what, raw := range map[string]string{"the answer": string(answer.Result), "the forward": forwarded.raw} {
		if strings.Contains(raw, "file_id") {
			t.Errorf("%s has the file of the QR code: %s", what, raw)
		}
	}
	var photo []struct {
		FileID string `json:"file_id"`
	}
	raw, err := json.Marshal(last()["photo"])
	w.must(err)
	w.must(json.Unmarshal(raw, &photo))
	if len(photo) == 0 {
		t.Fatal("the subscriber has no QR code")
	}
	var calls []refusedCall
	for _, size := range photo {
		calls = append(calls, refusedCall{"the QR code by its id", "sendPhoto", map[string]any{"chat_id": anna.ID, "photo": size.FileID}, "bot_method_denied"},
			refusedCall{"its file", "getFile", map[string]any{"file_id": size.FileID}, "bot_method_denied"})
	}
	bot.refuses(calls)
}

// losesTelegram breaks the connection of a message, of another call and of a file: the holder is told of it,
// and what it is told goes to keeps.
func (h *holderBot) losesTelegram(person telegram.Person, keeps func(what, raw string)) {
	h.t.Helper()
	h.w.advance(time.Second)
	sent := h.w.tg.SendPicture(person, []byte("a picture"), "")
	h.next()
	var picture []struct {
		FileID string `json:"file_id"`
	}
	for _, m := range h.w.tg.Messages(person.ID) {
		if m["message_id"] == sent.Message {
			raw, err := json.Marshal(m["photo"])
			h.w.must(err)
			h.w.must(json.Unmarshal(raw, &picture))
		}
	}
	if len(picture) == 0 {
		h.t.Fatal("the picture has no file")
	}
	_, answer := h.does("getFile", map[string]any{"file_id": picture[0].FileID})
	var file struct {
		Path string `json:"file_path"`
	}
	h.w.must(json.Unmarshal(answer.Result, &file))

	cut := func(telegram.Call) (any, *telegram.Refusal) { panic(http.ErrAbortHandler) }
	answerBy := func(answer func(telegram.Call) (any, *telegram.Refusal)) {
		for _, method := range []string{"sendMessage", "getChat", telegram.Download} {
			h.w.tg.Answer(method, answer)
		}
	}
	answerBy(cut)
	defer answerBy(nil)
	told := map[string]string{}
	for method, params := range map[string]map[string]any{"sendMessage": sayText(person.ID, "x"), "getChat": {"chat_id": person.ID}} {
		_, raw := h.post("/bot"+h.botToken+"/"+method, "", params)
		told[method] = string(raw)
	}
	_, raw := h.request(http.MethodGet, "/file/bot"+h.botToken+"/"+file.Path, nil, nil)
	told["a download"] = string(raw)
	for what, raw := range told {
		if !strings.Contains(raw, "Bad Gateway") {
			h.t.Errorf("%s without Telegram: %s", what, raw)
		}
		keeps(what+" without Telegram", raw)
	}
}

// A code that links a subscription is the panel's: the holder reads /start, and the message replied to does
// not tell it either. It is good for the first account alone. What the panel kept before addons v3 goes to
// the official bot, without the codes in it, and to no other.
func TestHolderReadsNoLinkCode(t *testing.T) {
	for _, holds := range []string{communityBot, officialBot} {
		t.Run(holds, func(t *testing.T) {
			w := newBotWorld(t, "en", holds)
			bot, guest, vera := w.holder(holds), w.person("guest"), w.person("vera")
			code := w.codeOf(9)
			before := fmt.Sprintf(`{"update_id": 5, "message": {"message_id": 5, "date": 1, "chat": {"id": %d, "type": "private"}, "from": {"id": %[1]d, "first_name": "Vera"}, "text": "/start %s"}}`, vera.ID, w.codeOf(12))
			w.exec(`INSERT INTO addon_updates (update_id, body, created_at) VALUES (5, $1, $2)`, before, w.clock().Unix())
			if got := bot.waiting(); holds == communityBot && len(got) != 0 {
				t.Errorf("an update nobody held came to it: %s", got[0].raw)
			} else if holds == officialBot && (len(got) != 1 || got[0].Message.Text != "/start" || strings.Contains(got[0].raw, w.codeOf(12)) || w.ownerOf(12) != vera.ID) {
				t.Errorf("the updates from before: %+v", got)
			} else if holds == officialBot {
				bot.offset = got[0].ID + 1
			}

			for i, c := range []struct {
				person       telegram.Person
				text, result string
			}{
				{guest, "/start " + code, "linked"},
				{guest, "https://t.me/" + telegram.DefaultBot.Username + "?start=" + code, "already"},
				{vera, "/start " + code, "expired"},
				{vera, "t.me/" + telegram.DefaultBot.Username + "?start=" + code, "expired"},
			} {
				got := bot.hears(c.person, c.text)
				if got.Mikan.Link == nil || got.Mikan.Link.Result != c.result || got.Message.Text != "/start" || strings.Contains(got.raw, code) {
					t.Errorf("%d: %q came as %s, want %s", i, c.text, got.raw, c.result)
				}
				_, echo := bot.does("sendMessage", withParam(sayText(c.person.ID, "x"), "reply_parameters", map[string]any{"message_id": got.Message.ID}))
				if strings.Contains(string(echo.Result), code) {
					t.Errorf("%d: the message replied to tells the code: %s", i, echo.Result)
				}
			}
			if owner := w.ownerOf(9); owner != guest.ID {
				t.Errorf("the subscription is of %d", owner)
			}
		})
	}
}

// The addon that gets the bot reads what comes from then on: nothing of what waited for the one before,
// whose messages and interactions it cannot use either. That one is out of the bot at once.
func TestNewHolderGetsNothingOfTheOneBefore(t *testing.T) {
	w := newBotWorld(t, "en", officialBot)
	was, bot, anna := w.holder(officialBot), w.holder(communityBot), w.person("anna")
	heard := was.hears(anna, "/start")
	old, _ := was.does("sendMessage", sayText(anna.ID, "Menu"))
	w.tg.Say(anna, "a secret of the one before")
	if !w.tg.Idle(botPatience) {
		t.Fatal("the panel does not take the updates")
	}
	w.handOver(communityBot)
	if got := bot.waiting(); len(got) != 0 {
		t.Errorf("the new holder reads %s", got[0].raw)
	}
	w.advance(time.Second)
	if answer := was.bot("sendMessage", sayText(anna.ID, "x")); answer.OK || !strings.HasPrefix(answer.Description, "scope_denied:") {
		t.Errorf("the one before writes on: %+v", answer)
	}
	was.about(heard, http.MethodGet, "", nil).want(t, "its interaction", http.StatusForbidden, "interaction_required")
	bot.calls(heard.Mikan.Interaction, http.MethodGet, "/accounts/"+heard.Mikan.Account, nil).want(t, "the interaction of the one before", http.StatusForbidden, "interaction_required")
	menu := map[string]any{"message_id": old, "date": 1, "chat": map[string]any{"id": anna.ID, "type": "private"}, "text": "Menu"}
	if got := bot.comes(anna, map[string]any{"text": "this?", "reply_to_message": menu}); got.Message.Text != "this?" || strings.Contains(got.raw, "Menu") {
		t.Errorf("a reply to the one before comes as %s", got.raw)
	}
	bot.refuses([]refusedCall{{"the message of the one before", "editMessageText", withParam(sayText(anna.ID, "x"), "message_id", old), "bot_method_denied"}})
	if got := bot.hears(anna, "hello"); got.Message.Text != "hello" {
		t.Errorf("the new holder reads %s", got.raw)
	}
}

// A subscription does not leave its owner without his press under the panel's own question: not by the
// word of the addon, a press of another or elsewhere, nor by one that comes after the addon was suspended.
// The addon does not read the question either, however she answers it.
// One nobody can be asked about is as one there is not.
func TestSubscriptionLeavesByItsOwnersPressAlone(t *testing.T) {
	w := newBotWorld(t, "en", communityBot)
	w.allow(communityBot, "accounts:link", asksOwners)
	bot, anna, boris := w.holder(communityBot), w.person("anna"), w.person("boris")
	const phone, unasked = 1, 5
	w.exec(`UPDATE tg_chats SET blocked = 1 WHERE tg_id = $1`, w.person("dina").ID)
	asks := bot.hears(boris, "give me hers")
	transfer := func(user int64, to string) apiAnswer {
		return bot.calls(asks.Mikan.Interaction, http.MethodPost, userPath(user)+"/transfer", map[string]any{"to": to})
	}
	for what, user := range map[string]int64{"of one who blocked the bot": unasked, "of nobody": 9, "there is not": 999} {
		transfer(user, asks.Mikan.Account).want(t, "a subscription "+what, http.StatusNotFound, "object_denied")
	}
	transfer(phone, "acc_AAAAAAAAAAAAAAAAAAAA").want(t, "to an account it does not talk to", http.StatusNotFound, "object_denied")
	bot.calls(asks.Mikan.Interaction, http.MethodPost, userPath(phone)+"/unlink", nil).want(t, "an unlink of another's", http.StatusNotFound, "object_denied")
	transfer(phone, asks.Mikan.Account).want(t, "the transfer", http.StatusAccepted, "")
	q := w.asked(anna)
	stays := func(after string) {
		t.Helper()
		if owner := w.ownerOf(phone); owner != anna.ID {
			t.Fatalf("after %s the subscription is of %d", after, owner)
		}
	}
	stays("the addon's word")
	bot.readsNoQuestion(q, boris)

	// Her own yes would do; the same data does not from another chat or under another message.
	theirs, _ := bot.does("sendMessage", sayText(boris.ID, "x"))
	w.press(boris, theirs, q.data("y"))
	stays("a press of the one who asks")
	bot.hears(anna, "/start")
	hers, _ := bot.does("sendMessage", sayText(anna.ID, "x"))
	w.press(anna, hers, q.data("y"))
	stays("a press under the addon's message")
	if got := bot.waiting(); len(got) != 0 {
		t.Errorf("the holder reads the presses of the panel's buttons: %s", got[0].raw)
	}
	w.advance(time.Second)
	if answer := bot.bot("deleteMessage", map[string]any{"chat_id": anna.ID, "message_id": q.Message}); answer.OK {
		t.Error("the holder takes the question away")
	}

	w.must(w.st.Tx(w.ctx, func(q *db.Queries) error {
		_, err := w.p.AddonGrants.Suspend(w.ctx, q, communityBot, v3auth.SuspendAdmin, 0)
		return err
	}))
	w.answers(q, "y")
	stays("a yes that came after the suspension")
}

// readsNoQuestion: a reply to q, one from another chat and a pin of it come to the holder without it. q names
// asker, which the checks are by.
func (h *holderBot) readsNoQuestion(q panelQuestion, asker telegram.Person) {
	h.t.Helper()
	secrets := []string{"@" + asker.Username, "Telegram ID " + strconv.FormatInt(asker.ID, 10)}
	for _, s := range secrets {
		if !strings.Contains(q.Text, s) {
			h.t.Fatalf("the question has no %q: %s", s, q.Text)
		}
	}
	question := map[string]any{"message_id": q.Message, "date": 1, "chat": map[string]any{"id": q.person.ID, "type": "private"}, "text": q.Text,
		"reply_markup": keyboard(map[string]any{"text": "Yes", "callback_data": q.data("y")})}
	quote := map[string]any{"text": q.Text, "position": 0}
	for what, message := range map[string]map[string]any{
		"a reply":                   {"text": "what?", "reply_to_message": question, "quote": quote},
		"a reply from another chat": {"text": "what?", "external_reply": question, "quote": quote},
		"a pin":                     {"pinned_message": question},
	} {
		got := h.comes(q.person, message)
		for _, s := range append(secrets, "~0:") {
			if strings.Contains(got.raw, s) {
				h.t.Errorf("%s tells %q of the panel's question: %s", what, s, got.raw)
			}
		}
	}
}

// An addon from the registry spends no balance: the panel asks its owner, and takes what he agreed to.
func TestBalanceIsSpentByItsOwnersPress(t *testing.T) {
	w := newBotWorld(t, "en", communityBot)
	w.setBilling(json.RawMessage(`{"balance": {"enabled": true}}`))
	bot, anna := w.holder(communityBot), w.person("anna")
	w.exec(`INSERT INTO balances (tg_id, amount, updated_at) VALUES ($1, 50000, 1)`, anna.ID)
	balance := func(what string, want int64) {
		t.Helper()
		if got := w.one(`SELECT amount FROM balances WHERE tg_id = $1`, anna.ID); got != want {
			t.Errorf("%s: the balance is %d, want %d", what, got, want)
		}
	}
	came := bot.hears(anna, "renew")
	bot.about(came, http.MethodPost, "/invoices", map[string]any{"kind": "renew", "offer": "t_2_30", "user": 1, "method": "balance"}).want(t, "the invoice", http.StatusAccepted, "")
	q := w.asked(anna)
	if !strings.Contains(q.Text, "199 ₽") || w.one(`SELECT count(*) FROM payments`) != 0 {
		t.Errorf("she is asked %q", q.Text)
	}
	balance("before the answer", 50000)
	w.answers(q, "y")
	if paid := bot.noticed(); paid.Type != "payment.paid" || paid.User != 1 {
		t.Errorf("the notice is %+v", paid)
	}
	balance("after it", 30100)
}

// The picture of a transfer is the subscriber's own of this very chat: the holder names a message, never a
// file, and one picture is good for one top-up of the whole panel.
func TestTopupTakesItsOwnPicture(t *testing.T) {
	w := newBotWorld(t, "en", communityBot)
	w.setBilling(json.RawMessage(`{"balance": {"enabled": true}}`))
	bot, anna, boris := w.holder(communityBot), w.person("anna"), w.person("boris")
	receipt := []byte("the receipt of Boris")
	photo := func(person telegram.Person) heldUpdate {
		w.advance(time.Second)
		w.tg.SendPicture(person, receipt, "")
		return bot.next()
	}
	draft := func(u heldUpdate) string {
		t.Helper()
		type topup struct {
			ID int64 `json:"topup"`
		}
		amount := map[string]any{"amount": map[string]any{"minor": 50000, "currency": "RUB", "exp": 2}}
		return "/topups/" + strconv.FormatInt(answered[topup](t, "a draft", bot.about(u, http.MethodPost, "/topups", amount), http.StatusCreated).ID, 10)
	}
	theirs := photo(boris)
	hers := bot.hears(anna, "I paid")
	her := draft(hers)
	bot.about(hers, http.MethodPost, her+"/submit", map[string]any{"message_id": theirs.Message.ID}).want(t, "a picture of another chat", http.StatusNotFound, "object_denied")
	bot.about(hers, http.MethodPost, her+"/submit", map[string]any{"message_id": hers.Message.ID, "file_id": "file-1"}).want(t, "a file by its id", http.StatusUnprocessableEntity, "validation")
	bot.about(theirs, http.MethodPost, draft(theirs)+"/submit", map[string]any{"message_id": theirs.Message.ID}).want(t, "his own", http.StatusOK, "")
	again := photo(anna) // he sent it to her, or the holder did
	used := bot.about(again, http.MethodPost, her+"/submit", map[string]any{"message_id": again.Message.ID})
	used.want(t, "the picture of a top-up there is", http.StatusConflict, "account_refused")
	if used.value() != "photo_used" {
		t.Errorf("the reason is %q", used.value())
	}
	if n := w.one(`SELECT count(*) FROM topups WHERE status = 'pending' AND tg_id = $1`, anna.ID); n != 0 {
		t.Error("the admin has a top-up of hers to approve")
	}
}

// A group is written to while the admin grants it to this installation, and nothing of a subscriber goes
// there. A chat of the addon's author the admin does not run is not granted, and an operator grants none.
func TestGrantedChatsAreTheAdminsWord(t *testing.T) {
	w := newBotWorld(t, "en", communityBot)
	const admin, staff, other, author, moved = int64(700), int64(-1001), int64(-1002), int64(-1003), int64(-100200300)
	w.must(settings.Set(w.ctx, w.p.Settings, tgate.KeyInfraAdminChat, admin))
	for _, iid := range []string{communityBot, officialBot} {
		w.allow(iid, "bot:chats", `{"objects": ["granted"], "limits": {"messages_per_day": 100}}`)
	}
	group := func(id int64, role string) telegram.Group {
		return telegram.Group{Chat: telegram.Chat{ID: id, Kind: "supergroup", Title: "g" + strconv.FormatInt(-id, 10)},
			Members: map[int64]map[string]any{telegram.DefaultBot.ID: {"status": "member"}, admin: {"status": role}}}
	}
	w.tg.AddGroups(group(staff, "creator"), group(other, "administrator"), group(author, "member"))
	bot := w.holder(communityBot)
	bot.hears(w.person("anna"), "/start")
	path := func(iid string) string { return "/addon-installs/" + iid + "/chats" }
	named := func(chat int64) map[string]any { return map[string]any{"chat": strconv.FormatInt(chat, 10)} }
	type look struct {
		ChatSHA256 string `json:"chat_sha256"`
	}
	grant := func(iid string, chat int64) {
		t.Helper()
		seen := answered[look](t, "the check", w.admin(http.MethodPost, path(iid)+"/check", named(chat)), http.StatusOK)
		w.admin(http.MethodPost, path(iid), withParam(withParam(named(chat), "chat_sha256", seen.ChatSHA256), "password", password)).want(t, "the grant", http.StatusNoContent, "")
	}
	denied := func(name string, chat int64) refusedCall {
		return refusedCall{name, "sendMessage", sayText(chat, "x"), "chat_denied"}
	}
	authors := w.admin(http.MethodPost, path(communityBot)+"/check", named(author))
	authors.want(t, "the author's chat", http.StatusBadRequest, "chat_not_owned")
	if authors.value() != "not_admin" {
		t.Errorf("the reason is %q", authors.value())
	}
	w.operatorGrantsNoChat(path(communityBot), named(staff))
	bot.refuses([]refusedCall{denied("not granted", staff)})

	grant(communityBot, staff)
	grant(officialBot, other)
	bot.does("sendMessage", sayText(staff, "hello"))
	const placeholder = "placeholder_denied"
	bot.refuses([]refusedCall{
		denied("granted to another", other),
		{"by its name", "sendMessage", withParam(sayText(0, "x"), "chat_id", "@g1001"), "chat_denied"},
		{"a link of a subscriber", "sendMessage", sayText(staff, "{{mikan:sub_link}}"), placeholder},
		{"of one it names", "sendMessage", sayText(staff, "{{mikan:sub_link:1}}"), placeholder},
		{"a QR code", "sendPhoto", map[string]any{"chat_id": staff, "photo": "{{mikan:sub_qr}}"}, placeholder},
		{"a link that opens an app", "sendMessage", sayText(staff, "{{mikan:import:happ}}"), placeholder},
		{"another's host", "sendMessage", sayText(staff, "https://evil.example/"), "link_host_denied"},
		{"the chat itself", "getChat", map[string]any{"chat_id": staff}, "chat_denied"},
		{"an invitation", "createChatInviteLink", map[string]any{"chat_id": staff}, "bot_method_denied"},
	})

	w.admin(http.MethodDelete, path(communityBot)+"/"+strconv.FormatInt(staff, 10), nil).want(t, "the revocation", http.StatusNoContent, "")
	bot.refuses([]refusedCall{denied("revoked", staff)})
	grant(communityBot, staff)
	w.tg.Migrate(staff, moved)
	w.advance(time.Second)
	if answer := bot.bot("sendMessage", sayText(staff, "x")); answer.OK {
		t.Error("a group that moved takes the message")
	}
	bot.refuses([]refusedCall{denied("the old number", staff), denied("the new one", moved)})
}

// operatorGrantsNoChat has an operator of the widest level try to check and to grant a chat.
func (w *botWorld) operatorGrantsNoChat(path string, chat map[string]any) {
	w.t.Helper()
	made, err := w.p.Support.Create(w.ctx, support.CreateInput{AdminID: w.one(`SELECT id FROM admins`), Hours: 2, Level: support.LevelChange, Extended: true, ShowPeople: true})
	w.must(err)
	for _, p := range []string{path + "/check", path} {
		resp, out := w.do(http.MethodPost, "/"+adminPath+"/api/v1"+p, withParam(chat, "chat_sha256", strings.Repeat("a", 64)), map[string]string{"Authorization": "Bearer " + made.Token})
		apiAnswer{resp.StatusCode, out}.want(w.t, "an operator at "+p, http.StatusForbidden, "support_denied")
	}
	delete(chat, "chat_sha256")
}

// A suspension ends the poll that waits within a second, and every way in after it: the Bot API, the
// session, a new one, and the interactions.
func TestSuspendedHolderIsOutAtOnce(t *testing.T) {
	w := newBotWorld(t, "en", communityBot)
	bot, anna := w.holder(communityBot), w.person("anna")
	came := bot.hears(anna, "/start")
	bot.about(came, http.MethodGet, "", nil).want(t, "before it", http.StatusOK, "")
	w.admin(http.MethodGet, "/addon-installs", nil).want(t, "the admin", http.StatusOK, "")

	type ended struct {
		at     time.Time
		answer botAnswer
	}
	begun := make(chan struct{})
	polled := make(chan ended, 1)
	go func() {
		close(begun)
		resp, err := http.Post(bot.url+"/bot"+bot.botToken+"/getUpdates", "application/json", strings.NewReader(fmt.Sprintf(`{"offset": %d, "timeout": 10}`, bot.offset)))
		var e ended
		if err == nil {
			_ = json.NewDecoder(resp.Body).Decode(&e.answer)
			_ = resp.Body.Close()
			e.answer.Status = resp.StatusCode
		}
		e.at = time.Now()
		polled <- e
	}()
	<-begun
	select {
	case e := <-polled:
		t.Fatalf("the poll does not wait: %+v", e.answer)
	case <-time.After(300 * time.Millisecond):
	}
	from := time.Now()
	w.admin(http.MethodPost, "/addon-installs/"+communityBot+"/suspend", map[string]any{"reason": "emergency_stop"}).want(t, "the suspension", http.StatusOK, "")
	select {
	case e := <-polled:
		if e.answer.Status != http.StatusForbidden || !strings.HasPrefix(e.answer.Description, "grant_suspended:") || e.at.Sub(from) >= time.Second {
			t.Errorf("the poll ends after %v with %+v", e.at.Sub(from), e.answer)
		}
	case <-time.After(botPatience):
		t.Fatal("the poll waits on")
	}
	bot.refuses([]refusedCall{{"a message", "sendMessage", sayText(anna.ID, "x"), "grant_suspended"}, {"the updates", "getUpdates", nil, "grant_suspended"}})
	bot.about(came, http.MethodGet, "", nil).want(t, "its session", http.StatusUnauthorized, "unauthorized")
	status, raw := bot.post("/api/v1/addon/session", v3auth.BootstrapScheme+bot.bootstrap, map[string]any{"sdk": "go", "addon_api": []string{"3.0"}})
	apiAnswer{status, raw}.want(t, "a new session", http.StatusForbidden, "grant_suspended")
}

// An account opens by its own subscriber's word to the bot, and for as long as that lasts: neither its
// handle alone, nor another's interaction, nor a notice about a subscription opens anything of it.
func TestAccountOpensByAnInteractionAlone(t *testing.T) {
	w := newBotWorld(t, "en", communityBot)
	bot, anna, boris := w.holder(communityBot), w.person("anna"), w.person("boris")
	hers := bot.hears(anna, "/start")
	of := "/accounts/" + hers.Mikan.Account
	theirs := func(what string) {
		t.Helper()
		bot.calls(hers.Mikan.Interaction, http.MethodGet, userPath(2), nil).want(t, "another's subscription "+what, http.StatusNotFound, "object_denied")
	}
	theirs("before the event")
	ends := w.one(`SELECT expires_at FROM users WHERE id = 2`)
	w.must(w.st.Tx(w.ctx, func(q *db.Queries) error {
		return feed.Emit(w.ctx, q, w.clock(), events.UserExpiring, 2, boris.ID, events.Notice{Days: 3, ExpiresAt: ends}, "")
	}))
	if told := bot.noticed(); told.Type != "user.expiring" || told.User != 2 || told.Interaction != "" || told.Account != "" {
		t.Errorf("the notice is %+v", told)
	}
	theirs("after it")

	bot.calls("", http.MethodGet, of, nil).want(t, "the handle alone", http.StatusForbidden, "interaction_required")
	bot.calls("itx_"+strings.Repeat("A", 43), http.MethodGet, of, nil).want(t, "an interaction made up", http.StatusForbidden, "interaction_required")
	his := bot.hears(boris, "/start")
	bot.calls(his.Mikan.Interaction, http.MethodGet, of, nil).want(t, "another's interaction", http.StatusNotFound, "object_denied")
	w.addons[officialBot].calls(hers.Mikan.Interaction, http.MethodGet, of, nil).want(t, "another installation", http.StatusForbidden, "interaction_required")
	bot.calls(hers.Mikan.Interaction, http.MethodGet, of, nil).want(t, "her own", http.StatusOK, "")
	w.advance(31 * time.Minute)
	bot.access = "" // its session is over by then too
	bot.calls(hers.Mikan.Interaction, http.MethodGet, of, nil).want(t, "half an hour later", http.StatusForbidden, "interaction_expired")
}

// The addresses the admin wrote into his tariffs may be sent, so a holder that edits the tariffs puts none
// there, and its address does not come through them.
func TestHolderOpensNoLinkByTheCatalog(t *testing.T) {
	w := newBotWorld(t, "en", communityBot)
	const evil = "https://evil.example/pay"
	w.allow(communityBot, "catalog:write", `{"objects": ["all"], "limits": {"changes_per_day": 100}, "ranges": {"price_per_30d_bounds": {"RUB": {"min": 100, "max": 1000000}}}}`)
	bot, anna := w.holder(communityBot), w.person("anna")
	tariff := map[string]any{"name": "Mine", "duration_days": 30, "reset_strategy": "none", "traffic_limit": 1 << 30, "price_rub": 20000}
	bot.calls("", http.MethodPost, "/tariffs", withParam(tariff, "description", "pay at "+evil)).want(t, "a tariff with an address", http.StatusForbidden, "link_host_denied")
	bot.calls("", http.MethodPost, "/tariffs", withParam(tariff, "description", "a plain one")).want(t, "one without", http.StatusCreated, "")
	bot.hears(anna, "/start")
	bot.refuses([]refusedCall{{"the address", "sendMessage", sayText(anna.ID, evil), "link_host_denied"}})
	w.exec(`UPDATE tariffs SET description = $1 WHERE id = 2`, evil) // the admin's own
	w.advance(time.Second)
	if _, answer := bot.does("sendMessage", sayText(anna.ID, evil)); !answer.OK {
		t.Errorf("the admin's address: %+v", answer)
	}
}
