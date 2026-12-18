package inbox

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/spec"
)

// event is an item of the events lane as its source hands it out.
func event(id int64) Item {
	return Item{ID: FeedID(id), Lease: newLease(), Lane: laneEvents, Kind: "event", DeadlineMS: 60000, Body: json.RawMessage(`{}`)}
}

func TestPollSkipsLanesTheGrantDoesNotGive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.g = grantee(testIID, laneInteractive)
		h.grantees.set(h.g, nil)
		p := h.poll(t.Context(), h.g, []string{"jobs", laneEvents, "x.unknown", laneInteractive, laneInteractive}, 8, 25*time.Second)
		pending(t, p)
		h.call(t.Context(), request("call_1", "ui.rpc", 0))
		if got := ended(t, p); got.err != nil || len(got.items) != 1 || got.items[0].Kind != "ui.rpc" {
			t.Fatalf("got %+v, want the ui.rpc item", got)
		}

		// A poll of no lane it is given waits out its wait and answers no items.
		p = h.poll(t.Context(), h.g, []string{laneEvents, "jobs"}, 8, 2*time.Second)
		pending(t, p)
		h.clock.Advance(2 * time.Second)
		if got := ended(t, p); got.err != nil || got.items == nil || len(got.items) != 0 {
			t.Fatalf("got %+v, want an empty list", got)
		}
		if takes, _ := h.events.stats(); takes != 0 {
			t.Errorf("the source of a lane the grant does not give was asked %d times", takes)
		}
		if h.d.Live(testIID, laneEvents) {
			t.Error("a poll made a lane it is not given live")
		}
	})
}

func TestPollReadsItsCredentialAgainAfterTheWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		p := h.poll(t.Context(), h.g, []string{laneInteractive}, 8, 25*time.Second)
		pending(t, p)
		h.grantees.set(Grantee{}, refuse(addonauth.CodeGrantSuspended, "admin"))
		c := h.call(t.Context(), request("call_1", "ui.rpc", 10*time.Second))
		got := ended(t, p)
		wantProblem(t, got.err, addonauth.CodeGrantSuspended, "admin")
		if len(got.items) != 0 || h.grantees.count() != 1 {
			t.Fatalf("items %+v after %d reads, want none after one", got.items, h.grantees.count())
		}
		h.clock.Advance(10 * time.Second)
		if got := ended(t, c); !errors.Is(got.err, ErrUnavailable) {
			t.Fatalf("the item no poll handed out: %v, want ErrUnavailable", got.err)
		}
	})
}

func TestPollWithItemsThereTakesThemAsTheRequestWasRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.pollNow(t, laneInteractive)
		h.queue(t, request("call_1", "ui.rpc", 0))
		leaseOf(t, h.pollNow(t, laneInteractive))
		if n := h.grantees.count(); n != 0 {
			t.Fatalf("a poll that did not wait read its credential %d times", n)
		}
	})
}

func TestPollServesTheLanesOfTheGrantAsItIsAfterTheWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		p := h.poll(t.Context(), h.g, []string{laneInteractive, laneControl}, 8, 25*time.Second)
		pending(t, p)
		h.grantees.set(grantee(testIID, laneControl), nil) // the grant no longer gives interactive
		lost := h.call(t.Context(), request("call_1", "ui.rpc", 10*time.Second))
		pending(t, p)
		h.call(t.Context(), request("cfg_1", "configure", 30*time.Second))
		got := ended(t, p)
		if got.err != nil || len(got.items) != 1 || got.items[0].Kind != "configure" {
			t.Fatalf("got %+v, want the configure item alone", got)
		}
		h.clock.Advance(10 * time.Second)
		if got := ended(t, lost); !errors.Is(got.err, ErrUnavailable) {
			t.Fatalf("the item of the lane taken away: %v, want ErrUnavailable", got.err)
		}
	})
}

func TestAnItemOfAnyLaneWakesThePoll(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		p := h.poll(t.Context(), h.g, []string{laneInteractive, laneControl, lanePayments}, 8, 25*time.Second)
		pending(t, p)
		h.call(t.Context(), request("pay_1", "payment.check", 30*time.Second))
		if got := ended(t, p); got.err != nil || len(got.items) != 1 || got.items[0].Lane != lanePayments {
			t.Fatalf("got %+v, want the payments item", got)
		}
	})
}

