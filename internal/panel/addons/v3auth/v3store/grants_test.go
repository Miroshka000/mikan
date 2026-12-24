package v3store

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3authtest"
	"mikan/internal/panel/store/db"
)

// After a suspension the next request with a token answers 401 and a handshake 403
// grant_suspended with the reason: the transaction that suspends drops the tokens and the
// interactions with it (§4.9, §5.2 p. 4). Both slots are suspended (§11.5), the installation goes
// to suspended, and the line of the journal is in the same transaction. Then the inbox and the
// host are told; what the panel holds of the host's state is not the panel's to change.
func TestSuspendRefusesTheNextRequest(t *testing.T) {
	w := newGrantWorld(t)
	s := w.session(1)
	addInteraction(t, w.st, "itx_s", worldIID, worldStart.Add(time.Hour).Unix())
	w.approve(v3auth.SlotNext, "sha256:next", addManifest(t, w.st, worldRef, "1.5.0"), readAll())
	if _, err := w.authenticate(s.Token); err != nil {
		t.Fatalf("before: %v", err)
	}
	done := w.suspend(v3auth.SuspendAdmin)
	if done.Tokens != 1 || !done.Changed {
		t.Fatalf("suspension %+v, want 1 token dropped", done)
	}
	_, err := w.authenticate(s.Token)
	v3authtest.WantRefusal(t, err, http.StatusUnauthorized, addonauth.CodeUnauthorized)
	_, err = w.handshake(1)
	v3authtest.WantSuspended(t, err, v3auth.SuspendAdmin)
	for _, table := range []string{"addon_tokens", "addon_interactions"} {
		if n := countRows(t, w.st, `SELECT count(*) FROM `+table+` WHERE iid = $1`, worldIID); n != 0 {
			t.Errorf("%d rows of %s", n, table)
		}
	}
	for slot, g := range w.slots() {
		if g.State != "suspended" || g.SuspendReason != "admin" || g.SuspendedAt.Int64 != worldStart.Unix() {
			t.Errorf("%s: %+v", slot, g)
		}
	}
	if state, reason := w.state(); state != v3auth.InstallSuspended || reason != "admin" {
		t.Errorf("installation %s (%s)", state, reason)
	}
	if action, details := w.lastAudit(); action != "addon.suspended" || details["reason"] != "admin" || details["tokens"] != float64(1) {
		t.Errorf("audit %s %v", action, details)
	}
	if err := w.grants.AfterSuspend(context.Background(), worldIID, done); err != nil {
		t.Fatal(err)
	}
	if got := w.hooks.got(); !slices.Equal(got, revokedHooks) {
		t.Errorf("hooks %q", got)
	}
	if _, ok := w.host.Runtime(worldIID); !ok {
		t.Error("the panel took the host's runtime away")
	}
}

// revokedHooks are what is told of a build in force that ended, in order.
var revokedHooks = []string{"egress.Drop subs", "inbox.Revoke subs", "fetches.Cancel subs", "host.Stop subs"}

// What follows a suspension goes by what it suspended (§2.7, §11.5). A verdict on the approved
// update's build alone has the host give the update up, and stops nothing: the build in force runs
// on. One on the build in force stops the installation, as a stop and a removal do. A repeat that
// changed nothing tells nobody.
func TestAfterAChangeTheHostGoesByTheBuildInForce(t *testing.T) {
	w := newGrantWorld(t)
	w.approve(v3auth.SlotNext, "sha256:next", addManifest(t, w.st, worldRef, "1.5.0"), readAll())
	for _, c := range []struct {
		what    string
		verdict v3auth.Verdict
		want    []string
	}{
		{"the update's build", verdictOn(v3auth.SuspendRevoked, "1.5.0"), []string{"host.Retract subs"}},
		{"the same again", verdictOn(v3auth.SuspendRevoked, "1.5.0"), nil},
		{"a build of neither slot", verdictOn(v3auth.SuspendRevoked, "1.3.0"), nil},
		{"the build in force", verdictOn(v3auth.SuspendRevoked, "1.4.0"), revokedHooks},
		{"both again", verdictOn(v3auth.SuspendRevoked, "1.4.0", "1.5.0"), nil},
	} {
		if err := w.grants.AfterSuspend(context.Background(), worldIID, w.judge(c.verdict)); err != nil {
			t.Fatalf("%s: %v", c.what, err)
		}
		if got := w.hooks.got(); !slices.Equal(got, c.want) {
			t.Errorf("after a verdict on %s: %q, want %q", c.what, got, c.want)
		}
	}
	if err := w.grants.AfterStop(context.Background(), worldIID); err != nil {
		t.Fatal(err)
	}
	if got := w.hooks.got(); !slices.Equal(got, revokedHooks) {
		t.Errorf("after a stop: %q", got)
	}
}

// A suspension does not hide a reason harder to lift (§4.9): the admin's own after a
// revocation leaves revoked, which only an update lifts, and changes nothing, so it writes no
// line; a revoked key outranks both.
func TestSuspendKeepsTheReasonHarderToLift(t *testing.T) {
	w := newGrantWorld(t)
	w.judge(verdictOn(v3auth.SuspendRevoked, "1.4.0"))
	lines := countRows(t, w.st, `SELECT count(*) FROM audit_log`)
	w.wait(time.Minute)
	if done := w.suspend(v3auth.SuspendAdmin); done.Changed {
		t.Fatalf("the admin's suspension of a revoked one: %+v", done)
	}
	if g := w.slots()[v3auth.SlotCurrent]; g.SuspendReason != "revoked" || g.SuspendedAt.Int64 != worldStart.Unix() {
		t.Fatalf("after the admin's: %+v", g)
	}
	if state, _ := w.state(); state != v3auth.InstallRevoked {
		t.Fatalf("installation %s", state)
	}
	if n := countRows(t, w.st, `SELECT count(*) FROM audit_log`); n != lines {
		t.Fatalf("%d lines of the journal, want %d", n, lines)
	}
	// An update approved meanwhile is suspended by it, the line telling the reason kept.
	w.approve(v3auth.SlotNext, "sha256:next", addManifest(t, w.st, worldRef, "1.5.0"), readAll())
	if done := w.suspend(v3auth.SuspendAdmin); !done.Changed || w.slots()[v3auth.SlotNext].SuspendReason != "admin" {
		t.Fatalf("the admin's suspension of the update: %+v, %+v", done, w.slots())
	}
	if action, details := w.lastAudit(); action != "addon.suspended" || details["reason"] != "revoked" || details["asked"] != "admin" {
		t.Fatalf("audit %s %v", action, details)
	}
	w.judge(v3auth.Verdict{Reason: v3auth.SuspendKeyRevoked, Keys: []string{publisherFP}})
	for slot, g := range w.slots() {
		if g.SuspendReason != "key_revoked" {
			t.Fatalf("%s after the key: %+v", slot, g)
		}
	}
	_, err := w.handshake(1)
	v3authtest.WantSuspended(t, err, v3auth.SuspendKeyRevoked)
}

