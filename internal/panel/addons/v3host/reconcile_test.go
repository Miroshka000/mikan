package v3host_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3authtest"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3host"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
)

// server is a world whose host does by itself what the installer's binary does (Р8, Р11 and Р12 of the
// step): it tries a build that does not come up once under its rev, goes back to the build before or
// stops, holds the installation by a mark until want.json takes that off, and tells of all of it. The
// panel takes that in by a Reconciler.
type server struct {
	*world
	reconciler *v3host.Reconciler
	notices    []v3host.Notice
	noticed    sync.Mutex
	// mark is the host's on subs, nil for none, and last is how its last build went.
	mark *v3host.Stop
	last *v3host.Last
	// refuses says how a build that does not come up goes, by the version.
	refuses map[string]v3host.Last
	tried   []string
	// keepsOutcome: the host tells of a failed build even after want.json asked for something else.
	keepsOutcome bool
}

// newServer is a server on which subs runs, as version 1.4.0.
func newServer(t *testing.T) *server {
	t.Helper()
	s := &server{world: newWorld(t), refuses: map[string]v3host.Last{}}
	s.reconcile()
	s.report(0)
	s.approve(v3auth.SlotCurrent, "1.4.0")
	s.apply()
	if err := s.handshake(s.epoch); err != nil {
		t.Fatalf("the handshake of the installation: %v", err)
	}
	return s
}

// reconcile makes the panel's Reconciler, after a start of the panel.
func (s *server) reconcile() {
	s.reconciler = v3host.NewReconciler(v3host.ReconcilerOptions{Host: s.host, Grants: s.grants, Tx: s.st.Tx, Log: slog.New(slog.NewTextHandler(s.log, nil)),
		Notify: func(_ context.Context, n v3host.Notice) {
			s.noticed.Lock()
			defer s.noticed.Unlock()
			s.notices = append(s.notices, n)
		}})
}

// restart is the panel starting over: it takes in what the host says before it lets anybody in.
func (s *server) restart() {
	s.t.Helper()
	s.stop()
	s.start()
	s.reconcile()
	if err := s.reconciler.First(s.ctx); err != nil {
		s.t.Fatal(err)
	}
}

// heard are the notices since the last time.
func (s *server) heard() []v3host.Notice {
	s.noticed.Lock()
	defer s.noticed.Unlock()
	heard := s.notices
	s.notices = nil
	return heard
}

// apply is the host coming to want.json.
func (s *server) apply() {
	s.t.Helper()
	want := (&asking{hostFiles: s.hostFiles}).want()
	in, there := want.Installs["subs"]
	if s.mark != nil && in.Run && in.Lift == s.mark.ID && s.mark.ReqAt <= want.Gen {
		s.mark = nil
	}
	failed := s.last != nil && s.last.State != v3host.OutcomeDone
	switch {
	case !there || !in.Run || s.mark != nil:
		s.runs = nil
		if failed && !in.Run && !s.keepsOutcome {
			s.last = nil // it may be tried again
		}
	case s.runs != nil && s.runs.ManifestSHA256 == in.ManifestSHA256:
		if failed && !s.keepsOutcome {
			s.last = nil
		}
	case failed && s.last.Rev == in.Rev && s.last.ManifestSHA256 == in.ManifestSHA256:
	default:
		s.try(in, want.Gen)
	}
	s.report(want.Gen)
}

// try starts the build in, asked for by the want.json of gen.
func (s *server) try(in v3host.WantInstall, gen int64) {
	s.epoch++
	s.tried = append(s.tried, in.Version)
	last, refused := s.refuses[in.Version]
	_, before := s.refuses["1.4.0"]
	if !refused {
		last.State, s.runs = v3host.OutcomeDone, &in
	} else {
		s.runs = nil
		if in.Fallback != nil && !before {
			s.epoch++
			s.runs = &v3host.WantInstall{Digest: in.Fallback.Digest, ManifestSHA256: in.Fallback.ManifestSHA256}
		}
	}
	last.Gen, last.Rev, last.Digest, last.ManifestSHA256 = gen, in.Rev, in.Digest, in.ManifestSHA256
	s.last = &last
}

// report writes what the host says of subs, once it has applied the want.json of gen.
func (s *server) report(gen int64) {
	s.t.Helper()
	marks := map[string]v3host.Stop{}
	if s.mark != nil {
		marks["subs"] = *s.mark
	}
	s.writeJSON(v3host.StopsFile, marksOf(marks))
	entry := map[string]any{"status": "stopped"}
	if s.last != nil {
		entry["last"] = s.last
		if s.last.State != v3host.OutcomeDone {
			entry["status"] = "failed"
		}
	}
	if s.runs != nil {
		maps.Copy(entry, map[string]any{"runtime": "container", "addr": "172.30.0.7", "epoch": s.epoch, "digest": s.runs.Digest,
			"manifest_sha256": s.runs.ManifestSHA256, "bootstrap_sha256": secure.SHA256Hex(bootstrapOf(s.epoch)), "status": "running"})
	}
	installs := map[string]any{}
	if s.epoch > 0 {
		installs["subs"] = entry
	}
	s.writeJSON(v3host.StateFile, map[string]any{"host_features": []string{"addons-v3"}, "want_gen": gen, "installs": installs,
		"bridge": map[string]any{"subnet": "172.30.0.0/24", "gateway": "172.30.0.1", "stub": "172.30.0.254", "listen_port": 1, "egress_port": 2}})
	s.reader.Refresh()
}

