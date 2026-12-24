package holder

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/activity"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/store/storetest"
)

// The parameters of getUpdates mean what they mean to Telegram.
func TestPollParameters(t *testing.T) {
	w := newWorld(t)
	for i := int64(1); i <= 4; i++ {
		w.comes(said(i, "hi"))
	}
	w.comes(press(5, 40, "m"))
	for _, c := range []struct {
		name string
		q    PollQuery
		want []int64
		left int64
	}{
		{"nothing confirmed", PollQuery{}, []int64{1, 2, 3, 4, 5}, 5},
		{"a limit", PollQuery{Limit: 2}, []int64{1, 2}, 5},
		{"an offset confirms", PollQuery{Offset: 3}, []int64{3, 4, 5}, 3},
		{"more than there are", PollQuery{Offset: -10}, []int64{3, 4, 5}, 3},
		{"the last two", PollQuery{Offset: -2}, []int64{4, 5}, 2},
		{"past all, for a moment", PollQuery{Offset: 6, Timeout: 50 * time.Millisecond}, []int64{}, 0},
		{"out of any range", PollQuery{Offset: math.MinInt64, Limit: -1, Timeout: -1}, []int64{}, 0},
	} {
		if got := idsOf(w.polled("subs", c.q)); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
		if left := w.count(`SELECT count(*) FROM addon_updates`); left != c.left {
			t.Errorf("%s: %d updates left, want %d", c.name, left, c.left)
		}
	}
}

// A holder that asks for some types alone has the others dropped, those that filled its buffer too.
func TestPollOfSomeTypes(t *testing.T) {
	w := newWorld(t)
	w.exec(`INSERT INTO addon_updates (update_id, body, created_at, holder_iid, tg_id, kind) SELECT n, '{}', 1, 'subs', 1, 'message' FROM generate_series(1, 2000) n`)
	presses := PollQuery{AllowedUpdates: []string{"callback_query", "poll"}}
	if got := idsOf(w.polled("subs", presses)); len(got) != 0 {
		t.Errorf("it got %v", got)
	}
	w.comes(press(2001, 40, "m"))
	if got := idsOf(w.polled("subs", presses)); !slices.Equal(got, []int64{2001}) {
		t.Errorf("it got %v", got)
	}
}

// The holder reads the people behind the updates it gets, each time it gets them (§6.9).
func TestPollIsCountedAsARead(t *testing.T) {
	w := newWorld(t)
	reads := activity.NewRecorder(w.st.Q, slog.New(slog.DiscardHandler), w.clock)
	w.h.d.Reads = reads
	w.polled("subs", PollQuery{})
	w.comes(said(1, "hi"))
	w.comes(press(2, 40, "m"))
	w.polled("subs", PollQuery{})
	w.polled("subs", PollQuery{Offset: 2})
	reads.Flush()
	if n := w.count(`SELECT count(*) FROM addon_activity WHERE iid = 'subs' AND kind = 'read' AND what = 'bot:holder' AND detail = 'bot_contacts' AND calls = 2 AND objects = 3`); n != 1 {
		t.Error("the updates are not counted as two reads of three people")
	}
}

// The numbers begin anew below the holder's offset with another bot, or after a week without updates:
// what it has not got is given all the same, and is confirmed as any other.
func TestNumbersThatBeginAnew(t *testing.T) {
	w := newWorld(t)
	step := func(what string, q PollQuery, want []int64, left int64) {
		t.Helper()
		if got := idsOf(w.polled("subs", q)); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", what, got, want)
		}
		if n := w.count(`SELECT count(*) FROM addon_updates`); n != left {
			t.Errorf("%s: %d updates left, want %d", what, n, left)
		}
	}
	w.comes(said(900, "hi"))
	step("the first", PollQuery{}, []int64{900}, 1)
	step("it is confirmed", PollQuery{Offset: 901}, []int64{}, 0)
	w.comes(said(100, "from a lower number"))
	w.comes(press(101, 40, "m"))
	step("lower numbers", PollQuery{Offset: 901, AllowedUpdates: []string{"message", "callback_query"}}, []int64{100, 101}, 2)
	step("they are confirmed", PollQuery{Offset: 102}, []int64{}, 0)
	// Of a type the holder does not ask for nothing is kept below its offset.
	w.comes(said(50, "nobody asked"))
	step("another type", PollQuery{Offset: 102, AllowedUpdates: []string{"callback_query"}}, []int64{}, 0)
	// What was never given goes with drop_pending_updates.
	w.comes(said(51, "dropped"))
	if err := w.h.Drop(w.ctx, principal("subs")); err != nil {
		t.Fatal(err)
	}
	step("after a drop", PollQuery{}, []int64{}, 0)
}

