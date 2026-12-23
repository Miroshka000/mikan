package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/store/storetest"
	"mikan/internal/tgapi"
	"mikan/test/fakes/telegram"
)

// Only the installation that holds the bot gets in, by its token from its address, and a suspension is
// told with its reason (§8.2, §15).
func TestWhoMayCall(t *testing.T) {
	w := newWorld(t)
	call := func(token, from, path string) got {
		r := w.request(w.ctx, "getMe", "")
		r.URL.Path, r.RemoteAddr = "/bot"+token+path, from
		return w.serve(r)
	}
	for _, c := range []struct {
		name, token, from, path string
		status                  int
		description             string
	}{
		{"the holder", botToken("subs"), holderAddr, "/getMe", 200, ""},
		{"a token nobody issued", botToken("x"), holderAddr, "/getMe", 401, "unauthorized: "},
		{"the token from another address", botToken("subs"), "172.30.0.9:40000", "/getMe", 401, "unauthorized: "},
		{"an installation that does not hold the bot", botToken("other"), "172.30.0.6:40000", "/getMe", 403, "scope_denied: "},
		{"no method", botToken("subs"), holderAddr, "", 404, "Not Found"},
		{"a file", botToken("subs"), holderAddr, "/a/b", 404, "Not Found"},
	} {
		if g := call(c.token, c.from, c.path); g.status != c.status || !strings.HasPrefix(g.Description, c.description) {
			t.Errorf("%s: %+v, want %d %s", c.name, g, c.status, c.description)
		}
	}
	w.suspends()
	if g := call(botToken("subs"), holderAddr, "/getMe"); g.status != 403 || !strings.HasPrefix(g.Description, "grant_suspended: ") || !strings.Contains(g.Description, "admin") {
		t.Errorf("suspended: %+v", g)
	}
}

// A chat is open when its account wrote to the bot and the panel does not keep it, or when the admin
// granted it, and then in its topic; Telegram hears of no other (§8.2).
func TestChats(t *testing.T) {
	w := newWorld(t)
	const text = `{"chat_id":%v,"text":"hi"}`
	const whole, topic = int64(-1002), int64(-1003)
	w.grants.topics[whole], w.grants.topics[topic] = []int64{0}, []int64{4, 5}
	for name, chat := range map[string]any{"one who never wrote": stranger, "the admin's chat": adminChat, "a channel by its name": `"@channel"`, "a group that is not granted": group} {
		w.denied(name, addonauth.CodeChatDenied, "sendMessage", text, chat)
	}
	w.done("sendMessage", text, account)
	w.done("sendMessage", text, whole)
	w.denied("a topic is granted, and none is named", addonauth.CodeChatDenied, "sendMessage", text, topic)
	w.denied("another topic", addonauth.CodeChatDenied, "sendMessage", `{"chat_id":%d,"text":"hi","message_thread_id":6}`, topic)
	id := w.done("sendMessage", `{"chat_id":%d,"text":"hi","message_thread_id":5}`, topic).message(t)
	w.done("editMessageText", `{"chat_id":%d,"message_id":%d,"text":"bye"}`, topic, id)
	w.denied("the chat itself", addonauth.CodeChatDenied, "getChat", `{"chat_id":%d}`, whole)
	w.denied("a pin", addonauth.CodeChatDenied, "pinChatMessage", `{"chat_id":%d,"message_id":%d}`, topic, id)
	w.grants.topics[topic] = []int64{4}
	const text4 = `{"chat_id":%d,"text":"hi","message_thread_id":4%s}`
	kept := w.done("sendMessage", text4, topic, "").message(t)
	w.denied("an edit in a topic taken back", addonauth.CodeChatDenied, "editMessageText", `{"chat_id":%d,"message_id":%d,"text":"bye"}`, topic, id)
	w.denied("a deletion there", addonauth.CodeChatDenied, "deleteMessages", `{"chat_id":%d,"message_ids":[%d,%d]}`, topic, kept, id)
	w.denied("a reply to one there", addonauth.CodeChatDenied, "sendMessage", text4, topic, fmt.Sprintf(`,"reply_parameters":{"message_id":%d}`, id))
	w.done("editMessageText", `{"chat_id":%d,"message_id":%d,"text":"bye"}`, topic, kept)
	w.grants.topics[topic] = []int64{0}
	w.done("editMessageText", `{"chat_id":%d,"message_id":%d,"text":"the whole chat"}`, topic, id)
	delete(w.grants.topics, topic)
	w.denied("its own message in a chat taken back", addonauth.CodeChatDenied, "editMessageText", `{"chat_id":%d,"message_id":%d,"text":"bye"}`, topic, id)
	w.exec(`UPDATE addon_grants_v3 SET permissions = '{"bot:holder": {}}' WHERE iid = 'subs'`)
	w.denied("without bot:chats", addonauth.CodeChatDenied, "sendMessage", text, whole)
}

