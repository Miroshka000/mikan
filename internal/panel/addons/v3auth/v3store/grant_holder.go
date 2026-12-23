package v3store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

// The bot has one holder (§8.2, Р37), so bot:holder changes hands in one transaction: DropHolder takes it
// from the installation that has it, with what goes with the bot, and an approval or TakeHolder gives it to
// another one. The caller holds the lock of the installations (LockAddonInstalling) from before it looked
// at who holds the bot, and which installation the updates go to is bot/holder's to set (holder.Take).

// LostHolder is an installation that lost the bot, with what gives it back (ReturnHolder). It is kept as
// JSON while the build that got the bot has not come up (holder.Await).
type LostHolder struct {
	IID  string
	Tier addonauth.Tier
	// Rights are the scopes of the bot it held.
	Rights v3auth.BotRights

	State  v3auth.InstallState
	Reason string
	Rev    int64                // of its slots without the bot
	Before []v3auth.GrantRecord // the slots it held the bot in
	Chats  []db.AddonChatGrant
}

// BotHolderBesides is the installation besides iid whose grant has bot:holder, suspended or not; "" none.
func BotHolderBesides(ctx context.Context, q *db.Queries, iid string) (string, error) {
	held, err := q.AddonHolderBesides(ctx, db.AddonHolderBesidesParams{Iid: iid, Scope: v3auth.ScopeBotHolder})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("v3store: who holds the bot: %w", err)
	}
	return held, nil
}

// DropHolder takes the bot from the installation besides iid that has it, for iid by the word of the admin
// by: bot:holder, bot:notices and bot:chats leave both slots of its grant, the chats granted to it go, its
// interactions and open questions end, and so does what it knew by the bot. All else it holds stays, and it
// runs on. One that does not work without the bot waits for the admin (pending_consent). nil: no other has
// the bot.
func (s *Grants) DropHolder(ctx context.Context, q *db.Queries, iid string, by int64) (*LostHolder, error) {
	prev, err := BotHolderBesides(ctx, q, iid)
	if err != nil || prev == "" {
		return nil, err
	}
	inst, slots, err := lockLive(ctx, q, prev)
	if err != nil {
		return nil, err
	}
	now := s.now()
	lost := &LostHolder{IID: prev, Tier: inst.Tier, State: inst.State, Reason: inst.StateReason, Rev: slots.nextRev()}
	for _, g := range slots.held() {
		if g.HoldsBot() {
			if err := lost.take(ctx, q, inst, g, now); err != nil {
				return nil, err
			}
		}
	}
	if lost.Chats, err = q.TakeAddonChats(ctx, prev); err != nil {
		return nil, fmt.Errorf("v3store: take the chats of %q: %w", prev, err)
	}
	if err := DropBotUse(ctx, q, prev); err != nil {
		return nil, err
	}
	state := inst.State
	if worksWith(state) && slots.current != nil {
		if state, err = stateWithoutBot(ctx, q, prev, state, slots.current.WithoutBot(), now); err != nil {
			return nil, err
		}
	}
	return lost, writeAudit(ctx, q, now, by, "addon.holder_lost", prev,
		map[string]any{"to": iid, "rev": lost.Rev, "chats": len(lost.Chats), "state": state})
}

// take takes the scopes of the bot out of the slot g of inst, which held them.
func (l *LostHolder) take(ctx context.Context, q *db.Queries, inst v3auth.Install, g *v3auth.GrantRecord, now time.Time) error {
	if l.Rights == nil {
		l.Rights = g.BotRights()
	}
	l.Before = append(l.Before, *g)
	without := g.WithoutBot()
	if err := leaveDevMode(ctx, q, inst, &without, now); err != nil {
		return err
	}
	return setScopes(ctx, q, l.IID, without, l.Rev, sql.NullInt64{}, sql.NullInt64{})
}

