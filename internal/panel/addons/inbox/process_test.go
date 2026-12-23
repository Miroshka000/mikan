package inbox

import (
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/spec"
)

// startEpoch is the host starting a process of epoch in the place of the one the test's installation
// had: the polls of the test are of it from then on, and its token holds.
func (h *harness) startEpoch(epoch int64) {
	h.g.Principal.Epoch = epoch
	h.grantees.set(h.g, nil)
}

// The host puts a process of another epoch in the place of the one before: an update, a rotation of
// its credentials, a start after a stop. Nobody is left to answer what the old one had in hand, so
// that ends with the first poll of the new one, whatever lane it takes, and the lanes are the new
// one's. What an admin waits for and no process took yet goes to the new one.
func TestNewProcessTakesTheLanesOver(t *testing.T) {
	for _, tc := range []struct {
		name          string
		before, after int64
		old           bool // the new one's first poll came with a credential read long ago
	}{
		{"the next epoch", 1, 2, false},
		{"a host that numbers the epochs anew", 7, 1, false},
		{"a poll that reads its credential again", 1, 2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newHarness(t)
				h.startEpoch(tc.before)
				lanes := []string{laneControl, laneInteractive, lanePayments}
				h.pollNow(t, lanes...)
				taken := []<-chan called{h.queue(t, request("move", "lifecycle.migrate", 0)), h.queue(t, request("call_1", "ui.rpc", 0)),
					h.queue(t, request("pay_1", "payment.invoice", 40*time.Second))}
				items := h.pollNow(t, lanes...)
				if len(items) != len(taken) {
					t.Fatalf("the old process took %+v", items)
				}
				if left, err := h.d.Extend(t.Context(), h.g, items[0].Lease, 10*time.Minute); err != nil || left != 10*time.Minute {
					t.Fatalf("extend the move: %v left, %v", left, err)
				}
				waits := h.queue(t, request("cfg_1", "configure", 30*time.Second))

				h.startEpoch(tc.after)
				first := h.pollRequest(laneInteractive)
				first.Wait = 0
				if tc.old {
					first.ReadAt = time.Time{}
				}
				if got := ended(t, h.pollWith(t.Context(), first)); got.err != nil || len(got.items) != 0 {
					t.Fatalf("the first poll of the new process got %+v", got)
				}
				for i, c := range taken {
					if got := ended(t, c); !errors.Is(got.err, ErrUnavailable) || errors.Is(got.err, ErrTimeout) {
						t.Errorf("%s in the hands of the old process: %v, want ErrUnavailable", items[i].Kind, got.err)
					}
					wantProblem(t, h.d.Answer(testIID, items[i].Lease, Answer{OK: true}), addonauth.CodeLeaseUnknown, "")
				}
				pending(t, waits)
				next := h.pollNow(t, laneControl)
				h.answer(t, leaseOf(t, next), `{"ok":true}`)
				if got := ended(t, waits); got.err != nil || next[0].ID.String() != "cfg_1" {
					t.Fatalf("the new process got %s, its caller %v", next[0].ID, got.err)
				}
			})
		})
	}
}

// A container Docker started again is of the epoch it was: an item it fell over stays in hand until
// its deadline and has failed then, so a move of the data that brings the process down each time
// does not go to it for ever.
func TestRestartWithinAnEpochKeepsTheLease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.startEpoch(3)
		h.pollNow(t, laneControl)
		c := h.queue(t, request("move", "lifecycle.migrate", 0))
		leaseOf(t, h.pollNow(t, laneControl))
		h.clock.Advance(20 * time.Second)
		if items := h.pollNow(t, laneControl); len(items) != 0 {
			t.Fatalf("the process started again got %+v", items)
		}
		h.clock.Advance(40*time.Second - time.Millisecond)
		pending(t, c)
		h.clock.Advance(time.Millisecond)
		if got := ended(t, c); !errors.Is(got.err, ErrTimeout) {
			t.Fatalf("the move: %v, want ErrTimeout", got.err)
		}
	})
}

// The polls of the process before that wait end as the new one comes, each with the refusal its
// token gets now, though they are as many as an installation may hold: they keep no lane live, and
// the new one is told to come again in a second rather than once their wait is over.
func TestWaitingPollsOfTheProcessBeforeEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.startEpoch(1)
		var before []<-chan polled
		for range spec.InboxPendingPollsMax {
			before = append(before, h.pollWith(t.Context(), h.pollRequest(laneControl)))
		}
		synctest.Wait()
		h.startEpoch(2)
		h.grantees.set(Grantee{}, refuse(addonauth.CodeEpochStale, ""))
		_, err := h.d.Poll(t.Context(), h.pollRequest(laneInteractive))
		wantProblem(t, err, addonauth.CodeRateLimited, pendingPollsLimit)
		for _, p := range before {
			wantProblem(t, ended(t, p).err, addonauth.CodeEpochStale, "")
		}
		if h.d.Live(testIID, laneControl) {
			t.Error("the polls of the process before keep its lane live")
		}
		h.pollNow(t, laneInteractive)
	})
}

// A poll of the process before may come once the new one polls, as its body was on its way: it reads
// its token again rather than go by the read before that, takes nothing and ends nothing of the new
// process's.
func TestLatePollOfTheProcessBeforeTakesNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.startEpoch(1)
		h.pollNow(t, laneControl)
		late := h.pollRequest(allLanes...)
		h.clock.Advance(FreshFor / 2)
		h.startEpoch(2)
		h.pollNow(t, laneControl)
		inHand := h.queue(t, request("cfg_1", "configure", 30*time.Second))
		lease := leaseOf(t, h.pollNow(t, laneControl))
		waits := h.queue(t, request("chk_1", "check", 30*time.Second))
		h.events.give(event(7))

		h.grantees.set(Grantee{}, refuse(addonauth.CodeEpochStale, ""))
		got := ended(t, h.pollWith(t.Context(), late))
		wantProblem(t, got.err, addonauth.CodeEpochStale, "")
		if takes, _ := h.events.stats(); takes != 0 {
			t.Errorf("the events lane was asked %d times for it", takes)
		}
		pending(t, inHand)
		pending(t, waits)
		h.answer(t, lease, `{"ok":true}`)
		if got := ended(t, inHand); got.err != nil {
			t.Fatalf("the item in the hands of the new process: %v", got.err)
		}
		leaseOf(t, h.pollNow(t, laneControl))
	})
}
