package holder

import (
	"context"
	"errors"
	"testing"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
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
