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
		_, err := h.d.Poll(t.Context(), PollRequest{Grantee: h.g, ReadAt: h.clock.Now(), Credential: testCredential,
			Lanes: []string{laneInteractive}, Max: 1, Wait: 25 * time.Second})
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
		_, err := h.d.Poll(t.Context(), PollRequest{Grantee: h.g, ReadAt: h.clock.Now(), Credential: testCredential,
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
		h.withJobs(t)
		p := h.poll(t.Context(), h.g, []string{laneEvents}, 100, 25*time.Second)
		pending(t, p)
		h.d.Wake(laneJobs) // news of another lane's source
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
	for _, tc := range []struct {
		name, lane string
		wake       func(*testing.T, *harness)
	}{
		{"an item", laneInteractive, func(t *testing.T, h *harness) { h.call(t.Context(), request("call_1", "ui.rpc", 0)) }},
		{"news of a source", laneEvents, func(_ *testing.T, h *harness) {
			h.events.give(event(81234))
			h.d.Wake(laneEvents)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newHarness(t)
				// The first poll came with a token the panel no longer takes: woken first, it is refused.
				stale := h.pollWith(t.Context(), PollRequest{Grantee: h.g, ReadAt: h.clock.Now(), Credential: Credential{Token: "mat_old", Peer: testPeer},
					Lanes: []string{tc.lane}, Max: 1, Wait: 25 * time.Second})
				pending(t, stale)
				live := h.poll(t.Context(), h.g, []string{tc.lane}, 1, 25*time.Second)
				pending(t, live)
				tc.wake(t, h)
				wantProblem(t, ended(t, stale).err, addonauth.CodeUnauthorized, "")
				if got := ended(t, live); got.err != nil || len(got.items) != 1 {
					t.Fatalf("the next poll got %+v, want the item the refused one was woken for", got)
				}
			})
		})
	}
}

func TestItemGoesOutWithWhatIsLeftOfItsDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.pollNow(t, laneInteractive)
		c := h.queue(t, request("call_1", "ui.rpc", 10*time.Second))
		h.events.hook(func() { h.clock.Advance(3 * time.Second) }) // the look at the events lane takes 3 s
		items := h.pollNow(t, laneInteractive, laneEvents)
		lease := leaseOf(t, items)
		if items[0].DeadlineMS != 7000 {
			t.Fatalf("deadline_ms %d, want the 7000 left when the poll handed it out", items[0].DeadlineMS)
		}
		h.events.hook(nil)
		h.clock.Advance(6 * time.Second)
		h.answer(t, lease, `{}`)
		if got := ended(t, c); got.err != nil {
			t.Fatalf("call: %v", got.err)
		}
	})
}

func TestItemWhoseDeadlinePassedBeforeTheHandOutIsUnavailable(t *testing.T) {
	for name, pass := range map[string]func(*fakeClock, time.Duration){
		"its timer ran":         (*fakeClock).Advance,
		"its timer has not run": (*fakeClock).Jump,
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newHarness(t)
				h.pollNow(t, laneInteractive)
				c := h.queue(t, request("call_1", "ui.rpc", time.Second))
				h.events.hook(func() { pass(h.clock, 2*time.Second) }) // the look at the events lane outlasts the deadline
				if items := h.pollNow(t, laneInteractive, laneEvents); len(items) != 0 {
					t.Fatalf("got %+v, want no item past its deadline", items)
				}
				if got := ended(t, c); !errors.Is(got.err, ErrUnavailable) || errors.Is(got.err, ErrTimeout) {
					t.Fatalf("call: %v, want ErrUnavailable: the addon never had the item", got.err)
				}
			})
		})
	}
}