// stateWithoutBot is the state iid goes on in with the grant g: it waits for the admin when it does not
// work without the bot.
func stateWithoutBot(ctx context.Context, q *db.Queries, iid string, state v3auth.InstallState, g v3auth.GrantRecord, now time.Time) (v3auth.InstallState, error) {
	waits, err := lacksBot(ctx, q, iid, g)
	if err != nil || !waits {
		return state, err
	}
	return v3auth.InstallPendingConsent, setState(ctx, q, iid, v3auth.InstallPendingConsent, "", now)
}

// upWithoutBot is inst, whose build came up by its handshake. One that lost the bot while it was not to run,
// and does not work without it, waits for the admin (DropHolder).
func upWithoutBot(ctx context.Context, q *db.Queries, inst v3auth.Install, now time.Time) (v3auth.Install, error) {
	if inst.Grant.HoldsBot() || !slices.Contains(inst.Grant.DeniedOptional, v3auth.ScopeBotHolder) {
		return inst, nil
	}
	state, err := stateWithoutBot(ctx, q, inst.IID, inst.State, *inst.Grant, now)
	inst.State = state
	return inst, err
}

// worksWith: an installation in state is to run, so it can come to wait for the admin's consent.
func worksWith(state v3auth.InstallState) bool {
	return state == v3auth.InstallRunning || state == v3auth.InstallInstalling
}

func lacksBot(ctx context.Context, q *db.Queries, iid string, g v3auth.GrantRecord) (bool, error) {
	body, err := q.GetAddonGrantManifest(ctx, g.ManifestSHA256)
	if err != nil {
		return false, fmt.Errorf("v3store: the manifest of the %s grant of %q: %w", g.Slot, iid, err)
	}
	return g.LacksBot(iid, body)
}

// DropBotUse ends what iid does and knows by holding the bot: its interactions with the questions it asked,
// the updates that wait for it and the messages it could name. An addon of protocol 2 has updates alone.
func DropBotUse(ctx context.Context, q *db.Queries, iid string) error {
	if _, err := q.DeleteAddonInteractions(ctx, iid); err != nil {
		return fmt.Errorf("v3store: drop the interactions of %q: %w", iid, err)
	}
	if err := q.DropAddonBotUse(ctx, iid); err != nil {
		return fmt.Errorf("v3store: drop what %q had of the bot: %w", iid, err)
	}
	return nil
}

// TakeHolder raises the grant in force of iid by c (v3auth.GrantTerms.TakeHolder), which gives it the bot;
// a c that changes nothing is of a grant that has it. An installation that waited for this consent alone
// runs again. It is refused with holder_taken while another installation has the bot (DropHolder).
func (s *Grants) TakeHolder(ctx context.Context, q *db.Queries, iid string, c v3auth.Change) error {
	switch prev, err := BotHolderBesides(ctx, q, iid); {
	case err != nil:
		return err
	case prev != "":
		return HolderTaken(prev)
	}
	if len(c.Told) > 0 {
		if _, err := s.Raise(ctx, q, iid, c); err != nil {
			return err
		}
	}
	inst, slots, err := lockGranted(ctx, q, iid)
	if err != nil || inst.State != v3auth.InstallPendingConsent {
		return err
	}
	if waits, err := lacksBot(ctx, q, iid, *slots.current); err != nil || waits {
		return err
	}
	return setState(ctx, q, iid, v3auth.InstallRunning, "", s.now())
}

// HolderTaken refuses the bot to an installation while held, another one, holds it.
func HolderTaken(held string) error {
	return &spec.InstallError{Code: string(addonauth.CodeHolderTaken), Value: held, Reason: held + " holds the bot"}
}

