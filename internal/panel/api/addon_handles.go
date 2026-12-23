package api

import (
	"context"
	"slices"
	"strconv"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
)

// What an addon gets in place of a Telegram account and a device's HWID: the handles of its own
// installation (spec §4.7, §9.4). A page asks for all of its own at once.

// linkOperation is the operation that shows what is behind a subscription's link: a permission that
// opens it for a subscription is one of users.link:read that covers it.
const linkOperation = "user-sub-preview"

// accountsOfUsers are the handles of the accounts the subscriptions of ids are linked to, by the
// subscription; nil for anyone but an addon.
func (h *handlers) accountsOfUsers(ctx context.Context, ids []int64) (map[int64]string, error) {
	if _, addon := v3auth.PrincipalOf(ctx); !addon || len(ids) == 0 {
		return nil, nil
	}
	links, err := h.d.Store.Q.TgLinksOfUsers(ctx, ids)
	if err != nil {
		return nil, err
	}
	tgIDs := make([]int64, len(links))
	for i, l := range links {
		tgIDs[i] = l.TgID
	}
	handles, err := h.accountHandles(ctx, tgIDs)
	if err != nil {
		return nil, err
	}
	accounts := make(map[int64]string, len(links))
	for _, l := range links {
		accounts[l.UserID] = handles[l.TgID]
	}
	return accounts, nil
}

// accountHandles are the handles of the Telegram accounts tgIDs, by the account; nil for anyone but
// an addon. 0 is no account.
func (h *handlers) accountHandles(ctx context.Context, tgIDs []int64) (map[int64]string, error) {
	p, addon := v3auth.PrincipalOf(ctx)
	if !addon {
		return nil, nil
	}
	return h.d.AddonGate.Handles.Of(ctx, p.IID, slices.DeleteFunc(tgIDs, func(id int64) bool { return id == 0 }))
}

// shownHWIDs is what ctx's caller sees of each of hwids: an addon its installation's handle of the
// device, anyone else the HWID itself.
func (h *handlers) shownHWIDs(ctx context.Context, hwids []string) (map[string]string, error) {
	if p, addon := v3auth.PrincipalOf(ctx); addon {
		return h.d.AddonGate.Handles.Devices(ctx, p.IID, hwids)
	}
	shown := make(map[string]string, len(hwids))
	for _, hwid := range hwids {
		shown[hwid] = hwid
	}
	return shown, nil
}

// addonOpensLink: p's users.link:read covers the subscription userID. It is asked beside the decision
// on the call itself, whose scope is another one.
func (h *handlers) addonOpensLink(ctx context.Context, p v3auth.Principal, userID int64) (bool, error) {
	if !addonGranted(p, scopeUsersLink) {
		return false, nil
	}
	match, err := h.d.AddonGate.Objects.Match(ctx, p, v3auth.ObjectQuery{Scope: scopeUsersLink,
		Ref: addonauth.ObjectRef{Resource: v3auth.ResourceUser}, ID: strconv.FormatInt(userID, 10)})
	if err != nil {
		return false, err
	}
	return addonauth.Decide(addonauth.Request{Operation: linkOperation, Tier: p.Tier, DevMode: p.DevMode, Grant: p.Grant, Object: &match}).Allowed, nil
}
