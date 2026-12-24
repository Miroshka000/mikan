package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"mikan/internal/tgapi"
)

const testToken = "123:test-token"

var anna = Person{ID: 555, FirstName: "Anna", Username: "anna"}

// world is a fake with the panel's client on it and a clock the test moves.
type world struct {
	*Server
	t   *testing.T
	c   *tgapi.Client
	url string
	now time.Time
}

func start(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, now: time.Unix(1_800_000_000, 0)}
	w.Server = New(Config{Token: testToken, Now: func() time.Time { return w.now }})
	srv := httptest.NewServer(w.Server)
	t.Cleanup(srv.Close)
	w.url = srv.URL
	w.c = tgapi.NewClient(srv.URL, testToken, nil)
	return w
}

// call calls a method with JSON parameters and returns the whole answer.
func (w *world) call(method, params string) map[string]any {
	w.t.Helper()
	return w.post(method, "application/json", strings.NewReader(params))
}

func (w *world) post(method, contentType string, body io.Reader) map[string]any {
	w.t.Helper()
	resp, err := http.Post(w.url+"/bot"+testToken+"/"+method, contentType, body)
	if err != nil {
		w.t.Fatal(err)
	}
	defer resp.Body.Close()
	var answer map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&answer); err != nil {
		w.t.Fatal(err)
	}
	if ok, _ := answer["ok"].(bool); ok != (resp.StatusCode == http.StatusOK) {
		w.t.Fatalf("%s: HTTP %d with %v", method, resp.StatusCode, answer)
	}
	return answer
}

// result is the message of an answer that is ok.
func (w *world) result(method, params string) map[string]any {
	w.t.Helper()
	answer := w.call(method, params)
	m, ok := answer["result"].(map[string]any)
	if !ok {
		w.t.Fatalf("%s %s: %v", method, params, answer)
	}
	return m
}

