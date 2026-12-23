package v3store

import (
	"context"
	"fmt"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

// What the host of addons v3 does by itself goes into the states and the grants here (§4.9, §11.4,
// §11.5), as any change of them does (Grants): in the caller's transaction, under the lock of the
// installation's row. v3host.Reconciler tells it from the host's files, which say the same for as long
// as they stand: what was taken in once changes nothing again.

// StartFailed takes in that the host did not bring up the build f of iid (§11.5). An approved update is
// given up: its slot goes, and the build in force, which the host goes back to, keeps its grant. The
// data of the addon are its still, so what an unfinished move of them waits for stays
// (addon_runtime.migrate_from). With the build in force failed, or suspended while the installation was
// starting for the update, there is nothing to run: the installation is stopped, and its tokens and
// interactions go. A start then needs no new consent. An update approved before the word of the build in
// force came runs all the same: the host has not tried it yet.
//
// The grant in force takes a rev past both slots'. So f names no slot any more, and the host, which
// tries no build again under the rev it failed with, tries it once the admin starts the installation or
// approves the update again, whatever it has read of want.json in between. That goes for an
// installation stopped before the word came too, of which nothing else changes. A build no slot names is
// left behind, and changes nothing. The caller runs AfterHalt once q commits.
func (s *Grants) StartFailed(ctx context.Context, q *db.Queries, iid string, f v3auth.FailedStart) (v3auth.Suspension, error) {
	inst, slots, err := lockLive(ctx, q, iid)
	if err != nil {
		return v3auth.Suspension{}, err
	}
	names := func(g *v3auth.GrantRecord) bool {
		return g != nil && g.AskedRev == f.Rev && g.ManifestSHA256 == f.ManifestSHA256
	}
	update, inForce := names(slots.next), names(slots.current)
	if !update && !inForce {
		return v3auth.Suspension{}, nil
	}
	if err := q.SetAddonGrantRev(ctx, db.SetAddonGrantRevParams{Iid: iid, Rev: slots.nextRev()}); err != nil {
		return v3auth.Suspension{}, fmt.Errorf("v3store: the rev of the grant of %q: %w", iid, err)
	}
	stops := inForce && slots.toRun() == slots.current && slots.runs(inst.State)
	if update {
		stops = inst.State == v3auth.InstallInstalling && !active(slots.current)
		if err := s.dropNext(ctx, q, iid, f); err != nil {
			return v3auth.Suspension{}, err
		}
	}
	done := v3auth.Suspension{Changed: update || stops, InForce: stops}
	if !done.Changed {
		return done, nil
	}
	if err := q.SetAddonStartFailure(ctx, db.SetAddonStartFailureParams{Iid: iid, Version: f.Version, Code: f.Code, Error: f.Error, At: s.now().Unix()}); err != nil {
		return v3auth.Suspension{}, fmt.Errorf("v3store: the failed start of %q: %w", iid, err)
	}
	if stops {
		reason := v3auth.StopStartFailed
		if f.Refused {
			reason = v3auth.StopHostRefused
		}
		done.Tokens, err = s.halt(ctx, q, iid, v3auth.InstallStopped, reason, 0, map[string]any{"version": f.Version, "code": f.Code, "error": f.Error})
	}
	return done, err
}

// dropNext gives the approved update f of iid up, with its line of the journal.
func (s *Grants) dropNext(ctx context.Context, q *db.Queries, iid string, f v3auth.FailedStart) error {
	if err := q.DeleteAddonGrantSlot(ctx, db.DeleteAddonGrantSlotParams{Iid: iid, Slot: string(v3auth.SlotNext)}); err != nil {
		return fmt.Errorf("v3store: the approved update of %q: %w", iid, err)
	}
	details := map[string]any{"version": f.Version, "rev": f.Rev, "code": f.Code, "error": f.Error}
	return writeAudit(ctx, q, s.now(), 0, "addon.update_failed", iid, details)
}

// HostHalted takes in that the host holds iid stopped by the mark of h (§4.9), of itself: for the crashes
// of its container, or by a stop the database knows nothing of. The installation goes to the state of h,
// with its grant as it is, and its tokens and interactions go. A mark is taken in once: the state tells
// of it from then on, so a start takes it off, and one without an id halts the installation whenever it
// is to run. Of an installation that is not to run anyway the mark alone is taken in. The caller runs
// AfterHalt once q commits.
func (s *Grants) HostHalted(ctx context.Context, q *db.Queries, iid string, h v3auth.HostHalt) (v3auth.Suspension, error) {
	inst, slots, err := lockLive(ctx, q, iid)
	if err != nil {
		return v3auth.Suspension{}, err
	}
	details := map[string]any{}
	if h.Mark != "" {
		if news, err := seeStop(ctx, q, iid, h.Mark); err != nil || !news {
			return v3auth.Suspension{}, err
		}
		details["mark"] = h.Mark
	}
	if !slots.runs(inst.State) {
		return v3auth.Suspension{}, nil
	}
	tokens, err := s.halt(ctx, q, iid, h.State, h.Reason, 0, details)
	return v3auth.Suspension{Changed: true, InForce: true, Tokens: tokens}, err
}

// HostStopped takes in the stop of iid on the server, mikan addon stop, by its mark (§4.9): the emergency
// stop, as the admin's own in the panel. Both slots are suspended by the rules of Suspend, unless no
// approval is left to suspend, and the state tells of the mark: once the admin resumes the installation
// the same mark changes nothing, and a start takes it off. The caller runs AfterHalt once q commits.
func (s *Grants) HostStopped(ctx context.Context, q *db.Queries, iid, mark string) (v3auth.Suspension, error) {
	inst, slots, err := lockLive(ctx, q, iid)
	if err != nil {
		return v3auth.Suspension{}, err
	}
	news, err := seeStop(ctx, q, iid, mark)
	if err != nil || !news || !slots.approved() {
		return v3auth.Suspension{}, err
	}
	done, err := s.suspend(ctx, q, inst, slots, slots.held(), v3auth.SuspendEmergencyStop, 0)
	if err != nil {
		return v3auth.Suspension{}, err
	}
	return done, writeAudit(ctx, q, s.now(), 0, "addon.emergency_stop", iid, map[string]any{"by": "cli", "mark": mark})
}

// HostStopSeen takes in the host's mark of a stop that the state of iid tells of already, as that of a
// stop the panel asked for: a start takes it off from now on. It gives whether one is asked for by now,
// so that the host is to be told.
func (s *Grants) HostStopSeen(ctx context.Context, q *db.Queries, iid, mark string) (runs bool, err error) {
	inst, slots, err := lockLive(ctx, q, iid)
	if err != nil {
		return false, err
	}
	if _, err := seeStop(ctx, q, iid, mark); err != nil {
		return false, err
	}
	return slots.runs(inst.State), nil
}

// AfterHalt runs what follows StartFailed, HostHalted and HostStopped once the caller's transaction
// committed. With the build in force ended, what the installation has under way in the panel ends too,
// and the host, which has stopped it already, is told what the states say now (v3auth.Hooks.Halted).
// Otherwise the host alone is told: it runs on, or back, by the grant there is.
func (s *Grants) AfterHalt(ctx context.Context, iid string, done v3auth.Suspension) error {
	switch {
	case !done.Changed:
		return nil
	case done.InForce:
		return s.hooks.Halted(ctx, iid)
	}
	return s.hooks.Retracted(ctx, iid)
}

// seeStop notes that the state of iid tells of the host's mark of a stop from now on; false when it did
// already.
func seeStop(ctx context.Context, q *db.Queries, iid, mark string) (news bool, err error) {
	n, err := q.SetAddonHostStopSeen(ctx, db.SetAddonHostStopSeenParams{Iid: iid, Mark: mark})
	if err != nil {
		return false, fmt.Errorf("v3store: the stop of %q on the host: %w", iid, err)
	}
	return n > 0, nil
}
