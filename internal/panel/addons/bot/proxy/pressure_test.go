package proxy

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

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

// The outbox holds so many calls of a level, and the ideas of the addon's own leave the answers theirs.
func TestQueueIsBounded(t *testing.T) {
	q := newQueue()
	for range maxQueued {
		if !q.enter(LevelBulk) {
			t.Fatal("refused before the limit")
		}
	}
	if q.enter(LevelBulk) || !q.enter(LevelReply) {
		t.Error("the levels do not have places of their own")
	}
	q.leave(LevelBulk)
	if !q.enter(LevelBulk) {
		t.Error("a place that came free is not given")
	}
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
