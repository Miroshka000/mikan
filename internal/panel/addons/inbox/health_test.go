package inbox

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"mikan/internal/panel/addons/v3auth"
)

// fakeHealthStore is the HealthStore of the tests: the runtimes by iid, and how often it was
// asked.
type fakeHealthStore struct {
	mu       sync.Mutex
	runtimes map[string]v3auth.Runtime
	lists    int
	err      error
}

func (f *fakeHealthStore) List(_ context.Context, iids []string) ([]v3auth.Runtime, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lists++
	if f.err != nil {
		return nil, f.err
	}
	var list []v3auth.Runtime
	for _, iid := range iids {
		if rt, ok := f.runtimes[iid]; ok {
			list = append(list, rt)
		}
	}
	return list, nil
}

// well is the runtime of the installation iid that runs, made its handshake at at and was given
// lanes.
func well(iid string, at time.Time, lanes ...string) v3auth.Runtime {
	return v3auth.Runtime{IID: iid, State: v3auth.InstallRunning, Session: v3auth.RuntimeSession{At: at, Epoch: 1, Lanes: lanes}}
}

// healthOf is the health of the test's installation with the runtime rt, whose polls are those
// of h.
func (h *harness) healthOf(t *testing.T, rt v3auth.Runtime, host HostHealth) Health {
	t.Helper()
	healths := NewHealths(h.d, &fakeHealthStore{runtimes: map[string]v3auth.Runtime{rt.IID: rt}}, host, h.clock)
	got, err := healths.Health(t.Context(), rt.IID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Runtime, rt) {
		t.Fatalf("the health is of %+v, want of %+v", got.Runtime, rt)
	}
	return got
}

// wantDegraded fails the test unless the installation is degraded for reasons, in their order,
// and shown as such.
func wantDegraded(t *testing.T, got Health, reasons ...DegradedReason) {
	t.Helper()
	shown := v3auth.InstallRunning
	if len(reasons) > 0 {
		shown = v3auth.InstallDegraded
	}
	if state := got.Shown(v3auth.InstallRunning); !slices.Equal(got.Degraded, reasons) || state != shown {
		t.Fatalf("degraded for %v and shown %s, want for %v and %s", got.Degraded, state, reasons, shown)
	}
}

// A lane works for 5 seconds after its last poll (§12.4), and while the addon has an item of it
// in hand: one that takes the control lane an item at a time polls no more of it meanwhile.
func TestHealthOfTheLanes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.startEpoch(1)
		rt := well(testIID, h.clock.Now(), laneInteractive, laneEvents, laneControl)
		wantDegraded(t, h.healthOf(t, rt, nil), DegradedLane) // no poll since the panel started
		h.pollNow(t, laneInteractive, laneControl)
		got := h.healthOf(t, rt, nil)
		wantDegraded(t, got)
		if want := []LaneHealth{{laneControl, true}, {laneInteractive, true}}; !slices.Equal(got.Lanes, want) {
			t.Fatalf("lanes %v, want %v", got.Lanes, want)
		}
		h.clock.Advance(liveWindow - time.Millisecond)
		wantDegraded(t, h.healthOf(t, rt, nil))
		h.pollNow(t, laneInteractive)
		h.clock.Advance(time.Millisecond)
		got = h.healthOf(t, rt, nil)
		wantDegraded(t, got, DegradedLane)
		if want := []LaneHealth{{laneControl, false}, {laneInteractive, true}}; !slices.Equal(got.Lanes, want) {
			t.Fatalf("5 seconds after the last poll of control: lanes %v, want %v", got.Lanes, want)
		}

		h.pollNow(t, laneControl)
		h.queue(t, request("move", "lifecycle.migrate", 0))
		lease := leaseOf(t, h.pollNow(t, laneControl, laneInteractive))
		h.clock.Advance(30 * time.Second)
		h.pollNow(t, laneInteractive)
		wantDegraded(t, h.healthOf(t, rt, nil))
		next := rt
		next.Session.Epoch = 2 // a build that took over and has not polled yet: the item is not its own
		wantDegraded(t, h.healthOf(t, next, nil), DegradedLane)
		h.answer(t, lease, `{}`)
		wantDegraded(t, h.healthOf(t, rt, nil), DegradedLane)
	})
}

// Only the lanes the handshake gave count: a payment adapter has payments and no interactive, and
// does well without it. The events lane counts for none of its own.
func TestHealthGoesByTheLanesGiven(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.pollNow(t, laneControl, lanePayments)
		got := h.healthOf(t, well(testIID, h.clock.Now(), lanePayments, laneControl, laneEvents), nil)
		wantDegraded(t, got)
		if want := []LaneHealth{{laneControl, true}, {lanePayments, true}}; !slices.Equal(got.Lanes, want) {
			t.Fatalf("lanes %v, want %v", got.Lanes, want)
		}
		wantDegraded(t, h.healthOf(t, well(testIID, h.clock.Now(), laneControl, laneInteractive), nil), DegradedLane)
		h.clock.Advance(liveWindow)
		wantDegraded(t, h.healthOf(t, well(testIID, h.clock.Now(), laneEvents), nil))
	})
}