func TestAnItemWakesOnePoll(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		p1 := h.poll(t.Context(), h.g, []string{laneInteractive}, 8, 25*time.Second)
		p2 := h.poll(t.Context(), h.g, []string{laneInteractive}, 8, 25*time.Second)
		pending(t, p1)
		pending(t, p2)
		h.call(t.Context(), request("call_1", "ui.rpc", 0))
		synctest.Wait()
		var answered, waiting int
		for _, p := range []<-chan polled{p1, p2} {
			select {
			case got := <-p:
				leaseOf(t, got.items)
				answered++
			default:
				waiting++
			}
		}
		if answered != 1 || waiting != 1 || h.grantees.count() != 1 {
			t.Fatalf("%d polls answered and %d wait after %d reads, want 1, 1 and 1", answered, waiting, h.grantees.count())
		}
	})
}

func TestPollAnswersInTheLanesOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.pollNow(t, allLanes...)
		h.queue(t, request("pay_1", "payment.invoice", 30*time.Second))
		h.queue(t, request("call_1", "ui.rpc", 0))
		h.queue(t, request("cfg_1", "configure", 30*time.Second))
		h.events.give(event(81234))
		items := h.pollNow(t, laneEvents, lanePayments, laneInteractive, laneControl)
		var lanes []string
		for _, it := range items {
			lanes = append(lanes, it.Lane)
		}
		if want := []string{laneControl, laneInteractive, lanePayments, laneEvents}; !slices.Equal(lanes, want) {
			t.Fatalf("lanes %v, want %v", lanes, want)
		}
	})
}

func TestPollTakesNoMoreThanItsMax(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.pollNow(t, laneInteractive)
		for _, id := range []string{"call_1", "call_2"} {
			h.queue(t, request(id, "ui.rpc", 0))
		}
		h.events.give(event(1), event(2), event(3))
		p := h.poll(t.Context(), h.g, []string{laneInteractive, laneEvents}, 3, 0)
		got := ended(t, p)
		if got.err != nil || len(got.items) != 3 || got.items[2].ID.String() != "1" {
			t.Fatalf("got %+v, want two calls and the first event", got)
		}
		if _, room := h.events.stats(); room != 1 {
			t.Errorf("the source was asked for %d, want the one place left", room)
		}
	})
}

func TestNinthPollIsRateLimited(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		var polls []<-chan polled
		for range spec.InboxPendingPollsMax {
			polls = append(polls, h.poll(t.Context(), h.g, []string{laneInteractive}, 1, 25*time.Second))
		}
		synctest.Wait()
		_, err := h.d.Poll(t.Context(), PollRequest{Grantee: h.g, Lanes: []string{laneInteractive}, Max: 1, Wait: 25 * time.Second})
		wantProblem(t, err, addonauth.CodeRateLimited, pendingPollsLimit)
		if got := retryAfter(err); got != "1" {
			t.Errorf("Retry-After %q, want 1", got)
		}
		h.clock.Advance(25 * time.Second)
		for _, p := range polls {
			if got := ended(t, p); got.err != nil {
				t.Fatalf("a waiting poll: %v", got.err)
			}
		}
		h.pollNow(t, laneInteractive) // the polls that ended free their places
	})
}

func TestFailedSourcePutsTheItemsBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.pollNow(t, laneInteractive)
		c := h.queue(t, request("call_1", "ui.rpc", 0))
		broken := errors.New("the database is gone")
		h.events.fail(broken)
		_, err := h.d.Poll(t.Context(), PollRequest{Grantee: h.g, Credential: Credential{Token: testToken, Peer: testPeer},
			Lanes: []string{laneInteractive, laneEvents}, Max: 8})
		if !errors.Is(err, broken) {
			t.Fatalf("got %v, want the source's error", err)
		}
		items := h.pollNow(t, laneInteractive)
		h.answer(t, leaseOf(t, items), `{}`)
		if items[0].ID.String() != "call_1" {
			t.Fatalf("the next poll got %s, want call_1 again", items[0].ID)
		}
		if got := ended(t, c); got.err != nil {
			t.Fatalf("call: %v", got.err)
		}
	})
}

func TestEndedRequestPutsTheItemsBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.pollNow(t, laneInteractive)
		h.queue(t, request("call_1", "ui.rpc", 0))
		ctx, cancel := context.WithCancel(t.Context())
		h.events.hook(cancel) // the addon hangs up while the poll takes from the source
		got := ended(t, h.poll(ctx, h.g, []string{laneInteractive, laneEvents}, 8, 0))
		if !errors.Is(got.err, context.Canceled) || len(got.items) != 0 {
			t.Fatalf("got %+v, want context.Canceled and no items", got)
		}
		h.events.hook(nil)
		if items := h.pollNow(t, laneInteractive); len(items) != 1 || items[0].ID.String() != "call_1" {
			t.Fatalf("the next poll got %+v, want call_1 again", items)
		}
	})
}

func TestWakeWakesThePollsOfTheLane(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		p := h.poll(t.Context(), h.g, []string{laneEvents}, 100, 25*time.Second)
		pending(t, p)
		h.d.Wake(laneInteractive)
		pending(t, p)
		h.events.give(event(81234))
		h.d.Wake(laneEvents)
		got := ended(t, p)
		if got.err != nil || len(got.items) != 1 || got.items[0].ID.String() != "81234" || h.grantees.count() != 1 {
			t.Fatalf("got %+v after %d reads, want the event after one", got, h.grantees.count())
		}
	})
}

func TestWakeForNothingGoesBackToWaiting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		p := h.poll(t.Context(), h.g, []string{laneEvents}, 100, 25*time.Second)
		pending(t, p)
		h.d.Wake(laneEvents) // an event of another installation
		pending(t, p)
		h.clock.Advance(25 * time.Second)
		if got := ended(t, p); got.err != nil || len(got.items) != 0 {
			t.Fatalf("got %+v, want no items once the wait is over", got)
		}
	})
}

func TestItemPastItsDeadlineIsNotHandedOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.pollNow(t, laneInteractive)
		c := h.queue(t, request("call_1", "ui.rpc", 0))
		h.clock.Jump(10 * time.Second) // the deadline passed; its timer has not run yet
		if items := h.pollNow(t, laneInteractive); len(items) != 0 {
			t.Fatalf("got %+v, want no item with no time left", items)
		}
		if got := ended(t, c); !errors.Is(got.err, ErrUnavailable) {
			t.Fatalf("call: %v, want ErrUnavailable", got.err)
		}
	})
}

func TestPollRequestBounds(t *testing.T) {
	got := PollRequest{Max: 0, Wait: -time.Second}.bounded()
	if got.Max != 1 || got.Wait != 0 {
		t.Errorf("bounded %d %v, want 1 and 0", got.Max, got.Wait)
	}
	got = PollRequest{Max: 1000, Wait: time.Hour}.bounded()
	if got.Max != spec.InboxPollMaxItems || got.Wait != millis(spec.InboxPollWaitMaxMS) {
		t.Errorf("bounded %d %v, want inbox.yaml's limits", got.Max, got.Wait)
	}
}

func TestPollThatEndsPassesItsWakeOn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		// The first poll came with a token the panel no longer takes: woken first, it is refused.
		stale := h.pollWith(t.Context(), PollRequest{Grantee: h.g, Credential: Credential{Token: "mat_old", Peer: testPeer},
			Lanes: []string{laneInteractive}, Max: 1, Wait: 25 * time.Second})
		pending(t, stale)
		live := h.poll(t.Context(), h.g, []string{laneInteractive}, 1, 25*time.Second)
		pending(t, live)
		h.call(t.Context(), request("call_1", "ui.rpc", 0))
		wantProblem(t, ended(t, stale).err, addonauth.CodeUnauthorized, "")
		if got := ended(t, live); got.err != nil || len(got.items) != 1 {
			t.Fatalf("the next poll got %+v, want the item the refused one was woken for", got)
		}
	})
}
