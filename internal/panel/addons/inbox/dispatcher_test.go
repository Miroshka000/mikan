package inbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
)

func TestCallGoesToAWaitingPollAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		p := h.poll(t.Context(), h.g, []string{laneInteractive}, 8, 25*time.Second)
		pending(t, p)
		c := h.call(t.Context(), Request{ID: "call_1", Lane: laneInteractive, Kind: "ui.rpc",
			Ctx: json.RawMessage(`{"page":"settings"}`), Body: json.RawMessage(`{"method":"summary"}`)})
		got := ended(t, p)
		if got.err != nil {
			t.Fatal(got.err)
		}
		lease := leaseOf(t, got.items)
		it := got.items[0]
		if it.ID.String() != "call_1" || it.Lane != laneInteractive || it.Kind != "ui.rpc" || it.DeadlineMS != 10000 ||
			string(it.Ctx) != `{"page":"settings"}` || string(it.Body) != `{"method":"summary"}` {
			t.Fatalf("item %+v, want call_1 of ui.rpc with its default 10 s, ctx and body", it)
		}
		pending(t, c)
		h.answer(t, lease, `{"total":12}`)
		ans := ended(t, c)
		if ans.err != nil || !ans.answer.OK || string(ans.answer.Result) != `{"total":12}` {
			t.Fatalf("call ended in %+v, want the answer", ans)
		}
	})
}

func TestCallWithoutALivePollIsUnavailableAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		if _, err := h.d.Call(t.Context(), testIID, request("call_1", "ui.rpc", 0)); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("no poll ever: %v, want ErrUnavailable", err)
		}
		h.pollNow(t, laneInteractive)
		h.clock.Advance(liveWindow)
		if _, err := h.d.Call(t.Context(), testIID, request("call_2", "ui.rpc", 0)); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("the last poll ended %v ago: %v, want ErrUnavailable", liveWindow, err)
		}
		if _, err := h.d.Call(t.Context(), otherIID, request("call_3", "ui.rpc", 0)); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("another installation's poll: %v, want ErrUnavailable", err)
		}
	})
}

func TestItemWaitsForTheNextPollWithinFiveSeconds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.pollNow(t, laneInteractive)
		h.clock.Advance(liveWindow - time.Millisecond)
		c := h.queue(t, request("call_1", "ui.rpc", 10*time.Second))
		// The next poll comes past the window: the item has waited for it, not for the window.
		h.clock.Advance(7 * time.Second)
		items := h.pollNow(t, laneInteractive)
		lease := leaseOf(t, items)
		if items[0].DeadlineMS != 3000 {
			t.Errorf("deadline_ms %d, want the 3000 left", items[0].DeadlineMS)
		}
		h.answer(t, lease, `{}`)
		if got := ended(t, c); got.err != nil {
			t.Fatalf("call: %v", got.err)
		}
	})
}

func TestItemNoPollTookIsUnavailableAtItsDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.pollNow(t, laneControl)
		c := h.queue(t, request("cfg_1", "configure", 10*time.Second))
		h.clock.Advance(10*time.Second - time.Millisecond)
		pending(t, c)
		h.clock.Advance(time.Millisecond)
		got := ended(t, c)
		if !errors.Is(got.err, ErrUnavailable) || errors.Is(got.err, ErrTimeout) {
			t.Fatalf("got %v, want ErrUnavailable: no poll took the item", got.err)
		}
		if items := h.pollNow(t, laneControl); len(items) != 0 {
			t.Fatalf("a poll after the deadline got %+v", items)
		}
	})
}

