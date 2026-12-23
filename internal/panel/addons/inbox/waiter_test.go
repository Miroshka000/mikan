package inbox

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"mikan/internal/panel/addons/spec"
)

// A source holds one batch of an installation at a time, so one poll may take it: a wake costs
// the installation one read of its credential and one look at the source, not one per poll.
func TestWakeLooksOncePerInstallation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		var polls []<-chan polled
		for range spec.InboxPendingPollsMax {
			polls = append(polls, h.poll(t.Context(), h.g, []string{laneEvents}, 100, 25*time.Second))
		}
		synctest.Wait()
		before, _ := h.events.stats() // each poll looked once as it came
		h.d.Wake(laneEvents)          // an event of another installation
		synctest.Wait()
		if takes, _ := h.events.stats(); takes-before != 1 || h.grantees.count() != 1 {
			t.Fatalf("one wake: %d looks after %d reads, want 1 and 1", takes-before, h.grantees.count())
		}
		h.events.give(event(81234))
		h.d.Wake(laneEvents)
		synctest.Wait()
		var answered int
		for _, p := range polls {
			select {
			case got := <-p:
				leaseOf(t, got.items)
				answered++
			default:
			}
		}
		if answered != 1 || h.grantees.count() != 2 {
			t.Fatalf("%d polls answered after %d reads, want 1 after 2", answered, h.grantees.count())
		}
	})
}

// Only a look at a source spends news, so a lane in memory has none: an item wakes its polls as
// Call puts it in, and a Wake of the lane, which would wake them for nothing again and again,
// wakes none.
func TestWakeOfALaneInMemoryLeavesItsPollWaiting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		// A read of the credential, which follows a wake, ends the poll: woken for nothing, it
		// would wake again at once, and synctest.Wait would never return.
		h.grantees.hook(cancel)
		p := h.poll(ctx, h.g, []string{laneInteractive}, 8, 2*time.Second)
		pending(t, p)
		h.d.Wake(laneInteractive)
		pending(t, p)
		h.clock.Advance(2 * time.Second)
		if got := ended(t, p); got.err != nil || len(got.items) != 0 || h.grantees.count() != 0 {
			t.Fatalf("got %+v after %d reads, want no items after none", got, h.grantees.count())
		}
	})
}

// News that comes while a poll looks at its source, too late for that look, makes the poll look
// again rather than wait: no wake is lost.
func TestNewsDuringALookIsNotLost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		looks := 0
		h.events.hook(func() {
			looks++
			switch looks {
			case 1:
				h.d.Wake(laneEvents) // an event that came after the look read the lane
			case 2:
				h.events.give(event(5))
			}
		})
		got := ended(t, h.poll(t.Context(), h.g, []string{laneEvents}, 100, 25*time.Second))
		if got.err != nil || len(got.items) != 1 {
			t.Fatalf("got %+v, want the event the first look missed", got)
		}
	})
}

// While one poll reads its credential for news of a source, the others of the installation
// still wait, so a hook finds one of them.
func TestHookFindsAPollWaitingWhileAnotherLooksAtItsSource(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		lanes := []string{laneInteractive, laneEvents}
		pending(t, h.poll(t.Context(), h.g, lanes, 8, 25*time.Second))
		pending(t, h.poll(t.Context(), h.g, lanes, 8, 25*time.Second))
		var refused error
		h.grantees.hook(func() {
			h.grantees.hook(nil)
			r, err := request("hook_1", "hook", time.Second).prepared()
			if err != nil {
				t.Error(err)
				return
			}
			_, refused = h.d.enqueue(testIID, r)
		})
		h.d.Wake(laneEvents)
		synctest.Wait()
		if refused != nil {
			t.Fatalf("a hook while a poll reads its credential: %v, want the poll still waiting to take it", refused)
		}
	})
}

// An installation whose polls stopped with no revocation, as when its addon went away, is not
// kept for good. The poll that answered last leaves its lanes live, so it cannot forget the
// installation; Wake, which looks at every installation, forgets it once nothing of it is
// left: no poll, no item and no live lane.
func TestWakeForgetsAnInstallationWhosePollsStopped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.pollNow(t, laneInteractive)
		h.d.Wake(laneEvents)
		if !h.remembers(testIID) {
			t.Fatal("Wake forgot an installation whose lane is live")
		}

		h.clock.Advance(liveWindow - time.Millisecond)
		c := h.queue(t, request("call_1", "ui.rpc", 10*time.Second))
		h.clock.Advance(time.Millisecond) // the lane is no longer live; the item waits for the next poll
		h.d.Wake(laneEvents)
		h.answer(t, leaseOf(t, h.pollNow(t, laneInteractive)), `{}`)
		if got := ended(t, c); got.err != nil {
			t.Fatalf("the item Wake found queued: %v", got.err)
		}

		h.clock.Advance(liveWindow)
		p := h.poll(t.Context(), h.g, []string{laneControl}, 1, time.Second)
		pending(t, p)
		h.d.Wake(laneEvents)
		if !h.remembers(testIID) {
			t.Fatal("Wake forgot an installation with a poll in progress")
		}
		h.clock.Advance(time.Second)
		ended(t, p)

		h.clock.Advance(liveWindow)
		h.d.Wake(laneEvents)
		if h.remembers(testIID) {
			t.Fatal("Wake kept an installation with nothing left to remember")
		}
	})
}
