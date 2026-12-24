package v3install

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

// undoTimeout bounds the undoing of an approval, which goes on without the admin's request.
const undoTimeout = 10 * time.Second

// compensate takes back the approval w by the admin by, which the host refused with refused, and gives
// what he is told: nil when it went through all the same, as by a handshake that came meanwhile.
func (s *Service) compensate(ctx context.Context, w written, by int64, refused error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), undoTimeout)
	defer cancel()
	var undone bool
	err := s.d.Store.Tx(ctx, func(q *db.Queries) error {
		var err error
		undone, err = s.undo(ctx, q, w, by)
		return err
	})
	if err != nil {
		return fmt.Errorf("%w: %w; the approval of %q stands: %w", ErrHostFailed, refused, w.iid, err)
	}
	if !undone {
		return nil
	}
	if w.bot != nil {
		s.d.Grants.AfterChange() // the holder before has the bot again
	}
	if w.taken != nil {
		settings.Touch() // those of an adapter of v1 are back
	}
	// The host may have got the request late.
	if err := s.d.Host.Retract(ctx, w.iid); err != nil {
		s.d.Log.Warn("the host is not told that an approval of an addon was undone", "addon", w.iid, "err", err)
	}
	if errors.Is(refused, v3auth.ErrHostOutdated) {
		return refused
	}
	return fmt.Errorf("%w: %w", ErrHostFailed, refused)
}

// botMoved ends what the holder before still does as the bot, once the approval w that took the bot from it
// commits. That its commands stay in the bot is no failure of the approval.
func (s *Service) botMoved(ctx context.Context, w written) {
	if w.bot == nil || w.bot.From() == "" || w.bot.From() == w.iid {
		return
	}
	if err := s.d.Bot.Moved(ctx, w.bot.From()); err != nil {
		s.d.Log.Warn("the commands or the menu button of the bot's holder before are left", "addon", w.bot.From(), "err", err)
	}
	s.d.Grants.AfterChange()
}

// undo takes w back in q, false when the installation has moved on since: the slot is another
// approval's or was suspended, or the build made its handshake.
func (s *Service) undo(ctx context.Context, q *db.Queries, w written, by int64) (bool, error) {
	if w.bot != nil || w.lost != nil {
		if err := q.LockAddonInstalling(ctx); err != nil {
			return false, fmt.Errorf("v3install: the lock of the installations: %w", err)
		}
	}
	inst, held, err := lockWritten(ctx, q, w)
	if err != nil || held == nil {
		return false, err
	}
	state := v3auth.InstallState(inst.State)
	started := w.isNew() || startedBy(w.was.State)
	if w.slot == v3auth.SlotCurrent && (held.State != string(v3auth.GrantActive) || started && state != v3auth.InstallInstalling) {
		return false, nil
	}
	action := "addon.version_undone"
	switch {
	case w.isNew():
		action = "addon.install_undone"
		err = dropNew(ctx, q, w)
		if err == nil && w.unseed != nil {
			err = w.unseed(ctx, q)
		}
	case w.slot == v3auth.SlotNext:
		err = s.dropNext(ctx, q, w, *held)
	default:
		err = s.putBackCurrent(ctx, q, w)
	}
	if err == nil && w.bot != nil {
		err = s.d.Bot.Undo(ctx, q, s.d.Grants, w.iid, w.bot, by)
	}
	if err == nil && w.lost != nil {
		_, err = s.d.Grants.ReturnHolder(ctx, q, w.lost, by)
	}
	if err != nil {
		return false, fmt.Errorf("v3install: undo the approval of %q: %w", w.iid, err)
	}
	return true, s.audit(ctx, q, by, action, w.iid, map[string]any{"slot": w.slot, "rev": w.rev, "manifest_sha256": w.manifest})
}

// lockWritten locks the installation and gives it with the slot the approval wrote, nil when it is that
// approval's no more.
func lockWritten(ctx context.Context, q *db.Queries, w written) (inst db.AddonInstall, held *db.AddonGrantsV3, err error) {
	_, err = q.LockAddonInstallV3(ctx, w.iid)
	if err == nil {
		inst, err = q.GetAddonInstallRow(ctx, w.iid)
	}
	var slot db.AddonGrantsV3
	if err == nil {
		slot, err = q.GetAddonGrantSlot(ctx, db.GetAddonGrantSlotParams{Iid: w.iid, Slot: string(w.slot)})
	}
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return inst, nil, nil
	case err != nil:
		return inst, nil, fmt.Errorf("v3install: %q as it is now: %w", w.iid, err)
	case slot.Rev != w.rev || slot.ManifestSha256 != w.manifest:
		return inst, nil, nil
	}
	return inst, &slot, nil
}