func TestDeadlineFreesTheLaneForTheNextItem(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		p1 := h.poll(t.Context(), h.g, []string{laneControl}, 8, 25*time.Second)
		pending(t, p1)
		first := h.call(t.Context(), request("cfg_1", "configure", 10*time.Second))
		lease := leaseOf(t, ended(t, p1).items)
		p2 := h.poll(t.Context(), h.g, []string{laneControl}, 8, 25*time.Second)
		pending(t, p2)
		h.clock.Advance(time.Second)
		second := h.queue(t, request("chk_1", "check", 10*time.Second))
		pending(t, p2) // the control lane holds one item in flight
		h.clock.Advance(9 * time.Second)
		if got := ended(t, first); !errors.Is(got.err, ErrTimeout) {
			t.Fatalf("the unanswered item: %v, want ErrTimeout", got.err)
		}
		got := ended(t, p2)
		next := leaseOf(t, got.items)
		if it := got.items[0]; it.ID.String() != "chk_1" || it.DeadlineMS != 1000 {
			t.Fatalf("the next poll got %+v, want chk_1 with 1000 ms left", it)
		}
		wantProblem(t, h.d.Answer(testIID, lease, Answer{OK: true}), addonauth.CodeLeaseUnknown, "")
		h.answer(t, next, `{"status":"ok"}`)
		if got := ended(t, second); got.err != nil {
			t.Fatalf("the second item: %v", got.err)
		}
	})
}

func TestLanesHoldTheirItemsInFlight(t *testing.T) {
	for _, tc := range []struct {
		lane, kind string
		limit      int
		deadline   time.Duration
	}{
		{laneInteractive, "ui.rpc", 32, 0},
		{lanePayments, "payment.invoice", 16, 30 * time.Second},
		{laneControl, "configure", 1, 30 * time.Second},
	} {
		t.Run(tc.lane, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newHarness(t)
				h.pollNow(t, tc.lane)
				for i := range tc.limit {
					h.queue(t, request(fmt.Sprintf("id_%d", i), tc.kind, tc.deadline))
				}
				items := h.pollNow(t, tc.lane)
				if len(items) != tc.limit {
					t.Fatalf("a poll of 100 got %d items, want the lane's %d", len(items), tc.limit)
				}
				h.queue(t, request("next", tc.kind, tc.deadline))
				if more := h.pollNow(t, tc.lane); len(more) != 0 {
					t.Fatalf("with the lane full a poll got %d items", len(more))
				}
				h.answer(t, items[0].Lease, `{}`)
				rest := h.pollNow(t, tc.lane)
				leaseOf(t, rest)
				if rest[0].ID.String() != "next" {
					t.Fatalf("after an answer the poll got %s, want next", rest[0].ID)
				}
			})
		})
	}
}

// Callers the panel does not control (a frame's ui.rpc, a provider's webhook) cannot pile up in
// its memory: a lane queues as many items as it holds in flight, and refuses the next at once.
func TestLaneQueuesNoMoreThanItHoldsInFlight(t *testing.T) {
	for _, tc := range []struct {
		lane, kind string
		limit      int
		deadline   time.Duration
	}{
		{laneInteractive, "ui.rpc", 32, 0},
		{lanePayments, "payment.webhook", 16, 30 * time.Second},
		{laneControl, "check", 1, 30 * time.Second},
	} {
		t.Run(tc.lane, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newHarness(t)
				h.pollNow(t, tc.lane)
				for i := range tc.limit {
					h.queue(t, request(fmt.Sprintf("id_%d", i), tc.kind, tc.deadline))
				}
				if got := ended(t, h.call(t.Context(), request("one_more", tc.kind, tc.deadline))); !errors.Is(got.err, ErrUnavailable) {
					t.Fatalf("a call past a full queue: %v, want ErrUnavailable at once", got.err)
				}
				if items := h.pollNow(t, tc.lane); len(items) != tc.limit {
					t.Fatalf("a poll got %d items, want the %d queued", len(items), tc.limit)
				}
				h.queue(t, request("after", tc.kind, tc.deadline)) // the queue has room again
			})
		})
	}
}