// fail is the build want.json asks for not coming up, by how.
func (s *server) fail(how v3host.Last) {
	s.t.Helper()
	in := (&asking{hostFiles: s.hostFiles}).want().Installs["subs"]
	how.Rev, how.Digest, how.ManifestSHA256 = in.Rev, in.Digest, in.ManifestSHA256
	s.last = &how
}

// marked is the host stopping subs by mark. Its state tells which build it ran until then.
func (s *server) marked(mark v3host.Stop) {
	s.t.Helper()
	s.mark = &mark
	s.report(s.reader.WantGen())
	s.runs = nil
}

// settle has the panel take in what the host says.
func (s *server) settle() {
	s.t.Helper()
	if err := s.reconciler.Settle(s.ctx); err != nil {
		s.t.Fatal(err)
	}
	if strings.Contains(s.log.String(), context.DeadlineExceeded.Error()) { // as in world.ask
		s.log.Reset()
		if _, err := s.host.WriteWant(s.ctx); err != nil {
			s.t.Fatal(err)
		}
	}
}

// panel is all that a word of the host's may change in the panel, want.json among it.
func (s *server) panel() string {
	s.t.Helper()
	var state, reason, slots, runtime string
	var updated, lines int64
	row := s.st.DB.QueryRowContext(s.ctx, `SELECT i.state, i.state_reason, i.updated_at, (SELECT count(*) FROM audit_log),
		COALESCE((SELECT string_agg(concat_ws(' ', g.slot, g.rev, g.state, g.suspend_reason), ', ' ORDER BY g.slot) FROM addon_grants_v3 g WHERE g.iid = i.iid), ''),
		COALESCE((SELECT concat_ws(' ', r.host_stop_seen, r.failed_version, r.failed_code, r.failed_at) FROM addon_runtime r WHERE r.iid = i.iid), '')
		FROM addon_installs i WHERE i.iid = 'subs'`)
	if err := row.Scan(&state, &reason, &updated, &lines, &slots, &runtime); err != nil {
		s.t.Fatal(err)
	}
	return fmt.Sprintf("%s (%s) at %d, %d lines, slots %s, runtime %s, %s", state, reason, updated, lines, slots, runtime,
		(&asking{hostFiles: s.hostFiles}).read(v3host.WantFile))
}

// wantRepeat has the panel look at the same words of the host's twice more, as it does while they stand
// and when it starts over: nothing changes, and the admin hears of nothing.
func (s *server) wantRepeat() {
	s.t.Helper()
	before := s.panel()
	s.settle()
	if err := s.reconciler.First(s.ctx); err != nil {
		s.t.Fatal(err)
	}
	if after := s.panel(); after != before {
		s.t.Errorf("the repeat left\n%s\nafter\n%s", after, before)
	}
	if heard := s.heard(); len(heard) != 0 {
		s.t.Errorf("the repeat tells the admin of %+v", heard)
	}
}

func (s *server) wantState(when string, state v3auth.InstallState, reason string) {
	s.t.Helper()
	inst, err := v3store.NewInstalls(s.st.Q, s.table).InstallByIID(s.ctx, "subs")
	if err != nil || inst.State != state || inst.StateReason != reason {
		s.t.Errorf("%s subs is %s (%s), %v; want %s (%s)", when, inst.State, inst.StateReason, err, state, reason)
	}
}

// wantNotice is the one notice the admin has heard since the last time.
func (s *server) wantNotice(want v3host.Notice) {
	s.t.Helper()
	heard := s.heard()
	if len(heard) != 1 || heard[0] != want {
		s.t.Errorf("the admin hears of %+v, want %+v", heard, want)
	}
}

// act changes subs as the admin does and asks the host for the build it gives.
func (s *server) act(change func(q *db.Queries) (*v3auth.HostApply, error)) {
	s.t.Helper()
	var apply *v3auth.HostApply
	s.change(func(q *db.Queries) (err error) {
		apply, err = change(q)
		return err
	})
	s.ask(*apply)
}

func (s *server) startAgain() {
	s.t.Helper()
	s.act(func(q *db.Queries) (*v3auth.HostApply, error) {
		apply, err := s.grants.Start(s.ctx, q, "subs", 0)
		return &apply, err
	})
}

// stopNow is the admin stopping subs in the panel, whose host is away: the panel does not wait for it.
func (s *server) stopNow() v3host.StopRequest {
	s.t.Helper()
	s.change(func(q *db.Queries) error {
		_, err := s.grants.Stop(s.ctx, q, "subs", 0)
		return err
	})
	ctx, cancel := context.WithCancel(s.ctx)
	cancel()
	if err := s.host.Stop(ctx, "subs"); !errors.Is(err, context.Canceled) {
		s.t.Fatal(err)
	}
	return (&asking{hostFiles: s.hostFiles}).takes()
}