func TestMethodsOutOfTheContract(t *testing.T) {
	w := newWorld(t)
	for _, method := range []string{"setWebhook", "sendInvoice", "copyMessage", "getChatMember", "sendmessage", "x"} {
		w.denied(method, addonauth.CodeBotMethodDenied, method, `{"chat_id":%d}`, account)
	}
}

// A call names the messages the ledger has, as its method takes them: a message of the panel's own is
// in none (§8.2).
func TestMessagesOfTheLedger(t *testing.T) {
	w := newWorld(t)
	question := w.tg.Say(telegram.Person{ID: account}, "not given to the holder").Message
	incoming := w.incoming("hi")
	own := w.done("sendMessage", `{"chat_id":%d,"text":"hello","reply_parameters":{"message_id":%d}}`, account, incoming)
	if !strings.Contains(string(own.Result), `"reply_to_message"`) {
		t.Errorf("the message it replies to is not told: %s", own.Result)
	}
	const edit, remove, answer = `{"chat_id":%d,"message_id":%d,"text":"a"}`, `{"chat_id":%d,"message_id":%d}`, `{"chat_id":%d,"text":"a","reply_parameters":{"message_id":%d}}`
	w.denied("an edit of the panel's question", addonauth.CodeBotMethodDenied, "editMessageText", edit, account, question)
	w.denied("an edit of the subscriber's", addonauth.CodeBotMethodDenied, "editMessageText", edit, account, incoming)
	w.denied("a reply to one it did not get", addonauth.CodeBotMethodDenied, "sendMessage", answer, account, question)
	w.denied("one of two is not its own to delete", addonauth.CodeBotMethodDenied, "deleteMessages", `{"chat_id":%d,"message_ids":[%d,%d]}`, account, incoming, question)
	w.pass(49 * time.Hour)
	w.denied("an incoming one after 49 hours", addonauth.CodeBotMethodDenied, "deleteMessage", remove, account, incoming)
	if edited := w.done("editMessageText", edit, account, own.message(t)); strings.Contains(string(edited.Result), "reply_to_message") {
		t.Errorf("a message the ledger has no more came with the answer: %s", edited.Result)
	}
	fresh := w.incoming("again")
	w.done("deleteMessage", remove, account, fresh)
}