// ReturnHolder gives back what DropHolder took, as the installation that got the bot for it does not run:
// the scopes of each slot that is as DropHolder left it, the chats and the state. One the host has stopped
// since is stopped still: to start it is the caller's. What it knew by the bot is gone for good. false: the
// installation was removed or its grant changed since, or yet another has the bot.
func (s *Grants) ReturnHolder(ctx context.Context, q *db.Queries, lost *LostHolder, by int64) (bool, error) {
	if held, err := BotHolderBesides(ctx, q, lost.IID); err != nil || held != "" {
		return false, err
	}
	inst, slots, err := lockLive(ctx, q, lost.IID)
	if errors.Is(err, v3auth.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if over, err := s.lostDevMode(ctx, q, lost); err != nil || over {
		return false, err
	}
	now, rev := s.now(), slots.nextRev()
	if returned, err := lost.giveBack(ctx, q, slots, rev); err != nil || !returned {
		return false, err
	}
	if inst.State == v3auth.InstallPendingConsent && lost.State != inst.State {
		state, reason := lost.State, lost.Reason
		if !worksWith(state) { // it was started since, and came up without the bot
			state, reason = v3auth.InstallRunning, ""
		}
		if err := setState(ctx, q, lost.IID, state, reason, now); err != nil {
			return false, err
		}
	}
	if err := lost.giveBackChats(ctx, q); err != nil {
		return false, err
	}
	return true, writeAudit(ctx, q, now, by, "addon.holder_returned", lost.IID, map[string]any{"rev": rev})
}

// lostDevMode: lost held the bot by a developer mode its admin has ended since, which nothing brings back.
func (s *Grants) lostDevMode(ctx context.Context, q *db.Queries, lost *LostHolder) (bool, error) {
	for _, before := range lost.Before {
		if before.DevUntil.IsZero() {
			continue
		}
		until, err := s.DevModeUntil(ctx, q, before.ApprovedBy)
		if err != nil || before.DevUntil.After(until) {
			return true, err
		}
	}
	return false, nil
}

// giveBack gives the scopes back to each of slots that is as take left it, under rev. false: none is.
func (l *LostHolder) giveBack(ctx context.Context, q *db.Queries, slots grantSlots, rev int64) (returned bool, err error) {
	for _, held := range slots.held() {
		for _, before := range l.Before {
			switch same, err := leftOf(before, *held); {
			case err != nil:
				return false, err
			case !same:
				continue
			}
			before.Slot = held.Slot // an update that came up since is the build in force
			if err := setScopes(ctx, q, l.IID, before, rev, sql.NullInt64{}, sql.NullInt64{}); err != nil {
				return false, err
			}
			returned = true
			break
		}
	}
	return returned, nil
}

// leftOf: held is what take left of before: the same consent to the same build, with all but the bot. Its
// rev does not tell, as a build the host did not bring up takes a new one with the grant as it was
// (StartFailed).
func leftOf(before, held v3auth.GrantRecord) (bool, error) {
	left := before.WithoutBot()
	if held.ManifestSHA256 != left.ManifestSHA256 || held.ConsentSHA256 != left.ConsentSHA256 ||
		contactsWindow(held.ContactsWindowDays) != contactsWindow(left.ContactsWindowDays) ||
		!slices.Equal(held.DeniedOptional, left.DeniedOptional) || !slices.Equal(held.Events, left.Events) {
		return false, nil
	}
	leftPerms, leftSegments, err := scopeDocs(left)
	if err != nil {
		return false, err
	}
	perms, segments, err := scopeDocs(held)
	return perms == leftPerms && segments == leftSegments, err
}

func (l *LostHolder) giveBackChats(ctx context.Context, q *db.Queries) error {
	for _, c := range l.Chats {
		if c.RevokedAt.Valid { // the panel had closed it: the list alone showed it
			continue
		}
		if err := q.PutAddonChatGrant(ctx, db.PutAddonChatGrantParams{Iid: c.Iid, ChatID: c.ChatID, ThreadID: c.ThreadID, Type: c.Type, Title: c.Title,
			Username: c.Username, Members: c.Members, GrantedBy: c.GrantedBy, GrantedAt: c.GrantedAt}); err != nil {
			return fmt.Errorf("v3store: give a chat back to %q: %w", l.IID, err)
		}
	}
	return nil
}
