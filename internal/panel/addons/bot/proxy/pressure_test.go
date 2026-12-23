package proxy

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/bot/holder"
	"mikan/internal/panel/addons/bot/values"
	"mikan/internal/tgapi"
	"mikan/test/fakes/telegram"
)

// Calls the addon left take nothing from the chat: the queue is empty after them, and the next one goes
// at the pace of the chat. A call whose turn would not come in time is told so at once, with when to come.
func TestCallsLeftInTheQueue(t *testing.T) {
	w := newWorld(t)
	w.runs(w.tg, tgapi.DefaultLimits)
	for range 3 {
		w.done("sendMessage", sendText, account) // the burst of the chat
	}
	leaving, leave := context.WithCancel(w.ctx)
	var left []<-chan got
	for range 20 {
		left = append(left, w.calling(leaving, "left"))
	}
	w.waits("a call in the queue", left[0])
	leave()
	for _, call := range left {
		w.ends("a call the addon left", call, 5*time.Second)
	}
	for from := time.Now(); !w.running.outbox.Idle(); time.Sleep(5 * time.Millisecond) {
		if time.Since(from) > 3*time.Second {
			t.Fatal("the calls the addon left are in the queue still")
		}
	}
	from := time.Now()
	w.done("sendMessage", sendText, account)
	if took := time.Since(from); took > 4*time.Second {
		t.Errorf("the next call went after %v", took)
	}
	for range 40 {
		w.running.outbox.Do(account, "", 1, func(context.Context, *tgapi.Client) error { return nil }, func(error) {})
	}
	from = time.Now()
	if g := w.calls("sendMessage", sendText, account); g.status != 429 || g.Parameters.RetryAfter < 30 || time.Since(from) > 2*time.Second {
		t.Errorf("a call past forty others: %+v after %v", g, time.Since(from))
	}
}

// The outbox holds so many calls of a level: the next is told so at once, and the ideas of the addon's own
// leave the answers theirs.
func TestQueueIsBounded(t *testing.T) {
	w := newWorld(t)
	free := make(chan struct{})
	w.tg.Answer("sendMessage", func(telegram.Call) (any, *telegram.Refusal) {
		<-free
		return map[string]any{"message_id": 1}, nil
	})
	inQueue := func(level Level, want int) {
		t.Helper()
		for from := time.Now(); ; time.Sleep(5 * time.Millisecond) {
			w.h.queue.mu.Lock()
			n := w.h.queue.of[level]
			w.h.queue.mu.Unlock()
			if n == want {
				return
			}
			if time.Since(from) > 10*time.Second {
				t.Fatalf("%d calls of the level %s in the queue, want %d", n, level, want)
			}
		}
	}
	w.usage.level = LevelBulk
	var calls []<-chan got
	for i := range maxQueued {
		calls = append(calls, w.calling(w.ctx, "an idea"))
		inQueue(LevelBulk, i+1)
	}
	from := time.Now()
	if g := w.calls("sendMessage", sendText, account); g.status != 429 || g.Parameters.RetryAfter == 0 || time.Since(from) > 2*time.Second {
		t.Errorf("one past the limit: %+v after %v", g, time.Since(from))
	}
	w.usage.level = LevelReply
	calls = append(calls, w.calling(w.ctx, "an answer"))
	inQueue(LevelReply, 1)
	close(free)
	for _, call := range calls {
		if g := w.ends("a call in the queue", call, 10*time.Second); g.status != http.StatusOK {
			t.Fatalf("a call in the queue: %+v", g)
		}
	}
	inQueue(LevelBulk, 0)
}

// An album takes as much of the pace of its chat as it has messages.
func TestAlbumTakesItsPace(t *testing.T) {
	w := newWorld(t)
	w.runs(w.tg, tgapi.DefaultLimits)
	w.tg.Answer("sendMediaGroup", func(telegram.Call) (any, *telegram.Refusal) { return []any{map[string]any{"message_id": 1}}, nil })
	w.done("sendMediaGroup", `{"chat_id":%d,"media":[%s]}`, account, strings.TrimSuffix(strings.Repeat(`{"type":"photo","media":"AgAC"},`, 10), ","))
	if wait := w.running.outbox.Turn(account, ""); wait < 6*time.Second {
		t.Errorf("after an album of ten the next one waits %s", wait)
	}
}