func (s *server) wantRuns(when, version string) {
	s.t.Helper()
	if s.runs == nil || s.runs.ManifestSHA256 != buildOf(version, 1).ManifestSHA256 {
		s.t.Fatalf("%s the host runs %+v, want %s", when, s.runs, version)
	}
	if err := s.handshake(s.epoch); err != nil {
		s.t.Fatalf("%s the handshake: %v", when, err)
	}
	s.wantState(when, v3auth.InstallRunning, "")
}

// noHandshake is how the host tells of a build that did not come up in time.
var noHandshake = v3host.Last{State: v3host.OutcomeFailed, Code: v3host.CodeNoHandshake, Error: "no handshake in 60 s, twice"}

// An update that did not come up, or that the host refused, is given up (§11.5): the host has gone back
// to the build before, want.json names that alone, and the admin hears why. Approved again at once, the
// very build is tried again, though the host has not read that it was given up meanwhile, and whether
// or not it still tells of the first try.
func TestUpdateThatDidNotComeUp(t *testing.T) {
	refused := v3host.Last{State: v3host.OutcomeRefused, Code: v3host.CodeImageSize, Error: "the layers are 3.1 GiB,\nthe limit is 2 GiB"}
	for _, c := range []struct {
		name  string
		how   v3host.Last
		error string
	}{{"no handshake", noHandshake, "no handshake in 60 s, twice"}, {"refused", refused, "the layers are 3.1 GiB, the limit is 2 GiB"}} {
		t.Run(c.name, func(t *testing.T) {
			s := newServer(t)
			s.keepsOutcome = c.how.State == v3host.OutcomeRefused
			s.refuses["1.5.0"] = c.how
			s.approve(v3auth.SlotNext, "1.5.0")
			s.apply()
			s.settle()
			s.wantNotice(v3host.Notice{Kind: v3host.NoticeUpdateFailed, IID: "subs", Version: "1.5.0", Back: "1.4.0",
				Failure: v3auth.StartFailure{Version: "1.5.0", Code: c.how.Code, Error: c.error}, Of: buildOf("1.5.0", 1).ManifestSHA256})
			if wants := s.wants(); !strings.HasPrefix(wants, "run true 1.4.0 ") || !strings.HasSuffix(wants, "back to nothing") {
				t.Errorf("want.json asks to %s", wants)
			}
			s.wantRuns("after the update", "1.4.0")
			s.wantRepeat()

			s.approve(v3auth.SlotNext, "1.5.0")
			s.settle()
			s.settle()
			if heard := s.heard(); len(heard) != 0 {
				t.Errorf("the admin hears of %+v before the host tries again", heard)
			}
			delete(s.refuses, "1.5.0")
			s.apply()
			if want := []string{"1.4.0", "1.5.0", "1.5.0"}; !slices.Equal(s.tried, want) {
				t.Fatalf("the host has tried %q, want %q", s.tried, want)
			}
			s.settle()
			s.wantRuns("approved again", "1.5.0")
			s.wantRepeat()
		})
	}
}

// An edit of the grant while the host starts a build is no new approval of it (§11.5): the start that
// failed is taken in at once, by the rev it was asked under, and the host does not try the build again,
// whether it reads a want.json of after the edit or not.
func TestStartThatFailsAfterAnEditOfTheGrant(t *testing.T) {
	for name, edit := range map[string]func(*v3store.Grants, context.Context, *db.Queries, string, v3auth.Change) (int64, error){
		"narrowed": (*v3store.Grants).Narrow,
		"raised":   (*v3store.Grants).Raise,
	} {
		t.Run(name, func(t *testing.T) {
			s := newServer(t)
			editGrant := func() {
				s.change(func(q *db.Queries) error {
					inst, err := v3store.NewInstalls(q, s.table).InstallByIID(s.ctx, "subs")
					if err == nil {
						_, err = edit(s.grants, s.ctx, q, "subs", v3auth.Change{BaseRev: inst.Grant.Rev, Permissions: inst.Grant.Permissions, ConsentSHA256: strings.Repeat("d", 64)})
					}
					return err
				})
				if _, err := s.host.WriteWant(s.ctx); err != nil {
					t.Fatal(err)
				}
			}
			s.refuses["1.5.0"] = noHandshake
			s.approve(v3auth.SlotNext, "1.5.0")
			s.apply()
			editGrant()
			s.apply()
			s.settle()
			if heard := s.heard(); len(heard) != 1 || heard[0].Kind != v3host.NoticeUpdateFailed {
				t.Errorf("the admin hears of %+v", heard)
			}
			s.apply()
			s.wantRuns("after the update", "1.4.0")
			s.wantRepeat()

			s.stopNow()
			s.startAgain()
			s.runs, s.refuses["1.4.0"] = nil, noHandshake
			s.apply()
			editGrant()
			s.apply()
			s.settle()
			s.wantState("with the build in force failed", v3auth.InstallStopped, "start_failed")
			if want := []string{"1.4.0", "1.5.0", "1.4.0"}; !slices.Equal(s.tried, want) {
				t.Errorf("the host has tried %q, want %q", s.tried, want)
			}
		})
	}
}

