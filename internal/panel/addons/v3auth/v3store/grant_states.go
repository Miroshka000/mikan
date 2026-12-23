package v3store

import (
	"context"
	"fmt"
	"slices"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

// Suspend suspends both slots of iid's grant for a reason of the installation (§4.9, §11.5), the
// admin's own: admin or emergency_stop. The other reasons hold for slots: the trust scanner's come
// as its verdict on builds (SuspendBuilds), and the end of a developer mode takes the slots
// approved in it (TurnOffDevMode, ExpireDevModes). The installation goes to the state of the
// reason, and its tokens and interactions go with it, so the next request answers 401 and a
// handshake 403 grant_suspended with the reason. A slot suspended already keeps its reason when it
// is as hard to lift or harder, and the installation the state of it; one the admin stopped stays
// stopped, its grant suspended, so that only Start runs it again (§11.4, В14). A repeat that finds
// all as it would leave it changes nothing and writes no line (Suspension.Changed false). by is
// the admin, 0 the panel. The caller runs AfterSuspend once q commits.
func (s *Grants) Suspend(ctx context.Context, q *db.Queries, iid string, reason v3auth.SuspendReason, by int64) (v3auth.Suspension, error) {
	switch {
	case !reason.Known():
		return v3auth.Suspension{}, fmt.Errorf("v3store: suspend %q: %q is no reason of grant_suspended", iid, reason)
	case reason.OfBuilds():
		return v3auth.Suspension{}, fmt.Errorf("v3store: suspend %q for %q: %w", iid, reason, v3auth.ErrVerdict)
	case !reason.Resumable():
		return v3auth.Suspension{}, fmt.Errorf("v3store: suspend %q: %s holds for the slots approved in the mode, not for the installation", iid, reason)
	}
	inst, slots, err := lockGranted(ctx, q, iid)
	if err != nil {
		return v3auth.Suspension{}, err
	}
	return s.suspend(ctx, q, inst, slots, slots.held(), reason, by)
}

// SuspendBuilds suspends, by the panel and by the rules of Suspend, the slots of iid's grant
// whose builds the trust scanner's verdict v holds for (§2.7, §4.9): those of the manifests it
// names and of the manifests its keys signed, as the slots are under the lock. A slot of another
// build stays as it is. So the scanner's next pass over a version it revoked leaves the update
// to a safe version an admin approved meanwhile, which lifts revoked and outdated at its
// handshake, and a verdict read before an update took over changes nothing after it, as no build
// it names runs any more (Suspension.Changed false, no line). The installation goes to the state
// of the reason and loses its tokens when the build in force (current) is the verdict's
// (Suspension.InForce). A verdict on the approved update's build alone leaves both to the build in
// force, which is not to stop: the host was asked to run the update at the approval, and gives it
// up once the caller runs AfterSuspend. While the installation starts for the approved update, the
// build in force suspended before is not what runs: a repeat of its verdict leaves the start alone,
// and a verdict on the update ends the installation, with nothing left to start.
func (s *Grants) SuspendBuilds(ctx context.Context, q *db.Queries, iid string, v v3auth.Verdict) (v3auth.Suspension, error) {
	if err := v.Check(); err != nil {
		return v3auth.Suspension{}, fmt.Errorf("v3store: suspend %q for %q: %w", iid, v.Reason, err)
	}
	inst, slots, err := lockGranted(ctx, q, iid)
	if err != nil {
		return v3auth.Suspension{}, err
	}
	judged, err := judgedSlots(ctx, q, iid, slots, v)
	if err != nil {
		return v3auth.Suspension{}, err
	}
	return s.suspend(ctx, q, inst, slots, judged, v.Reason, 0)
}

// suspend suspends targets, slots of the installation's, for reason by the rules of Suspend: the
// build in force takes the installation's state and tokens along when it is among them.
func (s *Grants) suspend(ctx context.Context, q *db.Queries, inst v3auth.Install, slots grantSlots, targets []*v3auth.GrantRecord,
	reason v3auth.SuspendReason, by int64) (v3auth.Suspension, error) {
	if len(targets) == 0 {
		return v3auth.Suspension{}, nil
	}
	now, replaces, names := s.now(), reason.Replaces(), slotNames(targets)
	suspended, err := q.SuspendAddonGrant(ctx, db.SuspendAddonGrantParams{Iid: inst.IID, Slots: names, Reason: string(reason),
		At: now.Unix(), SuspendedBy: nullID(by), Replaces: reasonNames(replaces)})
	if err != nil {
		return v3auth.Suspension{}, fmt.Errorf("v3store: suspend the grant of %q: %w", inst.IID, err)
	}
	news := newlySuspended(suspended)
	kept, held := reason, slots.current.Reason // of targets, and of the build in force
	if slices.Contains(targets, slots.current) {
		kept = keptReason(*slots.current, reason, replaces)
		held = kept
	}
	var done v3auth.Suspension
	if slots.endWith(targets, inst.State, news.Slot == v3auth.SlotCurrent) {
		if done, err = cutOff(ctx, q, inst, held, now); err != nil {
			return v3auth.Suspension{}, err
		}
	}
	done = done.And(news)
	if !done.Changed {
		return done, nil
	}
	details := map[string]any{"reason": kept, "slots": names, "tokens": done.Tokens}
	if kept != reason {
		details["asked"] = reason
	}
	return done, writeAudit(ctx, q, now, by, "addon.suspended", inst.IID, details)
}

// newlySuspended is what rows, the slots a suspension changed, are of it: the build in force before the
// update.
func newlySuspended(rows []db.SuspendAddonGrantRow) v3auth.Suspension {
	if len(rows) == 0 {
		return v3auth.Suspension{}
	}
	first := rows[max(0, slices.IndexFunc(rows, func(r db.SuspendAddonGrantRow) bool { return r.Slot == string(v3auth.SlotCurrent) }))]
	return v3auth.Suspension{Changed: true, Slot: v3auth.GrantSlot(first.Slot), ManifestSHA256: first.ManifestSha256}
}

// endWith: a suspension of targets ends the installation in state. That is one of the build in force,
// unless it is no news of that build and the host starts the approved update, which lifts it. When the
// update goes too, nothing is left to start.
func (s grantSlots) endWith(targets []*v3auth.GrantRecord, state v3auth.InstallState, news bool) bool {
	inForce := slices.Contains(targets, s.current)
	switch {
	case state != v3auth.InstallInstalling || !active(s.next):
		return inForce
	case slices.Contains(targets, s.next):
		return inForce || !active(s.current)
	}
	return inForce && news
}

// cutOff is what a suspension of the build in force does besides its slot: the installation goes
// to the state of reason, and its tokens and interactions go.
func cutOff(ctx context.Context, q *db.Queries, inst v3auth.Install, reason v3auth.SuspendReason, now time.Time) (v3auth.Suspension, error) {
	moved, err := suspendState(ctx, q, inst, reason, now)
	if err != nil {
		return v3auth.Suspension{}, err
	}
	tokens, interactions, err := dropInstallTokens(ctx, q, inst.IID)
	if err != nil {
		return v3auth.Suspension{}, err
	}
	return v3auth.Suspension{Changed: moved || tokens > 0 || interactions > 0, InForce: true, Tokens: tokens}, nil
}

// keptReason is the reason g holds once suspended for reason, which takes the place of
// replaces: its own when it is suspended already for one harder to lift.
func keptReason(g v3auth.GrantRecord, reason v3auth.SuspendReason, replaces []v3auth.SuspendReason) v3auth.SuspendReason {
	if g.State == v3auth.GrantSuspended && !slices.Contains(replaces, g.Reason) {
		return g.Reason
	}
	return reason
}

// judgedSlots are the slots of iid whose builds v holds for: of a manifest it names, or of one a
// key it names signed.
func judgedSlots(ctx context.Context, q *db.Queries, iid string, slots grantSlots, v v3auth.Verdict) ([]*v3auth.GrantRecord, error) {
	held := slots.held()
	signed, err := signedBy(ctx, q, iid, held, v.Keys)
	if err != nil {
		return nil, err
	}
	var judged []*v3auth.GrantRecord
	for _, g := range held {
		if slices.Contains(v.Manifests, g.ManifestSHA256) || slices.Contains(signed, g.ManifestSHA256) {
			judged = append(judged, g)
		}
	}
	return judged, nil
}

// signedBy are the manifests of the builds of held that one of keys signed.
func signedBy(ctx context.Context, q *db.Queries, iid string, held []*v3auth.GrantRecord, keys []string) ([]string, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	manifests := make([]string, len(held))
	for i, g := range held {
		manifests[i] = g.ManifestSHA256
	}
	signed, err := q.AddonManifestsSignedBy(ctx, db.AddonManifestsSignedByParams{Manifests: manifests, Keys: keys})
	if err != nil {
		return nil, fmt.Errorf("v3store: the keys of the builds of %q: %w", iid, err)
	}
	return signed, nil
}

// suspendState puts the installation in the state of a suspension for reason, unless it is there
// already or the admin stopped it, and tells whether it moved.
func suspendState(ctx context.Context, q *db.Queries, inst v3auth.Install, reason v3auth.SuspendReason, now time.Time) (bool, error) {
	state := reason.InstallState()
	if inst.State == v3auth.InstallStopped || (inst.State == state && inst.StateReason == string(reason)) {
		return false, nil
	}
	return true, setState(ctx, q, inst.IID, state, string(reason), now)
}

// Resume lifts a suspension the admin lifts himself, admin or emergency_stop, from both slots
// (§4.9), and gives what the host is to run once q commits: the installation installs until the
// handshake of the build, an approved update's when there is one. An installation the admin
// stopped stays stopped, with nothing to run (nil): Start runs it. What he does not lift himself is
// refused by v3auth.GrantRecord.CheckResume.
func (s *Grants) Resume(ctx context.Context, q *db.Queries, iid string, by int64) (*v3auth.HostApply, error) {
	inst, slots, err := lockGranted(ctx, q, iid)
	if err != nil {
		return nil, err
	}
	cur := slots.current
	if err := cur.CheckResume(inst.State, s.now()); err != nil {
		return nil, err
	}
	resumable := reasonNames([]v3auth.SuspendReason{v3auth.SuspendAdmin, v3auth.SuspendEmergencyStop})
	if _, err := q.ResumeAddonGrant(ctx, db.ResumeAddonGrantParams{Iid: iid, Reasons: resumable}); err != nil {
		return nil, fmt.Errorf("v3store: resume the grant of %q: %w", iid, err)
	}
	now := s.now()
	if err := writeAudit(ctx, q, now, by, "addon.resumed", iid, map[string]any{"reason": cur.Reason}); err != nil {
		return nil, err
	}
	if inst.State != v3auth.InstallSuspended {
		return nil, nil
	}
	if err := setState(ctx, q, iid, v3auth.InstallInstalling, "", now); err != nil {
		return nil, err
	}
	resumed := grantSlots{current: afterResume(cur), next: afterResume(slots.next)}
	apply, err := buildApply(ctx, q, inst, *resumed.toRun())
	if err != nil {
		return nil, err
	}
	return &apply, nil
}

// afterResume is g as Resume leaves it: active, when it was suspended for a reason the admin
// lifts.
func afterResume(g *v3auth.GrantRecord) *v3auth.GrantRecord {
	if g == nil || g.State != v3auth.GrantSuspended || !g.Reason.Resumable() {
		return g
	}
	resumed := *g
	resumed.State, resumed.Reason, resumed.SuspendedAt = v3auth.GrantActive, "", time.Time{}
	return &resumed
}

// Stop stops an installation that runs or installs (§11.4, В14) and gives the number of tokens
// it dropped: its grant stays active, its tokens and interactions go, and nothing of it is
// let in until Start, which needs no new consent. The caller runs AfterStop once q commits.
func (s *Grants) Stop(ctx context.Context, q *db.Queries, iid string, by int64) (int64, error) {
	inst, _, err := lockLive(ctx, q, iid)
	if err != nil {
		return 0, err
	}
	switch inst.State {
	case v3auth.InstallInstalling, v3auth.InstallRunning, v3auth.InstallPendingConsent, v3auth.InstallCrashloop:
	default:
		return 0, &v3auth.StateError{State: inst.State}
	}
	return s.halt(ctx, q, iid, v3auth.InstallStopped, v3auth.StopAdmin, by, map[string]any{})
}

// halt puts iid in state, stopped for reason or in crashloop, and gives the number of tokens it dropped:
// they and the interactions go, as nothing of the installation is to run. details is what the caller
// adds to the line of the journal.
func (s *Grants) halt(ctx context.Context, q *db.Queries, iid string, state v3auth.InstallState, reason v3auth.StopReason, by int64,
	details map[string]any) (int64, error) {
	now := s.now()
	if err := setState(ctx, q, iid, state, string(reason), now); err != nil {
		return 0, err
	}
	tokens, _, err := dropInstallTokens(ctx, q, iid)
	if err != nil {
		return 0, err
	}
	details["tokens"] = tokens
	action := "addon.crashloop"
	if state == v3auth.InstallStopped {
		action, details["reason"] = "addon.stopped", reason
	}
	return tokens, writeAudit(ctx, q, now, by, action, iid, details)
}

// Start starts a stopped installation again with the grant it has (§11.4, В14) and gives what
// the host is to run once q commits: the build of an update approved meanwhile or before the
// stop, or the build of current; the installation installs until its handshake. A suspended
// grant of that build is a SuspendedError: Resume, an update or a new approval lifts it first.
func (s *Grants) Start(ctx context.Context, q *db.Queries, iid string, by int64) (v3auth.HostApply, error) {
	inst, slots, err := lockLive(ctx, q, iid)
	if err != nil {
		return v3auth.HostApply{}, err
	}
	if inst.State != v3auth.InstallStopped && inst.State != v3auth.InstallCrashloop {
		return v3auth.HostApply{}, &v3auth.StateError{State: inst.State}
	}
	run := slots.toRun()
	switch {
	case run == nil:
		return v3auth.HostApply{}, v3auth.ErrNotFound
	case run.State == v3auth.GrantSuspended:
		return v3auth.HostApply{}, &v3auth.SuspendedError{Reason: run.Reason}
	case run.DevOver(s.now()):
		return v3auth.HostApply{}, &v3auth.SuspendedError{Reason: v3auth.SuspendDevMode}
	}
	apply, err := buildApply(ctx, q, inst, *run)
	if err != nil {
		return v3auth.HostApply{}, err
	}
	now := s.now()
	if err := setState(ctx, q, iid, v3auth.InstallInstalling, "", now); err != nil {
		return v3auth.HostApply{}, err
	}
	return apply, writeAudit(ctx, q, now, by, "addon.started", iid, map[string]any{"slot": run.Slot, "digest": run.Digest})
}

// Remove removes an installation (§9.4) and gives the number of tokens it dropped. At once
// go both slots of the grant, the secrets, the tokens and interactions, the kept answers, the
// budgets spent, the contacts, the objects opened, the settings, the event cursor with the events
// delivered and the runtime; the KV, the key of the handles and their refs stay 30 days with the
// row, which the same pair takes back meanwhile (PickIID). The caller runs AfterStop once q
// commits.
func (s *Grants) Remove(ctx context.Context, q *db.Queries, iid string, by int64) (int64, error) {
	inst, _, err := lockLive(ctx, q, iid)
	if err != nil {
		return 0, err
	}
	tokens, _, err := dropInstallTokens(ctx, q, iid)
	if err != nil {
		return 0, err
	}
	if err := q.DeleteAddonInstallData(ctx, iid); err != nil {
		return 0, fmt.Errorf("v3store: delete the data of %q: %w", iid, err)
	}
	now := s.now()
	if err := q.RemoveAddonInstall(ctx, db.RemoveAddonInstallParams{Iid: iid, At: now.Unix()}); err != nil {
		return 0, fmt.Errorf("v3store: remove %q: %w", iid, err)
	}
	details := map[string]any{"ref": inst.Ref, "version": inst.Version, "tokens": tokens}
	return tokens, writeAudit(ctx, q, now, by, "addon.removed", iid, details)
}

// Exchange implements v3auth.Handshake.
func (s *Grants) Exchange(ctx context.Context, q *db.Queries, inst v3auth.Install, now time.Time) (v3auth.Install, error) {
	fresh, slots, err := lock(ctx, q, inst.IID)
	if err != nil {
		return v3auth.Install{}, err
	}
	fresh = fresh.WithHostPart(inst)
	fresh.Grant, fresh.Next = slots.running(fresh.RunningDigest), slots.next
	if err := v3auth.CheckHandshake(fresh, now); err != nil {
		return v3auth.Install{}, err
	}
	if fresh.RunsNext() {
		if err := startEvents(ctx, q, fresh.IID, slots.current, *fresh.Next, now); err != nil {
			return v3auth.Install{}, err
		}
		if err := carrySecretTerms(ctx, q, fresh.IID, slots.current, fresh.Next.ManifestSHA256); err != nil {
			return v3auth.Install{}, err
		}
		if fresh, err = s.makeNextCurrent(ctx, q, fresh, slots.current, slots.nextRev(), now); err != nil {
			return v3auth.Install{}, err
		}
		return upWithoutBot(ctx, q, fresh, now)
	}
	if fresh.State == v3auth.InstallInstalling {
		if err := setState(ctx, q, fresh.IID, v3auth.InstallRunning, "", now); err != nil {
			return v3auth.Install{}, err
		}
		fresh.State = v3auth.InstallRunning
		return upWithoutBot(ctx, q, fresh, now)
	}
	return fresh, nil
}

// makeNextCurrent is the handshake of an update's build (§11.4, §11.5): its slot next takes the
// place of current with rev, past both slots', and the installation runs that build, the
// version of its manifest. The grant in force is another one, so it takes a rev the addon has
// not seen: rev tells the addon of a change (grant.changed) and enters the hash of the window
// of consent. The build before kept current until now; its tokens are of the epoch before
// (epoch_stale). before is the grant that was in force, nil for none.
func (s *Grants) makeNextCurrent(ctx context.Context, q *db.Queries, inst v3auth.Install, before *v3auth.GrantRecord, rev int64, now time.Time) (v3auth.Install, error) {
	if err := q.DeleteAddonGrantSlot(ctx, db.DeleteAddonGrantSlotParams{Iid: inst.IID, Slot: string(v3auth.SlotCurrent)}); err != nil {
		return v3auth.Install{}, fmt.Errorf("v3store: the current grant of %q: %w", inst.IID, err)
	}
	if err := q.MakeAddonGrantNextCurrent(ctx, db.MakeAddonGrantNextCurrentParams{Iid: inst.IID, Rev: rev}); err != nil {
		return v3auth.Install{}, fmt.Errorf("v3store: the next grant of %q: %w", inst.IID, err)
	}
	version, err := q.SetAddonInstallBuild(ctx, db.SetAddonInstallBuildParams{Iid: inst.IID, UpdatedAt: now.Unix()})
	if err != nil {
		return v3auth.Install{}, fmt.Errorf("v3store: the build of %q: %w", inst.IID, err)
	}
	current := *inst.Next
	current.Slot, current.Rev = v3auth.SlotCurrent, rev
	details := map[string]any{"from": inst.Version, "to": version, "digest": current.Digest, "rev": rev}
	if err := leaveChats(ctx, q, inst.IID, before, &current, details); err != nil {
		return v3auth.Install{}, err
	}
	inst.Grant, inst.Next, inst.Version, inst.ManifestSHA256 = &current, nil, version, current.ManifestSHA256
	inst.State, inst.StateReason = v3auth.InstallRunning, ""
	return inst, writeAudit(ctx, q, now, 0, "addon.updated", inst.IID, details)
}

// buildApply is the request for the host to run the build of g, by the version of its manifest:
// an update's is not the installation's yet.
func buildApply(ctx context.Context, q *db.Queries, inst v3auth.Install, g v3auth.GrantRecord) (v3auth.HostApply, error) {
	version, err := q.GetAddonManifestVersion(ctx, g.ManifestSHA256)
	if err != nil {
		return v3auth.HostApply{}, fmt.Errorf("v3store: the version of the %s build of %q: %w", g.Slot, inst.IID, err)
	}
	return v3auth.HostApply{IID: inst.IID, Ref: inst.Ref, Version: version, Digest: g.Digest, ManifestSHA256: g.ManifestSHA256}, nil
}

// toRun is the slot of the build the host is to run: an approved update's, active, which the host
// was asked for and has not made its handshake yet, or current.
func (s grantSlots) toRun() *v3auth.GrantRecord {
	if active(s.next) {
		return s.next
	}
	return s.current
}

// runs: the host is to run the build of toRun, as its approval holds and the installation, in state,
// is not stopped (v3auth.InstallState.Halted). An update approved over a suspension runs whatever the
// state says yet, as its handshake is what lifts the suspension.
func (s grantSlots) runs(state v3auth.InstallState) bool { return active(s.toRun()) && !state.Halted() }

// approved: a slot is active, so something of the installation may run, now or by a start.
func (s grantSlots) approved() bool { return active(s.current) || active(s.next) }

// active: there is the slot g, and its approval holds.
func active(g *v3auth.GrantRecord) bool { return g != nil && g.State == v3auth.GrantActive }

// held are the slots the grant has, current first.
func (s grantSlots) held() []*v3auth.GrantRecord {
	var held []*v3auth.GrantRecord
	for _, g := range []*v3auth.GrantRecord{s.current, s.next} {
		if g != nil {
			held = append(held, g)
		}
	}
	return held
}

// reasonNames are the reasons as the column holds them.
func reasonNames(reasons []v3auth.SuspendReason) []string {
	names := make([]string, len(reasons))
	for i, r := range reasons {
		names[i] = string(r)
	}
	return names
}

// slotNames are the slots of grants as the column holds them.
func slotNames(grants []*v3auth.GrantRecord) []string {
	names := make([]string, len(grants))
	for i, g := range grants {
		names[i] = string(g.Slot)
	}
	return names
}
