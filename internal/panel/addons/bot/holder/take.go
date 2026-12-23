package holder

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/audit"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

// The bot changes hands in one transaction, which the caller opens and holds under the lock of the
// installations (LockAddonInstalling): Evict takes it from whoever has it, an approval or Hand gives the
// new holder its scopes, and Take turns the updates to it. Outside the database Moved follows once it
// commits, and Undo is of the transaction that takes all of it back.

const (
	// formerKey is the setting with the Former.
	formerKey = "addons.bot_former"
	// movedTime bounds what follows a change of the holder, the calls to Telegram among it.
	movedTime = 5 * time.Second
	// permBot is the permission of protocol 2 to hold the bot.
	permBot = "bot"
)

// Former is who held the bot before the holder of now.
type Former struct {
	IID string `json:"iid,omitempty"`
	// Official is the official bot another addon took the bot from: it gets the bot back once that one
	// is stopped or removed (GiveUp). nil: none did.
	Official *OfficialRights `json:"official,omitempty"`
}

// OfficialRights are what the official bot may be given back without the admin's word: what it held.
type OfficialRights struct {
	IID    string           `json:"iid"`
	Rights v3auth.BotRights `json:"rights"`
}

// Eviction is what Evict took, for Undo.
type Eviction struct {
	Slot   string // who the updates went to, "" nobody
	Auto   bool   // Auto as it was, which the official bot turns on (Take)
	Former Former
	Lost   *v3store.LostHolder
}

// From is who the bot was taken from, "" nobody.
func (e *Eviction) From() string {
	if e.Lost != nil {
		return e.Lost.IID
	}
	return e.Slot
}

// Former is who held the bot before, by q.
func (h *Holder) Former(ctx context.Context, q *db.Queries) (Former, error) {
	f, _, err := settings.Get[Former](ctx, settings.New(q), formerKey)
	return f, err
}

// Auto: the official bot gets the bot back by itself while nobody holds it (AutoBotKey).
func Auto(ctx context.Context, q *db.Queries) (bool, error) {
	auto, set, err := settings.Get[bool](ctx, settings.New(q), AutoBotKey)
	return auto || !set, err
}

// HeldBesides is the addon besides the installation iid that holds the bot, of protocol 2 as well; ""
// none.
func (h *Holder) HeldBesides(ctx context.Context, q *db.Queries, iid string) (string, error) {
	held, err := v3store.BotHolderBesides(ctx, q, iid)
	if err != nil || held != "" {
		return held, err
	}
	slot, err := Slot(ctx, settings.New(q))
	if err != nil || slot == "" || slot == iid {
		return "", err
	}
	if held, err := heldOld(ctx, q, slot); err != nil || !held {
		return "", err
	}
	return slot, nil
}

// HeldNow is the addon the bot's updates go to, of either protocol, "" nobody.
func (h *Holder) HeldNow(ctx context.Context, q *db.Queries) (string, error) {
	slot, err := Slot(ctx, settings.New(q))
	if err != nil || slot == "" {
		return "", err
	}
	_, err = v3store.NewBotUpdates(q).Holder(ctx, slot, "")
	held := err == nil
	if errors.Is(err, v3auth.ErrNotFound) {
		held, err = heldOld(ctx, q, slot)
	}
	if err != nil || !held {
		return "", err
	}
	return slot, nil
}

// heldOld: id is an addon of protocol 2 that may hold the bot.
func heldOld(ctx context.Context, q *db.Queries, id string) (bool, error) {
	perms, _, err := addons.LoadGrant(ctx, q, id)
	if errors.Is(err, addons.ErrNoGrant) { // removed since, or an installation that gave the scope up
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("holder: the grant of %q: %w", id, err)
	}
	return addons.HasPerm(perms, permBot), nil
}

// Evict takes the bot from the installation besides iid that has it, for iid by the word of the admin by
// (v3store.Grants.DropHolder). What the official bot held is kept for its return.
func (h *Holder) Evict(ctx context.Context, q *db.Queries, grants *v3store.Grants, iid string, by int64) (*Eviction, error) {
	set := settings.New(q)
	slot, err := Slot(ctx, set)
	if err != nil {
		return nil, err
	}
	e := &Eviction{Slot: slot}
	if e.Former, err = h.Former(ctx, q); err != nil {
		return nil, err
	}
	if e.Auto, err = Auto(ctx, q); err != nil {
		return nil, err
	}
	if e.Lost, err = grants.DropHolder(ctx, q, iid, by); err != nil {
		return nil, err
	}
	if e.Lost == nil || e.Lost.Tier != addonauth.TierOfficial {
		return e, nil
	}
	former := e.Former
	former.Official = &OfficialRights{IID: e.Lost.IID, Rights: e.Lost.Rights}
	return e, settings.Set(ctx, set, formerKey, former)
}