// An installation whose only build did not come up is stopped, with the reason (§11.4, В30): the admin
// is at it, so no notice goes. The host is told by want.json. Started again at once, the build is tried
// again, though the host has not read that it was to stop.
func TestInstallationThatDidNotComeUp(t *testing.T) {
	for _, c := range []struct {
		name, reason string
		how          v3host.Last
	}{
		{"no handshake", "start_failed", noHandshake},
		{"refused", "host_refused", v3host.Last{State: v3host.OutcomeRefused, Code: "catalog_stale"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newServer(t)
			s.keepsOutcome = c.how.State == v3host.OutcomeRefused
			s.stopNow()
			s.startAgain()
			s.runs, s.refuses["1.4.0"] = nil, c.how // the host has lost the container
			s.apply()
			s.settle()
			s.wantState("after it", v3auth.InstallStopped, c.reason)
			if wants := s.wants(); !strings.HasPrefix(wants, "run false 1.4.0 ") {
				t.Errorf("want.json asks to %s", wants)
			}
			if heard := s.heard(); len(heard) != 0 {
				t.Errorf("the admin hears of %+v", heard)
			}
			if !strings.Contains(s.log.String(), c.how.Code) {
				t.Errorf("the log says %s", s.log)
			}
			s.wantRepeat()

			delete(s.refuses, "1.4.0")
			s.startAgain()
			s.settle()
			s.wantState("started again, before the host has come to it", v3auth.InstallInstalling, "")
			s.apply()
			s.settle()
			s.wantRuns("started again", "1.4.0")
			s.wantRepeat()
		})
	}
}

// Neither the update nor the build before it comes up. With the update given up the host is asked for the
// build in force alone, tries that once more, and its failure stops the installation. The admin, who
// waits for none of it, hears of both.
func TestNeitherTheUpdateNorTheBuildBeforeComesUp(t *testing.T) {
	s := newServer(t)
	s.refuses["1.5.0"], s.refuses["1.4.0"] = noHandshake, v3host.Last{State: v3host.OutcomeFailed, Code: v3host.CodeStartFailed, Error: "exit code 1"}
	s.approve(v3auth.SlotNext, "1.5.0")
	s.apply()
	s.settle()
	s.wantState("with the update given up", v3auth.InstallRunning, "")
	s.wantNotice(v3host.Notice{Kind: v3host.NoticeUpdateFailed, IID: "subs", Version: "1.5.0", Back: "1.4.0", Of: buildOf("1.5.0", 1).ManifestSHA256,
		Failure: v3auth.StartFailure{Version: "1.5.0", Code: v3host.CodeNoHandshake, Error: noHandshake.Error}})
	s.wantRepeat()
	s.apply()
	s.settle()
	s.wantState("with the build before tried again", v3auth.InstallStopped, "start_failed")
	s.wantNotice(v3host.Notice{Kind: v3host.NoticeStartFailed, IID: "subs", Version: "1.4.0", Of: buildOf("1.4.0", 1).ManifestSHA256,
		Failure: v3auth.StartFailure{Version: "1.4.0", Code: v3host.CodeStartFailed, Error: "exit code 1"}})
	s.wantRepeat()
	if want := []string{"1.4.0", "1.5.0", "1.4.0"}; !slices.Equal(s.tried, want) {
		t.Errorf("the host has tried %q, want %q", s.tried, want)
	}
}

// The host refuses the build that runs, as it would have to start it anew: for the bot token of a raised
// grant, say, with the registry of images away. What runs is let run on (В30 is of a fresh one), and is
// stopped once the host tells that nothing of it runs, which the admin hears of.
func TestRefusalOfWhatRunsOn(t *testing.T) {
	s := newServer(t)
	s.fail(v3host.Last{State: v3host.OutcomeRefused, Code: v3host.CodeImageUnavailable})
	s.report(s.reader.WantGen())
	s.settle()
	s.wantState("while it runs", v3auth.InstallRunning, "")
	s.wantRepeat()
	s.runs = nil
	s.report(s.reader.WantGen())
	s.settle()
	s.wantState("with nothing running", v3auth.InstallStopped, "host_refused")
	s.wantNotice(v3host.Notice{Kind: v3host.NoticeStartFailed, IID: "subs", Version: "1.4.0", Of: buildOf("1.4.0", 1).ManifestSHA256,
		Failure: v3auth.StartFailure{Version: "1.4.0", Code: v3host.CodeImageUnavailable}})
	s.wantRepeat()
}

