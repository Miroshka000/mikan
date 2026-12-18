package v3store

import (
	"context"
	"fmt"
	"slices"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

// stopReasonAdmin is the state_reason of an installation the admin stopped (§11.4).
const stopReasonAdmin = "admin"

// Suspend suspends both slots of iid's grant for reason (§4.9, §11.5) and gives the number
// of tokens it dropped: the installation goes to the state of the reason (revoked, outdated or
// suspended), and its tokens and interactions go with it, so the next request answers 401
// and a handshake 403 grant_suspended with the reason. A slot suspended already keeps a
// reason harder to lift, and the installation the state of it. by is the admin, 0 the panel
// (a revocation, the end of developer mode). The caller runs AfterCommit once q commits.
func (s *Grants) Suspend(ctx context.Context, q *db.Queries, iid string, reason v3auth.SuspendReason, by int64) (int64, error) {
	if !reason.Known() {
		return 0, fmt.Errorf("v3store: suspend %q: %q is no reason of grant_suspended", iid, reason)
	}
	_, slots, err := lockLive(ctx, q, iid)
	if err != nil {
		return 0, err
	}
	if slots.current == nil {
		return 0, v3auth.ErrNotFound
	}
	now := s.now()
	_, err = q.SuspendAddonGrant(ctx, db.SuspendAddonGrantParams{Iid: iid, Reason: string(reason), At: now.Unix(),
		SuspendedBy: nullID(by), Replaces: reasonNames(reason.Replaces())})
	if err != nil {
		return 0, fmt.Errorf("v3store: suspend the grant of %q: %w", iid, err)
	}
	kept := reason
	if cur := slots.current; cur.State == v3auth.GrantSuspended && !slices.Contains(reason.Replaces(), cur.Reason) {
		kept = cur.Reason
	}
	if err := setState(ctx, q, iid, kept.InstallState(), string(kept), now); err != nil {
		return 0, err
	}
	tokens, err := dropInstallTokens(ctx, q, iid)
	if err != nil {
		return 0, err
	}
	details := map[string]any{"reason": kept, "tokens": tokens}
	if kept != reason {
		details["asked"] = reason
	}
	return tokens, writeAudit(ctx, q, now, by, "addon.suspended", iid, details)
}

// Resume lifts a suspension the admin lifts himself, admin or emergency_stop, from both slots
// (§4.9), and gives what the host is to run once q commits: the installation installs
// until the handshake of its build. Another reason is a SuspendedError: a revoked or outdated
// version passes only with an update, a revoked key only with removal, developer mode only with
// a new approval in it.
func (s *Grants) Resume(ctx context.Context, q *db.Queries, iid string, by int64) (v3auth.HostApply, error) {
	inst, slots, err := lockLive(ctx, q, iid)
	if err != nil {
		return v3auth.HostApply{}, err
	}
	cur := slots.current
	switch {
	case cur == nil:
		return v3auth.HostApply{}, v3auth.ErrNotFound
	case cur.State != v3auth.GrantSuspended:
		return v3auth.HostApply{}, &v3auth.StateError{State: inst.State}
	case !cur.Reason.Resumable():
		return v3auth.HostApply{}, &v3auth.SuspendedError{Reason: cur.Reason}
	}
	resumable := reasonNames([]v3auth.SuspendReason{v3auth.SuspendAdmin, v3auth.SuspendEmergencyStop})
	if _, err := q.ResumeAddonGrant(ctx, db.ResumeAddonGrantParams{Iid: iid, Reasons: resumable}); err != nil {
		return v3auth.HostApply{}, fmt.Errorf("v3store: resume the grant of %q: %w", iid, err)
	}
	now := s.now()
	if err := setState(ctx, q, iid, v3auth.InstallInstalling, "", now); err != nil {
		return v3auth.HostApply{}, err
	}
	return hostApply(inst, *cur), writeAudit(ctx, q, now, by, "addon.resumed", iid, map[string]any{"reason": cur.Reason})
}

// Stop stops an installation that runs or installs (§11.4, В14) and gives the number of tokens
// it dropped: its grant stays active, its tokens and interactions go, and nothing of it is
// let in until Start, which needs no new consent. The caller runs AfterCommit once q commits.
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
	now := s.now()
	if err := setState(ctx, q, iid, v3auth.InstallStopped, stopReasonAdmin, now); err != nil {
		return 0, err
	}
	tokens, err := dropInstallTokens(ctx, q, iid)
	if err != nil {
		return 0, err
	}
	return tokens, writeAudit(ctx, q, now, by, "addon.stopped", iid, map[string]any{"tokens": tokens})
}

