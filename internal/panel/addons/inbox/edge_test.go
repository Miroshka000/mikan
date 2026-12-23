package inbox

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/spec"
)

func TestSystemClockRunsAndStopsItsTimers(t *testing.T) {
	ran := make(chan struct{})
	SystemClock{}.AfterFunc(time.Millisecond, func() { close(ran) })
	<-ran
	if !(SystemClock{}).AfterFunc(time.Hour, func() {}).Stop() {
		t.Error("Stop of a timer that has not run is false")
	}
	if (SystemClock{}).Now().IsZero() {
		t.Error("Now is zero")
	}
}

func TestNewRefusesASourceOfALaneItKeepsInMemory(t *testing.T) {
	for _, lane := range []string{laneInteractive, "x.unknown"} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("a source of %q: no panic", lane)
				}
			}()
			New(newFakeClock(), &fakeGrantees{}, map[string]LaneSource{lane: &fakeSource{}})
		}()
	}
}

func TestCallWithAnEndedContextPutsNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.pollNow(t, laneInteractive)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := h.d.Call(ctx, testIID, request("call_1", "ui.rpc", 0)); !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v, want context.Canceled", err)
		}
		if items := h.pollNow(t, laneInteractive); len(items) != 0 {
			t.Fatalf("got %+v", items)
		}
	})
}

func TestRevokeOfAnInstallationWithNothingHere(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.d.Revoke(otherIID)
		h.pollNow(t, laneInteractive)
		h.d.Revoke(testIID)
		if len(h.d.installs) != 0 {
			t.Errorf("the dispatcher still holds %d installations", len(h.d.installs))
		}
	})
}

func TestPollOfNoInstallationIsAMistake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		if _, err := h.d.Poll(t.Context(), PollRequest{Lanes: allLanes, Max: 1}); err == nil {
			t.Fatal("no error")
		}
	})
}

func TestCredentialThatReadsAnotherInstallationEndsThePoll(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		p := h.poll(t.Context(), h.g, []string{laneInteractive}, 8, 25*time.Second)
		pending(t, p)
		h.grantees.set(grantee(otherIID, allLanes...), nil)
		h.call(t.Context(), request("call_1", "ui.rpc", 0))
		if got := ended(t, p); got.err == nil || len(got.items) != 0 {
			t.Fatalf("got %+v, want an error and no items", got)
		}
	})
}

func TestPollThatRunsOutOfRoomAsksNoFurtherLane(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.pollNow(t, laneControl, laneInteractive)
		takes, _ := h.events.stats()
		h.queue(t, request("cfg_1", "configure", 30*time.Second))
		h.queue(t, request("call_1", "ui.rpc", 0))
		got := ended(t, h.poll(t.Context(), h.g, []string{laneControl, laneInteractive, laneEvents}, 1, 0))
		if got.err != nil || len(got.items) != 1 || got.items[0].Kind != "configure" {
			t.Fatalf("got %+v, want the configure item alone", got)
		}
		if now, _ := h.events.stats(); now != takes {
			t.Error("the source was asked with no room left")
		}
	})
}

func TestRevokedPollTakesNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.pollNow(t, laneInteractive)
		h.queue(t, request("call_1", "ui.rpc", 0))
		w := newWaiter(h.g.Principal, []string{laneInteractive}, nil)
		w.revoked = true
		if calls := h.d.take(w, laneInteractive, 8); len(calls) != 0 {
			t.Fatalf("a revoked poll took %d items", len(calls))
		}
	})
}

func TestItemThatEndedBeforeTheRestoreStaysEnded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.pollNow(t, laneInteractive)
		c := h.queue(t, request("call_1", "ui.rpc", 10*time.Second))
		broken := errors.New("the database is gone")
		h.events.hook(func() { h.clock.Advance(10 * time.Second) }) // the source is slow past the deadline
		h.events.fail(broken)
		got := ended(t, h.poll(t.Context(), h.g, []string{laneInteractive, laneEvents}, 8, 0))
		if !errors.Is(got.err, broken) {
			t.Fatalf("poll: %v, want the source's error", got.err)
		}
		if got := ended(t, c); !errors.Is(got.err, ErrUnavailable) || errors.Is(got.err, ErrTimeout) {
			t.Fatalf("call: %v, want ErrUnavailable: no poll handed the item out", got.err)
		}
		h.events.hook(nil)
		h.events.fail(nil)
		if items := h.pollNow(t, laneInteractive); len(items) != 0 {
			t.Fatalf("an ended item came back: %+v", items)
		}
	})
}

func TestAnswerOfAnItemThatEndedDuringItsCheckIsUnknown(t *testing.T) {
	for name, pass := range map[string]func(*fakeClock, time.Duration){
		"its timer ran":         (*fakeClock).Advance,
		"its timer has not run": (*fakeClock).Jump,
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newHarness(t)
				h.pollNow(t, laneControl)
				r := request("cfg_1", "configure", 10*time.Second)
				r.Check = func(Answer) error {
					pass(h.clock, 10*time.Second) // a slow check runs past the deadline
					return nil
				}
				h.queue(t, r)
				lease := leaseOf(t, h.pollNow(t, laneControl))
				wantProblem(t, h.d.Answer(testIID, lease, Answer{OK: true}), addonauth.CodeLeaseUnknown, "")
			})
		})
	}
}

