package inbox

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
)

// run starts the control lane as the panel does and stops it with the test, or by the function
// it gives.
func (h *controlHarness) run(t *testing.T) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	over := make(chan struct{})
	go func() {
		h.c.Run(ctx)
		close(over)
	}()
	stop = func() {
		cancel()
		<-over
	}
	t.Cleanup(stop)
	synctest.Wait()
	return stop
}

// restart is the panel started anew: the inbox and what the control lane remembers are gone, the
// database is as it was.
func (h *controlHarness) restart(t *testing.T, stop func()) (stopAgain func()) {
	t.Helper()
	h.d.Close()
	stop()
	h.d = New(h.clock, h.grantees, map[string]LaneSource{laneEvents: h.events})
	t.Cleanup(h.d.Close)
	h.c = NewControl(h.d, h.store, h.clock, h.c.log)
	return h.run(t)
}

// live polls the control lane, which gets nothing, so what is due finds the addon there.
func (h *controlHarness) live(t *testing.T) {
	t.Helper()
	h.none(t)
}

// next is what goes to the addon first once it polls the lane and the panel looks.
func (h *controlHarness) next(t *testing.T) Item {
	t.Helper()
	h.live(t)
	h.c.Wake()
	return h.one(t)
}

// tick is a round of Run: the clock moves by it with the control lane live all along.
func (h *controlHarness) tick(t *testing.T) {
	t.Helper()
	h.live(t)
	h.clock.Advance(liveWindow - time.Millisecond)
	h.live(t)
	h.clock.Advance(lookEvery - liveWindow + time.Millisecond)
	synctest.Wait()
}

// wantItem fails the test unless it is the item id of kind with body.
func wantItem(t *testing.T, it Item, id, kind, body string) {
	t.Helper()
	if it.ID.String() != id || it.Kind != kind || it.Lane != laneControl || string(it.Body) != body {
		t.Fatalf("got %s %s %s, want %s %s %s", it.ID, it.Kind, it.Body, id, kind, body)
	}
}

// failItem answers the item under lease with the addon's failure.
func (h *controlHarness) failItem(t *testing.T, lease, code string, retry bool) {
	t.Helper()
	if err := h.d.Answer(testIID, lease, Answer{Error: &AnswerError{Code: code, Retry: retry}}); err != nil {
		t.Fatal(err)
	}
	synctest.Wait()
}

func TestChangeOfTheGrantGoesOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newControlHarness(t)
		h.run(t)
		h.tick(t)
		h.none(t) // the handshake told the grant of rev 7

		h.store.change(testIID, func(r *runtimeRow) { r.grantRev = 8 })
		h.c.Wake()
		it := h.one(t)
		wantItem(t, it, "grant.changed_8", "grant.changed", `{"rev":8}`)
		if it.DeadlineMS != 30000 {
			t.Errorf("deadline_ms %d, want 30000", it.DeadlineMS)
		}
		h.answer(t, it.Lease, `{}`)
		synctest.Wait()
		if r := h.store.row(testIID); r.grantSeen != 8 {
			t.Fatalf("after the answer the database has %v", r)
		}
		for range 3 {
			h.tick(t)
			h.none(t)
		}

		// Without Wake a change goes within a round.
		h.store.change(testIID, func(r *runtimeRow) { r.grantRev = 9 })
		h.tick(t)
		wantItem(t, h.one(t), "grant.changed_9", "grant.changed", `{"rev":9}`)
	})
}

