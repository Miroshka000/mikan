package v3store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

// A start asks the host after its transaction commits, so one the host did not take is undone by a
// transaction of its own (v3auth.Host.Apply). was is the installation as the transaction of the start
// found it. An installation that moved on since is left alone, false then: the build may have made
// its handshake all the same, or the admin stopped it again. Once an undoing commits, the host is to
// be told of it (v3auth.Host.Retract): it may have got the request late.

// UndoStart takes Start back by the admin by: the installation is stopped, or in crashloop, as before.
func (s *Grants) UndoStart(ctx context.Context, q *db.Queries, was v3auth.Install, by int64) (bool, error) {
	_, waiting, err := lockInstalling(ctx, q, was.IID)
	if err != nil || !waiting {
		return false, err
	}
	now := s.now()
	if err := setState(ctx, q, was.IID, was.State, was.StateReason, now); err != nil {
		return false, err
	}
	return true, writeAudit(ctx, q, now, by, "addon.start_undone", was.IID, map[string]any{"state": was.State})
}

// UndoResume takes Resume back by the admin by: the slots it made active are suspended for the
// reasons they were before, and the installation with them.
func (s *Grants) UndoResume(ctx context.Context, q *db.Queries, was v3auth.Install, by int64) (bool, error) {
	slots, waiting, err := lockInstalling(ctx, q, was.IID)
	if err != nil || !waiting {
		return false, err
	}
	now := s.now()
	var undone []string
	for _, pair := range [][2]*v3auth.GrantRecord{{was.Grant, slots.current}, {was.Next, slots.next}} {
		before, held := pair[0], pair[1]
		if !resumed(before, held) {
			continue
		}
		if err := suspendAgain(ctx, q, was.IID, *before, by, now); err != nil {
			return false, err
		}
		undone = append(undone, string(before.Slot))
	}
	if err := setState(ctx, q, was.IID, was.State, was.StateReason, now); err != nil {
		return false, err
	}
	return true, writeAudit(ctx, q, now, by, "addon.resume_undone", was.IID, map[string]any{"reason": was.StateReason, "slots": undone})
}

// resumed: Resume made the slot before active, and it holds the same build still. Another build is
// an approval of its own.
func resumed(before, held *v3auth.GrantRecord) bool {
	return before != nil && held != nil && before.State == v3auth.GrantSuspended && before.Reason.Resumable() &&
		held.State == v3auth.GrantActive && held.ManifestSHA256 == before.ManifestSHA256
}

// suspendAgain suspends the slot of g for the reason and from the time it was suspended before.
func suspendAgain(ctx context.Context, q *db.Queries, iid string, g v3auth.GrantRecord, by int64, now time.Time) error {
	at := g.SuspendedAt
	if at.IsZero() {
		at = now
	}
	_, err := q.SuspendAddonGrant(ctx, db.SuspendAddonGrantParams{Iid: iid, Slots: []string{string(g.Slot)}, Reason: string(g.Reason),
		At: at.Unix(), SuspendedBy: nullID(by), Replaces: []string{}})
	if err != nil {
		return fmt.Errorf("v3store: suspend the %s grant of %q again: %w", g.Slot, iid, err)
	}
	return nil
}

// lockInstalling locks iid and tells whether it still waits for the handshake of a start.
func lockInstalling(ctx context.Context, q *db.Queries, iid string) (grantSlots, bool, error) {
	inst, slots, err := lockLive(ctx, q, iid)
	if errors.Is(err, v3auth.ErrNotFound) { // removed since
		return grantSlots{}, false, nil
	}
	return slots, err == nil && inst.State == v3auth.InstallInstalling, err
}
