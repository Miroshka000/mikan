package v3store

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3authtest"
	"mikan/internal/panel/store/db"
)

// takeIn takes a word of the host's in, in a transaction of its own as v3host.Reconciler does.
func (w *grantWorld) takeIn(what string, take func(q *db.Queries) (v3auth.Suspension, error)) v3auth.Suspension {
	w.t.Helper()
	var done v3auth.Suspension
	if err := w.tx(func(q *db.Queries) (err error) {
		done, err = take(q)
		return err
	}); err != nil {
		w.t.Fatalf("%s: %v", what, err)
	}
	return done
}

func (w *grantWorld) startFailed(f v3auth.FailedStart) v3auth.Suspension {
	w.t.Helper()
	return w.takeIn("a failed start", func(q *db.Queries) (v3auth.Suspension, error) {
		return w.grants.StartFailed(context.Background(), q, worldIID, f)
	})
}

func (w *grantWorld) hostHalted(h v3auth.HostHalt) v3auth.Suspension {
	w.t.Helper()
	return w.takeIn("a halt of the host's", func(q *db.Queries) (v3auth.Suspension, error) {
		return w.grants.HostHalted(context.Background(), q, worldIID, h)
	})
}

func (w *grantWorld) hostStopped(mark string) v3auth.Suspension {
	w.t.Helper()
	return w.takeIn("a stop on the server", func(q *db.Queries) (v3auth.Suspension, error) {
		return w.grants.HostStopped(context.Background(), q, worldIID, mark)
	})
}

// failedStart is the build of the world's version, approved under rev, as the host tells that it made no
// handshake.
func failedStart(version string, rev int64) v3auth.FailedStart {
	return v3auth.FailedStart{Rev: rev, ManifestSHA256: sha256Hex(manifestBody(worldRef, version)),
		StartFailure: v3auth.StartFailure{Version: version, Code: "no_handshake", Error: "no handshake in 60 s, twice"}}
}

// update approves version, of an image of its own, over the build in force and gives its rev.
func (w *grantWorld) update(version string) int64 {
	w.t.Helper()
	return w.approve(v3auth.SlotNext, "sha256:"+version, addManifest(w.t, w.st, worldRef, version), readAll()).Rev
}

// setInstall puts the installation in state, as an installation or a start leaves it.
func (w *grantWorld) setInstall(state v3auth.InstallState) {
	w.t.Helper()
	exec(w.t, w.st, `UPDATE addon_installs SET state = $2, state_reason = '' WHERE iid = $1`, worldIID, string(state))
}

func (w *grantWorld) wantState(when string, state v3auth.InstallState, reason string) {
	w.t.Helper()
	if got, why := w.state(); got != state || why != reason {
		w.t.Errorf("%s the installation is %s (%s), want %s (%s)", when, got, why, state, reason)
	}
}

// stopSeen is the host's mark the state tells of.
func (w *grantWorld) stopSeen() string {
	w.t.Helper()
	wanted, err := NewInstalls(w.st.Q, w.host).Wanted(context.Background())
	if err != nil || len(wanted) != 1 {
		w.t.Fatalf("%+v, %v", wanted, err)
	}
	return wanted[0].StopSeen
}

// panelRow is all of the panel's that a word of the host's may change: a repeat of it leaves this as it
// is.
func (w *grantWorld) panelRow() string {
	w.t.Helper()
	state, reason := w.state()
	return fmt.Sprintf("%s (%s) at %d, %+v, %d tokens, %d lines, mark %q, %+v", state, reason, w.updatedAt(), w.slots(),
		countRows(w.t, w.st, `SELECT count(*) FROM addon_tokens`), countRows(w.t, w.st, `SELECT count(*) FROM audit_log`), w.stopSeen(),
		runtimeRow(w.t, w))
}