func TestPollAsksNoSourceOnceItIsOver(t *testing.T) {
	for name, end := range map[string]func(*harness, context.CancelFunc){
		"revoked":           func(h *harness, _ context.CancelFunc) { h.d.Revoke(testIID) },
		"the panel stops":   func(h *harness, _ context.CancelFunc) { h.d.Close() },
		"the request ended": func(_ *harness, cancel context.CancelFunc) { cancel() },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newHarness(t)
				jobs := h.withJobs(t)
				h.g = grantee(testIID, laneEvents, laneJobs)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				h.events.give(event(7))
				jobs.give(Item{ID: TextID("run_1"), Lease: newLease(), Lane: laneJobs, Kind: "job", DeadlineMS: 60000, Body: json.RawMessage(`{}`)})
				h.events.hook(func() { end(h, cancel) })
				if got := ended(t, h.poll(ctx, h.g, []string{laneEvents, laneJobs}, 8, 0)); len(got.items) != 0 {
					t.Fatalf("got %+v, want no items", got)
				}
				if takes, _ := jobs.stats(); takes != 0 {
					t.Errorf("the jobs lane was asked %d times after the poll was over", takes)
				}
			})
		})
	}
}

// The middleware reads the credential before the body, which the addon may send up to the
// server's read timeout later: a suspension in between must not let the poll act on it.
func TestPollReadBeforeARevocationTakesNothing(t *testing.T) {
	for name, wait := range map[string]time.Duration{"no wait": 0, "a long poll": 25 * time.Second} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newHarness(t)
				h.events.give(event(81234))
				readAt := h.clock.Now()
				h.clock.Advance(500 * time.Millisecond) // within FreshFor: the revocation alone makes it stale
				h.grantees.set(Grantee{}, refuse(addonauth.CodeGrantSuspended, "admin"))
				h.d.Revoke(testIID)
				got := ended(t, h.pollWith(t.Context(), PollRequest{Grantee: h.g, ReadAt: readAt, Credential: testCredential,
					Lanes: allLanes, Max: 8, Wait: wait}))
				wantProblem(t, got.err, addonauth.CodeGrantSuspended, "admin")
				if len(got.items) != 0 {
					t.Errorf("a suspended installation got %+v", got.items)
				}
				if takes, _ := h.events.stats(); takes != 0 {
					t.Errorf("the events lane was asked %d times", takes)
				}
				if h.d.Live(testIID, laneInteractive) {
					t.Error("the refused poll made the lane live")
				}
				if _, err := h.d.Call(t.Context(), testIID, request("call_1", "ui.rpc", 0)); !errors.Is(err, ErrUnavailable) {
					t.Errorf("a call after the refused poll: %v, want ErrUnavailable", err)
				}
			})
		})
	}
}

func TestPollWithAnOldCredentialReadsItAgain(t *testing.T) {
	for name, age := range map[string]time.Duration{"read 2 s ago": 2 * time.Second, "no time of the read": -1} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newHarness(t)
				h.pollNow(t, laneInteractive, laneControl)
				h.queue(t, request("call_1", "ui.rpc", 0))
				var readAt time.Time
				if age > 0 {
					readAt = h.clock.Now()
					h.clock.Advance(age) // the addon sent its body slowly
				}
				h.grantees.set(grantee(testIID, laneControl), nil) // meanwhile the grant lost interactive
				got := ended(t, h.pollWith(t.Context(), PollRequest{Grantee: h.g, ReadAt: readAt, Credential: testCredential,
					Lanes: allLanes, Max: 8}))
				if got.err != nil || len(got.items) != 0 || h.grantees.count() != 1 {
					t.Fatalf("got %+v after %d reads, want no items after one", got, h.grantees.count())
				}
			})
		})
	}
}

func TestPollRevokedWhileItReadsItsCredentialTakesNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.pollNow(t, laneInteractive)
		c := h.queue(t, request("call_1", "ui.rpc", 0))
		h.grantees.hook(func() { h.d.Revoke(testIID) }) // the suspension commits during the read, which still finds the grant
		got := ended(t, h.pollWith(t.Context(), PollRequest{Grantee: h.g, Credential: testCredential,
			Lanes: []string{laneInteractive}, Max: 8}))
		if got.err != nil || len(got.items) != 0 {
			t.Fatalf("got %+v, want no items and no error", got)
		}
		if got := ended(t, c); !errors.Is(got.err, ErrUnavailable) {
			t.Fatalf("call: %v, want ErrUnavailable", got.err)
		}
		if h.d.Live(testIID, laneInteractive) {
			t.Error("the lane is live after the revocation")
		}
	})
}