// A change the addon had and did not answer goes no more in this run of the panel, as it may have
// taken it in, and once more when the panel starts anew. A handshake meanwhile told it all.
func TestChangeWithoutAnAnswerGoesAgainAfterARestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newControlHarness(t)
		stop := h.run(t)
		h.store.change(testIID, func(r *runtimeRow) { r.grantRev, r.settingsRev = 8, 4 })
		wantItem(t, h.next(t), "grant.changed_8", "grant.changed", `{"rev":8}`)
		h.clock.Advance(newsDeadline)
		wantItem(t, h.next(t), "settings.changed_4", "settings.changed", `{"rev":4}`) // the lane is not held up
		h.clock.Advance(newsDeadline)
		for range 10 {
			h.tick(t)
			h.none(t)
		}

		stop = h.restart(t, stop)
		wantItem(t, h.next(t), "grant.changed_8", "grant.changed", `{"rev":8}`)
		h.store.change(testIID, func(r *runtimeRow) { r.grantSeen = 8 }) // the handshake it made upon it
		h.clock.Advance(newsDeadline)
		wantItem(t, h.next(t), "settings.changed_4", "settings.changed", `{"rev":4}`)

		h.restart(t, stop)
		it := h.next(t)
		wantItem(t, it, "settings.changed_4", "settings.changed", `{"rev":4}`)
		h.answer(t, it.Lease, `{}`)
		synctest.Wait()
		if r := h.store.row(testIID); r.settingsRev != 0 {
			t.Fatalf("after the answer the database has %v", r)
		}
		h.none(t)
	})
}

// A change saved while the addon takes in the one before goes after it: the answer to the first
// is not one to the second.
func TestChangeOnTopOfAChange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newControlHarness(t)
		h.run(t)
		h.store.change(testIID, func(r *runtimeRow) { r.settingsRev = 4 })
		first := h.next(t)
		h.store.change(testIID, func(r *runtimeRow) { r.settingsRev = 5 })
		h.c.Wake()
		h.none(t)
		h.answer(t, first.Lease, `{}`)
		wantItem(t, h.one(t), "settings.changed_5", "settings.changed", `{"rev":5}`)
	})
}

// An addon that asks for a change again gets it in 30 seconds under the same id, three times in
// all; one that failed it for good has had it.
func TestChangeTheAddonAsksForAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newControlHarness(t)
		h.run(t)
		h.store.change(testIID, func(r *runtimeRow) { r.settingsRev = 4 })
		h.live(t)
		h.c.Wake()
		for n := 1; n <= newsTries; n++ {
			it := h.one(t)
			wantItem(t, it, "settings.changed_4", "settings.changed", `{"rev":4}`)
			h.failItem(t, it.Lease, "reload_failed", true)
			h.none(t)
			h.clock.Advance(retryPause - time.Millisecond)
			h.none(t)
			h.clock.Advance(time.Millisecond)
		}
		for range 10 {
			h.tick(t)
			h.none(t)
		}
		if r := h.store.row(testIID); r.settingsRev != 4 {
			t.Fatalf("the database has %v, want rev 4 due for the next run of the panel", r)
		}

		h.store.change(testIID, func(r *runtimeRow) { r.settingsRev = 5 })
		h.c.Wake()
		it := h.one(t)
		wantItem(t, it, "settings.changed_5", "settings.changed", `{"rev":5}`)
		h.failItem(t, it.Lease, "bad_settings", false)
		if r := h.store.row(testIID); r.settingsRev != 0 {
			t.Fatalf("a change failed for good leaves %v", r)
		}
	})
}

// What the panel remembers of an item goes once the database has it due no more: an installation
// removed and installed anew counts its revs from the start, and hears of one it never had.
func TestRevsOfANewInstallationAreNew(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newControlHarness(t)
		h.run(t)
		h.store.change(testIID, func(r *runtimeRow) { r.grantRev, r.settingsRev = 8, 2 })
		h.next(t)
		h.clock.Advance(newsDeadline)
		h.next(t)
		h.clock.Advance(newsDeadline) // neither was answered
		h.store.change(testIID, func(r *runtimeRow) { r.grantRev, r.grantSeen, r.settingsRev = 1, 1, 0 })
		h.tick(t)
		h.none(t)
		h.store.change(testIID, func(r *runtimeRow) { r.settingsRev = 2 })
		wantItem(t, h.next(t), "settings.changed_2", "settings.changed", `{"rev":2}`)
	})
}