// The values the panel puts in go to the subscriber alone: the addon reads its placeholder, and of a
// QR code no id it could send or fetch the picture by (§8.3).
func TestWhatThePanelPutInIsNotTold(t *testing.T) {
	w := newWorld(t)
	shown := func(from int) string {
		calls := w.tg.Calls(from)
		return fmt.Sprint(calls[len(calls)-1].Body)
	}
	sent := w.done("sendMessage", `{"chat_id":%d,"text":"Link: {{mikan:sub_link}}"}`, account)
	if !strings.Contains(shown(0), subLink) || !strings.Contains(string(sent.Result), `Link: {{mikan:sub_link}}`) {
		t.Errorf("Telegram got %s, the addon %s", shown(0), sent.Result)
	}
	edited := w.done("editMessageText", `{"chat_id":%d,"message_id":%d,"text":"<code>{{mikan:sub_link:7}}</code>","parse_mode":"HTML"}`, account, sent.message(t))
	if !strings.Contains(shown(0), subLink) || !strings.Contains(string(edited.Result), `{{mikan:sub_link:7}}`) {
		t.Errorf("Telegram got %s, the addon %s", shown(0), edited.Result)
	}
	w.denied("a link to a host that is not approved", addonauth.CodeLinkHostDenied, "sendMessage", `{"chat_id":%d,"text":"https://evil.example/"}`, account)
	w.done("sendMessage", `{"chat_id":%d,"text":"https://vpn.example:2096/"}`, account)

	picture := w.done("sendPhoto", `{"chat_id":%d,"photo":"{{mikan:sub_qr}}"}`, account)
	if strings.Contains(string(picture.Result), "file_id") || !strings.Contains(string(picture.Result), `"mikan_media":"sub_qr"`) {
		t.Errorf("the QR code: %s", picture.Result)
	}
	messages := w.tg.Messages(account)
	var photo []struct {
		FileID string `json:"file_id"`
	}
	raw, _ := json.Marshal(messages[len(messages)-1]["photo"])
	w.must(json.Unmarshal(raw, &photo))
	for _, size := range photo {
		w.denied("the QR code by its id", addonauth.CodeBotMethodDenied, "sendPhoto", `{"chat_id":%d,"photo":%q}`, account, size.FileID)
		w.denied("the file of the QR code", addonauth.CodeBotMethodDenied, "getFile", `{"file_id":%q}`, size.FileID)
	}
	if len(photo) == 0 {
		t.Error("Telegram got no picture")
	}
	// A picture that may be with the subscriber though its answer is not known stays noted, and until it
	// is told apart no picture of that chat keeps its ids (echo.Media).
	for _, c := range []struct {
		name    string
		refusal telegram.Refusal
		noted   int
	}{
		{"refused", telegram.Refusal{Code: http.StatusBadRequest, Description: "Bad Request: x"}, 0},
		{"a failure of Telegram's own", telegram.Refusal{Code: http.StatusInternalServerError, Description: "Internal Server Error"}, 1},
	} {
		w.tg.Refuse("sendPhoto", c.refusal, 1)
		w.calls("sendPhoto", `{"chat_id":%d,"photo":"{{mikan:sub_qr}}"}`, account)
		var noted int
		w.must(w.st.DB.QueryRowContext(w.ctx, `SELECT count(*) FROM addon_panel_media_sent WHERE chat_id = $1`, account).Scan(&noted))
		if noted != c.noted {
			t.Errorf("%s: %d pictures are noted as sent, want %d", c.name, noted, c.noted)
		}
	}
}

// Files go through the disk, all the messages of an album become the holder's own, and nothing of them
// stays on the disk.
func TestAlbumOfFiles(t *testing.T) {
	w := newWorld(t)
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	w.must(form.WriteField("chat_id", fmt.Sprint(account)))
	w.must(form.WriteField("media", `[{"type":"photo","media":"attach://a"},{"type":"photo","media":"attach://b"}]`))
	for _, name := range []string{"a", "b"} {
		part, err := form.CreateFormFile(name, name+".png")
		w.must(err)
		_, err = part.Write([]byte("picture " + name))
		w.must(err)
	}
	w.must(form.Close())
	r := w.request(w.ctx, "sendMediaGroup", body.String())
	r.Header.Set("Content-Type", form.FormDataContentType())
	album := w.serve(r)
	var messages []struct {
		ID int64 `json:"message_id"`
	}
	if err := json.Unmarshal(album.Result, &messages); err != nil || len(messages) != 2 {
		t.Fatalf("%+v: %v", album, err)
	}
	if files := w.tg.Calls(0)[0].Files; len(files) != 2 {
		t.Errorf("Telegram got the files %v", files)
	}
	w.done("deleteMessages", `{"chat_id":%d,"message_ids":[%d,%d]}`, account, messages[0].ID, messages[1].ID)
	if n := w.filesLeft(); n != 0 {
		t.Errorf("%d files are left", n)
	}
}

// Telegram's refusal goes to the addon as it is, and the panel draws its own conclusions: who blocked
// the bot is marked, a chat it cannot write to is taken back (§8.2).
func TestTelegramRefuses(t *testing.T) {
	w := newWorld(t)
	const text = `{"chat_id":%d,"text":"hi"}`
	w.grants.topics[group] = []int64{0}
	w.tg.AddChat(telegram.Chat{ID: group, Kind: "group", Title: "g"})
	w.tg.Block(account)
	if g := w.calls("sendMessage", text, account); g.status != 403 || g.Description != telegram.Blocked.Description {
		t.Errorf("blocked: %+v", g)
	}
	if chat, err := w.st.Q.GetTgChat(w.ctx, account); err != nil || chat.Blocked != 1 {
		t.Errorf("the chat is not marked: %+v %v", chat, err)
	}
	w.tg.Migrate(group, -1009)
	if g := w.calls("sendMessage", text, group); g.status != 400 || w.grants.lost[group] != LossMigrated {
		t.Errorf("a group that became a supergroup: %+v, lost %v", g, w.grants.lost)
	}
	w.denied("the chat after that", addonauth.CodeChatDenied, "sendMessage", text, group)
	if w.usage.back != 2 || w.usage.taken != 2 {
		t.Errorf("of %d messages taken %d are given back", w.usage.taken, w.usage.back)
	}
	for words, want := range map[string]Loss{
		"Forbidden: bot was kicked from the supergroup chat":                  LossNotMember,
		"Forbidden: bot is not a member of the channel chat":                  LossNotMember,
		"Bad Request: not enough rights to send text messages to the chat":    LossCannotPost,
		"Bad Request: need administrator rights in the channel chat":          LossCannotPost,
		"Bad Request: have no rights to send a message":                       LossCannotPost,
		"Bad Request: CHAT_WRITE_FORBIDDEN":                                   LossCannotPost,
		"Bad Request: not enough rights to send photos to the chat":           "",
		"Bad Request: not enough rights to send polls to the chat":            "",
		"Bad Request: not enough rights to send stickers to the chat":         "",
		"Bad Request: message text is empty":                                  "",
		"Bad Request: message is not modified: specified new message content": "",
	} {
		if got := lossOf(words, 0); got != want {
			t.Errorf("%s: %q, want %q", words, got, want)
		}
	}
}