// Revoke ends what one installation has in the inbox and nothing of another's.
func TestRevokeLeavesAnotherInstallationAlone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		other := grantee(otherIID, allLanes...)
		h.pollNow(t, laneControl)
		h.pollNowAs(t, other, laneControl)
		mine := h.call(t.Context(), request("cfg_1", "configure", 30*time.Second))
		theirs := h.callAs(t.Context(), otherIID, request("cfg_2", "configure", 30*time.Second))
		synctest.Wait()
		leaseOf(t, h.pollNow(t, laneControl))
		theirLease := leaseOf(t, h.pollNowAs(t, other, laneControl))
		myQueued := h.call(t.Context(), request("chk_1", "check", 30*time.Second))
		theirQueued := h.callAs(t.Context(), otherIID, request("chk_2", "check", 30*time.Second))
		synctest.Wait()
		h.d.Revoke(testIID)
		for _, c := range []<-chan called{mine, myQueued} {
			if got := ended(t, c); !errors.Is(got.err, ErrUnavailable) {
				t.Fatalf("a caller of the revoked installation: %v, want ErrUnavailable", got.err)
			}
		}
		pending(t, theirs)
		pending(t, theirQueued)
		if !h.d.Live(otherIID, laneControl) {
			t.Fatal("the other installation's lane is not live")
		}
		if err := h.d.Answer(otherIID, theirLease, Answer{OK: true}); err != nil {
			t.Fatalf("the other installation's answer: %v", err)
		}
		if got := ended(t, theirs); got.err != nil {
			t.Fatalf("the other installation's caller: %v", got.err)
		}
		if items := h.pollNowAs(t, other, laneControl); len(items) != 1 || items[0].ID.String() != "chk_2" {
			t.Fatalf("the other installation's poll got %+v, want chk_2", items)
		}
	})
}

func TestRevokeWakesPollsAndFailsCallers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		p1 := h.poll(t.Context(), h.g, []string{laneControl}, 8, 25*time.Second)
		pending(t, p1)
		inFlight := h.call(t.Context(), request("cfg_1", "configure", 30*time.Second))
		lease := leaseOf(t, ended(t, p1).items)
		p2 := h.poll(t.Context(), h.g, []string{laneControl}, 8, 25*time.Second)
		queued := h.queue(t, request("chk_1", "check", 30*time.Second))
		h.grantees.set(Grantee{}, refuse(addonauth.CodeGrantSuspended, "admin"))
		h.d.Revoke(testIID)
		for name, c := range map[string]<-chan called{"in flight": inFlight, "queued": queued} {
			if got := ended(t, c); !errors.Is(got.err, ErrUnavailable) {
				t.Errorf("the item %s: %v, want ErrUnavailable", name, got.err)
			}
		}
		got := ended(t, p2)
		wantProblem(t, got.err, addonauth.CodeGrantSuspended, "admin")
		if len(got.items) != 0 {
			t.Errorf("a revoked poll got %+v", got.items)
		}
		wantProblem(t, h.d.Answer(testIID, lease, Answer{OK: true}), addonauth.CodeLeaseUnknown, "")
		if h.d.Live(testIID, laneControl) {
			t.Error("the lane is live after the revocation")
		}
		if _, err := h.d.Call(t.Context(), testIID, request("chk_2", "check", 30*time.Second)); !errors.Is(err, ErrUnavailable) {
			t.Errorf("a call after the revocation: %v, want ErrUnavailable at once", err)
		}
	})
}

func TestRevokedPollHandsOutNothingThoughItsCredentialHolds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		p := h.poll(t.Context(), h.g, []string{laneInteractive}, 8, 25*time.Second)
		pending(t, p)
		h.d.Revoke(testIID)
		got := ended(t, p)
		if got.err != nil || len(got.items) != 0 {
			t.Fatalf("got %+v, want no items and no error", got)
		}
		if h.d.Live(testIID, laneInteractive) {
			t.Error("the lane is live after the revocation")
		}
	})
}

func TestRevokeDuringATakeHandsOutNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.pollNow(t, laneInteractive)
		c := h.queue(t, request("call_1", "ui.rpc", 0))
		h.events.give(Item{ID: FeedID(7), Lease: newLease(), Lane: laneEvents, Kind: "event", Body: json.RawMessage(`{}`)})
		h.events.hook(func() { h.d.Revoke(testIID) })
		if items := h.pollNow(t, laneInteractive, laneEvents); len(items) != 0 {
			t.Fatalf("a poll revoked while it took got %+v", items)
		}
		if got := ended(t, c); !errors.Is(got.err, ErrUnavailable) {
			t.Fatalf("the item the revoked poll took: %v, want ErrUnavailable", got.err)
		}
	})
}

