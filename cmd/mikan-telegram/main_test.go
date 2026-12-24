package main

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"mikan/internal/bottext"
	"mikan/test/fakes/addonpanel"
	"mikan/test/fakes/telegram"
)

// The bot is stopped while it handles the first of two updates: that one's screen is sent before the
// process ends and is not drawn again, the other is for the next start.
func TestRestartMidUpdate(t *testing.T) {
	w := newWorld(t)
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	w.panel.Answer("get-service", func(addonpanel.Call) addonpanel.Reply {
		once.Do(func() {
			close(entered)
			<-release
		})
		return addonpanel.Reply{Body: map[string]any{"brand": "Mikan VPN"}}
	})
	w.say(anna, "/start")
	w.say(boris, "/start")

	first := w.start(nil)
	select {
	case <-entered:
	case <-time.After(patience):
		t.Fatal("the update is not handled")
	}
	first.stop()
	close(release)
	first.ended()
	if a, b := w.sent(anna), w.sent(boris); !slices.Equal(a, []string{"MENU"}) || b != nil {
		t.Fatalf("before the restart Anna has got %q and Boris %q, want the menu and nothing", a, b)
	}

	second := w.start(nil)
	w.awaitSent(boris, 1)
	second.end()
	if a, b := w.sent(anna), w.sent(boris); len(a) != 1 || len(b) != 1 {
		t.Errorf("after the restart Anna has got %q and Boris %q, want one menu each", a, b)
	}
}

// A screen that is not sent within the time after a stop is of an update that is not confirmed: the next
// start draws it.
func TestStopWithoutTheScreen(t *testing.T) {
	w := newWorld(t)
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	w.panel.Answer("get-service", func(addonpanel.Call) addonpanel.Reply {
		once.Do(func() {
			close(entered)
			<-release
		})
		return addonpanel.Reply{Body: map[string]any{"brand": "Mikan VPN"}}
	})
	w.say(anna, "/start")
	first := w.start(nil, func(h *holder) { h.grace = 50 * time.Millisecond })
	select {
	case <-entered:
	case <-time.After(patience):
		t.Fatal("the update is not handled")
	}
	first.stop()
	time.Sleep(200 * time.Millisecond) // its time is over, and the panel has not answered
	close(release)
	first.ended()
	if got := w.sent(anna); got != nil {
		t.Fatalf("after its time she has got %q", got)
	}
	second := w.start(nil)
	w.awaitSent(anna, 1)
	second.end()
}

func TestUpdatesGoOnAfterFailures(t *testing.T) {
	doubled := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}
	for name, c := range map[string]struct {
		fail func(w *world)
		want []time.Duration
	}{
		"409": {func(w *world) { w.tg.Refuse("getUpdates", telegram.Conflict, 3) }, doubled},
		"502": {func(w *world) {
			w.tg.Refuse("getUpdates", telegram.Refusal{Code: http.StatusBadGateway, Description: "Bad Gateway: the bot is not running"}, 3)
		}, doubled},
		"429": {func(w *world) { w.tg.Refuse("getUpdates", telegram.TooMany(7), 1) }, []time.Duration{7 * time.Second}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			c.fail(w)
			w.say(anna, "/start")
			var mu sync.Mutex
			var rested []time.Duration
			p := w.start(func(d time.Duration) {
				mu.Lock()
				defer mu.Unlock()
				rested = append(rested, d)
			})
			w.awaitSent(anna, 1)
			p.end()
			if !slices.Equal(rested, c.want) {
				t.Errorf("the pauses are %v, want %v", rested, c.want)
			}
		})
	}
}

// Calls without an answer fail with an error that could quote the address, which has the token in it: the
// world looks for it in the journal.
func TestNoAnswerLeaksNothing(t *testing.T) {
	w := newWorld(t)
	w.cut.Store(6)
	w.say(anna, "/start")
	p := w.start(func(time.Duration) {})
	w.awaitSent(anna, 1)
	p.end()
}