// Take turns the bot's updates to the installation iid, whose grant has bot:holder by now, by the word of
// the admin by, 0 the panel itself, and gives who had them, "" nobody. What waits for that one goes: the
// new holder gets the updates that come from now on. It is refused with holder_taken while the grant of
// another installation has the bot, and with v3auth.ErrNotFound when that of iid does not. An addon of
// protocol 2 loses the bot without a word: whether it may, the caller asks (HeldBesides).
func (h *Holder) Take(ctx context.Context, q *db.Queries, iid string, by int64) (prev string, err error) {
	switch held, err := v3store.BotHolderBesides(ctx, q, iid); {
	case err != nil:
		return "", err
	case held != "":
		return "", v3store.HolderTaken(held)
	}
	taker, err := v3store.NewBotUpdates(q).Holder(ctx, iid, "")
	if err != nil {
		return "", err
	}
	set := settings.New(q)
	if prev, err = Slot(ctx, set); err != nil {
		return "", err
	}
	if taker.Tier == addonauth.TierOfficial {
		// The admin has the official bot again, so it is the panel's to bring back again.
		if err := settings.Set(ctx, set, AutoBotKey, true); err != nil {
			return "", err
		}
	}
	if prev == iid {
		return prev, nil
	}
	if err := h.pass(ctx, q, prev, iid, taker.Tier == addonauth.TierOfficial); err != nil {
		return "", err
	}
	err = audit.Write(ctx, q, h.d.Now(), audit.Entry{AdminID: by, Action: "addon.bot_taken", TargetType: "addon", TargetID: iid, Details: map[string]any{"from": prev}})
	return prev, err
}

// Release leaves the bot without a holder when iid has it: the updates wait for the official bot. What
// iid had of the bot goes.
func (h *Holder) Release(ctx context.Context, q *db.Queries, iid string) error {
	slot, err := Slot(ctx, settings.New(q))
	if err != nil || slot != iid || iid == "" {
		return err
	}
	return h.pass(ctx, q, iid, "", false)
}

// pass turns the updates from the addon prev to the addon to, either "" for nobody. official: to is the
// official bot, which waits for its return no more.
func (h *Holder) pass(ctx context.Context, q *db.Queries, prev, to string, official bool) error {
	set := settings.New(q)
	if err := forget(ctx, set); err != nil {
		return err
	}
	former, err := h.Former(ctx, q)
	if err != nil {
		return err
	}
	if prev != "" {
		former.IID = prev
		if err := v3store.DropBotUse(ctx, q, prev); err != nil {
			return err
		}
	}
	if official {
		former.Official = nil
	}
	if err := settings.Set(ctx, set, formerKey, former); err != nil {
		return err
	}
	return settings.Set(ctx, set, SlotKey, to)
}

// Hand gives the bot to the installation iid by the change c of its grant (v3auth.GrantTerms.TakeHolder),
// whoever has it, and tells who had.
func (h *Holder) Hand(ctx context.Context, q *db.Queries, grants *v3store.Grants, iid string, c v3auth.Change) (from string, err error) {
	e, err := h.Evict(ctx, q, grants, iid, c.By)
	if err != nil {
		return "", err
	}
	if err := grants.TakeHolder(ctx, q, iid, c); err != nil {
		return "", err
	}
	if _, err = h.Take(ctx, q, iid, c.By); err != nil || e.From() == iid {
		return "", err
	}
	return e.From(), nil
}

