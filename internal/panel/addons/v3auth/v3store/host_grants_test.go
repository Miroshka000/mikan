package v3store

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3authtest"
	"mikan/internal/panel/store/db"
)

// report is the host's report of the world's installation alone: the build of digest by manifest in
// epoch, with the credentials of the epoch.
func (w *grantWorld) report(epoch int, digest, manifest string) {
	w.t.Helper()
	left := w.host.Sync(map[string]HostEntry{worldIID: {
		HostRuntime:     HostRuntime{Epoch: int64(epoch), RunningDigest: digest, ManifestSHA256: manifest, Addr: bridgeAddr},
		BootstrapSHA256: hashOf(worldBootstrap(epoch)), BotTokenSHA256: hashOf(worldBotToken(epoch))}})
	if len(left) != 0 {
		w.t.Fatalf("the report left out %q", left)
	}
}

// followEpochs brings the approved updates in line with the epochs the host tells of.
func (w *grantWorld) followEpochs() {
	w.t.Helper()
	if err := w.grants.FollowHostEpochs(context.Background(), w.st.Q, w.host.Snapshot()); err != nil {
		w.t.Fatal(err)
	}
}

// An update of the manifest alone keeps the image, and the host tells which manifest it runs that
// by (§11.5). The update that did not start gives way to the build before in an epoch past all of
// the update's, and that build's handshake and bot token keep the grant in force: by the epoch
// alone they would make next current, a build that does not run.
func TestRollbackOfAManifestUpdateKeepsCurrent(t *testing.T) {
	w := newGrantWorld(t)
	before := sha256Hex(manifestBody(worldRef, "1.4.0"))
	current := w.approve(v3auth.SlotCurrent, worldBuild, before, holderGrant()).Rev
	w.report(2, worldBuild, before)
	w.session(2)
	update := addManifest(t, w.st, worldRef, "1.4.1")
	next := w.approve(v3auth.SlotNext, worldBuild, update, holderGrant()).Rev
	w.report(3, worldBuild, update)
	if p, err := w.authenticateBot(3); err != nil || p.GrantRev != next {
		t.Fatalf("the update's bot token acts by %+v, %v; want rev %d", p, err, next)
	}
	w.report(4, worldBuild, before) // no handshake in time: the host went back
	if p, err := w.authenticateBot(4); err != nil || p.GrantRev != current {
		t.Fatalf("the bot token of the build before acts by %+v, %v; want rev %d", p, err, current)
	}
	if s := w.session(4); s.Principal.Version != "1.4.0" || s.Principal.GrantRev != current {
		t.Fatalf("the build before acts by %+v", s.Principal)
	}
	if slots := w.slots(); len(slots) != 2 {
		t.Fatalf("its handshake took the update: %+v", slots)
	}
	// Tried again, the update takes over.
	w.report(5, worldBuild, update)
	if s := w.session(5); s.Principal.Version != "1.4.1" || s.Principal.GrantRev != next+1 {
		t.Fatalf("the update acts by %+v", s.Principal)
	}
}

// Approved again once the host runs it, an update of the manifest alone still takes over at its
// handshake (§11.5): the process that runs is its own, whatever the epoch of the new approval.
func TestUpdateApprovedAgainWhileItStarts(t *testing.T) {
	w := newGrantWorld(t)
	w.session(1)
	update := addManifest(t, w.st, worldRef, "1.4.1")
	w.approve(v3auth.SlotNext, worldBuild, update, readAll())
	w.report(2, worldBuild, update)
	again := w.approve(v3auth.SlotNext, worldBuild, update, readAll()).Rev
	if s := w.session(2); s.Principal.Version != "1.4.1" || s.Principal.GrantRev != again+1 {
		t.Fatalf("the update acts by %+v", s.Principal)
	}
}