func TestCallerThatStopsWaitingTakesItsItemBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.pollNow(t, laneControl)
		ctx, cancel := context.WithCancel(t.Context())
		c := h.call(ctx, request("cfg_1", "configure", 30*time.Second))
		pending(t, c)
		cancel()
		if got := ended(t, c); !errors.Is(got.err, context.Canceled) {
			t.Fatalf("got %v, want context.Canceled", got.err)
		}
		if items := h.pollNow(t, laneControl); len(items) != 0 {
			t.Fatalf("a withdrawn item went out: %+v", items)
		}

		ctx, cancel = context.WithCancel(t.Context())
		c = h.call(ctx, request("cfg_2", "configure", 30*time.Second))
		pending(t, c)
		lease := leaseOf(t, h.pollNow(t, laneControl))
		cancel()
		ended(t, c)
		wantProblem(t, h.d.Answer(testIID, lease, Answer{OK: true}), addonauth.CodeLeaseUnknown, "")
		next := h.queue(t, request("chk_1", "check", 30*time.Second))
		h.answer(t, leaseOf(t, h.pollNow(t, laneControl)), `{}`) // the one place of control is free again
		if got := ended(t, next); got.err != nil {
			t.Fatalf("the next item: %v", got.err)
		}
	})
}

func TestCloseEndsPollsAndCallersAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		p := h.poll(t.Context(), h.g, []string{laneInteractive}, 8, 25*time.Second)
		pending(t, p)
		h.pollNow(t, lanePayments)
		inFlight := h.queue(t, request("pay_1", "payment.invoice", 30*time.Second))
		leaseOf(t, h.pollNow(t, lanePayments))
		queued := h.queue(t, request("pay_2", "payment.status", 30*time.Second))
		h.d.Close()
		if got := ended(t, p); got.err != nil || len(got.items) != 0 {
			t.Fatalf("a waiting poll: %+v, want no items at once", got)
		}
		for _, c := range []<-chan called{inFlight, queued} {
			if got := ended(t, c); !errors.Is(got.err, ErrUnavailable) {
				t.Fatalf("a caller: %v, want ErrUnavailable", got.err)
			}
		}
		if items := h.pollNow(t, laneInteractive); len(items) != 0 {
			t.Fatalf("a poll after Close got %+v", items)
		}
		if _, err := h.d.Call(t.Context(), testIID, request("pay_3", "payment.status", 30*time.Second)); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("a call after Close: %v", err)
		}
		h.d.Close()
	})
}

func TestLiveForFiveSecondsAfterThePoll(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		if h.d.Live(testIID, laneInteractive) {
			t.Fatal("live before any poll")
		}
		p := h.poll(t.Context(), h.g, []string{laneInteractive}, 8, 25*time.Second)
		pending(t, p)
		if !h.d.Live(testIID, laneInteractive) || h.d.Live(testIID, laneControl) {
			t.Fatal("a waiting poll of interactive: want interactive live and control not")
		}
		h.clock.Advance(25 * time.Second)
		if got := ended(t, p); got.err != nil || len(got.items) != 0 {
			t.Fatalf("the poll's wait ended in %+v, want no items", got)
		}
		h.clock.Advance(liveWindow - time.Millisecond)
		if !h.d.Live(testIID, laneInteractive) {
			t.Fatal("not live within the window")
		}
		h.clock.Advance(time.Millisecond)
		if h.d.Live(testIID, laneInteractive) {
			t.Fatal("live past the window")
		}
	})
}

func TestMigrateExtendsUpToItsLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.pollNow(t, laneControl)
		c := h.queue(t, request("mig_1", "lifecycle.migrate", 0)) // 60 s by default
		lease := leaseOf(t, h.pollNow(t, laneControl))
		h.clock.Advance(50 * time.Second)
		if left, err := h.d.Extend(t.Context(), h.g, lease, 30*time.Second); err != nil || left != 30*time.Second {
			t.Fatalf("extend by 30 s: %v %v, want 30 s left", left, err)
		}
		h.clock.Advance(20 * time.Second) // past the first deadline, within the new one
		pending(t, c)
		left, err := h.d.Extend(t.Context(), h.g, lease, time.Hour)
		if want := extendLimit(laneControl) - 70*time.Second; err != nil || left != want {
			t.Fatalf("extend by an hour: %v %v, want the %v left to the lane's limit", left, err, want)
		}
		if again, _ := h.d.Extend(t.Context(), h.g, lease, time.Second); again != left {
			t.Fatalf("a shorter extension left %v, want %v: it never shortens", again, left)
		}
		h.clock.Advance(left)
		if got := ended(t, c); !errors.Is(got.err, ErrTimeout) {
			t.Fatalf("past the limit: %v, want ErrTimeout", got.err)
		}
	})
}