func TestLeasePastItsDeadlineIsUnknownBeforeItsTimerRuns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.pollNow(t, laneControl)
		c := h.queue(t, request("mig_1", "lifecycle.migrate", 0))
		lease := leaseOf(t, h.pollNow(t, laneControl))
		h.clock.Jump(time.Minute)
		_, err := h.d.Extend(t.Context(), h.g, lease, time.Minute)
		wantProblem(t, err, addonauth.CodeLeaseUnknown, "")
		wantProblem(t, h.d.Answer(testIID, lease, Answer{OK: true}), addonauth.CodeLeaseUnknown, "")
		h.clock.Advance(0)
		if got := ended(t, c); !errors.Is(got.err, ErrTimeout) {
			t.Fatalf("call: %v, want ErrTimeout once the timer runs", got.err)
		}
	})
}

func TestItemThatCameBeforeTheWaitEndsItAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		var c *call
		h.events.hook(func() {
			// While the poll looks at the source it waits on nothing, so Call wakes no one.
			h.events.hook(nil)
			r, err := request("call_1", "ui.rpc", 0).prepared()
			if err == nil {
				c, err = h.d.enqueue(testIID, r)
			}
			if err != nil {
				t.Error(err)
			}
		})
		got := ended(t, h.poll(t.Context(), h.g, []string{laneInteractive, laneEvents}, 8, 25*time.Second))
		if got.err != nil || len(got.items) != 1 || got.items[0].ID.String() != "call_1" || h.grantees.count() != 1 {
			t.Fatalf("got %+v after %d reads, want call_1 after one", got, h.grantees.count())
		}
		if c == nil || c.state != leased {
			t.Fatal("the item is not in flight")
		}
	})
}

func TestWakesDuringTheReadAreSpentByTheLookThatFollows(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		p := h.poll(t.Context(), h.g, []string{laneEvents}, 100, 25*time.Second)
		pending(t, p)
		h.grantees.hook(func() {
			h.grantees.hook(nil)
			h.d.Wake(laneEvents) // new events, which the look after this read sees
			h.d.Wake(laneEvents)
		})
		h.d.Wake(laneEvents)
		pending(t, p)
		if n := h.grantees.count(); n != 1 {
			t.Fatalf("%d reads, want 1: the wakes the look saw woke the poll again", n)
		}
		h.events.give(event(5))
		h.d.Wake(laneEvents)
		if got := ended(t, p); got.err != nil || len(got.items) != 1 || h.grantees.count() != 2 {
			t.Fatalf("got %+v after %d reads, want the event after 2", got, h.grantees.count())
		}
	})
}

// A panic of Grantees or of a source, which net/http recovers as it does any handler's, ends the
// poll as an error does: what it took from memory goes to the next poll, it no longer counts
// among the installation's polls, and it keeps no lane live.
func TestAPanicOfASourceOrGranteesCountsThePollOut(t *testing.T) {
	for name, panicking := range map[string]panickingPoll{
		"a source's Take":                takePanics,
		"the read after a wake":          readAfterAWakePanics,
		"the first read of a stale poll": staleReadPanics,
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newHarness(t)
				h.pollNow(t, laneInteractive, lanePayments) // the lanes are live: a call waits for the next poll
				for i := range spec.InboxPendingPollsMax {
					id := fmt.Sprintf("call_%d", i+1)
					c, p := panicking(t, h, request(id, "ui.rpc", 0))
					if p == nil {
						t.Fatal("the poll did not panic")
					}
					items := h.pollNow(t, laneInteractive)
					lease := leaseOf(t, items)
					if got := items[0].ID.String(); got != id {
						t.Fatalf("the next poll got %s, want %s", got, id)
					}
					h.answer(t, lease, `{}`)
					if got := ended(t, c); got.err != nil {
						t.Fatalf("call %s: %v", id, got.err)
					}
				}
				h.clock.Advance(liveWindow)
				if h.d.Live(testIID, laneInteractive) || h.d.Live(testIID, lanePayments) {
					t.Fatal("a lane is live past liveWindow after the last poll that answered")
				}
				h.pollNow(t, laneInteractive, lanePayments) // no 429: the polls that panicked hold no place
			})
		})
	}
}

// panickingPoll calls r, and a poll of the test's installation panics on its way. It returns the
// call, which waits for the next poll, and what the poll panicked with.
type panickingPoll func(t *testing.T, h *harness, r Request) (<-chan called, any)

// bug panics as a bug of Grantees or of a source would.
func bug() { panic("inbox test: a bug of Grantees or of a source") }

// takePanics queues r, which the poll takes from memory before the source of the lane after it
// panics.
func takePanics(t *testing.T, h *harness, r Request) (<-chan called, any) {
	c := h.queue(t, r)
	h.events.hook(bug)
	defer h.events.hook(nil)
	return c, ended(t, h.pollRecovering(t.Context(), h.pollRequest(laneInteractive, lanePayments, laneEvents)))
}

// readAfterAWakePanics wakes a waiting poll with r, and the poll's read of its credential panics.
func readAfterAWakePanics(t *testing.T, h *harness, r Request) (<-chan called, any) {
	p := h.pollRecovering(t.Context(), h.pollRequest(laneInteractive, lanePayments))
	pending(t, p)
	h.grantees.hook(bug)
	defer h.grantees.hook(nil)
	c := h.call(t.Context(), r)
	return c, ended(t, p)
}

// staleReadPanics queues r, and a poll whose credential its middleware read long ago panics as
// it reads it again.
func staleReadPanics(t *testing.T, h *harness, r Request) (<-chan called, any) {
	c := h.queue(t, r)
	h.grantees.hook(bug)
	defer h.grantees.hook(nil)
	req := h.pollRequest(laneInteractive, lanePayments)
	req.ReadAt = time.Time{}
	return c, ended(t, h.pollRecovering(t.Context(), req))
}
