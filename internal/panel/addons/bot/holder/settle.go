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
		if err := h.takeRights(ctx, q, grants, slot, by); err != nil {
			return "", false, err
		}
		if err := h.Release(ctx, q, slot); err != nil {
			return "", false, err
		}
	}
	returned, err := h.bringBack(ctx, q, grants, slot, by)
	return slot, undone || slot != "" || returned, err
}

// undoFailed gives back what was taken for an awaited build that will not run: the host did not bring it up,
// or it was revoked or its developer mode ended before it did. The addon of a new installation has no other
// build, so it is left as it is without the bot.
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
	holds := inst.Grant.HoldsBot()
	switch {
	case comesWithBot(inst): // the host has not told of the update yet
		return false, nil
	case holds && (inst.State == v3auth.InstallRunning || inst.State == v3auth.InstallPendingConsent):
		return false, forget(ctx, set)
	case holds && inst.Grant.Waits() && !gaveUpByHost(inst.State, inst.StateReason):
		return false, nil
	case holds || inst.Next.HoldsBot(): // without either the host gave the update up, and its slot is gone
		if _, err := grants.DropHolder(ctx, q, kept.Taken.From(), by); err != nil {
			return false, err
		}
	}
	h.d.Log.Warn("addons v3: the build that took the bot does not run, and the bot goes back", "addon", kept.IID, "to", kept.Taken.From())
	return true, h.Undo(ctx, q, grants, kept.IID, &kept.Taken, by)
}

// lostScope: slot, whom the updates go to, is an installation without bot:holder. An addon of protocol 2
// holds the bot by a grant of its own.
func (h *Holder) lostScope(ctx context.Context, q *db.Queries, grants *v3store.Grants, slot string) (bool, error) {
	card, err := grants.Card(ctx, q, slot)
	if errors.Is(err, v3auth.ErrNotFound) {
		return false, nil
	}
	if err != nil || card.Install.Grant.HoldsBot() || comesWithBot(card.Install) {
		return false, err
	}
	old, err := heldOld(ctx, q, slot)
	return !old, err
}

// takeRights takes what is left of the bot from slot, whose build in force does not hold it: the scopes of an
// update that will not take over, and the chats.
func (h *Holder) takeRights(ctx context.Context, q *db.Queries, grants *v3store.Grants, slot string, by int64) error {
	held, err := v3store.BotHolderBesides(ctx, q, "")
	if err != nil {
		return err
	}
	if held == slot {
		_, err := grants.DropHolder(ctx, q, "", by) // the chats go too
		return err
	}
	if _, err := q.TakeAddonChats(ctx, slot); err != nil {
		return fmt.Errorf("holder: the chats of %q: %w", slot, err)
	}
	return nil
}

// bringBack gives the bot to the official one another addon took it from, once iid, who has it now, no longer
// does, "" nobody. It gets no more than it held. false: the panel is not to do it (AutoBotKey), or the
// official one cannot have the bot now.
func (h *Holder) bringBack(ctx context.Context, q *db.Queries, grants *v3store.Grants, iid string, by int64) (bool, error) {
	auto, err := Auto(ctx, q)
	if err != nil || !auto {
		return false, err
	}
	former, err := h.Former(ctx, q)
	if err != nil {
		return false, err
	}
	change, err := h.officialReturn(ctx, q, grants, former, iid)
	if err != nil || change == nil {
		return false, err
	}
	official := former.Official.IID
	if runs, err := startAgain(ctx, q, grants, official, by); err != nil || !runs {
		return false, err
	}
	change.By = by
	_, err = h.Hand(ctx, q, grants, official, *change)
	return err == nil, err
}

// revive starts lost, which has the bot again, when the host has stopped it since it lost the bot.
func (h *Holder) revive(ctx context.Context, q *db.Queries, grants *v3store.Grants, lost *v3store.LostHolder, by int64) error {
	if gaveUpByHost(lost.State, lost.Reason) {
		return nil // it did not run with the bot either
	}
	card, err := grants.Card(ctx, q, lost.IID)
	if err != nil || !gaveUpByHost(card.Install.State, card.Install.StateReason) {
		return err
	}
	_, err = startAgain(ctx, q, grants, lost.IID, by)
	return err
}

// startAgain starts iid again if it is stopped, as the host may have stopped it for the want of the bot. The
// host hears of it as of any change of a grant (Grants.AfterChange). false: iid is suspended.
func startAgain(ctx context.Context, q *db.Queries, grants *v3store.Grants, iid string, by int64) (bool, error) {
	var runs *v3auth.StateError
	var suspended *v3auth.SuspendedError
	switch _, err := grants.Start(ctx, q, iid, by); {
	case errors.As(err, &suspended):
		return false, nil
	case err != nil && !errors.As(err, &runs):
		return false, err
	}
	return true, nil
}

// comesWithBot: an update of inst that holds the bot is still to take over. One that was revoked, or whose
// developer mode ended, is not (v3auth.GrantRecord.Waits).
func comesWithBot(inst v3auth.Install) bool { return inst.Next.Waits() && inst.Next.HoldsBot() }

// gaveUpByHost: an installation in state for reason is one whose build the host did not bring up, or gave
// up for its crashes.
func gaveUpByHost(state v3auth.InstallState, reason string) bool {
	why := v3auth.StopReason(reason)
	return state == v3auth.InstallCrashloop || state == v3auth.InstallStopped && (why == v3auth.StopStartFailed || why == v3auth.StopHostRefused)
}