// The data move once after an update: to the build that runs, within the kind's 60 seconds, which
// the addon extends to 10 minutes.
func TestMigrationGoesOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newControlHarness(t)
		h.run(t)
		h.store.change(testIID, func(r *runtimeRow) { r.dataOf = "1.3.2" })
		it := h.next(t)
		wantItem(t, it, "lifecycle.migrate_1797000000", "lifecycle.migrate", `{"from":"1.3.2","to":"1.4.0"}`)
		if it.DeadlineMS != 60000 {
			t.Errorf("deadline_ms %d, want 60000", it.DeadlineMS)
		}
		for range 9 {
			h.clock.Advance(59 * time.Second)
			if left, err := h.d.Extend(t.Context(), h.g, it.Lease, time.Minute); err != nil || left != time.Minute {
				t.Fatalf("extend: %v left, %v", left, err)
			}
			h.none(t)
		}
		h.clock.Advance(59 * time.Second)
		if left, err := h.d.Extend(t.Context(), h.g, it.Lease, time.Minute); err != nil || left != 10*time.Second {
			t.Fatalf("590 seconds after the delivery: %v left, %v, want the 10 seconds to 10 minutes", left, err)
		}
		h.answer(t, it.Lease, `{}`)
		synctest.Wait()
		if r := h.store.row(testIID); r.dataOf != "1.4.0" || r.failures != 0 {
			t.Fatalf("after the answer the database has %v", r)
		}
		h.tick(t)
		h.none(t)
	})
}

// A move of the data that fails goes again in 30 seconds, no answer being a failure as well, and
// the third failure is the last. A failure the addon does not want to try again is the last at
// once.
func TestMigrationFails(t *testing.T) {
	t.Run("three times", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			h := newControlHarness(t)
			h.run(t)
			h.store.change(testIID, func(r *runtimeRow) { r.dataOf = "1.3.2" })
			h.live(t)
			h.c.Wake()
			id := ""
			for n, fail := range []func(lease string){
				func(lease string) { h.failItem(t, lease, "db_locked", true) },
				func(string) { h.clock.Advance(time.Minute); synctest.Wait() },
				func(lease string) { h.failItem(t, lease, "db_gone", true) },
			} {
				it := h.one(t)
				if n > 0 && it.ID.String() != id {
					t.Fatalf("the id is %s after %s", it.ID, id)
				}
				id = it.ID.String()
				fail(it.Lease)
				want := []string{"db_locked", string(addonauth.CodeAddonTimeout), "db_gone"}[n]
				if r := h.store.row(testIID); r.failures != n+1 || r.code != want {
					t.Fatalf("after failure %d the database has %v, want %s", n+1, r, want)
				}
				h.clock.Advance(retryPause - time.Millisecond)
				h.none(t)
				h.clock.Advance(time.Millisecond)
			}
			for range 3 {
				h.tick(t)
				h.none(t)
			}
		})
	})
	t.Run("for good", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			h := newControlHarness(t)
			h.run(t)
			h.store.change(testIID, func(r *runtimeRow) { r.dataOf = "1.3.2" })
			h.failItem(t, h.next(t).Lease, "cannot_go_back", false)
			if r := h.store.row(testIID); r.failures != v3auth.MigrateFailuresMax || r.code != "cannot_go_back" {
				t.Fatalf("the database has %v", r)
			}
			h.clock.Advance(retryPause)
			h.none(t)
			// The failures are the database's to count: an update that started them over is a new try.
			h.store.change(testIID, func(r *runtimeRow) { r.failures = 0 })
			h.c.Wake()
			h.one(t)
		})
	})
}

// The host may replace the process in the middle of a move of its data: by an update, or with new
// credentials alone. The one that had the item is gone, though it extended the lease to 10 minutes,
// and so is one that was yet to take it. The new one hears of the move with its first poll: from the
// version the data are of, to its own. The move cut short is no failure.
func TestNewProcessMovesTheDataAtOnce(t *testing.T) {
	for _, tc := range []struct {
		name  string
		taken bool
		runs  string // the version of the new process
	}{
		{"an update with the move in hand", true, "1.5.0"},
		{"an update before the move was taken", false, "1.5.0"},
		{"new credentials with the move in hand", true, "1.4.0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newControlHarness(t)
				h.startEpoch(1)
				h.run(t)
				h.store.change(testIID, func(r *runtimeRow) { r.dataOf = "1.3.2" })
				h.live(t)
				h.c.Wake()
				synctest.Wait()
				if tc.taken {
					if left, err := h.d.Extend(t.Context(), h.g, h.one(t).Lease, 10*time.Minute); err != nil || left != 10*time.Minute {
						t.Fatalf("extend: %v left, %v", left, err)
					}
				}

				h.store.change(testIID, func(r *runtimeRow) { r.runs = tc.runs })
				h.startEpoch(2)
				got := ended(t, h.pollWith(t.Context(), h.pollRequest(laneControl)))
				if got.err != nil {
					t.Fatal(got.err)
				}
				lease := leaseOf(t, got.items)
				wantItem(t, got.items[0], "lifecycle.migrate_1797000000", "lifecycle.migrate", `{"from":"1.3.2","to":"`+tc.runs+`"}`)
				if r := h.store.row(testIID); r.failures != 0 {
					t.Fatalf("the database has %v", r)
				}
				h.answer(t, lease, `{}`)
				synctest.Wait()
				if r := h.store.row(testIID); r.dataOf != tc.runs {
					t.Fatalf("after the answer the database has %v", r)
				}
			})
		})
	}
}