// An entry of want.json the host cannot read is refused in each want.json anew, that of the stopped
// installation too, under whatever rev it has by then: once stopped for it, the installation stays as it
// is.
func TestEntryTheHostCannotRead(t *testing.T) {
	s := newServer(t)
	s.runs = nil
	unread := func() {
		s.fail(v3host.Last{State: v3host.OutcomeRefused, Code: v3host.CodeWantInvalid, Error: "unknown field region"})
		s.report(s.reader.WantGen())
	}
	unread()
	s.settle()
	s.wantState("after it", v3auth.InstallStopped, "host_refused")
	if heard := s.heard(); len(heard) != 1 || heard[0].Failure.Code != v3host.CodeWantInvalid {
		t.Errorf("the admin hears of %+v", heard)
	}
	unread()
	s.wantRepeat()
	s.startAgain()
	unread()
	s.settle()
	s.wantState("started again", v3auth.InstallStopped, "host_refused")
	// Of the build it cannot name by its rev and manifest the host says nothing the panel could take in.
	s.startAgain()
	s.last = &v3host.Last{State: v3host.OutcomeRefused, Code: v3host.CodeWantInvalid}
	s.report(s.reader.WantGen())
	s.wantRepeat()
}

// A container that keeps crashing is stopped by the host and marked (§12.4): the installation is in
// crashloop, and the admin hears of it once. His start takes the mark off, and the same mark, which the
// host has not taken off yet, halts it no more.
func TestCrashloopAndTheStartAfterIt(t *testing.T) {
	s := newServer(t)
	s.marked(v3host.Stop{ID: "m1", By: v3host.StoppedByHealth, NFT: true, Container: true})
	s.settle()
	s.wantState("after it", v3auth.InstallCrashloop, "")
	s.wantNotice(v3host.Notice{Kind: v3host.NoticeCrashloop, IID: "subs", Version: "1.4.0", Of: "m1"})
	s.wantRepeat()
	s.apply()
	s.wantRepeat()

	s.startAgain()
	s.settle()
	s.wantState("started again, before the host has come to it", v3auth.InstallInstalling, "")
	if lift := (&asking{hostFiles: s.hostFiles}).want().Installs["subs"].Lift; lift != "m1" {
		t.Errorf("want.json takes the mark %q off", lift)
	}
	s.apply()
	s.wantRuns("started again", "1.4.0")
	s.wantRepeat()
}

// An update that crashes over and over before its handshake is given up with the crashloop: the start
// after it runs the build before, not the update into the same crashes. While the build before crashes,
// an update that waits for the host stays approved: it may be what mends the crashes.
func TestCrashloopOfAnUpdate(t *testing.T) {
	s := newServer(t)
	s.approve(v3auth.SlotNext, "1.5.0")
	s.marked(v3host.Stop{ID: "m1", By: v3host.StoppedByHealth})
	s.settle()
	s.wantState("with the build before crashing", v3auth.InstallCrashloop, "")
	s.wantNotice(v3host.Notice{Kind: v3host.NoticeCrashloop, IID: "subs", Version: "1.4.0", Of: "m1"})
	s.startAgain()
	s.apply()
	if want := []string{"1.4.0", "1.5.0"}; !slices.Equal(s.tried, want) {
		t.Fatalf("the host has tried %q, want %q", s.tried, want)
	}

	s.marked(v3host.Stop{ID: "m2", By: v3host.StoppedByHealth})
	s.settle()
	s.wantState("with the update crashing", v3auth.InstallCrashloop, "")
	s.wantNotice(v3host.Notice{Kind: v3host.NoticeCrashloop, IID: "subs", Version: "1.5.0", Back: "1.4.0", Of: "m2"})
	s.wantRepeat()
	s.startAgain()
	s.apply()
	s.wantRuns("started after the update", "1.4.0")
	s.wantRepeat()
}

// The build before an update that keeps crashing is revoked, so no start brings anything up: the admin
// hears that the update did not start, and the installation stays revoked. Approved again, the update is
// tried again, and the mark of the crashes is taken off.
func TestCrashloopOfAnUpdateOfARevokedBuild(t *testing.T) {
	s := newServer(t)
	s.change(func(q *db.Queries) error {
		_, err := s.grants.SuspendBuilds(s.ctx, q, "subs", v3auth.Verdict{Reason: v3auth.SuspendRevoked, Manifests: []string{buildOf("1.4.0", 1).ManifestSHA256}})
		return err
	})
	s.approve(v3auth.SlotNext, "1.5.0")
	s.apply()
	s.marked(v3host.Stop{ID: "m1", By: v3host.StoppedByHealth})
	s.settle()
	s.wantState("after it", v3auth.InstallRevoked, "revoked")
	s.wantNotice(v3host.Notice{Kind: v3host.NoticeUpdateFailed, IID: "subs", Version: "1.5.0", Of: "m1",
		Failure: v3auth.StartFailure{Version: "1.5.0", Code: v3host.CodeNoHandshake, Error: "its container kept crashing"}})
	s.wantRepeat()

	s.approve(v3auth.SlotNext, "1.5.0")
	s.apply()
	s.wantRuns("approved again", "1.5.0")
	s.wantRepeat()
}