// A pause of Telegram's is waited out in the queue, but not one longer than a call may wait: the addon
// hears of that at once, as from Telegram, and so do the calls after it, which do not go (Б21).
func TestTelegramAsksToWait(t *testing.T) {
	w := newWorld(t)
	const text = `{"chat_id":%d,"text":"hi"}`
	w.tg.Refuse("sendMessage", telegram.TooMany(1), 1)
	from := time.Now()
	w.done("sendMessage", text, account)
	if took := time.Since(from); took < 900*time.Millisecond || w.tg.Count() != 2 {
		t.Errorf("sent after %v in %d calls", took, w.tg.Count())
	}
	w.tg.Refuse("sendMessage", telegram.TooMany(60), 0)
	for range 2 {
		if g := w.calls("sendMessage", text, account); g.status != 429 || g.Parameters.RetryAfter < 59 || g.Parameters.RetryAfter > 60 {
			t.Errorf("a pause of a minute: %+v", g)
		}
	}
	if n := w.tg.Count(); n != 3 {
		t.Errorf("Telegram got %d calls, want 3", n)
	}
}

// held has Telegram hold the first sendMessage: begun tells that it came, and release lets it go.
func (w *world) held() (begun <-chan struct{}, release func()) {
	came, free := make(chan struct{}), make(chan struct{})
	w.tg.Answer("sendMessage", func(call telegram.Call) (any, *telegram.Refusal) {
		close(came)
		<-free
		w.tg.Answer("sendMessage", nil)
		return map[string]any{"message_id": 4242, "date": 1, "chat": map[string]any{"id": call.Int("chat_id"), "type": "private"}, "text": "held"}, nil
	})
	return came, func() { close(free) }
}

// calling runs a sendMessage beside the test.
func (w *world) calling(ctx context.Context, text string) <-chan got {
	return w.callingBy(w.h, ctx, text)
}

func (w *world) callingBy(h *Handler, ctx context.Context, text string) <-chan got {
	done := make(chan got, 1)
	go func() {
		done <- w.serveBy(h, w.request(ctx, "sendMessage", fmt.Sprintf(`{"chat_id":%d,"text":%q}`, account, text)))
	}()
	return done
}

func (w *world) ends(what string, done <-chan got, within time.Duration) got {
	w.t.Helper()
	select {
	case g := <-done:
		return g
	case <-time.After(within):
		w.t.Fatalf("%s goes on", what)
		return got{}
	}
}

// waits checks that a call is still under way.
func (w *world) waits(what string, done <-chan got) {
	w.t.Helper()
	select {
	case g := <-done:
		w.t.Fatalf("%s ended: %+v", what, g)
	case <-time.After(200 * time.Millisecond):
	}
}