func runtimeRow(t *testing.T, w *grantWorld) v3auth.Runtime {
	t.Helper()
	list, err := NewRuntimes(w.st.Q).List(context.Background(), []string{worldIID})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) == 0 {
		return v3auth.Runtime{}
	}
	return list[0]
}

// wantRepeat takes the same word of the host's in once more, ten minutes later: nothing changes.
func (w *grantWorld) wantRepeat(again func() v3auth.Suspension) {
	w.t.Helper()
	before := w.panelRow()
	w.wait(10 * time.Minute)
	if done := again(); done != (v3auth.Suspension{}) {
		w.t.Errorf("the repeat did %+v", done)
	}
	if after := w.panelRow(); after != before {
		w.t.Errorf("the repeat left\n%s\nafter\n%s", after, before)
	}
}

// wantLine is the newest line of the journal, by the panel itself: action with details.
func (w *grantWorld) wantLine(action string, details map[string]any) {
	w.t.Helper()
	got, said := w.lastAudit()
	if got != action || fmt.Sprint(said) != fmt.Sprint(details) {
		w.t.Errorf("the journal says %s %v, want %s %v", got, said, action, details)
	}
	if n := countRows(w.t, w.st, `SELECT count(*) FROM audit_log WHERE action = $1 AND admin_id IS NOT NULL`, action); n != 0 {
		w.t.Errorf("%d lines of %s are an admin's", n, action)
	}
}

// An update the host did not bring up is given up (§11.5): its slot goes, and the build in force keeps
// its grant, its tokens and the installation its state. The data of the addon are of the version in
// force still, so what was planned for them holds. The admin reads why from the runtime. Approved once
// more, the very build has a rev past the one it failed with: the host tries none again under that.
func TestFailedUpdateIsGivenUp(t *testing.T) {
	w := newGrantWorld(t)
	s := w.session(1)
	rev := w.update("1.5.0")
	exec(t, w.st, `INSERT INTO addon_runtime (iid, migrate_from) VALUES ($1, '1.3.2')`, worldIID)
	failed := failedStart("1.5.0", rev)
	if done := w.startFailed(failed); done != (v3auth.Suspension{Changed: true}) {
		t.Fatalf("it did %+v", done)
	}
	w.wantLine("addon.update_failed", map[string]any{"version": "1.5.0", "rev": rev, "code": "no_handshake", "error": "no handshake in 60 s, twice"})
	slots := w.slots()
	if _, there := slots[v3auth.SlotNext]; there || slots[v3auth.SlotCurrent].State != "active" {
		t.Fatalf("slots %+v", slots)
	}
	w.wantState("after it", v3auth.InstallRunning, "")
	if _, err := w.authenticate(s.Token); err != nil {
		t.Errorf("the token of the build in force: %v", err)
	}
	want := failed.StartFailure
	want.At = worldStart
	if rt := runtimeRow(t, w); rt.Failure != want || rt.Migration.From != "1.3.2" {
		t.Errorf("the runtime tells of %+v, the data to move from %q", rt.Failure, rt.Migration.From)
	}
	w.wantRepeat(func() v3auth.Suspension { return w.startFailed(failed) })

	if again := w.update("1.5.0"); again <= rev {
		t.Errorf("approved again under rev %d, it failed under %d", again, rev)
	}
	w.wantRepeat(func() v3auth.Suspension { return w.startFailed(failed) })
}

// The host refuses a build it cannot start (В30): of an update that is the same, and the reason is
// another.
func TestRefusedUpdateIsGivenUp(t *testing.T) {
	w := newGrantWorld(t)
	refused := failedStart("1.5.0", w.update("1.5.0"))
	refused.Refused, refused.Code, refused.Error = true, "image_size", "the layers are 3.1 GiB, the limit is 2 GiB"
	if done := w.startFailed(refused); done != (v3auth.Suspension{Changed: true}) || len(w.slots()) != 1 {
		t.Fatalf("it did %+v, slots %+v", done, w.slots())
	}
	w.wantState("after it", v3auth.InstallRunning, "")
	if rt := runtimeRow(t, w); rt.Failure.Code != "image_size" {
		t.Errorf("the runtime tells of %+v", rt.Failure)
	}
}

