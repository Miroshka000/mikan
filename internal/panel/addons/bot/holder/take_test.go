package holder

import (
	"context"
	"errors"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
	"mikan/internal/tgapi"
	"mikan/test/fakes/telegram"
)

// alone leaves bot:holder to the grant of iid.
func (w *world) alone(iid string) {
	w.exec(`UPDATE addon_grants_v3 SET permissions = CASE WHEN iid = $1 THEN '{"bot:holder": {}}'::JSONB ELSE '{}'::JSONB END`, iid)
}

func (w *world) take(iid string) (prev string, err error) {
	err = w.st.Tx(w.ctx, func(q *db.Queries) error {
		prev, err = w.h.Take(w.ctx, q, iid, 0)
		return err
	})
	return prev, err
}

// The updates go to the one installation whose grant has the bot, and none that came for the holder
// before is left for it.
func TestTake(t *testing.T) {
	w := newWorld(t)
	w.comes(said(1, "hi"))
	var refused *spec.InstallError
	if _, err := w.take("other"); !errors.As(err, &refused) || refused.Code != "holder_taken" {
		t.Errorf("while the grant of another has the bot: %v", err)
	}
	w.alone("telegram")
	if _, err := w.take("other"); !errors.As(err, &refused) {
		t.Errorf("without the scope: %v", err)
	}
	w.alone("other")
	if prev, err := w.take("other"); err != nil || prev != "subs" {
		t.Fatalf("from %q: %v", prev, err)
	}
	if n := w.count(`SELECT (SELECT count(*) FROM addon_updates) + (SELECT count(*) FROM addon_bot_messages)`); n != 0 {
		t.Errorf("%d of what the holder before had are left", n)
	}
	w.comes(said(2, "hello"))
	if got := w.polled("other", PollQuery{}); len(got) != 1 || got[0].ID != 2 {
		t.Errorf("the new holder gets %+v", got)
	}
	if f, err := w.h.Former(w.ctx, w.st.Q); err != nil || f.IID != "subs" {
		t.Errorf("held before by %+v, %v", f, err)
	}
	if err := w.st.Tx(w.ctx, func(q *db.Queries) error { return w.h.Release(w.ctx, q, "other") }); err != nil {
		t.Fatal(err)
	}
	if _, held := w.h.Current(w.ctx); held || w.count(`SELECT count(*) FROM addon_updates`) != 0 {
		t.Error("released, somebody holds the bot")
	}
}

// An addon of protocol 2 loses the bot with the updates that wait for it, which are under no holder; those
// that came while nobody held the bot wait for the official one.
func TestTakeFromProtocol2(t *testing.T) {
	for _, c := range []struct {
		slot string
		left int64
	}{{"old-bot", 0}, {"", 1}} {
		w := newWorld(t)
		w.exec(`INSERT INTO addon_grants (addon_id, version, permissions, approved_at) VALUES ('old-bot', '1', '["bot"]', 1)`)
		w.exec(`INSERT INTO addon_updates (update_id, body, created_at) VALUES (1, '{"update_id": 1}', 1)`)
		w.holds(c.slot)
		w.alone("other")
		if held, err := w.h.HeldBesides(w.ctx, w.st.Q, "other"); err != nil || held != c.slot {
			t.Errorf("held by %q, %v", held, err)
		}
		if prev, err := w.take("other"); err != nil || prev != c.slot {
			t.Fatalf("from %q: %v", prev, err)
		}
		if n := w.count(`SELECT count(*) FROM addon_updates`); n != c.left {
			t.Errorf("after %q %d updates wait, want %d", c.slot, n, c.left)
		}
	}
}

// The getUpdates of the holder before ends with 403 as the bot moves, and what came for it meanwhile goes.
func TestMovedEndsTheCallsOfTheHolderBefore(t *testing.T) {
	w := newWorld(t)
	ctx, done := w.h.Track(w.ctx, "subs")
	defer done()
	w.comes(said(1, "late"))
	w.holds("other")
	if err := w.h.Moved(w.ctx, "subs"); err != nil {
		t.Fatal(err)
	}
	var refused *v3auth.Problem
	if !errors.As(context.Cause(ctx), &refused) || refused.Detail != "scope_denied" {
		t.Errorf("the call ended with %v", context.Cause(ctx))
	}
	if n := w.count(`SELECT count(*) FROM addon_updates`); n != 0 {
		t.Errorf("%d updates are left", n)
	}
}