// Undo takes back what Evict and Take did for iid, which does not run: the bot goes back to whoever had
// it, unless that one or the bot moved on since. The updates that came for either are gone. The official bot
// that cannot have it so gets it later (Settle), and one that was stopped since gives it up.
func (h *Holder) Undo(ctx context.Context, q *db.Queries, grants *v3store.Grants, iid string, e *Eviction, by int64) error {
	set := settings.New(q)
	slot, err := Slot(ctx, set)
	if err != nil || slot != iid || slot == e.Slot {
		return err
	}
	if err := forget(ctx, set); err != nil {
		return err
	}
	to, former := e.Slot, e.Former
	if e.Lost != nil {
		returned, err := grants.ReturnHolder(ctx, q, e.Lost, by)
		if err != nil {
			return err
		}
		if !returned && to == e.Lost.IID {
			to = ""
		}
		if !returned && e.Lost.Tier == addonauth.TierOfficial {
			former.Official = &OfficialRights{IID: e.Lost.IID, Rights: e.Lost.Rights}
		}
		if returned {
			if err := h.revive(ctx, q, grants, e.Lost, by); err != nil {
				return err
			}
		}
	}
	if err := v3store.DropBotUse(ctx, q, iid); err != nil {
		return err
	}
	if err := settings.Set(ctx, set, formerKey, former); err != nil {
		return err
	}
	if !e.Auto { // Take alone turns it on, and the admin may have turned it off since
		if err := settings.Set(ctx, set, AutoBotKey, false); err != nil {
			return err
		}
	}
	if err := settings.Set(ctx, set, SlotKey, to); err != nil {
		return err
	}
	return h.stoppedSince(ctx, q, grants, to, by)
}

// stoppedSince has iid, which has the bot again by Undo, give it up when the admin has stopped it meanwhile:
// the bot was another one's then, and that stop gave up nothing. A suspended one keeps the bot, and one the
// host gave up is started again (revive).
func (h *Holder) stoppedSince(ctx context.Context, q *db.Queries, grants *v3store.Grants, iid string, by int64) error {
	card, err := grants.Card(ctx, q, iid)
	if errors.Is(err, v3auth.ErrNotFound) { // nobody, or an addon of protocol 2
		return nil
	}
	if err != nil {
		return err
	}
	inst := card.Install
	if inst.State != v3auth.InstallStopped || gaveUpByHost(inst.State, inst.StateReason) {
		return nil
	}
	_, err = h.GiveUp(ctx, q, grants, iid, false, by)
	return err
}

// GiveUp follows a stop or, when removed, a removal of the installation iid by the admin by, in its
// transaction: when it held the bot, the official bot another addon had taken it from gets it back, with no
// more than it held. from is iid when the bot is its no more. A stopped one keeps the bot while the panel
// is not to bring the official one back (AutoBotKey), and gets it by its next start otherwise (Reclaim).
// An official bot that cannot have it now gets it once it can (Settle).
func (h *Holder) GiveUp(ctx context.Context, q *db.Queries, grants *v3store.Grants, iid string, removed bool, by int64) (from string, err error) {
	slot, err := Slot(ctx, settings.New(q))
	if err != nil {
		return "", err
	}
	former, err := h.Former(ctx, q)
	if err != nil {
		return "", err
	}
	if removed {
		if err := h.dismiss(ctx, q, iid, slot, former); err != nil {
			return "", err
		}
	}
	if slot != iid {
		return "", nil
	}
	auto, err := Auto(ctx, q)
	if err != nil || !auto && !removed {
		return "", err
	}
	returned, err := h.bringBack(ctx, q, grants, iid, by)
	if err != nil || returned {
		return iid, err
	}
	return iid, h.Release(ctx, q, iid)
}

// OfficialReturns: the official bot answers in the bot again as soon as iid, which holds it, is stopped or
// removed. GiveUp gives it the bot, or the panel installs it anew where it is not installed
// (app/botaddon.go).
func (h *Holder) OfficialReturns(ctx context.Context, q *db.Queries, grants *v3store.Grants, former Former, iid string) (bool, error) {
	auto, err := Auto(ctx, q)
	if err != nil || !auto {
		return false, err
	}
	change, err := h.officialReturn(ctx, q, grants, former, iid)
	if err != nil || change != nil {
		return err == nil, err
	}
	installed, err := q.AddonIIDInstalled(ctx, addons.OfficialBotID)
	if err != nil {
		return false, fmt.Errorf("holder: whether the official bot is installed: %w", err)
	}
	return !installed, nil
}

// dismiss has the panel bring the official bot back by itself no more, once the admin removed it: iid,
// while the bot is slot's or it waited for its return.
func (h *Holder) dismiss(ctx context.Context, q *db.Queries, iid, slot string, former Former) error {
	if slot != iid && (former.Official == nil || former.Official.IID != iid) {
		return nil
	}
	row, err := q.GetAddonInstallRow(ctx, iid)
	if err != nil {
		return fmt.Errorf("holder: the removed %q: %w", iid, err)
	}
	if addonauth.Tier(row.Tier) != addonauth.TierOfficial {
		return nil
	}
	return settings.Set(ctx, settings.New(q), AutoBotKey, false)
}