// The lanes in memory come before the sources in the order of the answer, so a poll hands out
// what it took from memory first.
func TestLanesInMemoryComeFirstInTheOrder(t *testing.T) {
	for i, lane := range spec.LaneOrder {
		if inMemory(lane) != (i < len(memoryLanes)) {
			t.Fatalf("the order %v puts %s at %d among %d lanes in memory", spec.LaneOrder, lane, i, len(memoryLanes))
		}
	}
}

// Close and Revoke end what a poll does, not only its wait: a read of its credential or a look at
// a source that waits on the database ends with them, and the poll answers no items at once. The
// end of its request still ends it with the request's error.
func TestPollStuckInALookupEndsWithTheInbox(t *testing.T) {
	for name, stuck := range map[string]stuckPoll{
		"the first read of a stale poll": stuckInTheFirstRead,
		"the read after a wake":          stuckInTheReadAfterAWake,
		"a look at a source":             stuckInALook,
	} {
		for _, end := range pollEnds {
			t.Run(name+", "+end.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					h := newHarness(t)
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					p := stuck(ctx, t, h)
					pending(t, p)
					end.end(h, cancel)
					got := ended(t, p)
					if end.err != nil && !errors.Is(got.err, end.err) {
						t.Fatalf("got %+v, want %v", got, end.err)
					}
					if end.err == nil && (got.err != nil || got.items == nil || len(got.items) != 0) {
						t.Fatalf("got %+v, want no items at once", got)
					}
				})
			})
		}
	}
}

// pollEnds are what ends a poll from outside: the panel stops, Revoke and a poll of the process that
// took over end it with no items, the end of its request with the request's error.
var pollEnds = []struct {
	name string
	end  func(*harness, context.CancelFunc)
	err  error
}{
	{"the panel stops", func(h *harness, _ context.CancelFunc) { h.d.Close() }, nil},
	{"revoked", func(h *harness, _ context.CancelFunc) { h.d.Revoke(testIID) }, nil},
	{"another process took over", func(h *harness, _ context.CancelFunc) {
		req := h.pollRequest(lanePayments)
		req.Grantee.Principal.Epoch++
		req.Wait = 0
		_, _ = h.d.Poll(context.Background(), req)
	}, nil},
	{"the request ended", func(_ *harness, cancel context.CancelFunc) { cancel() }, context.Canceled},
}

// stuckPoll starts a poll of the test's installation with the request ctx, and the poll gets
// stuck on its way in a read or a look that waits until its context ends.
type stuckPoll func(ctx context.Context, t *testing.T, h *harness) <-chan polled

// stuckInTheFirstRead: the middleware read the poll's credential long ago, so the poll reads it
// before it serves any lane.
func stuckInTheFirstRead(ctx context.Context, _ *testing.T, h *harness) <-chan polled {
	h.grantees.hang()
	req := h.pollRequest(laneInteractive)
	req.ReadAt = time.Time{}
	return h.pollWith(ctx, req)
}

// stuckInTheReadAfterAWake: an item wakes the waiting poll, which reads its credential again.
func stuckInTheReadAfterAWake(ctx context.Context, t *testing.T, h *harness) <-chan polled {
	p := h.pollWith(ctx, h.pollRequest(laneInteractive))
	pending(t, p)
	h.grantees.hang()
	h.call(ctx, request("call_1", "ui.rpc", 0))
	return p
}

// stuckInALook: the poll looks at the source of the events lane.
func stuckInALook(ctx context.Context, _ *testing.T, h *harness) <-chan polled {
	h.events.hang()
	return h.pollWith(ctx, h.pollRequest(laneEvents))
}