type polled struct {
	updates []json.RawMessage
	err     error
	took    time.Duration
}

// waiting starts a getUpdates of 50 seconds and returns once it waits.
func (w *world) waiting(iid string) <-chan polled {
	w.t.Helper()
	done := make(chan polled, 1)
	go func() {
		from := time.Now()
		updates, err := w.h.Poll(w.ctx, principal(iid), PollQuery{Timeout: 50 * time.Second})
		done <- polled{updates, err, time.Since(from)}
	}()
	time.Sleep(300 * time.Millisecond)
	return done
}

func (w *world) ended(done <-chan polled) polled {
	w.t.Helper()
	select {
	case p := <-done:
		return p
	case <-time.After(5 * time.Second):
		w.t.Fatal("the poll goes on")
		return polled{}
	}
}

func wantProblem(t *testing.T, err error, code addonauth.Code) {
	t.Helper()
	var p *v3auth.Problem
	if !errors.As(err, &p) || p.Detail != string(code) || p.Status != http.StatusForbidden {
		t.Fatalf("err %v, want %s", err, code)
	}
}

// Of two getUpdates the first ends with a conflict, and the second gets the update that comes.
func TestSecondPollEndsTheFirst(t *testing.T) {
	w := newWorld(t)
	first := w.waiting("subs")
	second := w.waiting("subs")
	if p := w.ended(first); !errors.Is(p.err, ErrConflict) {
		t.Fatalf("the first: %v", p.err)
	}
	w.comes(said(1, "hi"))
	if p := w.ended(second); p.err != nil || len(p.updates) != 1 {
		t.Fatalf("the second: %d updates, %v", len(p.updates), p.err)
	}
}

// A suspension ends the getUpdates that waits within a second, and the next ones; what came
// meanwhile is there once the installation is back.
func TestSuspensionEndsThePoll(t *testing.T) {
	w := newWorld(t)
	done := w.waiting("subs")
	tracked, over := w.h.Track(w.ctx, "subs")
	defer over()
	w.suspended("subs", true)
	from := time.Now()
	w.h.Revoke("subs")
	p := w.ended(done)
	wantProblem(t, p.err, addonauth.CodeGrantSuspended)
	if took := time.Since(from); took > time.Second {
		t.Errorf("it took %v", took)
	}
	wantProblem(t, context.Cause(tracked), addonauth.CodeGrantSuspended)
	w.comes(said(1, "hi"))
	_, err := w.h.Poll(w.ctx, principal("subs"), PollQuery{})
	wantProblem(t, err, addonauth.CodeGrantSuspended)
	w.suspended("subs", false)
	if got := idsOf(w.polled("subs", PollQuery{})); !slices.Equal(got, []int64{1}) {
		t.Fatalf("after its return: %v", got)
	}
}

// A suspension that comes between the look for updates and their handing out leaves the holder nothing: no
// update, no interaction and no account it could act for.
func TestSuspensionBeforeTheHandingOut(t *testing.T) {
	w := newWorld(t)
	w.comes(said(1, "hi"))
	found, err := w.h.updates.List(w.ctx, "subs", 0, nil, maxBatch)
	if err != nil || len(found) != 1 {
		t.Fatalf("%d updates, %v", len(found), err)
	}
	w.suspended("subs", true)
	given, err := w.h.handOut(w.ctx, principal("subs"), found)
	if len(given) != 0 {
		t.Errorf("it got %s", given)
	}
	wantProblem(t, err, addonauth.CodeGrantSuspended)
	if n := w.count(`SELECT (SELECT count(*) FROM addon_interactions) + (SELECT count(*) FROM addon_object_access) + (SELECT count(*) FROM addon_contacts)`); n != 0 {
		t.Errorf("it is opened %d things", n)
	}
}