// What the holder before put on the bot comes off whole, however slow Telegram is: the button first, each
// thing noted as it goes, the rest later, also after a restart. What the new holder puts there stays.
func TestFaceComesOffWhole(t *testing.T) {
	w := newWorld(t)
	tg := telegram.New(telegram.Config{Token: "1:x"})
	srv := httptest.NewServer(tg)
	defer srv.Close()
	bot := tgapi.NewClient(srv.URL, "1:x", nil)
	w.h.d.Client = func() *tgapi.Client { return bot }
	put := func(iid string, languages ...string) {
		t.Helper()
		if err := w.h.NoteFace(w.ctx, func(f *Face) {
			f.HeldBy(iid)
			for _, lang := range languages {
				f.SetCommands(lang, true)
			}
			f.SetMenuButton("web_app")
		}); err != nil {
			t.Fatal(err)
		}
	}
	face := func(what string, want Face) {
		t.Helper()
		if got, err := w.h.Face(w.ctx); err != nil || !got.equal(want) {
			t.Errorf("%s: %+v, %v, want %+v", what, got, err, want)
		}
	}
	off := func(from int) (languages []string) {
		for _, call := range tg.Calls(from) {
			if call.Method == "deleteMyCommands" {
				languages = append(languages, call.Str("language_code"))
			}
		}
		return languages
	}
	put("subs", "de", "en", "ru", "uk")
	left := 2 // so many languages Telegram takes, and then it fails
	tg.Answer("deleteMyCommands", func(telegram.Call) (any, *telegram.Refusal) {
		if left--; left < 0 {
			return nil, &telegram.Refusal{Code: 500, Description: "Internal Server Error"}
		}
		return true, nil
	})
	w.holds("other")
	if err := w.h.Moved(w.ctx, "subs"); err == nil {
		t.Error("nothing is told of what is left")
	}
	if calls := tg.Calls(0); calls[0].Method != "setChatMenuButton" {
		t.Errorf("%s goes before the button", calls[0].Method)
	}
	face("a part is off", Face{Left: []string{"en", "ru", "uk"}})

	put("other", "ru")
	from := tg.Count()
	left = 100
	w.h = w.holderOver(w.st) // the panel started again
	w.h.d.Client = func() *tgapi.Client { return bot }
	w.h.tidy(w.ctx)
	face("the rest is off", Face{Of: "other", Languages: []string{"ru"}, MenuButton: "web_app"})
	if got := off(from); !slices.Equal(got, []string{"en", "uk"}) {
		t.Errorf("off now: %q", got)
	}

	// The panel stopped between the change and Moved, and Telegram knows none of the languages.
	w.holds("subs")
	tg.Refuse("deleteMyCommands", telegram.Refusal{Code: 400, Description: "Bad Request: LANGUAGE_CODE_INVALID"}, 0)
	w.h.tidy(w.ctx)
	face("off without Moved", Face{})
	from = tg.Count()
	w.h.tidy(w.ctx)
	if n := tg.Count() - from; n != 0 {
		t.Errorf("%d calls with nothing left", n)
	}
}

// The new holder may be told of the bot, and put its own there, before Moved follows the change: that stays,
// and of the holder before all comes off, also what an addon of protocol 2 left, which nobody noted.
func TestMovedLeavesWhatTheNewHolderPut(t *testing.T) {
	for _, c := range []struct {
		name string
		put  func(*Face)
		want Face
		off  []string // the calls to Telegram
	}{
		{"all", func(f *Face) { f.SetCommands("", true); f.SetCommands("en", true); f.SetMenuButton("web_app") },
			Face{Of: "other", Languages: []string{"", "en"}, MenuButton: "web_app"}, []string{"deleteMyCommands ru"}},
		{"a language", func(f *Face) { f.SetCommands("en", true) },
			Face{Of: "other", Languages: []string{"en"}}, []string{"setChatMenuButton ", "deleteMyCommands ", "deleteMyCommands ru"}},
	} {
		w := newWorld(t)
		tg := telegram.New(telegram.Config{Token: "1:x"})
		srv := httptest.NewServer(tg)
		t.Cleanup(srv.Close)
		bot := tgapi.NewClient(srv.URL, "1:x", nil)
		w.h.d.Client = func() *tgapi.Client { return bot }
		note := func(iid string, put func(*Face)) {
			if err := w.h.NoteFace(w.ctx, func(f *Face) { f.HeldBy(iid); put(f) }); err != nil {
				t.Fatal(err)
			}
		}
		note("subs", func(f *Face) { f.SetCommands("en", true); f.SetCommands("ru", true); f.SetMenuButton("web_app") })
		w.holds("other")
		note("other", c.put)
		if err := w.h.Moved(w.ctx, "subs"); err != nil {
			t.Fatal(err)
		}
		if got, err := w.h.Face(w.ctx); err != nil || !got.equal(c.want) {
			t.Errorf("%s: %+v, %v, want %+v", c.name, got, err, c.want)
		}
		var off []string
		for _, call := range tg.Calls(0) {
			off = append(off, call.Method+" "+call.Str("language_code"))
		}
		if !slices.Equal(off, c.off) {
			t.Errorf("%s: Telegram is asked for %q, want %q", c.name, off, c.off)
		}
	}
}

// The note of the face is the panel's own, which its other calls wait for: addons that hold every connection
// of theirs do not hold it up.
func TestFaceIsNotedPastBusyAddons(t *testing.T) {
	w := newWorld(t)
	storetest.HoldAddons(t, w.st)
	soon, cancel := context.WithTimeout(store.ForAddon(w.ctx), 5*time.Second)
	defer cancel()
	if err := w.h.NoteFace(soon, func(f *Face) { f.HeldBy("subs"); f.SetCommands("ru", true) }); err != nil {
		t.Error(err)
	}
}