func TestOnlyMigrateAndSourceLeasesExtend(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.pollNow(t, laneControl, laneInteractive)
		h.queue(t, request("cfg_1", "configure", 30*time.Second))
		h.queue(t, request("call_1", "ui.rpc", 0))
		for _, it := range h.pollNow(t, laneControl, laneInteractive) {
			_, err := h.d.Extend(t.Context(), h.g, it.Lease, time.Minute)
			wantProblem(t, err, addonauth.CodeLeaseNotExtendable, "")
		}

		eventsLease := newLease()
		h.events.leases = map[string]time.Duration{eventsLease: 42 * time.Second}
		if left, err := h.d.Extend(t.Context(), h.g, eventsLease, time.Minute); err != nil || left != 42*time.Second {
			t.Fatalf("the events lease: %v %v, want what the source left", left, err)
		}
		_, err := h.d.Extend(t.Context(), grantee(testIID, laneControl), eventsLease, time.Minute)
		wantProblem(t, err, addonauth.CodeLeaseUnknown, "") // without the events lane its source is not asked
		_, err = h.d.Extend(t.Context(), h.g, newLease(), time.Minute)
		wantProblem(t, err, addonauth.CodeLeaseUnknown, "")
		_, err = h.d.Extend(t.Context(), h.g, "l_not-a-lease", time.Minute)
		wantProblem(t, err, addonauth.CodeLeaseUnknown, "")
	})
}

func TestAForeignLeaseIsUnknown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.pollNow(t, laneControl)
		c := h.queue(t, request("mig_1", "lifecycle.migrate", 0))
		lease := leaseOf(t, h.pollNow(t, laneControl))
		wantProblem(t, h.d.Answer(otherIID, lease, Answer{OK: true}), addonauth.CodeLeaseUnknown, "")
		_, err := h.d.Extend(t.Context(), grantee(otherIID, allLanes...), lease, time.Minute)
		wantProblem(t, err, addonauth.CodeLeaseUnknown, "")
		for _, made := range []string{newLease(), "l_", "L_" + lease[2:], lease + "0", ""} {
			wantProblem(t, h.d.Answer(testIID, made, Answer{OK: true}), addonauth.CodeLeaseUnknown, "")
		}
		h.answer(t, lease, `{}`) // the lease outlived the attempts
		if got := ended(t, c); got.err != nil {
			t.Fatalf("call: %v", got.err)
		}
		wantProblem(t, h.d.Answer(testIID, lease, Answer{OK: true}), addonauth.CodeLeaseUnknown, "")
	})
}

func TestHookGoesOnlyToAPollWaitingNow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.pollNow(t, laneInteractive) // the lane is live, but no poll waits on it
		if _, err := h.d.Call(t.Context(), testIID, request("hook_1", "hook", time.Second)); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("no poll waits: %v, want ErrUnavailable at once", err)
		}
		p := h.poll(t.Context(), h.g, []string{laneInteractive}, 8, 25*time.Second)
		pending(t, p)
		c := h.call(t.Context(), request("hook_2", "hook", time.Second))
		h.answer(t, leaseOf(t, ended(t, p).items), `{"allow":true}`)
		if got := ended(t, c); got.err != nil || string(got.answer.Result) != `{"allow":true}` {
			t.Fatalf("the hook ended in %+v, want the answer", got)
		}
	})
}

func TestHookFindsNoPlaceInAFullLane(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.pollNow(t, laneInteractive)
		for i := range 32 {
			h.queue(t, request(fmt.Sprintf("call_%d", i), "ui.rpc", 0))
		}
		if items := h.pollNow(t, laneInteractive); len(items) != 32 {
			t.Fatalf("got %d items in flight, want 32", len(items))
		}
		pending(t, h.poll(t.Context(), h.g, []string{laneInteractive}, 8, 25*time.Second))
		if _, err := h.d.Call(t.Context(), testIID, request("hook_1", "hook", time.Second)); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("a full lane: %v, want ErrUnavailable at once", err)
		}
	})
}