// An addon that leaves takes its call out of the queue; one Telegram has already is noted all the same,
// and the message can be edited. One that waits for its turn too long is told to come later.
func TestAddonLeaves(t *testing.T) {
	w := newWorld(t)
	begun, release := w.held()
	leave, cancel := context.WithCancel(w.ctx)
	first := w.calling(leave, "first")
	<-begun
	gone, cancelSecond := context.WithCancel(w.ctx)
	second := w.calling(gone, "second")
	w.waits("the call in the queue", second)
	cancelSecond()
	w.ends("the call in the queue", second, time.Second)
	cancel()
	w.waits("the call on its way", first)
	hurried := w.over(w.st) // on the same queue
	hurried.turn = 100 * time.Millisecond
	if g := w.ends("the call past its turn", w.callingBy(hurried, w.ctx, "third"), time.Second); g.status != 429 || g.Parameters.RetryAfter < 1 {
		t.Errorf("past its turn: %+v", g)
	}
	release()
	w.ends("the call on its way", first, 5*time.Second)
	w.done("sendMessage", `{"chat_id":%d,"text":"last"}`, account)
	if n := w.tg.Count(); n != 2 {
		t.Errorf("Telegram got %d messages, want the first and the last", n)
	}
	if n := w.count(`SELECT count(*) FROM addon_bot_messages WHERE message_id = 4242 AND kind = 'own'`); n != 1 {
		t.Error("the message of an addon that left is not noted")
	}
}

func (w *world) count(query string) (n int) {
	w.t.Helper()
	w.must(w.st.DB.QueryRowContext(w.ctx, query).Scan(&n))
	return n
}

// A suspension ends the calls that wait within a second: in the queue, and while their body still
// comes (§15).
func TestSuspensionEndsTheCalls(t *testing.T) {
	w := newWorld(t)
	begun, release := w.held()
	first := w.calling(w.ctx, "first")
	<-begun
	second := w.calling(w.ctx, "second")
	w.waits("the call in the queue", second)

	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		r.RemoteAddr = holderAddr
		w.h.ServeHTTP(rw, r)
	}))
	defer srv.Close()
	reading, writing := io.Pipe()
	defer writing.Close()
	slow := make(chan got, 1)
	go func() {
		resp, err := http.Post(srv.URL+"/bot"+botToken("subs")+"/sendMessage", "application/json", reading)
		if err != nil {
			slow <- got{Description: err.Error()}
			return
		}
		defer resp.Body.Close()
		g := got{status: resp.StatusCode}
		_ = json.NewDecoder(resp.Body).Decode(&g)
		slow <- g
	}()
	_, err := writing.Write([]byte(`{"chat_id":`))
	w.must(err)
	w.waits("the call whose body comes", slow)

	w.suspends()
	for what, call := range map[string]<-chan got{"the call in the queue": second, "the call whose body comes": slow} {
		if g := w.ends(what, call, time.Second); g.status != 403 || !strings.HasPrefix(g.Description, "grant_suspended: ") {
			t.Errorf("%s: %+v", what, g)
		}
	}
	w.waits("the call on its way", first)
	release()
	if g := w.ends("the call on its way", first, 5*time.Second); g.status != 403 || w.tg.Count() != 1 {
		t.Errorf("the call on its way: %+v, Telegram got %d calls", g, w.tg.Count())
	}
}

// Nothing the addon or the log gets has the token of the bot when Telegram cannot be reached, and the
// call does not go a second time by itself: it may have been done.
func TestTelegramOutOfReach(t *testing.T) {
	w := newWorld(t)
	var calls atomic.Int32
	w.runs(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		calls.Add(1)
		panic(http.ErrAbortHandler)
	}), tgapi.DefaultLimits)
	for _, c := range [][2]string{{"sendMessage", fmt.Sprintf(`{"chat_id":%d,"text":"hi"}`, account)}, {"getMe", ""}} {
		if g := w.calls(c[0], "%s", c[1]); g.status != http.StatusBadGateway || !strings.HasPrefix(g.Description, "Bad Gateway: ") {
			t.Errorf("%s: %+v", c[0], g)
		}
	}
	if log := w.log.String(); !strings.Contains(log, "no answer from Telegram") || strings.Contains(log, realToken) || strings.Contains(log, botToken("subs")) {
		t.Errorf("the log:\n%s", log)
	}
	if calls.Load() != 2 || w.usage.back != 0 {
		t.Errorf("%d calls, %d messages given back; want 2 and none", calls.Load(), w.usage.back)
	}
	w.running.client, w.running.outbox = nil, nil
	if g := w.calls("getMe", ""); g.status != http.StatusBadGateway {
		t.Errorf("the bot is off: %+v", g)
	}
}