// The admin resumes what he suspended himself, and nothing else (§4.9): the host starts the
// build anew, and its handshake makes the installation run.
func TestResumeLiftsTheAdminsOwnAlone(t *testing.T) {
	for _, reason := range []v3auth.SuspendReason{v3auth.SuspendAdmin, v3auth.SuspendEmergencyStop} {
		t.Run(string(reason), func(t *testing.T) {
			w := newGrantWorld(t)
			w.suspend(reason)
			if apply := w.resume(); apply == nil || *apply != buildOf("1.4.0", worldBuild) {
				t.Fatalf("apply %+v, want %+v", apply, buildOf("1.4.0", worldBuild))
			}
			if g := w.slots()[v3auth.SlotCurrent]; g.State != "active" || g.SuspendReason != "" || g.SuspendedAt.Valid {
				t.Fatalf("grant %+v", g)
			}
			if state, _ := w.state(); state != v3auth.InstallInstalling {
				t.Fatalf("installation %s", state)
			}
			w.session(1)
			if state, _ := w.state(); state != v3auth.InstallRunning {
				t.Fatalf("after the handshake %s", state)
			}
		})
	}
	for _, reason := range []v3auth.SuspendReason{v3auth.SuspendRevoked, v3auth.SuspendKeyRevoked, v3auth.SuspendOutdated, v3auth.SuspendDevMode} {
		t.Run(string(reason), func(t *testing.T) {
			w := newGrantWorld(t)
			w.suspendInForce(reason)
			err := w.tx(func(q *db.Queries) error {
				_, err := w.grants.Resume(context.Background(), q, worldIID, 1)
				return err
			})
			var refused *v3auth.SuspendedError
			if !errors.As(err, &refused) || refused.Reason != reason {
				t.Fatalf("resume: %v", err)
			}
			if g := w.slots()[v3auth.SlotCurrent]; g.State != "suspended" || g.SuspendReason != string(reason) {
				t.Fatalf("grant %+v", g)
			}
		})
	}
	w := newGrantWorld(t)
	err := w.tx(func(q *db.Queries) error {
		_, err := w.grants.Resume(context.Background(), q, worldIID, 1)
		return err
	})
	var wrongState *v3auth.StateError
	if !errors.As(err, &wrongState) || wrongState.State != v3auth.InstallRunning {
		t.Fatalf("resume of an active grant: %v", err)
	}
}

// A narrowing holds from the next request: the token stays, the grant read with it is the new
// one (§4.9), and the scope taken away is among the optional ones the admin did not give.
func TestNarrowHoldsFromTheNextRequest(t *testing.T) {
	w := newGrantWorld(t)
	write := addonauth.Permission{Objects: []addonauth.Selector{addonauth.SelectorAll}, Limits: map[string]int64{"changes_per_day": 10}}
	grant := readAll()
	grant["users:write"] = write
	rev := w.approve(v3auth.SlotCurrent, worldBuild, sha256Hex(manifestBody(worldRef, "1.4.0")), grant).Rev
	s := w.session(1)
	narrowed, err := w.change(false, rev, readAll())
	if err != nil {
		t.Fatal(err)
	}
	p, err := w.authenticate(s.Token)
	if err != nil {
		t.Fatal(err)
	}
	if _, held := p.Grant["users:write"]; held || p.GrantRev != rev+1 || narrowed != rev+1 {
		t.Fatalf("principal %+v after the narrowing to rev %d", p, narrowed)
	}
	if g := w.slots()[v3auth.SlotCurrent]; !slices.Equal(g.DeniedOptional, []string{"users:write"}) {
		t.Fatalf("denied %q", g.DeniedOptional)
	}
	if action, details := w.lastAudit(); action != "addon.grant_narrowed" || details["rev"] != float64(rev+1) {
		t.Fatalf("audit %s %v", action, details)
	}
	if _, err := w.change(false, narrowed, grant); !errors.Is(err, v3auth.ErrWidens) {
		t.Fatalf("a narrowing that gives a scope back: %v", err)
	}
}

// The chats an installation was granted go with bot:chats: given the scope again, it has none.
func TestChatsGoWithTheirScope(t *testing.T) {
	w := newGrantWorld(t)
	inChats := addonauth.Permission{Objects: []addonauth.Selector{addonauth.SelectorGranted}}
	withChats := readAll()
	withChats["bot:holder"], withChats["bot:chats"] = addonauth.Permission{}, inChats
	chats := func() int { return countRows(t, w.st, `SELECT count(*) FROM addon_chat_grants`) }
	rev := w.approve(v3auth.SlotCurrent, worldBuild, sha256Hex(manifestBody(worldRef, "1.4.0")), withChats).Rev
	exec(t, w.st, `INSERT INTO addon_chat_grants (iid, chat_id, type, title, granted_at) VALUES ($1, -100, 'group', 'g', 1)`, worldIID)
	rev, err := w.change(false, rev, addonauth.Grant{"bot:holder": {}, "bot:chats": inChats})
	if err != nil || chats() != 1 {
		t.Fatalf("another scope is taken away: %d chats, %v", chats(), err)
	}
	if _, err = w.change(false, rev, addonauth.Grant{"bot:holder": {}}); err != nil || chats() != 0 {
		t.Fatalf("bot:chats is taken away: %d chats, %v", chats(), err)
	}
	if _, details := w.lastAudit(); details["chats"] != float64(1) {
		t.Errorf("the journal has %v", details)
	}
}