// Without the right to the bot the loop stands still in a process that lives, until the grant changes.
func TestHolderTakenAwayAndBack(t *testing.T) {
	w := newWorld(t)
	w.tg.Refuse("getUpdates", telegram.Refusal{Code: http.StatusForbidden, Description: "scope_denied: another addon holds the bot"}, 0)
	w.say(anna, "/start")
	stood := make(chan time.Duration, 10)
	p := w.start(func(d time.Duration) { stood <- d })
	select {
	case d := <-stood:
		if d != pauses.Max {
			t.Errorf("the loop looks again in %v, want %v", d, pauses.Max)
		}
	case <-time.After(patience):
		t.Fatal("the loop does not stand still")
	}
	if got := w.sent(anna); got != nil {
		t.Errorf("Anna has got %q", got)
	}
	w.tg.Allow("getUpdates")
	w.panel.Grant(scopes...)
	w.awaitSent(anna, 1)
	p.end()
}

// The panel clears what the chats show when it takes the bot away. Given back to the same process, the bot
// sets it anew.
func TestChatsSetUpAfterTheGrant(t *testing.T) {
	w := newWorld(t)
	setUp := func(n int) {
		t.Helper()
		calls, ok := w.tg.Until(0, patience, func(calls []telegram.Call) bool {
			made := map[string]int{}
			for _, c := range calls {
				made[c.Method]++
			}
			return made["setMyCommands"] >= n && made["setChatMenuButton"] >= n
		})
		if !ok {
			t.Fatalf("the chats are not set up %d times: %v", n, calls)
		}
	}
	p := w.start(nil)
	setUp(1)
	w.panel.Grant(scopes...)
	setUp(2)
	p.end()
}

// The buffer has taps of before the update: the yes to a transfer the bot of 2.x asked about, and a
// button of a menu this bot cannot edit.
func TestButtonsOfTheBotBefore(t *testing.T) {
	w := newWorld(t)
	w.press(anna, 70001, "ta:17")
	w.press(anna, 70002, "m")
	p := w.start(nil)
	got := w.awaitSent(anna, 2)
	p.end()
	slices.Sort(got)
	want := []string{"MENU", bottext.Words("ru").TransferStale}
	if slices.Sort(want); !slices.Equal(got, want) {
		t.Errorf("Anna has got %q, want %q", got, want)
	}
}

// A notice is told once and acked, each by its own id. A type of a later panel is passed over.
func TestNotices(t *testing.T) {
	w := newWorld(t)
	paid := map[string]any{"type": "payment.paid", "tg_id": anna.ID, "user": 1, "created": true, "vars": map[string]any{"name": "Sub"}}
	w.panel.Notify(paid)
	w.panel.Notify(map[string]any{"type": "later", "tg_id": anna.ID, "vars": map[string]any{}})
	last := w.panel.Notify(paid)
	p := w.start(nil)
	if !w.panel.Acked(last, patience) {
		t.Fatal("the notices are not acked")
	}
	p.end()
	if got := w.sent(anna); len(got) != 2 {
		t.Errorf("Anna has got %q, want two messages", got)
	}
}

// Without the bot the addon has its session and works on till it is stopped: the host takes one that exits
// for a build that does not start, and the bot could not come back to it.
func TestNoBot(t *testing.T) {
	w := newWorld(t)
	if err := os.Remove(filepath.Join(filepath.Dir(w.bootstrap), "bot_token")); err != nil {
		t.Fatal(err)
	}
	p := w.start(nil)
	if !w.panel.Polled(patience) {
		t.Fatal("the addon does not ask for its queue")
	}
	select {
	case err := <-p.done:
		t.Fatalf("the addon ended with %v", err)
	default:
	}
	p.end()
	if calls := w.tg.Calls(0); len(calls) != 0 {
		t.Errorf("Telegram was asked %d times", len(calls))
	}
}