// officialReturn is the change that gives the official bot what it held once iid no longer has it, nil when
// it cannot have it now: nobody took the bot from it, it is not there, the admin stopped or suspended it, it
// waits for an update, or its manifest no longer asks to hold the bot.
func (h *Holder) officialReturn(ctx context.Context, q *db.Queries, grants *v3store.Grants, former Former, iid string) (*v3auth.Change, error) {
	if former.Official == nil || former.Official.IID == iid {
		return nil, nil
	}
	was := *former.Official
	card, err := grants.Card(ctx, q, was.IID)
	if errors.Is(err, v3auth.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	inst := card.Install
	if inst.Tier != addonauth.TierOfficial || inst.Grant == nil || !MayHold(inst.State) && !gaveUpByHost(inst.State, inst.StateReason) || inst.Next.Waits() {
		return nil, nil
	}
	terms, err := v3auth.TermsOf(inst, card.Current.Manifest, time.Time{})
	if err != nil {
		return nil, err
	}
	edited, err := terms.TakeHolder(was.Rights)
	if err != nil {
		// Follow asks again and again.
		h.d.Log.Debug("addons v3: the official bot does not get the bot back", "addon", was.IID, "err", err)
		return nil, nil
	}
	return &edited.Change, nil
}

// MayHold: an installation in state answers in the bot once it has it.
func MayHold(state v3auth.InstallState) bool {
	return slices.Contains([]v3auth.InstallState{v3auth.InstallRunning, v3auth.InstallInstalling, v3auth.InstallPendingConsent}, state)
}

// Reclaim gives the bot to iid, which starts again in q by the word of the admin by, when its grant holds
// the bot and nobody has it.
func (h *Holder) Reclaim(ctx context.Context, q *db.Queries, inst v3auth.Install, by int64) error {
	if !inst.Grant.HoldsBot() && !comesWithBot(inst) {
		return nil
	}
	slot, err := Slot(ctx, settings.New(q))
	if err != nil || slot != "" {
		return err
	}
	_, err = h.Take(ctx, q, inst.IID, by)
	return err
}

// Moved follows a committed change of the holder: the calls of from, the holder before, end, and its
// commands and menu button come off the bot. An error is of what is left of it: the bot is the new
// holder's all the same. "" for from does nothing.
func (h *Holder) Moved(ctx context.Context, from string) error {
	if from == "" {
		return nil
	}
	h.calls.end(from, refuse(addonauth.CodeScopeDenied))
	// The change stands, whatever became of the request that made it.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), movedTime)
	defer cancel()
	return errors.Join(h.takeRest(ctx, from), h.takeOff(ctx))
}

// takeRest ends what from got of the bot while the change was on its way: an update kept for it, or handed
// out with an interaction, by a transaction the change did not see.
func (h *Holder) takeRest(ctx context.Context, from string) error {
	slot, err := Slot(ctx, h.d.Settings)
	if err != nil || slot == from {
		return err
	}
	return v3store.DropBotUse(ctx, h.d.Store.Q, from)
}

// takeOff takes the face of the former holder off the bot. An addon of protocol 2 left none in Face, so the
// commands of every language and the menu button are reset whatever is noted.
func (h *Holder) takeOff(ctx context.Context) error {
	if h.d.Client == nil {
		return nil
	}
	face, err := h.Face(ctx)
	if err != nil {
		return err
	}
	bot := h.d.Client()
	if bot == nil { // the bot is off, and shows nobody anything
		return nil
	}
	languages := face.Languages
	if !slices.Contains(languages, "") {
		languages = append([]string{""}, languages...)
	}
	var failed error
	var off []string
	for _, lang := range languages {
		if err := bot.DeleteCommands(ctx, lang); err != nil {
			failed = errors.Join(failed, fmt.Errorf("the commands for %q: %w", lang, err))
			continue
		}
		off = append(off, lang)
	}
	button := bot.ResetMenuButton(ctx)
	if button != nil {
		failed = errors.Join(failed, fmt.Errorf("the menu button: %w", button))
	}
	return errors.Join(failed, h.NoteFace(ctx, func(f *Face) {
		for _, lang := range off {
			f.SetCommands(lang, false)
		}
		if button == nil {
			f.SetMenuButton("")
		}
	}))
}