// What besides the lanes makes an installation that runs degraded, and what the card shows of it
// alone.
func TestHealthOfTheProcess(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(rt *v3auth.Runtime, now time.Time)
		want []DegradedReason
	}{
		{"nothing", func(*v3auth.Runtime, time.Time) {}, nil},
		{"a handshake 20 minutes ago", func(rt *v3auth.Runtime, now time.Time) { rt.Session.At = now.Add(-sessionStale) }, nil},
		{"one over 20 minutes ago", func(rt *v3auth.Runtime, now time.Time) { rt.Session.At = now.Add(-sessionStale - time.Second) },
			[]DegradedReason{DegradedSession}},
		{"no handshake", func(rt *v3auth.Runtime, _ time.Time) { rt.Session.At = time.Time{} }, []DegradedReason{DegradedSession}},
		{"a trouble it reports", func(rt *v3auth.Runtime, _ time.Time) {
			rt.Report = v3auth.AddonReport{Status: v3auth.ReportDegraded, Code: "partner_api_down"}
		}, []DegradedReason{DegradedReported}},
		{"well by its report", func(rt *v3auth.Runtime, _ time.Time) { rt.Report = v3auth.AddonReport{Status: v3auth.ReportOK} }, nil},
		{"a check that failed", func(rt *v3auth.Runtime, _ time.Time) { rt.Check.Status = v3auth.CheckFail }, []DegradedReason{DegradedCheck}},
		{"a check with a warning", func(rt *v3auth.Runtime, _ time.Time) { rt.Check.Status = v3auth.CheckWarn }, nil},
		{"a move of the data that failed twice", func(rt *v3auth.Runtime, _ time.Time) {
			rt.Migration = v3auth.Migration{From: "1.3.2", To: "1.4.0", Failures: 2, Code: "db_locked"}
		}, nil},
		{"one that failed three times", func(rt *v3auth.Runtime, _ time.Time) {
			rt.Migration = v3auth.Migration{From: "1.3.2", To: "1.4.0", Failures: 3, Code: "db_locked"}
		}, []DegradedReason{DegradedMigration}},
		{"a handshake refused", func(rt *v3auth.Runtime, now time.Time) {
			rt.Refusal = v3auth.HandshakeRefusal{Code: "epoch_stale", At: now}
		}, nil},
		{"all at once", func(rt *v3auth.Runtime, _ time.Time) {
			rt.Session.At, rt.Session.Lanes = time.Time{}, []string{laneInteractive}
			rt.Report.Status, rt.Check.Status = v3auth.ReportDegraded, v3auth.CheckFail
			rt.Migration = v3auth.Migration{From: "1.3.2", To: "1.4.0", Failures: 3}
		}, []DegradedReason{DegradedSession, DegradedLane, DegradedMigration, DegradedReported, DegradedCheck}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newHarness(t)
				h.pollNow(t, laneControl)
				rt := well(testIID, h.clock.Now(), laneControl)
				tc.set(&rt, h.clock.Now())
				wantDegraded(t, h.healthOf(t, rt, nil), tc.want...)
			})
		})
	}
}

// Only an installation that runs is degraded (§11.4): of one that is stopped, suspended or not
// started yet nothing is asked. One whose update waits for consent runs the build before.
func TestHealthOfOneThatDoesNotRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		host := func(string) []DegradedReason { return []DegradedReason{"host_restarts"} }
		for _, state := range []v3auth.InstallState{v3auth.InstallInstalling, v3auth.InstallSuspended, v3auth.InstallStopped,
			v3auth.InstallCrashloop, v3auth.InstallRevoked, v3auth.InstallOutdated, v3auth.InstallRemoved} {
			rt := well(testIID, time.Time{}, laneControl)
			rt.State = state
			if got := h.healthOf(t, rt, host); len(got.Degraded) != 0 || got.Shown(state) != state {
				t.Errorf("%s: degraded for %v and shown %s", state, got.Degraded, got.Shown(state))
			}
		}
		rt := well(testIID, time.Time{}, laneControl)
		rt.State = v3auth.InstallPendingConsent
		got := h.healthOf(t, rt, host)
		if want := []DegradedReason{DegradedSession, DegradedLane, "host_restarts"}; !slices.Equal(got.Degraded, want) ||
			got.Shown(rt.State) != v3auth.InstallPendingConsent {
			t.Errorf("an update waits for consent: degraded for %v and shown %s", got.Degraded, got.Shown(rt.State))
		}
	})
}

// What the host finds wrong with the container counts beside what the panel sees.
func TestHealthTakesTheHostsWord(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.pollNow(t, laneControl)
		host := func(iid string) []DegradedReason {
			if iid != testIID {
				t.Errorf("the host is asked of %s", iid)
			}
			return []DegradedReason{"host_restarts"}
		}
		wantDegraded(t, h.healthOf(t, well(testIID, h.clock.Now(), laneControl), host), "host_restarts")
	})
}

// The health of a list costs one read of the database whatever its length, and an installation
// the panel knows nothing of has none.
func TestHealthListIsOneRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.pollNow(t, laneControl)
		store := &fakeHealthStore{runtimes: map[string]v3auth.Runtime{
			testIID: well(testIID, h.clock.Now(), laneControl), otherIID: well(otherIID, h.clock.Now(), laneControl)}}
		healths := NewHealths(h.d, store, nil, h.clock)
		list, err := healths.HealthList(t.Context(), []string{testIID, otherIID, "fresh"})
		if err != nil || len(list) != 2 || store.lists != 1 {
			t.Fatalf("%d healths by %d reads, %v, want 2 by one", len(list), store.lists, err)
		}
		wantDegraded(t, list[testIID])
		wantDegraded(t, list[otherIID], DegradedLane) // the polls are the other's own

		got, err := healths.Health(t.Context(), "fresh")
		if err != nil || got.Shown(v3auth.InstallInstalling) != v3auth.InstallInstalling || !reflect.DeepEqual(got, Health{}) {
			t.Fatalf("an installation the panel knows nothing of: %+v, %v", got, err)
		}
		store.err = errors.New("the database is down")
		if _, err := healths.Health(t.Context(), testIID); !errors.Is(err, store.err) {
			t.Fatalf("with the database down: %v", err)
		}
	})
}
