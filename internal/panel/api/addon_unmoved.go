package api

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3migrate"
	"mikan/internal/panel/store/db"
)

// The addons of v1 and v2 without a version of v3 among the installations (spec §11.4, §16.8): stopped for
// good, or not moved for a reason. They have no grant, nothing of them runs, and the admin can but remove
// them or install a version of v3.

// degradedAdoption is the reason of AddonInstallBrief.Degraded for an addon the move did not bring over. It
// is of no health: the installation does not exist yet.
const degradedAdoption = "adoption_failed"

// AddonMoveFailure is why an addon of v1 or v2 did not go over to v3.
type AddonMoveFailure struct {
	Code string     `json:"code"`
	Text AddonWords `json:"text"`
}

// unmovedAddons are the cards of the addons without a version of v3, of iid alone when it is not "".
func (h *handlers) unmovedAddons(ctx context.Context, iid string) ([]AddonInstallBrief, error) {
	if h.d.AddonMove == nil {
		return nil, nil
	}
	list, err := h.d.AddonMove.Unmoved(ctx, iid)
	if err != nil {
		return nil, err
	}
	out := make([]AddonInstallBrief, 0, len(list))
	for _, u := range list {
		out = append(out, unmovedBrief(u))
	}
	return out, nil
}

func unmovedBrief(u v3migrate.Unmoved) AddonInstallBrief {
	i := u.Install
	b := AddonInstallBrief{IID: i.Iid, Ref: i.Ref, Version: i.Version, Tier: i.Tier, SourceKind: i.SourceKind, Source: i.SourceTitle, PublisherFP: i.PublisherFp,
		Protocol: int(i.Protocol), State: i.State, StateReason: i.StateReason, Degraded: []string{}, UpdatedAt: time.Unix(i.UpdatedAt, 0).UTC()}
	if u.Code != "" {
		b.State, b.Degraded = string(v3auth.InstallDegraded), []string{degradedAdoption}
		b.MoveFailure = &AddonMoveFailure{Code: u.Code, Text: *moveCodeText(u.Code)}
	}
	return b
}

// unmovedAddon is the card of iid, false when it is no addon without a version of v3.
func (h *handlers) unmovedAddon(ctx context.Context, iid string) (AddonInstallView, bool, error) {
	if h.d.AddonMove == nil {
		return AddonInstallView{}, false, nil
	}
	list, err := h.d.AddonMove.Unmoved(ctx, iid)
	if err != nil || len(list) == 0 {
		return AddonInstallView{}, false, err
	}
	bytes, err := h.d.AddonMove.KVBytes(ctx, iid)
	if err != nil {
		return AddonInstallView{}, false, err
	}
	return AddonInstallView{AddonInstallBrief: unmovedBrief(list[0]), CreatedAt: time.Unix(list[0].Install.CreatedAt, 0).UTC(), KeptBytes: &bytes}, true, nil
}

// withUnmoved puts the cards of unmoved among installs, all by iid.
func withUnmoved(installs, unmoved []AddonInstallBrief) []AddonInstallBrief {
	return slices.SortedFunc(slices.Values(append(installs, unmoved...)), func(a, b AddonInstallBrief) int { return cmp.Compare(a.IID, b.IID) })
}

// removeUnmoved removes the addon iid that has no version of v3. Its container is gone since the update, or
// goes once the host reads the mark of the move, so nobody is asked to stop it.
func (h *handlers) removeUnmoved(ctx context.Context, iid string) (*addonActionOutput, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), haltTimeout)
	defer cancel()
	var from string
	err := h.d.Store.Tx(ctx, func(q *db.Queries) error {
		by := sessionOf(ctx).AdminID
		var err error
		from, err = h.giveUpBot(ctx, q, iid, true, by, func() error { return h.d.AddonMove.Remove(ctx, q, iid, by) })
		return err
	})
	if err != nil {
		return nil, answerRefusal(err)
	}
	out := &addonActionOutput{Body: AddonActionResult{State: string(v3auth.InstallRemoved), Warnings: []string{}}}
	if from != "" {
		h.botMoved(ctx, from)
		h.grantChanged() // the official bot may have the bot again
		out.Body.Warnings = append(out.Body.Warnings, warnBotHolder)
	}
	return out, nil
}

// isUnmoved: iid is no installation of v3 but may be an addon of before it.
func (h *handlers) isUnmoved(ctx context.Context, iid string) (bool, error) {
	if h.d.AddonMove == nil {
		return false, nil
	}
	_, err := h.d.AddonGrants.Card(ctx, h.d.Store.Q, iid)
	if errors.Is(err, v3auth.ErrNotFound) {
		return true, nil
	}
	return false, err
}