// Start starts a stopped installation again with the grant it has (§11.4, В14) and gives what
// the host is to run once q commits: the installation installs until the handshake of its build.
func (s *Grants) Start(ctx context.Context, q *db.Queries, iid string, by int64) (v3auth.HostApply, error) {
	inst, slots, err := lockLive(ctx, q, iid)
	if err != nil {
		return v3auth.HostApply{}, err
	}
	if inst.State != v3auth.InstallStopped && inst.State != v3auth.InstallCrashloop {
		return v3auth.HostApply{}, &v3auth.StateError{State: inst.State}
	}
	if slots.current == nil {
		return v3auth.HostApply{}, v3auth.ErrNotFound
	}
	now := s.now()
	if err := setState(ctx, q, iid, v3auth.InstallInstalling, "", now); err != nil {
		return v3auth.HostApply{}, err
	}
	return hostApply(inst, *slots.current), writeAudit(ctx, q, now, by, "addon.started", iid, nil)
}

// Remove removes an installation (§9.4) and gives the number of tokens it dropped. At once
// go both slots of the grant, the tokens and interactions, the kept answers, the budgets
// spent, the contacts, the objects opened and the runtime; the KV, the key of the handles and
// their refs stay 30 days with the row, which the same pair takes back meanwhile (PickIID).
// The caller runs AfterCommit once q commits.
func (s *Grants) Remove(ctx context.Context, q *db.Queries, iid string, by int64) (int64, error) {
	inst, _, err := lockLive(ctx, q, iid)
	if err != nil {
		return 0, err
	}
	tokens, err := dropInstallTokens(ctx, q, iid)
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
	fresh.Epoch, fresh.RunningDigest, fresh.Addr, fresh.CredentialEpoch = inst.Epoch, inst.RunningDigest, inst.Addr, inst.CredentialEpoch
	fresh.Grant, fresh.Next = slots.running(fresh.RunningDigest), slots.next
	if err := v3auth.CheckHandshake(fresh, now); err != nil {
		return v3auth.Install{}, err
	}
	if fresh.Next != nil && fresh.HandshakeGrant() == fresh.Next {
		return s.makeNextCurrent(ctx, q, fresh, now)
	}
	if fresh.State == v3auth.InstallInstalling {
		if err := setState(ctx, q, fresh.IID, v3auth.InstallRunning, "", now); err != nil {
			return v3auth.Install{}, err
		}
		fresh.State = v3auth.InstallRunning
	}
	return fresh, nil
}

// makeNextCurrent is the handshake of an update's build (§11.4, §11.5): its slot next takes the
// place of current, and the installation runs that build, the version of its manifest. The
// build before kept current until now; its tokens are of the epoch before (epoch_stale).
func (s *Grants) makeNextCurrent(ctx context.Context, q *db.Queries, inst v3auth.Install, now time.Time) (v3auth.Install, error) {
	if err := q.DeleteAddonGrantSlot(ctx, db.DeleteAddonGrantSlotParams{Iid: inst.IID, Slot: string(v3auth.SlotCurrent)}); err != nil {
		return v3auth.Install{}, fmt.Errorf("v3store: the current grant of %q: %w", inst.IID, err)
	}
	if err := q.MakeAddonGrantNextCurrent(ctx, inst.IID); err != nil {
		return v3auth.Install{}, fmt.Errorf("v3store: the next grant of %q: %w", inst.IID, err)
	}
	version, err := q.SetAddonInstallBuild(ctx, db.SetAddonInstallBuildParams{Iid: inst.IID, UpdatedAt: now.Unix()})
	if err != nil {
		return v3auth.Install{}, fmt.Errorf("v3store: the build of %q: %w", inst.IID, err)
	}
	current := *inst.Next
	current.Slot = v3auth.SlotCurrent
	details := map[string]any{"from": inst.Version, "to": version, "digest": current.Digest, "rev": current.Rev}
	inst.Grant, inst.Next, inst.Version, inst.ManifestSHA256 = &current, nil, version, current.ManifestSHA256
	inst.State, inst.StateReason = v3auth.InstallRunning, ""
	return inst, writeAudit(ctx, q, now, 0, "addon.updated", inst.IID, details)
}

// hostApply is the request for the host to run the build of g.
func hostApply(inst v3auth.Install, g v3auth.GrantRecord) v3auth.HostApply {
	return v3auth.HostApply{IID: inst.IID, Ref: inst.Ref, Version: inst.Version, Digest: g.Digest, ManifestSHA256: g.ManifestSHA256}
}

// reasonNames are the reasons as the column holds them.
func reasonNames(reasons []v3auth.SuspendReason) []string {
	names := make([]string, len(reasons))
	for i, r := range reasons {
		names[i] = string(r)
	}
	return names
}