// An item the addon never had is due as before and counts as no failure: the access was revoked
// under it, no poll came for it, or the panel stopped.
func TestItemTheAddonNeverHadIsDueStill(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newControlHarness(t)
		stop := h.run(t)
		h.store.change(testIID, func(r *runtimeRow) { r.dataOf = "1.3.2" })
		h.next(t)
		h.d.Revoke(testIID) // suspended: what it had in hand is void
		synctest.Wait()
		h.clock.Advance(time.Hour)
		h.live(t)
		h.c.Wake()
		synctest.Wait()
		h.clock.Advance(time.Minute) // the addon went away before it took the item
		synctest.Wait()
		h.next(t)
		h.restart(t, stop)
		if r := h.store.row(testIID); r.failures != 0 || r.dataOf != "1.3.2" {
			t.Fatalf("the database has %v", r)
		}
		h.answer(t, h.next(t).Lease, `{}`)
		synctest.Wait()
		if r := h.store.row(testIID); r.dataOf != "1.4.0" {
			t.Fatalf("the database has %v", r)
		}
	})
}

// An addon hears of nothing else before its data are its own: the move goes first, then the rest,
// one at a time. A move that failed holds up nothing while it waits for its next try.
func TestDueItemsGoOneByOne(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newControlHarness(t)
		h.run(t)
		h.store.change(testIID, func(r *runtimeRow) { r.grantRev, r.settingsRev, r.dataOf = 8, 4, "1.3.2" })
		move := h.next(t)
		if move.Kind != "lifecycle.migrate" {
			t.Fatalf("got %s first", move.Kind)
		}
		h.none(t)
		h.failItem(t, move.Lease, "db_locked", true)
		for _, kind := range []string{"grant.changed", "settings.changed"} {
			it := h.one(t)
			if it.Kind != kind {
				t.Fatalf("got %s, want %s", it.Kind, kind)
			}
			h.none(t)
			h.answer(t, it.Lease, `{}`)
		}
		h.none(t)
		h.clock.Advance(retryPause)
		if it := h.next(t); it.Kind != "lifecycle.migrate" {
			t.Fatalf("got %s after the pause", it.Kind)
		}
	})
}

// What an admin waits for takes the place of the panel's own item in the queue, and that one goes
// after it. One the addon has in hand holds up neither: the admin's waits behind it.
func TestAdminsItemGoesFirst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newControlHarness(t)
		h.run(t)
		h.live(t)
		h.store.change(testIID, func(r *runtimeRow) { r.settingsRev = 4 })
		h.c.Wake()
		synctest.Wait() // settings.changed waits for a poll
		c := started(func() (Verdict, error) { return h.c.Configure(t.Context(), testIID, Proposal{}) })
		pending(t, c)
		it := h.one(t)
		if it.Kind != "configure" {
			t.Fatalf("got %s before the admin's configure", it.Kind)
		}
		h.answer(t, it.Lease, `{"ok":true}`)
		if got := ended(t, c); got.err != nil {
			t.Fatal(got.err)
		}
		h.tick(t)
		mine := h.one(t)
		wantItem(t, mine, "settings.changed_4", "settings.changed", `{"rev":4}`)
		c = started(func() (Verdict, error) { return h.c.Configure(t.Context(), testIID, Proposal{}) })
		pending(t, c)
		h.none(t)
		h.answer(t, mine.Lease, `{}`)
		if it = h.one(t); it.Kind != "configure" {
			t.Fatalf("got %s after the panel's own", it.Kind)
		}
	})
}