// An installation gets what came while it held the bot: neither the updates of the holder before nor
// those that came while nobody did, which are the official bot's.
func TestEachHolderGetsItsOwn(t *testing.T) {
	w := newWorld(t)
	w.comes(said(1, "to subs"))
	w.holds("other")
	w.exec(`INSERT INTO addon_updates (update_id, body, created_at) VALUES (2, $1, 1)`, said(2, "to nobody"))
	w.comes(said(3, "to other"))
	_, err := w.h.Poll(w.ctx, principal("subs"), PollQuery{})
	wantProblem(t, err, addonauth.CodeScopeDenied)
	if got := idsOf(w.polled("other", PollQuery{})); !slices.Equal(got, []int64{3}) {
		t.Fatalf("other: %v", got)
	}
	w.holds("telegram")
	w.comes(said(4, "to telegram"))
	if got := idsOf(w.polled("telegram", PollQuery{})); !slices.Equal(got, []int64{2, 4}) {
		t.Fatalf("telegram: %v", got)
	}
	if err := w.h.Drop(w.ctx, principal("telegram")); err != nil {
		t.Fatal(err)
	}
	if n := w.count(`SELECT count(*) FROM addon_updates WHERE holder_iid <> 'telegram'`); n != 2 || w.count(`SELECT count(*) FROM addon_updates`) != 2 {
		t.Fatalf("a drop of its own: %d of the others left", n)
	}
	if iid, ok := w.h.Current(w.ctx); !ok || iid != "telegram" {
		t.Fatalf("the holder is %q, %t", iid, ok)
	}
	// The bot is an addon's of protocol 2 or nobody's: the updates go where they went.
	w.holds("v2")
	if iid, ok := w.h.Current(w.ctx); ok {
		t.Fatalf("%q holds the bot of protocol 2", iid)
	}
	w.comes(said(5, "to v2"))
	if !slices.Equal(w.before.got, []int64{5}) {
		t.Fatalf("protocol 2 got %v", w.before.got)
	}
}

// An update given again carries the same interaction, which lasts for two hours of it and no more;
// a new update of the account prolongs the ones that live.
func TestInteractions(t *testing.T) {
	w := newWorld(t)
	left := func(u given) time.Duration {
		t.Helper()
		row, err := v3store.NewInteractions(w.st.Q).InteractionByHash(w.ctx, "subs", hashOf(u.Mikan.Interaction))
		if err != nil {
			t.Fatal(err)
		}
		if row.TgID != account || row.Account != u.Mikan.Account || row.Source != v3auth.InteractionBot {
			t.Fatalf("the interaction %+v of %+v", row, u)
		}
		return row.ExpiresAt.Sub(w.clock())
	}
	w.comes(said(1, "hi"))
	first := w.polled("subs", PollQuery{})[0]
	handles, err := v3store.NewHandles(w.st.Q).Of(w.ctx, "subs", []int64{account})
	if err != nil || first.Mikan.Account != handles[account] {
		t.Fatalf("the account %q, in an event %q, %v", first.Mikan.Account, handles[account], err)
	}
	if left(first) != updateTTL {
		t.Fatalf("a new one lasts %v", left(first))
	}
	for range 5 {
		w.pass(20 * time.Minute)
		if again := w.polled("subs", PollQuery{})[0]; again.Mikan.Interaction != first.Mikan.Interaction {
			t.Fatal("given again it is another interaction")
		}
	}
	if left(first) != 20*time.Minute {
		t.Fatalf("100 minutes after the first time it lasts %v", left(first))
	}
	w.comes(said(2, "more"))
	both := w.polled("subs", PollQuery{})
	if both[1].Mikan.Interaction == first.Mikan.Interaction || left(both[0]) != updateTTL || left(both[1]) != updateTTL {
		t.Fatalf("a new update: %v and %v", left(both[0]), left(both[1]))
	}
	w.pass(31 * time.Minute)
	if again := w.polled("subs", PollQuery{}); left(again[0]) > 0 || left(again[1]) != updateTTL {
		t.Fatalf("past two hours: %v, the later one %v", left(again[0]), left(again[1]))
	}
	contact, err := v3store.NewObjectAccess(w.st.Q).IsContact(w.ctx, "subs", account, w.clock().Add(-time.Hour))
	if err != nil || !contact {
		t.Fatalf("a contact %t, %v", contact, err)
	}
	sources, err := v3store.NewObjectAccess(w.st.Q).Sources(w.ctx, "subs", v3auth.ResourceAccount, "555", w.clock())
	if err != nil || !slices.Equal(sources, []v3auth.AccessSource{v3auth.AccessInteraction}) {
		t.Fatalf("the account is open by %v, %v", sources, err)
	}
}

// A getUpdates of a hundred updates is as few statements as one of a single one.
func TestPollStatements(t *testing.T) {
	w := newWorld(t)
	for i := int64(1); i <= 101; i++ {
		w.comes(message(i, 1000+i, `,"text":"hi"`))
	}
	traced, trace, err := storetest.WithTrace(w.ctx, w.st)
	if err != nil {
		t.Fatal(err)
	}
	defer traced.Close()
	w.h = w.holderOver(traced)
	if got := w.polled("subs", PollQuery{Offset: 2}); len(got) != 100 {
		t.Fatalf("%d updates", len(got))
	}
	committed, outside := trace.Take()
	n := len(outside)
	for _, tx := range committed {
		n += len(tx)
	}
	if n == 0 || n > 10 {
		t.Fatalf("%d statements: %v outside, %v in transactions", n, outside, committed)
	}
}