// What a call holds while Telegram has it is bounded, however it grew on its way: a byte of a form is six
// in JSON. Telegram hears of none of these.
func TestBodiesAreBounded(t *testing.T) {
	w := newWorld(t)
	row := func(button string, n int) string {
		return "[[" + strings.TrimSuffix(strings.Repeat(button+",", n), ",") + "]]"
	}
	form := func(fields url.Values) string { return fields.Encode() }
	huge := strings.Repeat("\x01", 300<<10)
	chat := fmt.Sprint(account)
	for _, c := range []struct {
		name, method, contentType, body string
		status                          int
	}{
		{"a word", "answerCallbackQuery", contentForm, form(url.Values{"callback_query_id": {"1"}, "text": {huge}}), 403},
		{"a press", "answerCallbackQuery", contentForm, form(url.Values{"callback_query_id": {huge}}), 403},
		{"a number", "sendVideo", contentJSON, `{"chat_id":` + chat + `,"video":"AgAC","width":` + strings.Repeat("9", 5000) + `}`, 403},
		{"buttons", "sendMessage", contentJSON, `{"chat_id":` + chat + `,"text":"a","reply_markup":{"keyboard":` + row(`""`, 300_000) + `}}`, 403},
		{"rows", "sendMessage", contentJSON, `{"chat_id":` + chat + `,"text":"a","reply_markup":{"inline_keyboard":[` + strings.TrimSuffix(strings.Repeat("[],", 301), ",") + `]}}`, 403},
		{"all together", "sendMessage", contentJSON, `{"chat_id":` + chat + `,"text":"a","reply_markup":{"keyboard":` + row(`"`+strings.Repeat("a", 1000)+`"`, 300) + `}}`, 413},
		{"entities", "sendMessage", contentForm, form(url.Values{"chat_id": {chat}, "text": {"a"},
			"entities": {`[{"type":"pre","offset":0,"length":1,"language":"` + strings.Repeat("a", 300<<10) + `"}]`}}), 413},
	} {
		r := w.request(w.ctx, c.method, c.body)
		r.Header.Set("Content-Type", c.contentType)
		if g := w.serve(r); g.status != c.status {
			t.Errorf("%s: %+v, want %d", c.name, g, c.status)
		}
	}
	if n := w.tg.Count(); n != 0 {
		t.Errorf("Telegram got %d calls", n)
	}
	if n := weight(map[string]any{"a": "\x01\n\"я", "b": []any{int64(1), true}}); n < len(`{"a":"\u0001\n\"я","b":[1,true]}`) {
		t.Errorf("a weight of %d is less than what is written", n)
	}
}

// The calls past the outbox that are at Telegram at once are bounded: the next waits.
func TestDirectCallsAreBounded(t *testing.T) {
	w := newWorld(t)
	var free []func()
	for range maxDirects {
		release, err := w.h.directs.take(w.ctx, "subs")
		w.must(err)
		free = append(free, release)
	}
	next := make(chan got, 1)
	go func() { next <- w.serve(w.request(w.ctx, "getMe", "")) }()
	w.waits("a call past the limit", next)
	free[0]()
	if g := w.ends("the call after one", next, 5*time.Second); g.status != http.StatusOK {
		t.Errorf("after one: %+v", g)
	}
}

// slowHapp are links whose service of Happ's answers once free is closed.
type slowHapp struct {
	values.Links
	came chan struct{}
	free chan struct{}
}

func (s slowHapp) HappLinks(_ context.Context, tokens []string) (map[string]string, error) {
	s.came <- struct{}{}
	<-s.free
	return map[string]string{tokens[0]: "happ://crypt5/x"}, nil
}

// The wait for Happ's service is no work with the database: the other calls go on beside it.
func TestHappIsWaitedForApart(t *testing.T) {
	w := newWorld(t)
	happ := slowHapp{came: make(chan struct{}, maxWorks), free: make(chan struct{})}
	w.h.d.Values.Links = happ
	var calls []<-chan got
	for range maxWorks {
		calls = append(calls, w.calling(w.ctx, "{{mikan:happ_link}}"))
		<-happ.came
	}
	from := time.Now()
	w.done("getMe", "")
	if took := time.Since(from); took > 2*time.Second {
		t.Errorf("getMe beside them took %v", took)
	}
	close(happ.free)
	for _, call := range calls {
		if g := w.ends("a call with a link of Happ's", call, 5*time.Second); g.status != http.StatusOK {
			t.Errorf("a call with a link of Happ's: %+v", g)
		}
	}
}

// The holder gives commands for so many languages; one of them it may give anew.
func TestLanguagesOfTheCommandsAreBounded(t *testing.T) {
	w := newWorld(t)
	w.must(w.bot.NoteFace(w.ctx, func(f *holder.Face) {
		f.HeldBy("subs")
		for i := range holder.MaxLanguages {
			f.SetCommands(fmt.Sprintf("a%c", 'a'+i), true)
		}
	}))
	const set = `{"commands":[{"command":"a","description":"b"}],"language_code":%q}`
	w.denied("one more", addonauth.CodeBotMethodDenied, "setMyCommands", set, "ru")
	w.done("setMyCommands", set, "aa")
	w.done("deleteMyCommands", `{"language_code":"aa"}`)
	w.done("setMyCommands", set, "ru")
}