// Until the host reports, the panel knows no epoch, and an update of the very image that runs is
// refused (v3auth.ErrHostUnknown); from the first report on it is approved in the epoch of the
// host's state. The report of an installation the host refused before it gave it an address says
// that no process of it runs: its update waits for nobody.
func TestApprovalGoesByTheFirstReport(t *testing.T) {
	w := newGrantWorld(t)
	w.host = NewHostTable()
	w.grants = NewGrants(v3auth.Hooks{}, w.host, w.clock)
	update := addManifest(t, w.st, worldRef, "1.4.1")
	if err := w.tryApprove(v3auth.SlotNext, worldBuild, update); !errors.Is(err, v3auth.ErrHostUnknown) {
		t.Fatalf("before the first report: %v", err)
	}
	w.report(6, worldBuild, sha256Hex(manifestBody(worldRef, "1.4.0")))
	if err := w.tryApprove(v3auth.SlotNext, worldBuild, update); err != nil {
		t.Fatalf("after it: %v", err)
	}
	if g := w.slots()[v3auth.SlotNext]; g.ApprovedEpoch != 6 {
		t.Fatalf("approved in epoch %d, want the host's 6", g.ApprovedEpoch)
	}
	w.host.Sync(map[string]HostEntry{worldIID: {}})
	if err := w.tryApprove(v3auth.SlotNext, worldBuild, update); err != nil {
		t.Fatalf("of an installation the host refused: %v", err)
	}
	if g := w.slots()[v3auth.SlotNext]; g.ApprovedEpoch != 0 {
		t.Fatalf("approved in epoch %d, want none", g.ApprovedEpoch)
	}
}

// After the host creates the container anew, what was issued in the epoch before is stale (409, the
// addon starts over): its bootstrap, its bot token and its session (§5.1, §12.2).
func TestReportOfANewEpochMakesTheOldStale(t *testing.T) {
	w := newGrantWorld(t)
	manifest := sha256Hex(manifestBody(worldRef, "1.4.0"))
	w.report(1, worldBuild, manifest)
	s := w.session(1)
	w.report(2, worldBuild, manifest)
	_, err := w.authenticate(s.Token)
	v3authtest.WantRefusal(t, err, http.StatusConflict, addonauth.CodeEpochStale)
	_, err = w.handshake(1)
	v3authtest.WantRefusal(t, err, http.StatusConflict, addonauth.CodeEpochStale)
	_, err = w.authenticateBot(1)
	v3authtest.WantRefusal(t, err, http.StatusConflict, addonauth.CodeEpochStale)
	w.session(2)
	w.report(3, worldBuild, manifest)
	_, err = w.handshake(1)
	v3authtest.WantRefusal(t, err, http.StatusUnauthorized, addonauth.CodeBootstrapInvalid)
}

// The mark of a stop the host reports closes the installation (§4.9), stopped on the server's
// console included, which the database learns of later: its session, its bootstrap and its bot
// token are refused, and once its grant is suspended the handshake tells the reason (§15).
func TestReportOfAStopClosesTheInstallation(t *testing.T) {
	w := newGrantWorld(t)
	s := w.session(1)
	stopped := HostEntry{HostRuntime: HostRuntime{Epoch: 1, RunningDigest: worldBuild, Addr: bridgeAddr, Stopped: true},
		BootstrapSHA256: hashOf(worldBootstrap(1)), BotTokenSHA256: hashOf(worldBotToken(1))}
	w.host.Sync(map[string]HostEntry{worldIID: stopped})
	_, err := w.authenticate(s.Token)
	v3authtest.WantRefusal(t, err, http.StatusUnauthorized, addonauth.CodeUnauthorized)
	_, err = w.authenticateBot(1)
	v3authtest.WantRefusal(t, err, http.StatusUnauthorized, addonauth.CodeUnauthorized)
	_, err = w.handshake(1)
	v3authtest.WantRefusal(t, err, http.StatusUnauthorized, addonauth.CodeBootstrapInvalid)
	if n := countRows(t, w.st, `SELECT count(*) FROM addon_tokens WHERE iid = $1`, worldIID); n != 1 {
		t.Errorf("%d tokens, want the one before the stop", n)
	}
	w.suspend(v3auth.SuspendEmergencyStop)
	_, err = w.handshake(1)
	v3authtest.WantSuspended(t, err, v3auth.SuspendEmergencyStop)
	if p, ok := w.host.ByAddr(bridgeAddr); !ok || !p.Stopped {
		t.Errorf("its address is %+v %t, want its own still, stopped", p, ok)
	}
}