// dropNew takes a new installation away, or returns one taken back to its 30 days with its KV, or stops
// the addon of v1 or v2 whose place it took again.
func dropNew(ctx context.Context, q *db.Queries, w written) error {
	if w.added {
		return q.DropAddonInstalling(ctx, w.iid)
	}
	if w.taken != nil {
		return putBackTaken(ctx, q, w)
	}
	if err := q.DeleteAddonInstallData(ctx, w.iid); err != nil {
		return err
	}
	r := w.removed
	return q.ReturnAddonRemoved(ctx, db.ReturnAddonRemovedParams{Iid: r.Iid, Tier: r.Tier, Protocol: r.Protocol, Version: r.Version, Digest: r.Digest,
		ManifestSha256: r.ManifestSha256, SourceKind: r.SourceKind, StateReason: r.StateReason, UpdatedAt: r.UpdatedAt, RemovedAt: r.RemovedAt, SourceID: r.SourceID,
		RepoID: r.RepoID, OwnerID: r.OwnerID})
}

// dropNext takes the update held away and puts back the one it took the place of. When the update was
// suspended meanwhile, by the admin or by a verdict, nothing is put back: the one before was active and
// would run in spite of it.
func (s *Service) dropNext(ctx context.Context, q *db.Queries, w written, held db.AddonGrantsV3) error {
	if err := q.DeleteAddonGrantSlot(ctx, db.DeleteAddonGrantSlotParams{Iid: w.iid, Slot: string(w.slot)}); err != nil {
		return err
	}
	if w.before != nil && held.State == string(v3auth.GrantActive) {
		if err := putBack(ctx, q, *w.before, w.rev+1); err != nil {
			return err
		}
	}
	m := w.migration
	return q.PutBackAddonMigration(ctx, db.PutBackAddonMigrationParams{Iid: w.iid, MigrateFrom: m.MigrateFrom, MigrateFailures: m.MigrateFailures, MigrateCode: m.MigrateCode})
}

// startedBy: the approval of the build in force put an installation that was in state to installing
// (v3store.Grants.Approve).
func startedBy(state v3auth.InstallState) bool {
	return state == v3auth.InstallSuspended || state == v3auth.InstallPendingConsent
}

// putBackCurrent gives the build in force the grant it had before it was approved again, none to one that
// waited for the approval, and the installation its state where that approval alone changed it (undo). Any
// other state is not the approval's: the admin may have stopped the addon meanwhile, the host given it up
// or its handshake come.
func (s *Service) putBackCurrent(ctx context.Context, q *db.Queries, w written) error {
	err := s.putBackGrant(ctx, q, w)
	if err != nil || !startedBy(w.was.State) {
		return err
	}
	return q.SetAddonInstallState(ctx, db.SetAddonInstallStateParams{Iid: w.iid, State: string(w.was.State), StateReason: w.was.StateReason, UpdatedAt: s.d.Now().Unix()})
}

func (s *Service) putBackGrant(ctx context.Context, q *db.Queries, w written) error {
	if w.before != nil {
		return putBack(ctx, q, *w.before, w.rev+1)
	}
	if err := q.DeleteAddonGrantSlot(ctx, db.DeleteAddonGrantSlotParams{Iid: w.iid, Slot: string(w.slot)}); err != nil || w.waiting == nil {
		return err
	}
	was := w.waiting
	return setWaitingBuild(ctx, q, w.iid, was.Version, was.Digest, was.ManifestSha256.String, s.d.Now().Unix())
}

func putBack(ctx context.Context, q *db.Queries, g db.AddonGrantsV3, rev int64) error {
	return q.PutBackAddonGrantSlot(ctx, db.PutBackAddonGrantSlotParams{Iid: g.Iid, Slot: g.Slot, Rev: rev, State: g.State, SuspendReason: g.SuspendReason,
		SuspendedAt: g.SuspendedAt, SuspendedBy: g.SuspendedBy, Digest: g.Digest, ManifestSha256: g.ManifestSha256, ConsentSha256: g.ConsentSha256,
		ContactsWindowDays: g.ContactsWindowDays, DeniedOptional: g.DeniedOptional, Events: g.Events, UiBundle: g.UiBundle, PaymentProvider: g.PaymentProvider,
		Approval: g.Approval, ApprovedBy: g.ApprovedBy, ApprovedAt: g.ApprovedAt, ApprovedEpoch: g.ApprovedEpoch, DevUntil: g.DevUntil,
		Permissions: string(g.Permissions), Segments: string(g.Segments), Inactive: string(g.Inactive)})
}