// mikan addon stop on the server is taken in as the emergency stop (§4.9): the grant is suspended, the
// handshake tells the reason, and the admin hears of it once. Resumed, the installation is not
// suspended by the same mark again, which the start takes off; by a new stop on the server it is.
func TestStopOnTheServerIsTakenIn(t *testing.T) {
	s := newServer(t)
	s.marked(v3host.Stop{ID: "m1", By: v3host.StoppedByCLI, NFT: true, Container: true})
	s.settle()
	s.wantState("after it", v3auth.InstallSuspended, "emergency_stop")
	s.wantNotice(v3host.Notice{Kind: v3host.NoticeStop, IID: "subs", Of: "m1"})
	s.wantRepeat()

	s.act(func(q *db.Queries) (*v3auth.HostApply, error) { return s.grants.Resume(s.ctx, q, "subs", 0) })
	s.settle()
	s.wantState("resumed, before the host has come to it", v3auth.InstallInstalling, "")
	s.wantRepeat()
	s.apply()
	s.wantRuns("resumed", "1.4.0")

	// Beside the new stop the host tells of the start that stop cut short: the stop is what counts.
	s.fail(v3host.Last{State: v3host.OutcomeFailed, Code: v3host.CodeNoHandshake})
	s.marked(v3host.Stop{ID: "m2", By: v3host.StoppedByCLI, NFT: true, Container: true})
	s.settle()
	s.wantState("stopped once more", v3auth.InstallSuspended, "emergency_stop")
	s.wantNotice(v3host.Notice{Kind: v3host.NoticeStop, IID: "subs", Of: "m2"})
	s.wantRepeat()
}

// The panel was down as somebody stopped the addon on the server: it takes the stop in before it lets
// anybody in, so the first handshake answers with the reason. The admin hears of it, and the host is
// told, once the panel runs.
func TestStopWhileThePanelWasDown(t *testing.T) {
	s := newServer(t)
	s.stop()
	s.marked(v3host.Stop{ID: "m1", By: v3host.StoppedByCLI})
	s.restart()
	v3authtest.WantSuspended(t, s.handshakeOf(s.epoch), v3auth.SuspendEmergencyStop)
	if heard := s.heard(); len(heard) != 0 {
		t.Errorf("the admin hears of %+v before the panel runs", heard)
	}
	var heard []v3host.Notice
	s.run()
	s.wait("the panel runs", func() bool {
		heard = append(heard, s.heard()...)
		return len(heard) > 0 && strings.HasPrefix(s.wants(), "run false")
	})
	if want := (v3host.Notice{Kind: v3host.NoticeStop, IID: "subs", Of: "m1"}); len(heard) != 1 || heard[0] != want {
		t.Errorf("the admin hears of %+v, want %+v", heard, want)
	}
}

// run runs the Reconciler until the test ends.
func (s *server) run() {
	ctx, cancel := context.WithCancel(s.ctx)
	ran := make(chan struct{})
	go func() {
		defer close(ran)
		s.reconciler.Run(ctx)
	}()
	s.t.Cleanup(func() {
		cancel()
		<-ran
	})
}

// wait waits until done is.
func (s *server) wait(what string, done func() bool) {
	s.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !done(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			s.t.Fatalf("%s: the panel is %s, the log says %s", what, s.panel(), s.log)
		}
	}
}

// handshakeOf is subs, which the host holds stopped, knocking all the same.
func (s *server) handshakeOf(epoch int64) error {
	s.runs = &v3host.WantInstall{Digest: buildOf("1.4.0", 1).Digest, ManifestSHA256: buildOf("1.4.0", 1).ManifestSHA256}
	s.report(s.reader.WantGen())
	return s.handshake(epoch)
}

// A stop the admin asked for in the panel comes back in the host's marks after a restore of an older
// database, by which the addon runs (§11.5). The installation is stopped, and the admin's start takes
// the mark off. The want.json of before the restore tells such a mark from one a start came after: then
// the start goes on.
func TestMarkOfAStopTheDatabaseDoesNotKnow(t *testing.T) {
	for _, c := range []struct {
		name    string
		found   func(s *server, mark v3host.Stop)
		started bool
	}{
		{"with want.json of before the stop", func(s *server, mark v3host.Stop) { s.wrote(mark.ReqAt-1, true, "") }, false},
		{"with want.json of the stop", func(s *server, mark v3host.Stop) { s.wrote(mark.ReqAt+1, false, "") }, false},
		{"without a want.json", func(s *server, _ v3host.Stop) { s.remove(v3host.WantFile) }, false},
		{"with a start asked for after the stop", func(s *server, mark v3host.Stop) { s.wrote(mark.ReqAt+1, true, "") }, true},
		{"with a start that takes the mark off", func(s *server, mark v3host.Stop) { s.wrote(mark.ReqAt-1, true, mark.ID) }, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newServer(t)
			at := time.Now().UnixMilli()
			mark := v3host.Stop{ID: strings.Repeat("a", 32), By: v3host.StoppedByPanel, At: at, NFT: true, Req: strings.Repeat("a", 32), ReqAt: at}
			s.stop()
			c.found(s, mark)
			s.restart()
			if _, err := s.host.WriteWant(s.ctx); err != nil { // the panel is up before the host tells of the mark
				t.Fatal(err)
			}
			s.marked(mark)
			s.settle()
			if heard := s.heard(); len(heard) != 0 {
				t.Errorf("the admin hears of %+v", heard)
			}
			if c.started {
				s.wantState("after it", v3auth.InstallRunning, "")
			} else {
				s.wantState("after it", v3auth.InstallStopped, "host")
				s.wantRepeat()
				s.apply()
				s.startAgain()
				s.settle()
			}
			s.wantRepeat()
			s.apply()
			s.wantRuns("started", "1.4.0")
		})
	}
}

