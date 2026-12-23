package holder

import (
	"context"
	"errors"
	"fmt"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

// The bot changes hands by the admin's word (take.go), and what he decided may come to nothing later: the
// build that took the bot does not start, the holder is left without bot:holder, or the official bot could
// not take the bot back when it was free. Settle looks at what the installations have come to and puts that
// right, whatever led there, so it is run after what may be of the kind and once in a while (Follow).

const (
	// awaitedKey is the setting with the awaited.
	awaitedKey = "addons.bot_awaited"
	// settleEvery is how often Follow looks by itself.
	settleEvery = time.Minute
	// settleTime bounds the transaction of a Settle.
	settleTime = 10 * time.Second
)

// awaited is an installation whose approved build took the bot and has not come up yet, with what was taken
// for it.
type awaited struct {
	IID   string   `json:"iid"`
	Taken Eviction `json:"taken"`
}

// Await keeps what the approval of a build of iid took, to give it back when the host does not bring that
// build up (Settle). An approval of another build over it takes nothing more, and what the first one took is
// kept.
func (h *Holder) Await(ctx context.Context, q *db.Queries, iid string, e *Eviction) error {
	if from := e.From(); from == "" || from == iid {
		return nil
	}
	return settings.Set(ctx, settings.New(q), awaitedKey, &awaited{IID: iid, Taken: *e})
}

// forget drops what Await kept: the bot moved on, or the build is up.
func forget(ctx context.Context, set *settings.Settings) error {
	kept, _, err := settings.Get[*awaited](ctx, set, awaitedKey)
	if err != nil || kept == nil {
		return err
	}
	return settings.Set[*awaited](ctx, set, awaitedKey, nil)
}

// Look has Follow look at the bot soon.
func (h *Holder) Look() {
	select {
	case h.looks <- struct{}{}:
	default: // it has a word it has not come to yet
	}
}

// Follow runs Settle now, after each Look and once in a while, until ctx ends, and calls changed when a
// grant is another one by it.
func (h *Holder) Follow(ctx context.Context, grants *v3store.Grants, changed func()) {
	every := time.NewTicker(settleEvery)
	defer every.Stop()
	for {
		done, err := h.Settle(ctx, grants)
		if err != nil && ctx.Err() == nil {
			h.d.Log.Warn("addons v3: whose the bot is now is not settled", "err", err)
		}
		if done {
			changed()
		}
		select {
		case <-ctx.Done():
			return
		case <-h.looks:
		case <-every.C:
		}
	}
}

// Settle is SettleIn in a transaction of its own, with what follows it outside the database.
func (h *Holder) Settle(ctx context.Context, grants *v3store.Grants) (changed bool, err error) {
	inTime, cancel := context.WithTimeout(ctx, settleTime)
	defer cancel()
	var from string
	err = h.d.Store.Tx(inTime, func(q *db.Queries) error {
		err := q.LockAddonInstalling(inTime)
		if err == nil {
			from, changed, err = h.SettleIn(inTime, q, grants, 0)
		}
		return err
	})
	if err != nil || !changed {
		return false, err
	}
	err = h.Moved(ctx, from)
	grants.AfterChange()
	return true, err
}

// SettleIn brings the bot in line with the installations, under the lock of the installations, by the admin
// by, 0 the panel itself. What a build that did not come up took goes back, a holder without bot:holder holds
// the bot no more, and the official bot another addon took the bot from has a free one again. from is who
// lost the bot, for Moved; changed: a grant or the holder is another one.
func (h *Holder) SettleIn(ctx context.Context, q *db.Queries, grants *v3store.Grants, by int64) (from string, changed bool, err error) {
	undone, err := h.undoFailed(ctx, q, grants, by)
	if err != nil {
		return "", false, err
	}
	slot, err := Slot(ctx, settings.New(q))
	if err != nil {
		return "", false, err
	}
	if slot != "" {
		if lost, err := h.lostScope(ctx, q, grants, slot); err != nil || !lost {
			return "", undone, err
		}
		if _, err := q.TakeAddonChats(ctx, slot); err != nil { // they went with the scope
			return "", false, fmt.Errorf("holder: the chats of %q: %w", slot, err)
		}
		if err := h.Release(ctx, q, slot); err != nil {
			return "", false, err
		}
	}
	returned, err := h.bringBack(ctx, q, grants, by)
	return slot, undone || slot != "" || returned, err
}

// undoFailed gives back what was taken for an awaited build the host did not bring up. The addon of a new
// installation has no other build, so it is left stopped without the bot.
func (h *Holder) undoFailed(ctx context.Context, q *db.Queries, grants *v3store.Grants, by int64) (bool, error) {
	set := settings.New(q)
	kept, _, err := settings.Get[*awaited](ctx, set, awaitedKey)
	if err != nil || kept == nil {
		return false, err
	}
	card, err := grants.Card(ctx, q, kept.IID)
	if errors.Is(err, v3auth.ErrNotFound) {
		return false, forget(ctx, set)
	}
	if err != nil {
		return false, err
	}
	inst := card.Install
	switch {
	case inst.Next.HoldsBot(): // the host has not told of the update yet
		return false, nil
	case !inst.Grant.HoldsBot(): // the update was given up
	case !gaveUpByHost(inst):
		if inst.State == v3auth.InstallRunning || inst.State == v3auth.InstallPendingConsent {
			return false, forget(ctx, set)
		}
		return false, nil
	default:
		if _, err := grants.DropHolder(ctx, q, kept.Taken.From(), by); err != nil {
			return false, err
		}
	}
	h.d.Log.Warn("addons v3: the build that took the bot did not start, and the bot goes back", "addon", kept.IID, "to", kept.Taken.From())
	return true, h.Undo(ctx, q, grants, kept.IID, &kept.Taken, by)
}

// lostScope: slot, whom the updates go to, is an installation without bot:holder. An addon of protocol 2
// holds the bot by a grant of its own.
func (h *Holder) lostScope(ctx context.Context, q *db.Queries, grants *v3store.Grants, slot string) (bool, error) {
	card, err := grants.Card(ctx, q, slot)
	if errors.Is(err, v3auth.ErrNotFound) {
		return false, nil
	}
	if err != nil || card.Install.Grant.HoldsBot() || card.Install.Next.HoldsBot() {
		return false, err
	}
	old, err := heldOld(ctx, q, slot)
	return !old, err
}

// bringBack gives the bot to the official one another addon took it from, whoever has it now, with no more
// than it held: false when the panel is not to do it (AutoBotKey), or that one cannot have the bot now.
func (h *Holder) bringBack(ctx context.Context, q *db.Queries, grants *v3store.Grants, by int64) (bool, error) {
	auto, err := Auto(ctx, q)
	if err != nil || !auto {
		return false, err
	}
	former, err := h.Former(ctx, q)
	if err != nil || former.Official == nil {
		return false, err
	}
	official := former.Official.IID
	change, err := h.officialReturn(ctx, q, grants, *former.Official)
	if err != nil || change == nil {
		return false, err
	}
	// One the host stopped, as it may have for the want of the bot, starts again. The host hears of it as of
	// any change of a grant (Grants.AfterChange).
	var runs *v3auth.StateError
	var suspended *v3auth.SuspendedError
	switch _, err := grants.Start(ctx, q, official, by); {
	case errors.As(err, &suspended):
		return false, nil
	case err != nil && !errors.As(err, &runs):
		return false, err
	}
	change.By = by
	_, err = h.Hand(ctx, q, grants, official, *change)
	return err == nil, err
}

// gaveUpByHost: the host did not bring the build of inst up, or gave it up for its crashes.
func gaveUpByHost(inst v3auth.Install) bool {
	reason := v3auth.StopReason(inst.StateReason)
	return inst.State == v3auth.InstallCrashloop ||
		inst.State == v3auth.InstallStopped && (reason == v3auth.StopStartFailed || reason == v3auth.StopHostRefused)
}