// getUpdates and deleteWebhook are the panel's own answers. A wait outlives the time the server gives a
// body, and ends with Telegram's conflict when another one comes, or with the panel.
func TestLocalCalls(t *testing.T) {
	w := newWorld(t)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		r.RemoteAddr = holderAddr
		w.h.ServeHTTP(rw, r)
	}))
	srv.Config.ReadTimeout, srv.Config.WriteTimeout = 200*time.Millisecond, 200*time.Millisecond
	srv.Start()
	defer srv.Close()
	poll := func(query string) <-chan got {
		done := make(chan got, 1)
		go func() {
			resp, err := http.Get(srv.URL + "/bot" + botToken("subs") + "/getUpdates?" + query)
			if err != nil {
				done <- got{Description: err.Error()}
				return
			}
			defer resp.Body.Close()
			g := got{status: resp.StatusCode}
			_ = json.NewDecoder(resp.Body).Decode(&g)
			done <- g
		}()
		return done
	}
	first := poll("timeout=50")
	time.Sleep(500 * time.Millisecond)
	w.waits("getUpdates", first)
	second := poll("timeout=50")
	if g := w.ends("the first getUpdates", first, 5*time.Second); g.status != http.StatusConflict || g.Description != telegram.Conflict.Description {
		t.Errorf("the first: %+v", g)
	}
	w.waits("the second getUpdates", second)
	w.bot.Close()
	if g := w.ends("the second getUpdates", second, 5*time.Second); g.status != http.StatusBadGateway {
		t.Errorf("as the panel stops: %+v", g)
	}

	w = newWorld(t)
	w.exec(`INSERT INTO addon_updates (update_id, body, created_at, holder_iid, tg_id, kind, delivered_at)
		VALUES (1, '{"update_id":1,"message":{"text":"a"}}', 1, 'subs', $1, 'message', 1), (2, '{"update_id":2,"message":{"text":"b"}}', 1, 'subs', $1, 'message', NULL)`, account)
	if g := w.calls("getUpdates", `{"offset":2,"limit":"5","allowed_updates":["message"]}`); !g.OK || !strings.Contains(string(g.Result), `"interaction":"itx_`) || strings.Contains(string(g.Result), `"update_id":1`) {
		t.Errorf("getUpdates: %+v", g)
	}
	if g := w.calls("deleteWebhook", `{"drop_pending_updates":true}`); string(g.Result) != "true" {
		t.Errorf("deleteWebhook: %+v", g)
	}
	if g := w.calls("getUpdates", ""); string(g.Result) != "[]" {
		t.Errorf("getUpdates after the drop: %+v", g)
	}
	if n := w.tg.Count(); n != 0 {
		t.Errorf("Telegram got %d calls", n)
	}
}

// Usage may refuse a call, and hears how each ended.
func TestUsage(t *testing.T) {
	w := newWorld(t)
	w.usage.level = LevelBulk
	w.done("sendMessage", `{"chat_id":%d,"text":"hi"}`, account)
	w.usage.refuse = &Refusal{Status: 429, Code: addonauth.CodeBudgetExhausted, Hint: "x", RetryAfter: 60}
	if g := w.calls("sendMessage", `{"chat_id":%d,"text":"hi"}`, account); g.status != 429 || g.Parameters.RetryAfter != 60 || w.tg.Count() != 1 {
		t.Errorf("without a budget: %+v, %d calls", g, w.tg.Count())
	}
	w.calls("setWebhook", "")
	want := []string{"subs sendMessage 200 ", "subs sendMessage 429 budget_exhausted", "subs setWebhook 403 bot_method_denied"}
	if !slices.Equal(w.usage.done, want) {
		t.Errorf("told %q, want %q", w.usage.done, want)
	}
}

// A message is as few statements as a table of them takes: seven, and eight with a substitution in an
// edit.
func TestStatementsOfACall(t *testing.T) {
	w := newWorld(t)
	traced, trace, err := storetest.WithTrace(w.ctx, w.st)
	w.must(err)
	defer traced.Close()
	w.h = w.over(traced)
	id := w.done("sendMessage", `{"chat_id":%d,"text":"warm up"}`, account).message(t)
	trace.Take()
	for _, c := range []struct {
		method, body string
		most         int
	}{
		{"sendMessage", fmt.Sprintf(`{"chat_id":%d,"text":"hi"}`, account), 7},
		{"editMessageText", fmt.Sprintf(`{"chat_id":%d,"message_id":%d,"text":"{{mikan:sub_link}}"}`, account, id), 8},
	} {
		w.done(c.method, "%s", c.body)
		committed, outside := trace.Take()
		n := len(outside)
		for _, tx := range committed {
			n += len(tx)
		}
		if n == 0 || n > c.most {
			t.Errorf("%s: %d statements, at most %d: %v %v", c.method, n, c.most, outside, committed)
		}
	}
}