// The calls of the holder go by the connections of the addons, so with those of the panel all taken they
// go on, and the panel does with them (store.ForAddon).
func TestCallsTakeTheAddonsConnections(t *testing.T) {
	w := newWorld(t)
	w.st.DB.SetMaxOpenConns(1)
	held, err := w.st.DB.BeginTx(w.ctx, nil)
	w.must(err)
	defer func() { _ = held.Rollback() }()
	ctx, cancel := context.WithTimeout(w.ctx, 3*time.Second)
	defer cancel()
	if g := w.serve(w.request(ctx, "sendMessage", fmt.Sprintf(sendText, account))); g.status != http.StatusOK {
		t.Errorf("beside a busy pool of the panel: %+v", g)
	}
}

// An installation has so many calls at the database at once; the next waits, and one that waits for an
// update is none of them.
func TestCallsAtWorkAreBounded(t *testing.T) {
	w := newWorld(t)
	polling, stop := context.WithCancel(w.ctx)
	poll := make(chan got, 1)
	go func() { poll <- w.serve(w.request(polling, "getUpdates", `{"timeout":50}`)) }()
	w.waits("getUpdates", poll)
	var free []func()
	for range maxWorks {
		release, err := w.h.works.take(w.ctx, "subs")
		w.must(err)
		free = append(free, release)
	}
	next := w.calling(w.ctx, "hi")
	w.waits("a call past the limit", next)
	for _, release := range free {
		release()
	}
	if g := w.ends("the call after them", next, 5*time.Second); g.status != http.StatusOK {
		t.Errorf("after them: %+v", g)
	}
	stop()
	w.ends("getUpdates", poll, time.Second)
}

// A call that is refused as it is read counts in the rate of the installation.
func TestMisreadCallsAreCounted(t *testing.T) {
	w := newWorld(t)
	w.metered(10)
	for range 20 {
		if g := w.calls("sendMessage", `{"chat_id":`); g.status != http.StatusBadRequest {
			t.Fatalf("a body cut short: %+v", g)
		}
	}
	w.refusedBy("the 21st of a second", 429, addonauth.CodeRateLimited, true, "sendMessage", `{"chat_id":`)
}

// What the holder puts on the bot's face is noted before Telegram gets it, so an addon that breaks the
// call off leaves nothing the next holder would not know of; what Telegram refuses is not noted.
func TestFaceOfACallBrokenOff(t *testing.T) {
	w := newWorld(t)
	const set = `{"commands":[{"command":"a","description":"b"}],"language_code":%q}`
	languages := func(what string, want ...string) {
		t.Helper()
		face, err := w.bot.Face(w.ctx)
		if w.must(err); !slices.Equal(face.Languages, want) {
			t.Errorf("%s: the languages are %q, want %q", what, face.Languages, want)
		}
	}
	came, free := make(chan struct{}), make(chan struct{})
	w.tg.Answer("setMyCommands", func(telegram.Call) (any, *telegram.Refusal) {
		close(came)
		<-free
		w.tg.Answer("setMyCommands", nil)
		return true, nil
	})
	leaving, leave := context.WithCancel(w.ctx)
	call := make(chan got, 1)
	go func() { call <- w.serve(w.request(leaving, "setMyCommands", fmt.Sprintf(set, "ru"))) }()
	<-came
	leave()
	languages("on its way", "ru")
	soon, cancel := context.WithTimeout(w.ctx, 50*time.Millisecond)
	defer cancel()
	if _, err := w.bot.ChangeFace(soon); err == nil {
		t.Error("the face is taken off while a call that changes it is on its way")
	}
	w.ends("a call that is not answered", call, faceGrace+3*time.Second)
	close(free)
	languages("broken off", "ru")

	w.tg.Refuse("setMyCommands", telegram.Refusal{Code: 400, Description: "Bad Request: x"}, 1)
	w.calls("setMyCommands", set, "zz")
	languages("refused", "ru")
	w.tg.Refuse("deleteMyCommands", telegram.Refusal{Code: 500, Description: "Internal Server Error"}, 1)
	w.calls("deleteMyCommands", `{"language_code":"ru"}`)
	languages("not deleted for sure", "ru")
	w.done("deleteMyCommands", `{"language_code":"ru"}`)
	languages("deleted")
}