// With no addon that polls the lane the panel asks its database nothing.
func TestNoPollNoRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newControlHarness(t)
		h.run(t)
		h.store.change(testIID, func(r *runtimeRow) { r.grantRev = 8 })
		h.pollNow(t, laneInteractive)
		h.clock.Advance(10 * lookEvery)
		synctest.Wait()
		if n := h.store.count(); n != 0 {
			t.Fatalf("%d reads of the database", n)
		}
		h.live(t)
		h.clock.Advance(lookEvery - time.Millisecond)
		synctest.Wait()
		if n := h.store.count(); n > 1 {
			t.Fatalf("%d reads in one round", n)
		}
	})
}

// An addon that takes its time holds up no other.
func TestSlowAddonHoldsUpNoOther(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newControlHarness(t)
		h.run(t)
		other := grantee(otherIID, allLanes...)
		h.store.change(testIID, func(r *runtimeRow) { r.dataOf = "1.3.2" })
		h.store.change(otherIID, func(r *runtimeRow) { r.settingsRev = 2 })
		h.next(t) // it moves its data for a while
		h.pollNowAs(t, other, laneControl)
		h.c.Wake()
		synctest.Wait()
		items := h.pollNowAs(t, other, laneControl)
		wantItem(t, items[0], "settings.changed_2", "settings.changed", `{"rev":2}`)
		if err := h.d.Answer(otherIID, leaseOf(t, items), Answer{OK: true}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if r := h.store.row(otherIID); r.settingsRev != 0 {
			t.Fatalf("the other has %v", r)
		}
	})
}

// A database that is down loses nothing and sends nothing twice: what could not be read goes once
// it can be, and what came of an item is stored once it can be, with nothing new to the addon
// before that.
func TestDatabaseThatIsDown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newControlHarness(t)
		h.run(t)
		down := errors.New("the database is down")
		h.store.fail(down, nil)
		h.store.change(testIID, func(r *runtimeRow) { r.settingsRev = 4 })
		h.tick(t)
		h.none(t)

		h.store.fail(nil, down)
		h.tick(t)
		h.answer(t, h.one(t).Lease, `{}`)
		h.store.change(testIID, func(r *runtimeRow) { r.grantRev = 8 })
		for range 3 {
			h.tick(t)
			h.none(t)
		}
		h.store.fail(nil, nil)
		h.clock.Advance(lookEvery)
		synctest.Wait()
		if r := h.store.row(testIID); r.settingsRev != 0 {
			t.Fatalf("with the database back it has %v", r)
		}
		wantItem(t, h.next(t), "grant.changed_8", "grant.changed", `{"rev":8}`)
	})
}

// What came of a move of the data reaches the database though it does not take it at first: a move
// that is done goes no more, and one that failed counts as a failure and goes again 30 seconds after
// it, as with a database that is well.
func TestOutcomeOfAMoveOutlivesAFailedWrite(t *testing.T) {
	for _, tc := range []struct {
		name string
		end  func(t *testing.T, h *controlHarness, lease string)
		// What the database is to have: the version the data are of and the code of the one failure.
		dataOf, code string
	}{
		{"done", func(t *testing.T, h *controlHarness, lease string) { h.answer(t, lease, `{}`) }, "1.4.0", ""},
		{"failed", func(t *testing.T, h *controlHarness, lease string) { h.failItem(t, lease, "db_locked", true) }, "1.3.2", "db_locked"},
		{"no answer", func(_ *testing.T, h *controlHarness, _ string) { h.clock.Advance(time.Minute) }, "1.3.2", string(addonauth.CodeAddonTimeout)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newControlHarness(t)
				h.run(t)
				h.store.change(testIID, func(r *runtimeRow) { r.dataOf = "1.3.2" })
				it := h.next(t)
				h.store.fail(nil, errors.New("the database is down"))
				tc.end(t, h, it.Lease)
				synctest.Wait()
				h.store.fail(nil, nil)
				h.none(t)
				h.clock.Advance(lookEvery)
				synctest.Wait()
				failures := 0
				if tc.code != "" {
					failures = 1
				}
				if r := h.store.row(testIID); r.dataOf != tc.dataOf || r.failures != failures || r.code != tc.code {
					t.Fatalf("with the database back it has %v", r)
				}
				h.clock.Advance(retryPause - lookEvery - time.Millisecond)
				h.none(t)
				h.clock.Advance(time.Millisecond)
				if tc.code == "" {
					h.tick(t)
					h.none(t)
					return
				}
				again := h.one(t)
				wantItem(t, again, it.ID.String(), it.Kind, string(it.Body))
				h.answer(t, again.Lease, `{}`)
				synctest.Wait()
				if r := h.store.row(testIID); r.dataOf != "1.4.0" || r.failures != 0 {
					t.Fatalf("after the second try the database has %v", r)
				}
			})
		})
	}
}