// An update over a suspended build has nothing to go back to. An installation the suspension had
// stopped stays in the state that tells why, and one the admin had started for the update is stopped
// again: nothing of it is to run, and only a start tries it anew.
func TestFailedUpdateOverASuspendedBuild(t *testing.T) {
	t.Run("of a revoked one", func(t *testing.T) {
		w := newGrantWorld(t)
		w.judge(verdictOn(v3auth.SuspendRevoked, "1.4.0"))
		if done := w.startFailed(failedStart("1.5.0", w.update("1.5.0"))); done != (v3auth.Suspension{Changed: true}) {
			t.Fatalf("it did %+v", done)
		}
		w.wantState("after it", v3auth.InstallRevoked, "revoked")
	})
	t.Run("of one started for it", func(t *testing.T) {
		w := newGrantWorld(t)
		w.stop()
		w.judge(verdictOn(v3auth.SuspendRevoked, "1.4.0"))
		failed := failedStart("1.5.0", w.update("1.5.0"))
		if _, err := w.start(); err != nil {
			t.Fatal(err)
		}
		if done := w.startFailed(failed); done != (v3auth.Suspension{Changed: true, InForce: true}) {
			t.Fatalf("it did %+v", done)
		}
		w.wantState("after it", v3auth.InstallStopped, "start_failed")
		w.wantRepeat(func() v3auth.Suspension { return w.startFailed(failed) })
		_, err := w.start()
		wantSuspendedError(t, err, v3auth.SuspendRevoked)
	})
}

// An installation whose only build did not come up is stopped (§11.4), with its grant: a start needs no
// new consent. What its builds hold goes, a session of the first try among it. It comes up no sooner by
// a word of the host's from before the start.
func TestInstallationThatDidNotComeUpIsStopped(t *testing.T) {
	for _, c := range []struct {
		name, reason string
		refused      bool
	}{{"no handshake", "start_failed", false}, {"refused by the host", "host_refused", true}} {
		t.Run(c.name, func(t *testing.T) {
			w := newGrantWorld(t)
			w.setInstall(v3auth.InstallInstalling)
			w.session(1)
			failed := failedStart("1.4.0", 1)
			failed.Refused = c.refused
			if done := w.startFailed(failed); done != (v3auth.Suspension{Changed: true, InForce: true, Tokens: 1}) {
				t.Fatalf("it did %+v", done)
			}
			w.wantLine("addon.stopped", map[string]any{"reason": c.reason, "version": "1.4.0", "code": "no_handshake",
				"error": "no handshake in 60 s, twice", "tokens": 1})
			w.wantState("after it", v3auth.InstallStopped, c.reason)
			if g := w.slots()[v3auth.SlotCurrent]; g.State != "active" {
				t.Errorf("its grant is %+v", g)
			}
			_, err := w.handshake(1)
			v3authtest.WantRefusal(t, err, 401, "bootstrap_invalid")
			w.wantRepeat(func() v3auth.Suspension { return w.startFailed(failed) })

			if apply, err := w.start(); err != nil || apply != buildOf("1.4.0", worldBuild) {
				t.Fatalf("the start: %+v, %v", apply, err)
			}
			if g := w.slots()[v3auth.SlotCurrent]; g.Rev <= 1 {
				t.Errorf("it is started again under rev %d, it failed under 1", g.Rev)
			}
			w.wantRepeat(func() v3auth.Suspension { return w.startFailed(failed) })
			w.wantState("started again", v3auth.InstallInstalling, "")
		})
	}
}

