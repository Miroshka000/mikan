package holder

import (
	"context"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/store/db"
)

// Start starts the stopped inst again by the admin by, 0 the panel itself, under the lock of the
// installations, and gives it the bot when its grant holds the bot and nobody has it. tookBot: it did, which
// UndoStart is to be told. The host is asked for apply once q commits.
func (h *Holder) Start(ctx context.Context, q *db.Queries, grants *v3store.Grants, inst v3auth.Install, by int64) (apply v3auth.HostApply, tookBot bool, err error) {
	if err := q.LockAddonInstalling(ctx); err != nil {
		return v3auth.HostApply{}, false, err
	}
	if apply, err = grants.Start(ctx, q, inst.IID, by); err != nil {
		return v3auth.HostApply{}, false, err
	}
	tookBot, err = h.Reclaim(ctx, q, inst, by)
	return apply, tookBot, err
}

// UndoStart takes back a Start the host did not take, the bot with it. was is the installation as Start found
// it. false: the installation moved on since, and nothing is undone (v3store.Grants.UndoStart).
func (h *Holder) UndoStart(ctx context.Context, q *db.Queries, grants *v3store.Grants, was v3auth.Install, tookBot bool, by int64) (bool, error) {
	if err := q.LockAddonInstalling(ctx); err != nil {
		return false, err
	}
	undone, err := grants.UndoStart(ctx, q, was, by)
	if err != nil || !undone || !tookBot {
		return undone, err
	}
	return true, h.Release(ctx, q, was.IID)
}