// Run ends with the panel, and the item on its way with it: the addon learns that its answer did
// not count, and the item is due as before.
func TestRunEndsWithThePanel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newControlHarness(t)
		stop := h.run(t)
		h.store.change(testIID, func(r *runtimeRow) { r.dataOf = "1.3.2" })
		lease := h.next(t).Lease
		stop() // returns: nothing waits out the 60 seconds
		wantProblem(t, h.d.Answer(testIID, lease, Answer{OK: true, Result: json.RawMessage(`{}`)}), addonauth.CodeLeaseUnknown, "")
		if r := h.store.row(testIID); r.dataOf != "1.3.2" || r.failures != 0 {
			t.Fatalf("the database has %v", r)
		}
	})
}

// What an addon answered counts: until it is stored the item does not go again, and a panel that
// stops meanwhile stores it before Run ends.
func TestAnswerIsStoredThoughThePanelStops(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newControlHarness(t)
		stop := h.run(t)
		h.store.change(testIID, func(r *runtimeRow) { r.dataOf = "1.3.2" })
		stored := make(chan struct{})
		var ended error
		h.store.hook(func(ctx context.Context) {
			<-stored
			ended = ctx.Err()
		})
		h.answer(t, h.next(t).Lease, `{}`)
		h.c.Wake()
		h.none(t) // the database has the move due still
		stopped := make(chan struct{})
		go func() {
			stop()
			close(stopped)
		}()
		pending(t, stopped)
		close(stored)
		synctest.Wait()
		<-stopped
		if r := h.store.row(testIID); r.dataOf != "1.4.0" || ended != nil {
			t.Fatalf("the database has %v, stored with a context that is over: %v", r, ended)
		}
	})
}

// A panel that stops tries once more to store what the database did not take, and no longer than
// storeTimeout: Run ends though the database hangs.
func TestPanelThatStopsWaitsForNoDatabase(t *testing.T) {
	t.Run("one that is back", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			h := newControlHarness(t)
			stop := h.run(t)
			h.store.change(testIID, func(r *runtimeRow) { r.dataOf = "1.3.2" })
			lease := h.next(t).Lease
			h.store.fail(nil, errors.New("the database is down"))
			h.answer(t, lease, `{}`)
			synctest.Wait()
			h.store.fail(nil, nil)
			stop()
			if r := h.store.row(testIID); r.dataOf != "1.4.0" {
				t.Fatalf("the database has %v", r)
			}
		})
	})
	t.Run("one that is down", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			h := newControlHarness(t)
			stop := h.run(t)
			h.store.change(testIID, func(r *runtimeRow) { r.dataOf = "1.3.2" })
			lease := h.next(t).Lease
			h.store.fail(nil, errors.New("the database is down"))
			h.answer(t, lease, `{}`)
			synctest.Wait()
			stop() // returns
		})
	})
	t.Run("one that hangs", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			h := newControlHarness(t)
			stop := h.run(t)
			h.store.change(testIID, func(r *runtimeRow) { r.dataOf = "1.3.2" })
			lease := h.next(t).Lease
			h.store.hook(func(ctx context.Context) { <-ctx.Done() })
			h.answer(t, lease, `{}`)
			synctest.Wait()
			start := time.Now() // the bubble's clock: it moves once everything waits
			stop()
			if took := time.Since(start); took != storeTimeout {
				t.Fatalf("Run ended in %v, want %v", took, storeTimeout)
			}
		})
	})
}