// What the host says of a build that an approval, a handshake or a removal has left behind changes
// nothing, and what it says of one the admin stopped meanwhile stops no later start.
func TestFailedStartOfABuildLeftBehind(t *testing.T) {
	w := newGrantWorld(t)
	first := w.update("1.5.0")
	second := w.update("1.6.0")
	for _, f := range []v3auth.FailedStart{failedStart("1.5.0", first), failedStart("1.5.0", second), failedStart("1.6.0", first), {}} {
		w.wantRepeat(func() v3auth.Suspension { return w.startFailed(f) })
	}
	w.run(2, "sha256:1.6.0")
	w.session(2)
	w.wantRepeat(func() v3auth.Suspension { return w.startFailed(failedStart("1.6.0", second)) })

	w.stop()
	lines := countRows(t, w.st, `SELECT count(*) FROM audit_log`)
	current := w.slots()[v3auth.SlotCurrent].Rev
	if done := w.startFailed(failedStart("1.6.0", current)); done != (v3auth.Suspension{}) {
		t.Errorf("of a stopped one: %+v", done)
	}
	w.wantState("told of while it is stopped", v3auth.InstallStopped, "admin")
	if n := countRows(t, w.st, `SELECT count(*) FROM audit_log`); n != lines {
		t.Errorf("%d lines of the journal, want %d", n, lines)
	}
	if _, err := w.start(); err != nil {
		t.Fatal(err)
	}
	w.wantRepeat(func() v3auth.Suspension { return w.startFailed(failedStart("1.6.0", current)) })
	w.wantState("told of again after the start", v3auth.InstallInstalling, "")
	if rt := runtimeRow(t, w); rt.Failure != (v3auth.StartFailure{}) {
		t.Errorf("the runtime tells of %+v", rt.Failure)
	}

	if err := w.tx(func(q *db.Queries) error {
		_, err := w.grants.Remove(context.Background(), q, worldIID, 1)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for what, take := range map[string]func(q *db.Queries) error{
		"a failed start": func(q *db.Queries) error {
			_, err := w.grants.StartFailed(context.Background(), q, worldIID, failedStart("1.6.0", current))
			return err
		},
		"a halt": func(q *db.Queries) error {
			_, err := w.grants.HostHalted(context.Background(), q, worldIID, v3auth.HostHalt{State: v3auth.InstallCrashloop, Mark: "m1"})
			return err
		},
		"a stop on the server": func(q *db.Queries) error {
			_, err := w.grants.HostStopped(context.Background(), q, worldIID, "m1")
			return err
		},
		"a mark": func(q *db.Queries) error {
			_, err := w.grants.HostStopSeen(context.Background(), q, worldIID, "m1")
			return err
		},
	} {
		if err := w.tx(take); !errors.Is(err, v3auth.ErrNotFound) {
			t.Errorf("%s of a removed one: %v", what, err)
		}
	}
	if n := countRows(t, w.st, `SELECT count(*) FROM addon_runtime`); n != 0 {
		t.Errorf("a removed one has %d runtimes", n)
	}
}

// The admin has approved an update while the host was still at the build in force: that this one failed
// does not stop the update.
func TestFailedStartUnderAnApprovedUpdate(t *testing.T) {
	w := newGrantWorld(t)
	first := w.update("1.5.0")
	w.run(2, "sha256:1.5.0")
	w.session(2)
	next := w.update("1.6.0")
	if done := w.startFailed(failedStart("1.5.0", first)); done != (v3auth.Suspension{}) {
		t.Errorf("the build in force: %+v", done)
	}
	if slot := w.slots()[v3auth.SlotNext]; slot.Rev != next || slot.State != string(v3auth.GrantActive) {
		t.Errorf("the update is %+v", slot)
	}
	if state, reason := w.state(); state.Halted() {
		t.Errorf("the installation is %s (%s)", state, reason)
	}
}

// A container the host stopped for its crashes leaves the installation in crashloop, with its grant, and
// one it holds stopped otherwise is stopped (§11.4): its tokens go. A start takes the mark off, so the
// state tells of the mark by its id, and that mark halts the installation no more. Another one does.
func TestHostHalts(t *testing.T) {
	for _, c := range []struct {
		halt    v3auth.HostHalt
		reason  string
		action  string
		details map[string]any
	}{
		{v3auth.HostHalt{State: v3auth.InstallCrashloop, Mark: "m1"}, "", "addon.crashloop", map[string]any{"mark": "m1", "tokens": 1}},
		{v3auth.HostHalt{State: v3auth.InstallStopped, Reason: v3auth.StopHost, Mark: "m1"}, "host", "addon.stopped",
			map[string]any{"mark": "m1", "tokens": 1, "reason": "host"}},
	} {
		t.Run(string(c.halt.State), func(t *testing.T) {
			w := newGrantWorld(t)
			w.session(1)
			if done := w.hostHalted(c.halt); done != (v3auth.Suspension{Changed: true, InForce: true, Tokens: 1}) {
				t.Fatalf("it did %+v", done)
			}
			w.wantLine(c.action, c.details)
			w.wantState("after it", c.halt.State, c.reason)
			if seen := w.stopSeen(); seen != "m1" || w.slots()[v3auth.SlotCurrent].State != "active" {
				t.Errorf("the state tells of the mark %q, slots %+v", seen, w.slots())
			}
			w.wantRepeat(func() v3auth.Suspension { return w.hostHalted(c.halt) })

			if apply, err := w.start(); err != nil || apply != buildOf("1.4.0", worldBuild) {
				t.Fatalf("the start: %+v, %v", apply, err)
			}
			w.wantRepeat(func() v3auth.Suspension { return w.hostHalted(c.halt) })
			again := c.halt
			again.Mark = "m2"
			if done := w.hostHalted(again); !done.Changed {
				t.Errorf("another mark did %+v", done)
			}
			w.wantState("by another mark", c.halt.State, c.reason)
		})
	}
}

// A mark that does not read has no id to know it again by: it halts the installation whenever that is to
// run, as nobody can take it off.
func TestHostHaltsByAMarkWithoutAnID(t *testing.T) {
	w := newGrantWorld(t)
	halt := v3auth.HostHalt{State: v3auth.InstallStopped, Reason: v3auth.StopHost}
	for range 2 {
		if done := w.hostHalted(halt); !done.Changed {
			t.Fatalf("it did %+v", done)
		}
		w.wantRepeat(func() v3auth.Suspension { return w.hostHalted(halt) })
		if _, err := w.start(); err != nil {
			t.Fatal(err)
		}
	}
	if seen := w.stopSeen(); seen != "" {
		t.Errorf("the state tells of the mark %q", seen)
	}
}

// The mark of an installation that is not to run is no news to its state: the admin's stop, a suspension
// and a crashloop before stay what they are, and only the mark is taken in, for the next start.
func TestHostHaltOfOneThatDoesNotRun(t *testing.T) {
	for name, stop := range map[string]func(w *grantWorld){
		"stopped":   (*grantWorld).stop,
		"suspended": func(w *grantWorld) { w.suspend(v3auth.SuspendAdmin) },
		"revoked":   func(w *grantWorld) { w.judge(verdictOn(v3auth.SuspendRevoked, "1.4.0")) },
	} {
		t.Run(name, func(t *testing.T) {
			w := newGrantWorld(t)
			stop(w)
			state, reason := w.state()
			lines := countRows(t, w.st, `SELECT count(*) FROM audit_log`)
			if done := w.hostHalted(v3auth.HostHalt{State: v3auth.InstallCrashloop, Mark: "m1"}); done != (v3auth.Suspension{}) {
				t.Errorf("it did %+v", done)
			}
			w.wantState("after it", state, reason)
			if n := countRows(t, w.st, `SELECT count(*) FROM audit_log`); n != lines || w.stopSeen() != "m1" {
				t.Errorf("%d lines, were %d; the state tells of the mark %q", n, lines, w.stopSeen())
			}
		})
	}
}

// An update that crashes as it starts over a suspended build halts the installation as well: otherwise
// the next want.json would take the mark off and start it once more, over and over.
func TestHostHaltOfAnUpdateOverASuspension(t *testing.T) {
	w := newGrantWorld(t)
	w.suspend(v3auth.SuspendAdmin)
	w.update("1.5.0")
	if done := w.hostHalted(v3auth.HostHalt{State: v3auth.InstallCrashloop, Mark: "m1"}); !done.Changed || !done.InForce {
		t.Fatalf("it did %+v", done)
	}
	w.wantState("after it", v3auth.InstallCrashloop, "")
}

// mikan addon stop on the server is the emergency stop (§4.9): both slots are suspended, the tokens go
// and the handshake tells the reason. The state tells of the mark, so once the admin resumes the
// installation the same mark stops it no more, and a new stop on the server does.
func TestStopOnTheServerSuspends(t *testing.T) {
	w := newGrantWorld(t)
	w.session(1)
	w.update("1.5.0")
	if done := w.hostStopped("m1"); done != (v3auth.Suspension{Changed: true, InForce: true, Tokens: 1, Slot: v3auth.SlotCurrent,
		ManifestSHA256: sha256Hex(manifestBody(worldRef, "1.4.0"))}) {
		t.Fatalf("it did %+v", done)
	}
	w.wantLine("addon.emergency_stop", map[string]any{"by": "cli", "mark": "m1"})
	if n := countRows(t, w.st, `SELECT count(*) FROM audit_log WHERE action = 'addon.suspended'`); n != 1 {
		t.Errorf("%d lines of a suspension", n)
	}
	w.wantState("after it", v3auth.InstallSuspended, "emergency_stop")
	for slot, g := range w.slots() {
		if g.SuspendReason != "emergency_stop" {
			t.Errorf("%s is %+v", slot, g)
		}
	}
	_, err := w.handshake(1)
	v3authtest.WantSuspended(t, err, v3auth.SuspendEmergencyStop)
	w.wantRepeat(func() v3auth.Suspension { return w.hostStopped("m1") })

	if apply := w.resume(); apply == nil || w.stopSeen() != "m1" {
		t.Fatalf("resumed: %+v, the state tells of the mark %q", apply, w.stopSeen())
	}
	w.wantRepeat(func() v3auth.Suspension { return w.hostStopped("m1") })
	w.wantState("resumed", v3auth.InstallInstalling, "")
	if done := w.hostStopped("m2"); !done.Changed || w.stopSeen() != "m2" {
		t.Errorf("a new stop did %+v", done)
	}
	w.wantState("stopped once more", v3auth.InstallSuspended, "emergency_stop")
}

// A stop on the server of an installation that did not run: with an approval left it is suspended, so
// that no start runs it before the admin resumes it, and with none there is nothing more to take away.
func TestStopOnTheServerOfOneThatDoesNotRun(t *testing.T) {
	t.Run("stopped by the admin", func(t *testing.T) {
		w := newGrantWorld(t)
		w.stop()
		if done := w.hostStopped("m1"); !done.Changed {
			t.Fatalf("it did %+v", done)
		}
		w.wantState("after it", v3auth.InstallStopped, "admin")
		_, err := w.start()
		wantSuspendedError(t, err, v3auth.SuspendEmergencyStop)
	})
	t.Run("suspended", func(t *testing.T) {
		w := newGrantWorld(t)
		w.suspend(v3auth.SuspendAdmin)
		lines := countRows(t, w.st, `SELECT count(*) FROM audit_log`)
		if done := w.hostStopped("m1"); done != (v3auth.Suspension{}) || w.stopSeen() != "m1" {
			t.Fatalf("it did %+v, the state tells of the mark %q", done, w.stopSeen())
		}
		w.wantState("after it", v3auth.InstallSuspended, "admin")
		if n := countRows(t, w.st, `SELECT count(*) FROM audit_log`); n != lines {
			t.Errorf("%d lines of the journal, want %d", n, lines)
		}
	})
	t.Run("suspended with an update approved over it", func(t *testing.T) {
		w := newGrantWorld(t)
		w.suspend(v3auth.SuspendAdmin)
		w.update("1.5.0")
		if done := w.hostStopped("m1"); !done.Changed {
			t.Fatalf("it did %+v", done)
		}
		wanted, err := NewInstalls(w.st.Q, w.host).Wanted(context.Background())
		if err != nil || len(wanted) != 1 || wanted[0].Run {
			t.Errorf("the host is to make of it %+v, %v", wanted, err)
		}
	})
}

// A mark the state tells of already in fact, as that of a stop the panel asked for, is taken in alone.
// The answer is whether the installation is to run by now: then want.json has to take the mark off.
func TestMarkOfAStopIsTakenIn(t *testing.T) {
	w := newGrantWorld(t)
	see := func(mark string) (runs bool) {
		t.Helper()
		if err := w.tx(func(q *db.Queries) (err error) {
			runs, err = w.grants.HostStopSeen(context.Background(), q, worldIID, mark)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return runs
	}
	w.stop()
	if runs := see("m1"); runs || w.stopSeen() != "m1" {
		t.Errorf("stopped: to run %t, the state tells of %q", runs, w.stopSeen())
	}
	if _, err := w.start(); err != nil {
		t.Fatal(err)
	}
	started, lines := w.updatedAt(), countRows(t, w.st, `SELECT count(*) FROM audit_log`)
	w.wait(time.Minute)
	if runs := see("m2"); !runs || w.stopSeen() != "m2" {
		t.Errorf("started since: to run %t, the state tells of %q", runs, w.stopSeen())
	}
	w.wantState("after them", v3auth.InstallInstalling, "")
	if n := countRows(t, w.st, `SELECT count(*) FROM audit_log`); w.updatedAt() != started || n != lines {
		t.Errorf("the mark moved updated_at from %d to %d and wrote %d lines", started, w.updatedAt(), n-lines)
	}
}

// What follows a word of the host's outside the database: what the installation has under way in the
// panel ends with the build in force, and the host is told what the states say now. It is not asked to
// stop what it has stopped. An update given up is told to the host alone.
func TestAfterHalt(t *testing.T) {
	w := newGrantWorld(t)
	for _, c := range []struct {
		done v3auth.Suspension
		want []string
	}{
		{v3auth.Suspension{}, nil},
		{v3auth.Suspension{Changed: true}, []string{"host.Retract subs"}},
		{v3auth.Suspension{Changed: true, InForce: true}, []string{"egress.Drop subs", "inbox.Revoke subs", "fetches.Cancel subs", "host.Retract subs"}},
	} {
		if err := w.grants.AfterHalt(context.Background(), worldIID, c.done); err != nil {
			t.Fatal(err)
		}
		if got := w.hooks.got(); !slices.Equal(got, c.want) {
			t.Errorf("after %+v: %q, want %q", c.done, got, c.want)
		}
	}
}

// The runtime is read back as it was taken in, whole.
func TestStartFailureIsKept(t *testing.T) {
	w := newGrantWorld(t)
	saveSession(t, w.st, worldIID, v3auth.RuntimeSession{At: at(0), Epoch: 1, SDK: "go/1.0.0", Features: []string{}, Lanes: []string{"control"}, GrantRev: 1})
	before := runtimeRow(t, w)
	w.setInstall(v3auth.InstallInstalling)
	w.startFailed(failedStart("1.4.0", 1))
	want := before
	want.State = v3auth.InstallStopped
	want.Failure = v3auth.StartFailure{Version: "1.4.0", Code: "no_handshake", Error: "no handshake in 60 s, twice", At: worldStart}
	if got := runtimeRow(t, w); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}