// wrote is the want.json a panel before this one has left.
func (s *server) wrote(gen int64, run bool, lift string) {
	b := buildOf("1.4.0", 1)
	s.writeJSON(v3host.WantFile, v3host.Want{Format: 1, Gen: gen, Installs: map[string]v3host.WantInstall{"subs": {Ref: worldRef, Version: "1.4.0",
		Tier: "community", SourceKind: "registry", Digest: b.Digest, ManifestSHA256: b.ManifestSHA256, Rev: 1, Run: run, Lift: lift}}})
}

// The admin stops an addon in the panel and starts it again before the host has come to either. The
// host then marks it by the stop, which the start came after: the panel knows its own request again and
// has the mark taken off.
func TestStopAndStartBeforeTheHostComesToThem(t *testing.T) {
	s := newServer(t)
	request := s.stopNow()
	s.startAgain()
	s.marked(v3host.Stop{ID: request.ID, By: v3host.StoppedByPanel, NFT: true, Req: request.ID, ReqAt: request.At})
	s.settle()
	s.wantState("after them", v3auth.InstallInstalling, "")
	if lift := (&asking{hostFiles: s.hostFiles}).want().Installs["subs"].Lift; lift != request.ID {
		t.Fatalf("want.json takes the mark %q off, want %q", lift, request.ID)
	}
	s.wantRepeat()
	s.apply()
	s.wantRuns("after them", "1.4.0")
	if heard := s.heard(); len(heard) != 0 {
		t.Errorf("the admin hears of %+v", heard)
	}

	// Stopped and not started, the installation stays what the admin made it, and the mark is known.
	request = s.stopNow()
	s.marked(v3host.Stop{ID: request.ID, By: v3host.StoppedByPanel, NFT: true, Req: request.ID, ReqAt: request.At})
	s.settle()
	s.wantState("stopped", v3auth.InstallStopped, "admin")
	s.wantRepeat()
	s.startAgain()
	s.apply()
	s.wantRuns("started from the panel", "1.4.0")
}

// A mark that does not read, and one of a kind a newer host makes, hold the installation stopped as any
// other. The first has no id a start could take it off by, so the installation stays stopped until the
// host has a sound one.
func TestMarksThePanelDoesNotKnow(t *testing.T) {
	s := newServer(t)
	s.marked(v3host.Stop{ID: "m1", By: "watchdog"})
	s.settle()
	s.wantState("by a newer host", v3auth.InstallStopped, "host")
	s.wantRepeat()
	s.startAgain()
	s.apply()
	s.wantRuns("started again", "1.4.0")

	s.marked(v3host.Stop{By: v3host.StoppedByCLI})
	for _, when := range []string{"by a mark that does not read", "started in spite of it"} {
		s.settle()
		s.wantState(when, v3auth.InstallStopped, "host")
		s.wantRepeat()
		s.startAgain()
	}
	if heard := s.heard(); len(heard) != 0 {
		t.Errorf("the admin hears of %+v", heard)
	}
}