// A host that lost its state numbers the epochs of an installation anew (§5.1). Every process of the
// new numbering started after the approval of an update the panel holds of an epoch past them, so
// the update is of the epoch before the reported one: by a host that names no manifest, the image it
// started anew takes over at its handshake rather than once the new numbering outgrows the old one.
func TestUpdateFollowsANewNumbering(t *testing.T) {
	w := newGrantWorld(t)
	w.run(7, worldBuild)
	w.session(7)
	w.approve(v3auth.SlotNext, worldBuild, addManifest(t, w.st, worldRef, "1.4.1"), readAll())
	approvedIn := func(want int64) {
		t.Helper()
		if g := w.slots()[v3auth.SlotNext]; g.ApprovedEpoch != want {
			t.Fatalf("the update is approved in epoch %d, want %d", g.ApprovedEpoch, want)
		}
	}
	w.followEpochs() // the epoch it was approved in, and then a later one, change nothing
	approvedIn(7)
	w.run(8, worldBuild)
	w.followEpochs()
	approvedIn(7)
	w.host.Sync(map[string]HostEntry{worldIID: {}}) // refused, with no process and no epoch
	w.followEpochs()
	approvedIn(7)
	w.run(2, worldBuild)
	w.followEpochs()
	approvedIn(1)
	w.followEpochs()
	approvedIn(1)
	if s := w.session(2); s.Principal.Version != "1.4.1" {
		t.Fatalf("the image started anew acts by %+v", s.Principal)
	}
}

// What a new numbering leaves alone: an update of another image, which waits for no epoch, the build
// in force and the installations the host tells nothing new of.
func TestNewNumberingLeavesOtherUpdates(t *testing.T) {
	w := newGrantWorld(t)
	w.run(7, worldBuild)
	w.approve(v3auth.SlotCurrent, worldBuild, sha256Hex(manifestBody(worldRef, "1.4.0")), readAll())
	w.approve(v3auth.SlotNext, "sha256:next", addManifest(t, w.st, worldRef, "1.5.0"), readAll())
	w.run(1, worldBuild)
	w.followEpochs()
	for slot, g := range w.slots() {
		if g.ApprovedEpoch != 7 {
			t.Errorf("%s is approved in epoch %d, want 7", slot, g.ApprovedEpoch)
		}
	}
	w.host.Sync(nil)
	w.followEpochs()
}

// InForce tells the caller of a suspension whether the installation is to stop (§2.7, §4.9): the
// build in force is suspended, by the admin or by a verdict on its manifest or key, a repeat
// included. A verdict on the approved update's build alone leaves it running.
func TestSuspensionInForce(t *testing.T) {
	w := newGrantWorld(t)
	w.approve(v3auth.SlotNext, "sha256:next", addManifest(t, w.st, worldRef, "1.5.0"), readAll())
	check := func(what string, done v3auth.Suspension, changed, inForce bool) {
		t.Helper()
		if done.Changed != changed || done.InForce != inForce {
			t.Errorf("%s: %+v, want changed %t, in force %t", what, done, changed, inForce)
		}
	}
	check("the admin", w.suspend(v3auth.SuspendAdmin), true, true)
	w.resume()
	check("a verdict on neither build", w.judge(verdictOn(v3auth.SuspendRevoked, "1.3.0")), false, false)
	check("a verdict on the update", w.judge(verdictOn(v3auth.SuspendRevoked, "1.5.0")), true, false)
	if state, _ := w.state(); state != v3auth.InstallInstalling {
		t.Errorf("a verdict on the update moved the installation to %s", state)
	}
	check("a verdict on the build in force", w.judge(verdictOn(v3auth.SuspendRevoked, "1.4.0")), true, true)
	check("the same again", w.judge(verdictOn(v3auth.SuspendRevoked, "1.4.0", "1.5.0")), false, true)
	check("their key", w.judge(v3auth.Verdict{Reason: v3auth.SuspendKeyRevoked, Keys: []string{publisherFP}}), true, true)
}

// The transaction of a handshake goes on by what the host said when the bootstrap was found, the
// manifest it runs among it: a change the host told of meanwhile is the next request's.
func TestExchangeGoesByTheManifestItWasFoundWith(t *testing.T) {
	w := newGrantWorld(t)
	before, update := sha256Hex(manifestBody(worldRef, "1.4.0")), addManifest(t, w.st, worldRef, "1.4.1")
	w.approve(v3auth.SlotNext, worldBuild, update, readAll())
	w.report(2, worldBuild, before)
	found, err := NewInstalls(w.st.Q, w.host).InstallByBootstrap(context.Background(), hashOf(worldBootstrap(2)))
	if err != nil {
		t.Fatal(err)
	}
	w.report(3, worldBuild, update)
	if err := w.tx(func(q *db.Queries) error {
		got, err := w.grants.Exchange(context.Background(), q, found, w.clock())
		if err == nil && (got.Next == nil || got.RunningManifestSHA256 != before || got.Epoch != 2) {
			t.Errorf("the handshake of the build before took %+v", got)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}