// An approved update narrows with the build that runs (§11.5), and a raise is the running build's
// alone: the update keeps the consent it was approved with.
func TestNarrowCarriesIntoTheUpdate(t *testing.T) {
	w := newGrantWorld(t)
	segment := addonauth.Grant{"users:read": {Objects: []addonauth.Selector{addonauth.SelectorSegment}}}
	manifests := map[v3auth.GrantSlot]string{
		v3auth.SlotCurrent: addManifest(t, w.st, worldRef, "1.4.0"), v3auth.SlotNext: addManifest(t, w.st, worldRef, "1.5.0")}
	err := w.tx(func(q *db.Queries) error {
		for _, slot := range []v3auth.GrantSlot{v3auth.SlotCurrent, v3auth.SlotNext} {
			_, err := w.grants.Approve(context.Background(), q, v3auth.Approval{IID: worldIID, Slot: slot, Grant: v3auth.GrantRecord{
				Digest: "sha256:" + string(slot), ManifestSHA256: manifests[slot], ConsentSHA256: strings.Repeat("c", 64),
				Permissions: segment, Segments: map[string]v3auth.Segment{"users:read": {Tariffs: []int64{3, 5}}}}})
			if err != nil {
				return err
			}
		}
		_, err := w.grants.Narrow(context.Background(), q, worldIID, v3auth.Change{BaseRev: 2, Permissions: segment,
			Segments: map[string]v3auth.Segment{"users:read": {Tariffs: []int64{3}}}})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	slots := w.slots()
	for slot, g := range slots {
		if string(g.Segments) != `{"users:read": {"tariffs": [3]}}` || g.Rev != 4 {
			t.Errorf("%s: rev %d, segments %s", slot, g.Rev, g.Segments)
		}
	}
	if len(slots) != 2 {
		t.Fatalf("slots %v", slots)
	}
	if _, err := w.change(true, 4, readAll()); err != nil {
		t.Fatal(err)
	}
	if slots := w.slots(); slots[v3auth.SlotCurrent].Rev != 5 || !strings.Contains(string(slots[v3auth.SlotCurrent].Permissions), `"all"`) ||
		slots[v3auth.SlotNext].Rev != 4 || strings.Contains(string(slots[v3auth.SlotNext].Permissions), `"all"`) {
		t.Fatalf("after the raise %+v", slots)
	}
}

// The build that runs keeps the grant of current until the update's build makes its
// handshake (§11.5): the old build's token is of an epoch before then (409 epoch_stale),
// the handshake makes next current and the installation names the new build, and a build of
// neither slot is refused (403 grant_digest).
func TestUpdateTakesOverAtItsHandshake(t *testing.T) {
	w := newGrantWorld(t)
	old := w.session(1)
	next := addManifest(t, w.st, worldRef, "1.5.0")
	if approved := w.approve(v3auth.SlotNext, "sha256:next", next, readAll()); approved.Rev != 2 ||
		approved.Apply == nil || *approved.Apply != buildOf("1.5.0", "sha256:next") {
		t.Fatalf("next approved %+v", approved)
	}
	if p, err := w.authenticate(old.Token); err != nil || p.GrantRev != 1 || p.Version != "1.4.0" {
		t.Fatalf("the old build before the update runs: %+v, %v", p, err)
	}
	if again := w.session(1); again.Principal.GrantRev != 1 {
		t.Fatalf("the old build's handshake took %+v", again.Principal)
	}
	w.run(2, "sha256:next")
	_, err := w.authenticate(old.Token)
	v3authtest.WantRefusal(t, err, http.StatusConflict, addonauth.CodeEpochStale)
	s := w.session(2)
	if s.Principal.Version != "1.5.0" || s.Principal.GrantRev != 3 || s.Principal.Digest != "sha256:next" {
		t.Fatalf("the new build's session %+v", s.Principal)
	}
	slots := w.slots()
	if len(slots) != 1 || slots[v3auth.SlotCurrent].Digest != "sha256:next" || slots[v3auth.SlotCurrent].Rev != 3 {
		t.Fatalf("slots after the handshake %+v", slots)
	}
	inst, err := NewInstalls(w.st.Q, w.host).InstallByIID(context.Background(), worldIID)
	if err != nil || inst.Version != "1.5.0" || inst.ManifestSHA256 != next || inst.State != v3auth.InstallRunning || inst.Next != nil {
		t.Fatalf("installation %+v, %v", inst, err)
	}
	if action, details := w.lastAudit(); action != "addon.updated" || details["from"] != "1.4.0" || details["to"] != "1.5.0" {
		t.Fatalf("audit %s %v", action, details)
	}
	if _, err := w.authenticate(s.Token); err != nil {
		t.Fatal(err)
	}
	w.run(3, "sha256:other")
	_, err = w.handshake(3)
	v3authtest.WantRefusal(t, err, http.StatusForbidden, addonauth.CodeGrantDigest)
}

// An update of the very image that runs takes over at the handshake of an epoch past the one it
// was approved in (§11.5): the process before renews its token by its own grant, as nothing
// restarted it with what the new manifest sets up; once the host starts the image anew, the slot
// next is the build's.
func TestUpdateOfTheSameImageTakesOver(t *testing.T) {
	w := newGrantWorld(t)
	w.session(1)
	w.approve(v3auth.SlotNext, worldBuild, addManifest(t, w.st, worldRef, "1.4.1"), readAll())
	if s := w.session(1); s.Principal.Version != "1.4.0" || s.Principal.GrantRev != 1 {
		t.Fatalf("the process before renewed its token as %+v", s.Principal)
	}
	if slots := w.slots(); len(slots) != 2 {
		t.Fatalf("the renewal took the update: %+v", slots)
	}
	if action, _ := w.lastAudit(); action == "addon.updated" {
		t.Fatal("the renewal wrote addon.updated")
	}
	w.run(2, worldBuild)
	if s := w.session(2); s.Principal.Version != "1.4.1" || s.Principal.GrantRev != 3 {
		t.Fatalf("session %+v", s.Principal)
	}
	if slots := w.slots(); len(slots) != 1 || slots[v3auth.SlotCurrent].Rev != 3 {
		t.Fatalf("slots %+v", slots)
	}
}

// The bot token needs no handshake, so it goes by the grant the handshake of its epoch takes
// (§5.1, §11.5): an update of the very image is the process before until the host starts the
// image anew, and that epoch's token keeps current; the token of the epoch after acts by the
// update's grant at once, refused when the update asks for no bot:holder or its build is revoked.
func TestBotTokenGoesByTheBuildOfItsEpoch(t *testing.T) {
	updated := func(t *testing.T, update addonauth.Grant) *grantWorld {
		t.Helper()
		w := newGrantWorld(t)
		w.approve(v3auth.SlotCurrent, worldBuild, sha256Hex(manifestBody(worldRef, "1.4.0")), holderGrant())
		w.approve(v3auth.SlotNext, worldBuild, addManifest(t, w.st, worldRef, "1.4.1"), update)
		return w
	}
	t.Run("the update asks for no bot:holder", func(t *testing.T) {
		w := updated(t, readAll())
		if p, err := w.authenticateBot(1); err != nil || p.GrantRev != 2 {
			t.Fatalf("the process before: %+v, %v", p, err)
		}
		w.run(2, worldBuild)
		_, err := w.authenticateBot(2)
		v3authtest.WantRefusal(t, err, http.StatusForbidden, addonauth.CodeScopeDenied)
	})
	t.Run("each says the version of its own build", func(t *testing.T) {
		w := updated(t, holderGrant())
		for epoch, version := range map[int]string{1: "1.4.0", 2: "1.4.1"} {
			w.run(epoch, worldBuild)
			if p, err := w.authenticateBot(epoch); err != nil || p.Version != version {
				t.Errorf("epoch %d: version %q (%v), want %s", epoch, p.Version, err, version)
			}
		}
	})
	t.Run("the update's build is revoked", func(t *testing.T) {
		w := updated(t, holderGrant())
		w.judge(verdictOn(v3auth.SuspendRevoked, "1.4.1"))
		if _, err := w.authenticateBot(1); err != nil {
			t.Fatalf("the process before: %v", err)
		}
		w.run(2, worldBuild)
		_, err := w.authenticateBot(2)
		v3authtest.WantSuspended(t, err, v3auth.SuspendRevoked)
	})
}

// An update of the very image that runs takes over in an epoch past the one it is approved in
// (§11.5), the epoch the host runs the installation in now. The panel holds it in memory alone,
// empty from a restart of the panel until the host reports again: an update of the very image
// approved meanwhile is refused (v3auth.ErrHostUnknown) before anything is written, for the
// caller to retry once the host reports. The build in force approved again and an update of
// another image do not go by the epoch, and pass.
func TestUpdateOfTheSameImageWaitsForTheHost(t *testing.T) {
	w := newGrantWorld(t)
	w.session(1)
	w.host.Stop(worldIID)
	update := v3auth.Approval{IID: worldIID, Slot: v3auth.SlotNext, Grant: v3auth.GrantRecord{Digest: worldBuild,
		ManifestSHA256: addManifest(t, w.st, worldRef, "1.4.1"), ConsentSHA256: strings.Repeat("c", 64), Permissions: readAll()}}
	lines := countRows(t, w.st, `SELECT count(*) FROM audit_log`)
	var refused error
	// The transaction commits whatever the refused approval wrote.
	if err := w.tx(func(q *db.Queries) error {
		_, refused = w.grants.Approve(context.Background(), q, update)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(refused, v3auth.ErrHostUnknown) {
		t.Fatalf("an update of the very image while the host is unknown: %v", refused)
	}
	if slots, n := w.slots(), countRows(t, w.st, `SELECT count(*) FROM audit_log`); len(slots) != 1 || n != lines {
		t.Fatalf("the refusal wrote: slots %+v, %d lines of the journal, want %d", slots, n, lines)
	}
	if err := w.tryApprove(v3auth.SlotNext, "sha256:next", addManifest(t, w.st, worldRef, "1.5.0")); err != nil {
		t.Fatalf("an update of another image while the host is unknown: %v", err)
	}
	if err := w.tryApprove(v3auth.SlotCurrent, worldBuild, sha256Hex(manifestBody(worldRef, "1.4.0"))); err != nil {
		t.Fatalf("the build in force approved again while the host is unknown: %v", err)
	}
}

// After a restart of the panel the host reports a process of the very image it started anew
// meanwhile, without a handshake, in an epoch past the last handshake's. That process ran before
// the update is approved, so the update is of the epoch the host reports: the process's bot token
// and handshake keep the grant in force, or its suspension the update would lift, and the image
// the host starts anew in a later epoch takes the update (§5.1, §11.5).
func TestUpdateOfTheSameImageGoesByTheEpochTheHostReports(t *testing.T) {
	for _, suspended := range []bool{false, true} {
		t.Run(fmt.Sprintf("suspended %t", suspended), func(t *testing.T) {
			w := newGrantWorld(t)
			current := w.approve(v3auth.SlotCurrent, worldBuild, sha256Hex(manifestBody(worldRef, "1.4.0")), holderGrant()).Rev
			w.session(1)
			if suspended {
				w.suspend(v3auth.SuspendAdmin)
			}
			// keepsCurrent: the process of epoch acts by the grant in force, its bot token as its
			// handshake.
			keepsCurrent := func(epoch int) {
				t.Helper()
				p, botErr := w.authenticateBot(epoch)
				s, err := w.handshake(epoch)
				if suspended {
					v3authtest.WantSuspended(t, botErr, v3auth.SuspendAdmin)
					v3authtest.WantSuspended(t, err, v3auth.SuspendAdmin)
					return
				}
				if botErr != nil || p.GrantRev != current {
					t.Fatalf("the bot token of epoch %d acts by %+v, %v; want rev %d", epoch, p, botErr, current)
				}
				if err != nil || s.Principal.Version != "1.4.0" || s.Principal.GrantRev != current {
					t.Fatalf("the handshake of epoch %d: %+v, %v", epoch, s.Principal, err)
				}
			}
			w.host.Stop(worldIID)
			update := v3auth.Approval{IID: worldIID, Slot: v3auth.SlotNext, Grant: v3auth.GrantRecord{Digest: worldBuild,
				ManifestSHA256: addManifest(t, w.st, worldRef, "1.4.1"), ConsentSHA256: strings.Repeat("c", 64), Permissions: holderGrant()}}
			err := w.tx(func(q *db.Queries) error {
				_, err := w.grants.Approve(context.Background(), q, update)
				return err
			})
			w.run(2, worldBuild)
			keepsCurrent(2)
			if !errors.Is(err, v3auth.ErrHostUnknown) {
				t.Fatalf("approved while the host is unknown: %v", err)
			}
			next := w.approve(v3auth.SlotNext, worldBuild, update.Grant.ManifestSHA256, holderGrant()).Rev
			if g := w.slots()[v3auth.SlotNext]; g.ApprovedEpoch != 2 {
				t.Fatalf("the update is approved in epoch %d while the host runs epoch 2", g.ApprovedEpoch)
			}
			keepsCurrent(2)
			w.run(3, worldBuild)
			if p, err := w.authenticateBot(3); err != nil || p.GrantRev != next {
				t.Fatalf("the bot token of the image started anew acts by %+v, %v; want rev %d", p, err, next)
			}
			if s := w.session(3); s.Principal.Version != "1.4.1" || s.Principal.GrantRev != next+1 {
				t.Fatalf("the image started anew acts by %+v", s.Principal)
			}
		})
	}
}

// The host may number the epochs of an installation anew, its state lost or moved to another
// server with a backup of the panel: an update of the very image approved then is of the epoch
// the host runs now, not of a later one the host ran before (§11.5). Else the image the host
// starts anew for the update acts by the build before until the host outgrows the old epoch.
func TestUpdateOfTheSameImageAfterTheHostStartedOver(t *testing.T) {
	w := newGrantWorld(t)
	w.run(5, worldBuild)
	w.session(5)
	w.run(1, worldBuild)
	w.session(1)
	w.approve(v3auth.SlotNext, worldBuild, addManifest(t, w.st, worldRef, "1.4.1"), readAll())
	if g := w.slots()[v3auth.SlotNext]; g.ApprovedEpoch != 1 {
		t.Fatalf("the update is approved in epoch %d while the host runs epoch 1", g.ApprovedEpoch)
	}
	if s := w.session(1); s.Principal.Version != "1.4.0" {
		t.Fatalf("the process before renewed its token as %+v", s.Principal)
	}
	w.run(2, worldBuild)
	if s := w.session(2); s.Principal.Version != "1.4.1" || s.Principal.GrantRev != 3 {
		t.Fatalf("the image started anew acts by %+v", s.Principal)
	}
}

// A grant approved in developer mode ends with the mode (§2.8): from dev_until on the
// token and the handshake are refused as suspended for dev_mode, before the panel writes it.
func TestDevUntilEndsTheGrant(t *testing.T) {
	w := newGrantWorld(t)
	until := worldStart.Add(v3auth.AccessTTL / 2) // a token issued before it outlives it
	exec(t, w.st, `INSERT INTO addon_dev_mode (admin_id, enabled_at, until) VALUES (1, $1, $2)`, worldStart.Unix()-1, until.Unix())
	if err := w.tx(func(q *db.Queries) error {
		_, err := w.grants.Approve(context.Background(), q, v3auth.Approval{IID: worldIID, Slot: v3auth.SlotCurrent, By: 1,
			Grant: v3auth.GrantRecord{Digest: worldBuild, ManifestSHA256: sha256Hex(manifestBody(worldRef, "1.4.0")),
				ConsentSHA256: strings.Repeat("c", 64), Permissions: readAll(), DevUntil: until}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if action, details := w.lastAudit(); action != "addon.approved_in_dev_mode" || details["dev_until"] != float64(until.Unix()) {
		t.Fatalf("audit %s %v", action, details)
	}
	s := w.session(1)
	if !s.Principal.DevMode {
		t.Fatal("no developer mode before dev_until")
	}
	w.wait(v3auth.AccessTTL / 2)
	_, err := w.authenticate(s.Token)
	v3authtest.WantSuspended(t, err, v3auth.SuspendDevMode)
	_, err = w.handshake(1)
	v3authtest.WantSuspended(t, err, v3auth.SuspendDevMode)
}

// The grant and the journal tell how an approval came about (§16.3, §16.7), with what its caller has to
// say of it, which the build it names stands over. A narrowing leaves that as it was; an admin who
// widens the grant approves it himself.
func TestApprovalTellsHowItCameAbout(t *testing.T) {
	w := newGrantWorld(t)
	approval := func() (kind string) {
		t.Helper()
		if err := w.st.DB.QueryRowContext(context.Background(), `SELECT approval FROM addon_grants_v3 WHERE slot = 'current'`).Scan(&kind); err != nil {
			t.Fatal(err)
		}
		return kind
	}
	if kind := approval(); kind != "admin" {
		t.Errorf("a window's approval is %q", kind)
	}
	wide := readAll()
	wide["users:write"] = wide["users:read"]
	rev := w.slots()[v3auth.SlotCurrent].Rev
	for kind, line := range map[v3auth.ApprovalKind]string{v3auth.ApprovedAutoInstall: "addon.auto_installed", v3auth.ApprovedMigrated: "addon.migrated"} {
		if err := w.tx(func(q *db.Queries) error {
			done, err := w.grants.Approve(context.Background(), q, v3auth.Approval{IID: worldIID, Slot: v3auth.SlotCurrent, Kind: kind,
				Details: map[string]any{"from": "2.0.0", "rev": 99}, Grant: v3auth.GrantRecord{Digest: worldBuild, Permissions: wide,
					ManifestSHA256: sha256Hex(manifestBody(worldRef, "1.4.0")), ConsentSHA256: strings.Repeat("c", 64)}})
			rev = done.Rev
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if got := approval(); got != string(kind) {
			t.Errorf("%s is stored as %q", kind, got)
		}
		if action, details := w.lastAudit(); action != line || details["from"] != "2.0.0" || details["rev"] != float64(rev) {
			t.Errorf("%s in the journal: %s %v", kind, action, details)
		}
	}
	before := approval()
	rev, err := w.change(false, rev, readAll())
	if err != nil {
		t.Fatal(err)
	}
	if got := approval(); got != before {
		t.Errorf("a narrowing made %q of %q", got, before)
	}
	if _, err := w.change(true, rev, wide); err != nil {
		t.Fatal(err)
	}
	if got := approval(); got != "admin" {
		t.Errorf("widened by an admin it is %q", got)
	}
}

// An installation that waits for the admin's consent, with a build that runs or with none, installs once he
// gives it, and runs from its handshake on.
func TestAnApprovalEndsTheWaitForIt(t *testing.T) {
	for name, wait := range map[string]string{
		"its build runs": `UPDATE addon_installs SET state = 'pending_consent'`,
		"nothing runs":   `WITH gone AS (DELETE FROM addon_grants_v3) UPDATE addon_installs SET state = 'pending_consent'`,
	} {
		t.Run(name, func(t *testing.T) {
			w := newGrantWorld(t)
			exec(t, w.st, wait)
			approved := w.approve(v3auth.SlotCurrent, worldBuild, addManifest(t, w.st, worldRef, "1.4.0"), readAll())
			if approved.Apply == nil {
				t.Error("the host is asked for nothing")
			}
			w.wantState("approved", v3auth.InstallInstalling, "")
			err := w.tx(func(q *db.Queries) error {
				_, err := w.grants.Exchange(context.Background(), q, v3auth.Install{IID: worldIID, Epoch: 1, CredentialEpoch: 1, RunningDigest: worldBuild}, w.clock())
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			w.wantState("after its handshake", v3auth.InstallRunning, "")
		})
	}
}

// A stop leaves the grant active and takes the tokens away; nothing of the installation gets
// in until it starts again, without a new consent (§11.4, В14).
func TestStopAndStart(t *testing.T) {
	w := newGrantWorld(t)
	s := w.session(1)
	var tokens int64
	if err := w.tx(func(q *db.Queries) error {
		var err error
		tokens, err = w.grants.Stop(context.Background(), q, worldIID, 1)
		return err
	}); err != nil || tokens != 1 {
		t.Fatalf("stop: %d tokens, %v", tokens, err)
	}
	if state, reason := w.state(); state != v3auth.InstallStopped || reason != "admin" || w.slots()[v3auth.SlotCurrent].State != "active" {
		t.Fatalf("after the stop: %s (%s), %+v", state, reason, w.slots())
	}
	_, err := w.authenticate(s.Token)
	v3authtest.WantRefusal(t, err, http.StatusUnauthorized, addonauth.CodeUnauthorized)
	_, err = w.handshake(1)
	v3authtest.WantRefusal(t, err, http.StatusUnauthorized, addonauth.CodeBootstrapInvalid)
	err = w.tx(func(q *db.Queries) error {
		_, err := w.grants.Stop(context.Background(), q, worldIID, 1)
		return err
	})
	var wrongState *v3auth.StateError
	if !errors.As(err, &wrongState) || wrongState.State != v3auth.InstallStopped {
		t.Fatalf("a second stop: %v", err)
	}
	if apply, err := w.start(); err != nil || apply != buildOf("1.4.0", worldBuild) {
		t.Fatalf("start: %+v, %v", apply, err)
	}
	w.session(1)
	if state, _ := w.state(); state != v3auth.InstallRunning {
		t.Fatalf("after the start's handshake %s", state)
	}
	if _, err := w.start(); !errors.As(err, &wrongState) || wrongState.State != v3auth.InstallRunning {
		t.Fatalf("a start of a running one: %v", err)
	}
}

// A removal deletes at once what §9.4 lists and keeps the KV, the key of the handles and their
// refs 30 days with the row (§9.4); nothing of the installation changes or gets in after it.
func TestRemove(t *testing.T) {
	w := newGrantWorld(t)
	w.session(1)
	addInteraction(t, w.st, "itx_s", worldIID, worldStart.Add(time.Hour).Unix())
	for _, q := range []string{
		`INSERT INTO addon_account_refs (iid, ref, tg_id) VALUES ($1, 'acc_x', 42)`,
		`WITH u AS (INSERT INTO users (id, name, sub_token, period_start, created_at, updated_at) VALUES (8, 'b', 'b', 0, 0, 0) RETURNING id)
			INSERT INTO addon_annotations (iid, user_id, key, value, updated_at) SELECT $1, id, 'k', 'v', 1 FROM u`,
		`INSERT INTO addon_kv (addon_id, key, value, version, updated_at) VALUES ($1, 'k', 'v', 1, 1)`,
		`UPDATE addon_installs SET handle_key = decode(repeat('ab', 32), 'hex') WHERE iid = $1`,
	} {
		exec(t, w.st, q, worldIID)
	}
	for table, row := range goesWithRemoval {
		if row != "" {
			exec(t, w.st, row, worldIID)
		}
		if countRows(t, w.st, `SELECT count(*) FROM `+table) == 0 {
			t.Fatalf("%s is empty before the removal", table)
		}
	}
	var tokens int64
	if err := w.tx(func(q *db.Queries) error {
		var err error
		tokens, err = w.grants.Remove(context.Background(), q, worldIID, 1)
		return err
	}); err != nil || tokens != 1 {
		t.Fatalf("remove: %d tokens, %v", tokens, err)
	}
	for table := range goesWithRemoval {
		if n := countRows(t, w.st, `SELECT count(*) FROM `+table); n != 0 {
			t.Errorf("%s: %d rows outlive the removal", table, n)
		}
	}
	if n := countRows(t, w.st, `SELECT count(*) FROM addon_account_refs WHERE iid = $1`, worldIID); n != 1 {
		t.Errorf("the refs of the handles: %d rows", n)
	}
	if n := countRows(t, w.st, `SELECT count(*) FROM addon_annotations WHERE iid = $1`, worldIID); n != 1 {
		t.Errorf("annotations: %d rows", n)
	}
	if n := countRows(t, w.st, `SELECT count(*) FROM addon_kv WHERE addon_id = $1`, worldIID); n != 1 {
		t.Errorf("KV: %d rows", n)
	}
	if n := countRows(t, w.st, `SELECT count(*) FROM addon_installs WHERE iid = $1 AND state = 'removed' AND removed_at = $2
		AND handle_key IS NOT NULL`, worldIID, worldStart.Unix()); n != 1 {
		t.Error("the row is not removed with its key")
	}
	if action, _ := w.lastAudit(); action != "addon.removed" {
		t.Errorf("audit %s", action)
	}
	_, err := w.handshake(1)
	v3authtest.WantRefusal(t, err, http.StatusForbidden, addonauth.CodeNotApproved)
	err = w.tx(func(q *db.Queries) error {
		_, err := w.grants.Suspend(context.Background(), q, worldIID, v3auth.SuspendAdmin, 1)
		return err
	})
	if !errors.Is(err, v3auth.ErrNotFound) {
		t.Fatalf("a suspension of a removed one: %v", err)
	}
}

// A change and its line of the journal commit together or not at all: a transaction that
// fails after a suspension leaves the grant, the tokens and the journal as they were (§6.9).
func TestChangeRollsBackWithItsTransaction(t *testing.T) {
	w := newGrantWorld(t)
	s := w.session(1)
	lines := countRows(t, w.st, `SELECT count(*) FROM audit_log`)
	failed := errors.New("the caller failed")
	err := w.tx(func(q *db.Queries) error {
		if _, err := w.grants.Suspend(context.Background(), q, worldIID, v3auth.SuspendEmergencyStop, 1); err != nil {
			return err
		}
		return failed
	})
	if !errors.Is(err, failed) {
		t.Fatal(err)
	}
	if _, err := w.authenticate(s.Token); err != nil {
		t.Fatalf("the token after the failed suspension: %v", err)
	}
	if n := countRows(t, w.st, `SELECT count(*) FROM audit_log`); n != lines {
		t.Fatalf("%d lines of the journal, want %d", n, lines)
	}
}

// What a new approval lifts and what it does not (§4.9), what it refuses before it writes (§4.1),
// and that an update wants a grant to update.
func TestApproveRefusals(t *testing.T) {
	approve := func(w *grantWorld, slot v3auth.GrantSlot, segments map[string]v3auth.Segment) error {
		manifest := addManifest(t, w.st, worldRef, "1.5.0")
		return w.tx(func(q *db.Queries) error {
			_, err := w.grants.Approve(context.Background(), q, v3auth.Approval{IID: worldIID, Slot: slot, Grant: v3auth.GrantRecord{
				Digest: "sha256:next", ManifestSHA256: manifest, ConsentSHA256: strings.Repeat("c", 64),
				Permissions: readAll(), Segments: segments}})
			return err
		})
	}
	w := newGrantWorld(t)
	w.suspendInForce(v3auth.SuspendKeyRevoked)
	var refused *v3auth.SuspendedError
	if err := approve(w, v3auth.SlotNext, nil); !errors.As(err, &refused) || refused.Reason != v3auth.SuspendKeyRevoked {
		t.Fatalf("an update under a revoked key: %v", err)
	}
	w = newGrantWorld(t)
	w.suspendInForce(v3auth.SuspendRevoked)
	if err := approve(w, v3auth.SlotCurrent, nil); !errors.As(err, &refused) || refused.Reason != v3auth.SuspendRevoked {
		t.Fatalf("the revoked version again: %v", err)
	}
	if err := approve(w, v3auth.SlotNext, nil); err != nil {
		t.Fatalf("an update of a revoked version: %v", err)
	}
	for _, empty := range []v3auth.Segment{{}, {Tariffs: []int64{}}} {
		if err := approve(w, v3auth.SlotNext, map[string]v3auth.Segment{"users:read": empty}); !errors.Is(err, v3auth.ErrEmptySegment) {
			t.Fatalf("an empty segment %+v: %v", empty, err)
		}
	}
	// A grant names a manifest of its installation's ref alone.
	foreign := addManifest(t, w.st, "evil/subs", "1.5.0")
	err := w.tx(func(q *db.Queries) error {
		_, err := w.grants.Approve(context.Background(), q, v3auth.Approval{IID: worldIID, Slot: v3auth.SlotNext, Grant: v3auth.GrantRecord{
			Digest: "sha256:evil", ManifestSHA256: foreign, ConsentSHA256: strings.Repeat("c", 64)}})
		return err
	})
	if err == nil || countRows(t, w.st, `SELECT count(*) FROM addon_grants_v3 WHERE manifest_sha256 = $1`, foreign) != 0 {
		t.Fatalf("a manifest of another addon: %v", err)
	}
	st := openStore(t)
	addInstall(t, st, "fresh", 3)
	manifest := addManifest(t, st, "acme/fresh", "1.4.0")
	err = st.Tx(context.Background(), func(q *db.Queries) error {
		_, err := NewGrants(v3auth.Hooks{}, NewHostTable(), time.Now).Approve(context.Background(), q, v3auth.Approval{IID: "fresh", Slot: v3auth.SlotNext,
			Grant: v3auth.GrantRecord{Digest: "sha256:x", ManifestSHA256: manifest, ConsentSHA256: strings.Repeat("c", 64)}})
		return err
	})
	if !errors.Is(err, v3auth.ErrNotFound) {
		t.Fatalf("an update of an installation without a grant: %v", err)
	}
}

// A verdict of the trust scanner holds for the build it judged in either slot (§2.7, §4.9), and
// an approval writes its slot whole and active: approved again, in its own slot or as the update
// of the build in force, the build would lift the verdict. So would another build the verdict
// holds for as well: one of its version for revoked and outdated, which are the version's, and
// one its key signed for key_revoked. An update to a build no verdict holds for goes to next.
func TestApproveRefusesWhatAVerdictHoldsFor(t *testing.T) {
	for _, reason := range []v3auth.SuspendReason{v3auth.SuspendRevoked, v3auth.SuspendOutdated, v3auth.SuspendKeyRevoked} {
		t.Run("the update, "+string(reason), func(t *testing.T) {
			w := newGrantWorld(t)
			update := addManifestOf(t, w.st, worldRef, "1.5.0", otherFP)
			if err := w.tryApprove(v3auth.SlotNext, "sha256:next", update, otherFP); err != nil {
				t.Fatal(err)
			}
			verdict := v3auth.Verdict{Reason: reason, Manifests: []string{update}}
			held, safe := addManifest(t, w.st, worldRef, "1.5.0"), addManifestOf(t, w.st, worldRef, "1.5.1", otherFP)
			if reason == v3auth.SuspendKeyRevoked {
				verdict = v3auth.Verdict{Reason: reason, Keys: []string{otherFP}}
				held, safe = addManifestOf(t, w.st, worldRef, "1.6.0", otherFP), addManifest(t, w.st, worldRef, "1.5.0")
			}
			w.judge(verdict)
			wantSuspendedError(t, w.tryApprove(v3auth.SlotNext, "sha256:next", update, otherFP), reason)
			wantSuspendedError(t, w.tryApprove(v3auth.SlotNext, "sha256:held", held, otherFP), reason)
			if g := w.slots()[v3auth.SlotNext]; g.State != "suspended" || g.SuspendReason != string(reason) {
				t.Fatalf("the update after the refusals: %+v", g)
			}
			if err := w.tryApprove(v3auth.SlotNext, "sha256:safe", safe, otherFP); err != nil {
				t.Fatalf("an update no verdict holds for: %v", err)
			}
			if g := w.slots()[v3auth.SlotNext]; g.State != "active" || g.Digest != "sha256:safe" {
				t.Fatalf("the update no verdict holds for: %+v", g)
			}
		})
	}
	for _, reason := range []v3auth.SuspendReason{v3auth.SuspendRevoked, v3auth.SuspendOutdated} {
		t.Run("the build in force, "+string(reason), func(t *testing.T) {
			w := newGrantWorld(t)
			w.judge(verdictOn(reason, "1.4.0"))
			wantSuspendedError(t, w.tryApprove(v3auth.SlotNext, worldBuild, sha256Hex(manifestBody(worldRef, "1.4.0"))), reason)
			resigned := addManifestOf(t, w.st, worldRef, "1.4.0", otherFP)
			wantSuspendedError(t, w.tryApprove(v3auth.SlotNext, "sha256:resigned", resigned, otherFP), reason)
			if slots := w.slots(); len(slots) != 1 {
				t.Fatalf("slots after the refusals: %+v", slots)
			}
		})
	}
}

// The key of getmikan is stolen and revoked: a release of mikan pins another, and the update that key
// signed brings the official addon back with its iid, its data and its history (§2.4). One the
// revoked key signed as well does not, nor the build in force approved again.
func TestAnOfficialAddonOutlivesItsRevokedKey(t *testing.T) {
	const official = "getmikan/subs"
	w := newGrantWorld(t)
	exec(t, w.st, `UPDATE addon_installs SET ref = $2, tier = 'official', source_kind = 'catalog' WHERE iid = $1`, worldIID, official)
	exec(t, w.st, `UPDATE addon_manifests SET ref = $1`, official)
	stolen, renewed := addManifest(t, w.st, official, "1.5.0"), addManifestOf(t, w.st, official, "1.5.1", otherFP)
	w.judge(v3auth.Verdict{Reason: v3auth.SuspendKeyRevoked, Keys: []string{publisherFP}})
	if state, reason := w.state(); state != v3auth.InstallRevoked || reason != string(v3auth.SuspendKeyRevoked) {
		t.Fatalf("installation %s (%s)", state, reason)
	}
	wantSuspendedError(t, w.tryApprove(v3auth.SlotNext, "sha256:next", stolen, otherFP), v3auth.SuspendKeyRevoked)
	wantSuspendedError(t, w.tryApprove(v3auth.SlotCurrent, "sha256:renewed", renewed, otherFP), v3auth.SuspendKeyRevoked)
	if err := w.tryApprove(v3auth.SlotNext, "sha256:renewed", renewed, otherFP); err != nil {
		t.Fatalf("the update of the new key: %v", err)
	}
	w.run(2, "sha256:renewed")
	w.session(2)
	if state, reason := w.state(); state != v3auth.InstallRunning || reason != "" {
		t.Fatalf("installation %s (%s) after the handshake", state, reason)
	}
	if slots := w.slots(); len(slots) != 1 || slots[v3auth.SlotCurrent].State != "active" || slots[v3auth.SlotCurrent].Digest != "sha256:renewed" {
		t.Fatalf("slots %+v", slots)
	}
}

// A new approval in developer mode brings back a grant the end of the mode suspended (§2.8):
// the installation installs, and the host starts the build anew.
func TestApproveLiftsDevMode(t *testing.T) {
	w := newGrantWorld(t)
	w.suspendInForce(v3auth.SuspendDevMode)
	if approved := w.approve(v3auth.SlotCurrent, worldBuild, sha256Hex(manifestBody(worldRef, "1.4.0")), readAll()); approved.Rev != 2 ||
		approved.Apply == nil || *approved.Apply != buildOf("1.4.0", worldBuild) {
		t.Fatalf("approved %+v", approved)
	}
	if g := w.slots()[v3auth.SlotCurrent]; g.State != "active" || g.SuspendReason != "" {
		t.Fatalf("grant %+v", g)
	}
	if state, _ := w.state(); state != v3auth.InstallInstalling {
		t.Fatalf("installation %s", state)
	}
	w.session(1)
}

// A scope taken away takes its predicate along, whatever the change still names for it: no
// segment of a scope the grant does not hold is stored.
func TestNarrowDropsThePredicateOfAScopeTakenAway(t *testing.T) {
	w := newGrantWorld(t)
	segmented := readAll()
	segmented["users:grant"] = addonauth.Permission{Objects: []addonauth.Selector{addonauth.SelectorSegment}}
	segments := map[string]v3auth.Segment{"users:grant": {Tariffs: []int64{3}}}
	err := w.tx(func(q *db.Queries) error {
		approved, err := w.grants.Approve(context.Background(), q, v3auth.Approval{IID: worldIID, Slot: v3auth.SlotCurrent, Grant: v3auth.GrantRecord{
			Digest: worldBuild, ManifestSHA256: sha256Hex(manifestBody(worldRef, "1.4.0")), ConsentSHA256: strings.Repeat("c", 64),
			Permissions: segmented, Segments: segments}})
		if err != nil {
			return err
		}
		_, err = w.grants.Narrow(context.Background(), q, worldIID, v3auth.Change{BaseRev: approved.Rev, Permissions: readAll(), Segments: segments})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if g := w.slots()[v3auth.SlotCurrent]; string(g.Segments) != "{}" {
		t.Fatalf("segments %s", g.Segments)
	}
}