// With nothing the host did by itself the panel asks the database for nothing, and otherwise once,
// whatever the number of installations: health.json alone changes every minute.
func TestSettleAsksTheDatabaseOnce(t *testing.T) {
	s := newServer(t)
	var mu sync.Mutex
	var statements []string
	counted, err := storetest.WithFault(s.ctx, s.st, func(query string) error {
		mu.Lock()
		defer mu.Unlock()
		statements = append(statements, strings.Fields(query)[2])
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer counted.Close()
	asked := func() []string {
		mu.Lock()
		defer mu.Unlock()
		all := statements
		statements = nil
		return all
	}
	host := v3host.NewHost(v3host.HostOptions{Dir: s.dir, Grants: v3store.NewInstalls(counted.Q, s.table), Reader: s.reader, Wake: func() error { return nil },
		Log: slog.New(slog.DiscardHandler), Now: time.Now})
	s.reconciler = v3host.NewReconciler(v3host.ReconcilerOptions{Host: host, Grants: s.grants, Tx: counted.Tx, Log: slog.New(slog.DiscardHandler),
		Notify: func(context.Context, v3host.Notice) {}})
	s.settle()
	if got := asked(); len(got) != 0 {
		t.Errorf("with nothing to take in: %q", got)
	}
	request := s.stopNow()
	s.marked(v3host.Stop{ID: request.ID, By: v3host.StoppedByPanel, NFT: true, Req: request.ID, ReqAt: request.At})
	s.settle()
	asked()
	s.settle()
	if got := asked(); !slices.Equal(got, []string{"ListAddonsWanted"}) {
		t.Errorf("with a mark that is known: %q", got)
	}
}

// Run takes in what the host says as it says it, and what the database did not take a little later.
func TestRunTriesAgain(t *testing.T) {
	s := newServer(t)
	var mu sync.Mutex
	away := true
	flaky, err := storetest.WithFault(s.ctx, s.st, func(string) error {
		mu.Lock()
		defer mu.Unlock()
		if away {
			return errors.New("no connection")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer flaky.Close()
	s.reconciler = v3host.NewReconciler(v3host.ReconcilerOptions{Host: s.host, Grants: s.grants, Tx: flaky.Tx, Log: slog.New(slog.NewTextHandler(s.log, nil)),
		Notify: func(context.Context, v3host.Notice) {}})
	s.run()
	s.marked(v3host.Stop{ID: "m1", By: v3host.StoppedByCLI})
	s.wait("the database is away", func() bool { return strings.Contains(s.log.String(), "no connection") })
	mu.Lock()
	away = false
	mu.Unlock()
	s.wait("it is back", func() bool { return strings.HasPrefix(s.panel(), "suspended (emergency_stop)") })
}

// The host has stopped every container, as the tables of the bridge do not come back: the admin hears of
// it once, and once when they are back. Tables the host has put back by itself are no news, and neither
// is a health.json that tells of no container or is not of now. The installations are to run all the while.
func TestLostIsolationIsToldOnce(t *testing.T) {
	s := newServer(t)
	minutes := 0
	health := func(age time.Duration, why, status string) string {
		minutes++
		at := time.Now().Add(-age).UnixMilli() + int64(minutes)
		installs := map[string]any{}
		if status != "" {
			installs["subs"] = map[string]any{"status": status, "restarts_10m": 0, "oom_10m": 0}
		}
		s.writeJSON(v3host.HealthFile, map[string]any{"format": 1, "at": at, "net": map[string]any{"ok": why == "", "error": why}, "installs": installs})
		s.reader.Refresh()
		s.settle()
		return strconv.FormatInt(at, 10)
	}
	for _, c := range []struct {
		name     string
		age      time.Duration
		why      string
		status   string
		tells    v3host.NoticeKind
		degraded bool
	}{
		{"all is well", 0, "", "running", "", false},
		{"put back", 0, "no table inet mikan_addons, put back", "running", "", false},
		{"lost, a while ago", v3host.HealthStale + time.Minute, "nft: no", "stopped", "", false},
		{"lost", 0, "nft:\nno", "stopped", v3host.NoticeIsolationLost, true},
		{"lost still", 0, "nft: no", "stopped", "", true},
		{"Docker does not answer", 0, "nft: no", "", "", false},
		{"back", 0, "", "stopped", v3host.NoticeIsolationBack, false},
		{"well again", 0, "", "running", "", false},
	} {
		of := health(c.age, c.why, c.status)
		var want []v3host.Notice
		if c.tells != "" {
			want = []v3host.Notice{{Kind: c.tells, Of: of}}
		}
		if c.tells == v3host.NoticeIsolationLost {
			want[0].Failure.Error = "nft: no"
		}
		if heard := s.heard(); !slices.Equal(heard, want) {
			t.Errorf("%s: the admin hears of %+v, want %+v", c.name, heard, want)
		}
		if got := slices.Contains(s.reader.Degraded("subs"), inbox.DegradedIsolation); got != c.degraded {
			t.Errorf("%s: degraded %t", c.name, got)
		}
	}
	s.wantState("after it", v3auth.InstallRunning, "")
}

// Two restarts of the container within ten minutes, or one out of memory, are what the host finds wrong
// with an installation (В12): a health.json over three minutes old says nothing of now, as that of a
// host that is away.
func TestDegradedByTheHostsWord(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHostFiles(t)
		h.refresh()
		if got := h.reader.Degraded("subs"); len(got) != 0 {
			t.Errorf("before the host has told of the health: %q", got)
		}
		at := time.Now()
		h.writeJSON(v3host.HealthFile, map[string]any{"format": 1, "at": at.UnixMilli(), "net": map[string]any{"ok": true}, "installs": map[string]any{
			"once":   map[string]any{"status": "running", "restarts_10m": 1, "oom_10m": 0},
			"twice":  map[string]any{"status": "running", "restarts_10m": 2, "oom_10m": 0},
			"memory": map[string]any{"status": "running", "restarts_10m": 1, "oom_10m": 1},
			"both":   map[string]any{"status": "starting", "restarts_10m": 4, "oom_10m": 2},
		}})
		h.refresh()
		want := map[string][]inbox.DegradedReason{"once": nil, "twice": {inbox.DegradedRestarts}, "memory": {inbox.DegradedMemory},
			"both": {inbox.DegradedRestarts, inbox.DegradedMemory}, "own-bot": nil}
		check := func(when string, want map[string][]inbox.DegradedReason) {
			t.Helper()
			for _, iid := range []string{"once", "twice", "memory", "both", "own-bot"} {
				if got := h.reader.Degraded(iid); !slices.Equal(got, want[iid]) {
					t.Errorf("%s %s: %q, want %q", when, iid, got, want[iid])
				}
			}
		}
		check("now", want)
		time.Sleep(v3host.HealthStale)
		check("three minutes later", want)
		time.Sleep(time.Millisecond)
		check("later than that", nil)
	})
}