// refused fails unless err is Telegram's refusal with code and a description that has want.
func refused(t *testing.T, err error, code int, want string) {
	t.Helper()
	var ae *tgapi.APIError
	if !errors.As(err, &ae) || ae.Code != code || !strings.Contains(ae.Description, want) {
		t.Fatalf("got %v, want %d %s", err, code, want)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Updates come until an offset confirms them, and a poll waits for the next one.
func TestUpdatesUntilConfirmed(t *testing.T) {
	w := start(t)
	ctx := context.Background()
	first := w.Say(anna, "/start abc")
	second := w.Say(anna, "hi")
	for range 2 {
		ups, err := w.c.Updates(ctx, 0)
		if err != nil || len(ups) != 2 || ups[0].UpdateID != first.Update || ups[1].Message.Text != "hi" {
			t.Fatalf("not confirmed, handed out again: %+v %v", ups, err)
		}
		if e := ups[0].Message.Entities; len(e) != 1 || e[0].Type != "bot_command" || e[0].Length != 6 {
			t.Fatalf("a command's entity: %+v", e)
		}
	}
	if w.Idle(0) {
		t.Fatal("done with updates it did not confirm")
	}
	ups, err := w.c.Updates(ctx, first.Update+1)
	if err != nil || len(ups) != 1 || ups[0].UpdateID != second.Update {
		t.Fatalf("after the first: %+v %v", ups, err)
	}
	if w.Idle(0) {
		t.Fatal("the offset confirms the updates before it alone")
	}
	got := make(chan []tgapi.Update, 1)
	go func() {
		ups, _ := w.c.Updates(ctx, second.Update+1)
		got <- ups
	}()
	w.wait(time.Second, func() bool { return len(w.offsets) == 4 })
	w.Say(anna, "later")
	if ups := <-got; len(ups) != 1 || ups[0].Message.Text != "later" {
		t.Fatalf("the poll did not wake: %+v", ups)
	}
	if o := w.Offsets(); len(o) != 4 || o[3] != second.Update+1 {
		t.Fatalf("offsets: %v", o)
	}
	if ups, err := w.c.Updates(ctx, w.lastUpdate+1); err != nil || len(ups) != 0 || !w.Idle(0) {
		t.Fatalf("nothing new: %+v %v", ups, err)
	}
	if n := w.Count(); n != 0 {
		t.Fatalf("polls are in the journal: %d", n)
	}
}

// An update of the test's own: a tgapi.Update without what Telegram leaves out, its message
// numbered, and the message of a pressed button as the fake knows it.
func TestPush(t *testing.T) {
	w := start(t)
	sent, err := w.Push(tgapi.Update{Message: &tgapi.Message{From: &tgapi.User{ID: 7}, Chat: tgapi.Chat{ID: 7, Type: "private"}, Text: "x"}})
	if err != nil || sent.Message == 0 {
		t.Fatalf("%+v %v", sent, err)
	}
	ups, err := w.c.Updates(context.Background(), 0)
	must(t, err)
	if len(ups) != 1 || strings.Contains(string(ups[0].Raw), "null") || !strings.Contains(string(ups[0].Raw), `"date":1800000000`) {
		t.Fatalf("raw: %s", ups[0].Raw)
	}
	m, err := w.c.Send(context.Background(), 7, "menu", nil, false)
	must(t, err)
	if _, err := w.Push(map[string]any{"callback_query": map[string]any{"id": "q", "from": map[string]any{"id": 7}, "data": "x",
		"message": map[string]any{"message_id": m.MessageID, "chat": map[string]any{"id": 7}}}}); err != nil {
		t.Fatal(err)
	}
	ups, err = w.c.Updates(context.Background(), sent.Update+1)
	if err != nil || len(ups) != 1 || ups[0].CallbackQuery.Message.Text != "menu" {
		t.Fatalf("the pressed message: %+v %v", ups, err)
	}
	if _, err := w.Push("text"); err == nil {
		t.Fatal("an update that is no object")
	}
}

// What a message becomes at Telegram: the text without its tags, entities in UTF-16, the
// message it replies to; a text that does not parse is refused in Telegram's words.
func TestSentMessage(t *testing.T) {
	w := start(t)
	asked := w.Say(anna, "/start code")
	m := w.result("sendMessage", `{"chat_id":555,"parse_mode":"HTML","text":"  👍 <b>жир <i>курсив</i></b> &lt;x&gt; <a href=\"https://a.example/?a=1&amp;b=2\">тут</a>\n",
		"reply_parameters":{"message_id":`+jsonOf(asked.Message)+`},"reply_markup":{"inline_keyboard":[[{"text":"b","callback_data":"m"}]]}}`)
	if m["text"] != "👍 жир курсив <x> тут" {
		t.Fatalf("text %q", m["text"])
	}
	want := `[{"length":10,"offset":3,"type":"bold"},{"length":6,"offset":7,"type":"italic"},{"length":3,"offset":18,"type":"text_link","url":"https://a.example/?a=1&b=2"}]`
	if got := plainJSON(m["entities"]); got != want {
		t.Fatalf("entities\n got %s\nwant %s", got, want)
	}
	reply, _ := m["reply_to_message"].(map[string]any)
	if reply["text"] != "/start code" || m["reply_markup"] == nil {
		t.Fatalf("message %v", m)
	}
	again := w.result("sendMessage", `{"chat_id":"555","text":"hi","entities":[{"type":"bold","offset":0,"length":2}],"reply_to_message_id":`+jsonOf(m["message_id"])+`}`)
	reply, _ = again["reply_to_message"].(map[string]any)
	if reply["text"] != m["text"] || reply["reply_to_message"] != nil || len(again["entities"].([]any)) != 1 {
		t.Fatalf("a reply to a reply: %v", again)
	}
	for params, why := range map[string]string{
		`"text":"<b>x","parse_mode":"HTML"`:                                                       `can't parse entities: Can't find end tag corresponding to start tag "b"`,
		`"text":"<b>x</i>","parse_mode":"HTML"`:                                                   "can't parse entities: Unmatched end tag",
		`"text":"x</i>","parse_mode":"HTML"`:                                                      "can't parse entities: Unexpected end tag",
		`"text":"<font>x</font>","parse_mode":"HTML"`:                                             `can't parse entities: Unsupported start tag "font"`,
		`"text":"a < b","parse_mode":"HTML"`:                                                      "can't parse entities: Unsupported start tag",
		`"text":"*x*","parse_mode":"MarkdownV2"`:                                                  "reads no parse mode but HTML",
		`"text":" \n "`:                                                                           "message text is empty",
		`"text":"` + strings.Repeat("я", maxText+1) + `"`:                                         "message is too long",
		`"text":"x","reply_parameters":{"message_id":99}`:                                         "message to be replied not found",
		`"text":"x","reply_markup":{"inline_keyboard":[[{"text":"b"}]]}`:                          "text buttons are unallowed",
		`"text":"x","reply_markup":{"inline_keyboard":[[{"text":"","url":"https://a.example"}]]}`: "must be non-empty",
		`"text":"x","reply_markup":{"inline_keyboard":[[{"text":"b","callback_data":"` + strings.Repeat("x", 65) + `"}]]}`: "BUTTON_DATA_INVALID",
	} {
		if answer := w.call("sendMessage", `{"chat_id":555,`+params+`}`); answer["error_code"] != 400.0 || !strings.Contains(answer["description"].(string), why) {
			t.Errorf("%s: %v, want %s", params, answer, why)
		}
	}
	if answer := w.call("sendMessage", `{"text":"x"}`); !strings.Contains(answer["description"].(string), "chat not found") {
		t.Errorf("no chat: %v", answer)
	}
}

func jsonOf(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

// plainJSON is jsonOf with & as it is.
func plainJSON(v any) string { return strings.ReplaceAll(jsonOf(v), `\u0026`, "&") }

// Only the bot's own messages are edited, and only into something else; nothing older than 48
// hours is deleted, a person's messages go from a private chat alone.
func TestEditAndDelete(t *testing.T) {
	w := start(t)
	ctx := context.Background()
	theirs := w.Say(anna, "hi")
	own, err := w.c.Send(ctx, anna.ID, "<b>one</b>", nil, false)
	must(t, err)
	refused(t, w.c.Edit(ctx, anna.ID, theirs.Message, "x", nil), 400, "message can't be edited")
	refused(t, w.c.Edit(ctx, anna.ID, 99, "x", nil), 400, "message to edit not found")
	if a := w.call("editMessageText", `{"chat_id":555,"message_id":`+jsonOf(own.MessageID)+`,"text":"one","entities":[{"type":"bold","offset":0,"length":3}]}`); !strings.Contains(a["description"].(string), "message is not modified") {
		t.Fatalf("the same content: %v", a)
	}
	kb := &tgapi.Keyboard{InlineKeyboard: [][]tgapi.Button{{{Text: "b", CallbackData: "m"}}}}
	must(t, w.c.Edit(ctx, anna.ID, own.MessageID, "two", kb))
	chat := w.Messages(anna.ID)
	if len(chat) != 2 || chat[0]["text"] != "hi" || chat[1]["text"] != "two" || chat[1]["entities"] != nil || chat[1]["reply_markup"] == nil {
		t.Fatalf("edited: %v", chat)
	}
	if m := w.result("editMessageReplyMarkup", `{"chat_id":555,"message_id":`+jsonOf(own.MessageID)+`}`); m["text"] != "two" || m["reply_markup"] != nil {
		t.Fatalf("the keyboard taken off: %v", m)
	}
	must(t, w.c.Delete(ctx, anna.ID, theirs.Message))
	refused(t, w.c.Delete(ctx, anna.ID, theirs.Message), 400, "message to delete not found")
	if chat := w.Messages(anna.ID); len(chat) != 1 || chat[0]["text"] != "two" {
		t.Fatalf("a deleted message is still there: %v", chat)
	}
	w.now = w.now.Add(deletable + time.Second)
	refused(t, w.c.Delete(ctx, anna.ID, own.MessageID), 400, "message can't be deleted")

	w.AddChat(Chat{ID: -5, Kind: "group", Title: "Group"})
	inGroup, err := w.Push(map[string]any{"message": map[string]any{"from": map[string]any{"id": 9}, "chat": map[string]any{"id": -5, "type": "group"}, "text": "x"}})
	must(t, err)
	refused(t, w.c.Delete(ctx, -5, inGroup.Message), 400, "message can't be deleted")
	mine := w.result("sendMessage", `{"chat_id":-5,"text":"x"}`)
	if a := w.call("deleteMessages", `{"chat_id":-5,"message_ids":[`+jsonOf(mine["message_id"])+`,`+jsonOf(inGroup.Message)+`]}`); a["result"] != true {
		t.Fatalf("deleteMessages: %v", a)
	}
	if chat := w.Messages(-5); len(chat) != 1 || chat[0]["from"].(map[string]any)["id"] != 9.0 {
		t.Fatalf("the bot's message goes, somebody else's stays: %v", chat)
	}
}

// A picture has two sizes; every message gives its file a new id, the unique one stays, and
// the file downloads by the path getFile gives.
func TestFiles(t *testing.T) {
	w := start(t)
	ctx := context.Background()
	w.SendPicture(anna, []byte("receipt"), "for July")
	ups, err := w.c.Updates(ctx, 0)
	must(t, err)
	received := ups[0].Message
	if len(received.Photo) != 2 || received.Picture() != received.Photo[1].FileID {
		t.Fatalf("photo: %+v", received)
	}
	data, err := w.c.File(ctx, received.Picture())
	if err != nil || string(data) != "receipt" {
		t.Fatalf("download: %q %v", data, err)
	}
	m, err := w.c.SendPhoto(ctx, 777, received.Picture(), "<b>top-up</b>")
	must(t, err)
	if m.Picture() == received.Picture() {
		t.Fatal("the same file_id in another message")
	}
	unique := func(id string) any {
		return w.result("getFile", `{"file_id":"`+id+`"}`)["file_unique_id"]
	}
	if a, b := unique(m.Picture()), unique(received.Picture()); a != b {
		t.Fatalf("file_unique_id changed: %v %v", a, b)
	}
	if unique(received.Photo[0].FileID) == unique(received.Picture()) {
		t.Fatal("two sizes are one file")
	}
	doc, err := w.c.SendDocument(ctx, 777, "backup.zip", strings.NewReader("zip"), 3, "a file")
	must(t, err)
	if data, err := w.c.File(ctx, doc.Document.FileID); err != nil || string(data) != "zip" {
		t.Fatalf("document: %q %v", data, err)
	}
	calls := w.Calls(w.Count() - 2)
	if up := calls[0].Files["document"]; up.Name != "backup.zip" || string(up.Data) != "zip" || calls[0].Int("chat_id") != 777 {
		t.Fatalf("the upload in the journal: %+v", calls[0])
	}
	_, err = w.c.SendPhoto(ctx, 777, "https://a.example/x.jpg", "")
	refused(t, err, 400, "wrong file identifier")
	resp, err := http.Get(w.url + "/file/bot" + testToken + "/photos/nope")
	must(t, err)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("a file there is not: %d", resp.StatusCode)
	}
}

// An album is uploaded with its files attached, and one of its messages takes another medium.
func TestAlbum(t *testing.T) {
	w := start(t)
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	must(t, form.WriteField("chat_id", "555"))
	must(t, form.WriteField("media", `[{"type":"photo","media":"attach://a","caption":"<i>one</i>","parse_mode":"HTML"},{"type":"document","media":"attach://b"}]`))
	for _, name := range []string{"a", "b"} {
		part, err := form.CreateFormFile(name, name+".bin")
		must(t, err)
		_, err = part.Write([]byte("data " + name))
		must(t, err)
	}
	must(t, form.Close())
	answer := w.post("sendMediaGroup", form.FormDataContentType(), &body)
	album, _ := answer["result"].([]any)
	if len(album) != 2 {
		t.Fatalf("album: %v", answer)
	}
	one, two := album[0].(map[string]any), album[1].(map[string]any)
	if one["caption"] != "one" || one["photo"] == nil || two["document"] == nil || one["media_group_id"] != two["media_group_id"] || one["message_id"] == two["message_id"] {
		t.Fatalf("album: %v", album)
	}
	id := two["document"].(map[string]any)["file_id"].(string)
	m := w.result("editMessageMedia", `{"chat_id":555,"message_id":`+jsonOf(one["message_id"])+`,"media":{"type":"document","media":"`+id+`","caption":"now"}}`)
	if m["photo"] != nil || m["document"] == nil || m["caption"] != "now" {
		t.Fatalf("another medium: %v", m)
	}
	if m := w.result("editMessageCaption", `{"chat_id":555,"message_id":`+jsonOf(one["message_id"])+`,"caption":"later"}`); m["caption"] != "later" {
		t.Fatalf("caption: %v", m)
	}
	if a := w.call("editMessageText", `{"chat_id":555,"message_id":`+jsonOf(one["message_id"])+`,"text":"x"}`); !strings.Contains(a["description"].(string), "there is no text") {
		t.Fatalf("text of an album: %v", a)
	}
	if a := w.call("sendMediaGroup", `{"chat_id":555,"media":[{"type":"photo","media":"x"}]}`); a["ok"] != false {
		t.Fatal("an album of one")
	}
}

// What Telegram refuses to the bot: a chat that blocked it, a group that moved, a pause.
func TestRefusals(t *testing.T) {
	w := start(t)
	ctx := context.Background()
	send := func(chat int64) error {
		_, err := w.c.Send(ctx, chat, "x", nil, false)
		return err
	}
	w.Say(anna, "hi")
	w.Block(anna.ID)
	refused(t, send(anna.ID), 403, "blocked by the user")
	w.Unblock(anna.ID)
	must(t, send(anna.ID))

	w.Refuse("sendMessage", TooMany(7), 1)
	paused := send(anna.ID)
	refused(t, paused, 429, "retry after 7")
	if ae, ok := errors.AsType[*tgapi.APIError](paused); !ok || ae.RetryAfter != 7*time.Second {
		t.Fatalf("the pause: %v", paused)
	}
	must(t, send(anna.ID))
	w.Refuse("getUpdates", Conflict, 0)
	for range 2 {
		_, err := w.c.Updates(ctx, 0)
		refused(t, err, 409, "terminated by other getUpdates")
	}
	w.Allow("getUpdates")
	if _, err := w.c.Updates(ctx, 0); err != nil {
		t.Fatal(err)
	}

	w.AddChat(Chat{ID: -5, Kind: "group", Title: "Group"})
	w.Migrate(-5, -1001234567890)
	answer := w.call("sendMessage", `{"chat_id":-5,"text":"x"}`)
	if p, _ := answer["parameters"].(map[string]any); answer["error_code"] != 400.0 || p["migrate_to_chat_id"] != -1001234567890.0 {
		t.Fatalf("a group that moved: %v", answer)
	}
	must(t, send(-1001234567890))
	ups, err := w.c.Updates(ctx, w.lastUpdate-1)
	if err != nil || len(ups) != 2 || !strings.Contains(string(ups[0].Raw), "migrate_to_chat_id") || !strings.Contains(string(ups[1].Raw), "migrate_from_chat_id") {
		t.Fatalf("the service messages: %+v %v", ups, err)
	}
	last := w.Calls(w.Count() - 2)
	if last[0].Refused == nil || last[0].Refused.MigrateTo == 0 || last[1].Refused != nil {
		t.Fatalf("refusals in the journal: %v", last)
	}
}

// Another token is nobody's bot, and the journal never has the token.
func TestToken(t *testing.T) {
	w := start(t)
	ctx := context.Background()
	stranger := tgapi.NewClient(w.url, "123:other", nil)
	_, err := stranger.Me(ctx)
	refused(t, err, 401, "Unauthorized")
	_, err = stranger.File(ctx, "x")
	refused(t, err, 401, "Unauthorized")
	me, err := w.c.Me(ctx)
	if err != nil || !me.IsBot || me.Username != DefaultBot.Username {
		t.Fatalf("getMe: %+v %v", me, err)
	}
	must(t, w.c.DropWebhook(ctx))
	if got := jsonOf(w.Calls(0)); strings.Contains(got, testToken) {
		t.Fatalf("the token is in the journal: %s", got)
	}
}

// A method the fake does not know is refused and told of, until a test answers it itself.
func TestUnknownMethod(t *testing.T) {
	w := start(t)
	ctx := context.Background()
	if a := w.call("banChatMember", `{}`); a["error_code"] != 404.0 || a["description"] != "Not Found" {
		t.Fatalf("a method it does not know: %v", a)
	}
	if got := w.Unknown(); len(got) != 1 || got[0] != "banChatMember" {
		t.Fatalf("unknown: %v", got)
	}
	w.Answer("getChatMember", func(c Call) (any, *Refusal) {
		if c.Int("user_id") != anna.ID {
			return nil, badRequest("user not found")
		}
		return map[string]any{"status": "member"}, nil
	})
	if m, err := w.c.ChatMember(ctx, "@channel", anna.ID); err != nil || !m.In() {
		t.Fatalf("answered by the test: %+v %v", m, err)
	}
	_, err := w.c.ChatMember(ctx, "@channel", 1)
	refused(t, err, 400, "user not found")
	if n := w.Count(); n != 3 || len(w.Unknown()) != 1 {
		t.Fatalf("%d calls, unknown %v", n, w.Unknown())
	}
}

// The invoice in Stars from its link to the refund, with what the bot is told on the way.
func TestStars(t *testing.T) {
	w := start(t)
	ctx := context.Background()
	link, err := w.c.InvoiceLink(ctx, "Month", "30 days", "payload-1", 50)
	must(t, err)
	next := int64(0)
	update := func() tgapi.Update {
		t.Helper()
		ups, err := w.c.Updates(ctx, next)
		if err != nil || len(ups) != 1 {
			t.Fatalf("updates: %+v %v", ups, err)
		}
		next = ups[0].UpdateID + 1
		return ups[0]
	}
	_, declined, err := w.Pay(anna, link)
	must(t, err)
	q := update().PreCheckoutQuery
	if q == nil || q.TotalAmount != 50 || q.InvoicePayload != "payload-1" || q.From.ID != anna.ID {
		t.Fatalf("the question: %+v", q)
	}
	must(t, w.c.AnswerPreCheckout(ctx, q.ID, false, "not now"))
	if _, err := w.Refund(declined); !errors.Is(err, ErrNoCharge) {
		t.Fatalf("a refund of a payment declined: %v", err)
	}
	_, charge, err := w.Pay(anna, link)
	must(t, err)
	q = update().PreCheckoutQuery
	must(t, w.c.AnswerPreCheckout(ctx, q.ID, true, ""))
	refused(t, w.c.AnswerPreCheckout(ctx, q.ID, true, ""), 400, "query is too old")
	if p := update().Message.SuccessfulPayment; p == nil || p.ChargeID != charge || p.TotalAmount != 50 {
		t.Fatalf("the payment: %+v", p)
	}
	if a := w.call("refundStarPayment", `{"user_id":1,"telegram_payment_charge_id":"`+charge+`"}`); !strings.Contains(a["description"].(string), "CHARGE_NOT_FOUND") {
		t.Fatalf("somebody else's payment: %v", a)
	}
	must(t, w.c.RefundStars(ctx, anna.ID, charge))
	if r := update().Message.RefundedPayment; r == nil || r.ChargeID != charge {
		t.Fatalf("the refund: %+v", r)
	}
	if a := w.call("refundStarPayment", `{"user_id":555,"telegram_payment_charge_id":"`+charge+`"}`); !strings.Contains(a["description"].(string), "CHARGE_ALREADY_REFUNDED") {
		t.Fatalf("twice: %v", a)
	}
	if _, _, err := w.Pay(anna, "https://t.me/$nope"); !errors.Is(err, ErrNoInvoice) {
		t.Fatalf("no such invoice: %v", err)
	}
	if a := w.call("createInvoiceLink", `{"title":"x","description":"x","payload":"x","currency":"XTR","prices":[]}`); a["ok"] != false {
		t.Fatal("an invoice without a price")
	}
}

// A button is pressed on a message of the bot that is there, with whatever data it had.
func TestPress(t *testing.T) {
	w := start(t)
	ctx := context.Background()
	theirs := w.Say(anna, "hi")
	m, err := w.c.Send(ctx, anna.ID, "menu", nil, false)
	must(t, err)
	if _, err := w.Press(anna, theirs.Message, "s"); !errors.Is(err, ErrNoMessage) {
		t.Fatalf("a press on a person's own message: %v", err)
	}
	pressed, err := w.Press(anna, m.MessageID, "s")
	must(t, err)
	ups, err := w.c.Updates(ctx, pressed.Update)
	must(t, err)
	if q := ups[0].CallbackQuery; q.Data != "s" || q.Message.Text != "menu" || q.Message.Chat.Type != "private" {
		t.Fatalf("the press: %+v", q)
	}
	must(t, w.c.Answer(ctx, ups[0].CallbackQuery.ID, ""))
	must(t, w.c.Delete(ctx, anna.ID, m.MessageID))
	if _, err := w.Press(anna, m.MessageID, "s"); !errors.Is(err, ErrNoMessage) {
		t.Fatalf("a press on a deleted message: %v", err)
	}
}

// The commands and the menu button stay as the bot set them; a chat tells who it is.
func TestSetup(t *testing.T) {
	w := start(t)
	ctx := context.Background()
	if text, _, err := w.c.MenuButton(ctx); err != nil || text != "" || w.Menu() != nil {
		t.Fatalf("a fresh menu: %q %v", text, err)
	}
	must(t, w.c.SetMenuButton(ctx, "Open", "https://a.example/app"))
	if text, link, err := w.c.MenuButton(ctx); err != nil || text != "Open" || link != "https://a.example/app" {
		t.Fatalf("the menu: %q %q %v", text, link, err)
	}
	w.SetMenu(nil)
	if text, _, err := w.c.MenuButton(ctx); err != nil || text != "" {
		t.Fatalf("the menu taken away: %q %v", text, err)
	}
	must(t, w.c.SetCommands(ctx, "Menu"))
	if a := w.call("getMyCommands", `{}`); jsonOf(a["result"]) != `[{"command":"start","description":"Menu"}]` {
		t.Fatalf("commands: %v", a)
	}
	w.call("deleteMyCommands", `{}`)
	if a := w.call("getMyCommands", `{}`); jsonOf(a["result"]) != `[]` {
		t.Fatalf("no commands: %v", a)
	}
	if a := w.call("getChat", `{"chat_id":555}`); a["ok"] != false {
		t.Fatalf("a chat nobody opened: %v", a)
	}
	w.Say(anna, "hi")
	if c := w.result("getChat", `{"chat_id":555}`); c["username"] != "anna" || c["type"] != "private" {
		t.Fatalf("chat: %v", c)
	}
	w.AddChat(Chat{ID: -1001, Kind: "channel", Title: "News", Username: "News"})
	posted := w.result("sendMessage", `{"chat_id":"@news","text":"x"}`)
	if c := posted["chat"].(map[string]any); c["title"] != "News" {
		t.Fatalf("a channel by its name: %v", posted)
	}
	must(t, w.c.PinTo(ctx, "@news", int64(posted["message_id"].(float64))))
	refused(t, w.c.PinTo(ctx, "@news", 99), 400, "message to pin not found")
	if a := w.call("sendChatAction", `{"chat_id":555,"action":"typing"}`); a["result"] != true {
		t.Fatalf("sendChatAction: %v", a)
	}
}

// Parameters come in the address, in a form and as JSON, and read the same.
func TestParameters(t *testing.T) {
	w := start(t)
	form := url.Values{"chat_id": {"555"}, "text": {"<b>x</b>"}, "parse_mode": {"HTML"}, "reply_markup": {`{"inline_keyboard":[[{"text":"b","callback_data":"m"}]]}`}}
	a := w.post("sendMessage", "application/x-www-form-urlencoded", strings.NewReader(form.Encode()))
	if m, _ := a["result"].(map[string]any); m["text"] != "x" || m["reply_markup"] == nil {
		t.Fatalf("a form: %v", a)
	}
	if a := w.post("sendMessage?chat_id=555&text=hi", "", http.NoBody); a["ok"] != true {
		t.Fatalf("in the address: %v", a)
	}
	if a := w.call("sendMessage", `{"chat_id":`); a["error_code"] != 400.0 {
		t.Fatalf("broken JSON: %v", a)
	}
	calls, ok := w.Until(0, time.Second, func(cs []Call) bool { return len(cs) == 2 })
	if !ok || calls[0].Int("chat_id") != 555 || calls[1].String() != `sendMessage to 555 "hi"` {
		t.Fatalf("journal: %v", calls)
	}
	if _, ok := w.Until(2, time.Millisecond, func(cs []Call) bool { return len(cs) > 0 }); ok {
		t.Fatal("a call nobody made")
	}
	resp, err := http.Get(w.url + "/")
	must(t, err)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("the root: %d", resp.StatusCode)
	}
}
