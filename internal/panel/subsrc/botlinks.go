package subsrc

import (
	"context"
	"errors"
	"slices"
	"time"

	"mikan/internal/panel/subpage"
)

// What a message of the bot holds in place of an addon's placeholders (addons/bot/values.Links).

// happAppID is Happ among the built-in apps of the page.
const happAppID = "happ"

// happLinksTimeout bounds the wait for Happ's service over all the links of one message; past
// it the panel makes the rest itself (HappLinks.Link).
const happLinksTimeout = 5 * time.Second

// errNoSubBase: a link was asked for on a panel without an address for subscriptions.
var errNoSubBase = errors.New("subscription: the panel has no address for subscriptions")

// HappLinks are the links that open Happ with the subscriptions of tokens, by token: the crypt
// ones when the panel makes them, otherwise those that add the address as it is.
func (h *Handler) HappLinks(ctx context.Context, tokens []string) (map[string]string, error) {
	cfg, err := h.cfg(ctx)
	if err != nil {
		return nil, err
	}
	if cfg.SubBase == "" {
		return nil, errNoSubBase
	}
	apps := subpage.ImportApps(subpage.PageApps{}, nil) // every one, whatever a page hides
	i := slices.IndexFunc(apps, func(a subpage.ImportApp) bool { return a.ID == happAppID })
	if i < 0 {
		return nil, errors.New("subscription: Happ is not among the built-in apps")
	}
	ctx, cancel := context.WithTimeout(ctx, happLinksTimeout)
	defer cancel()
	out := make(map[string]string, len(tokens))
	for _, token := range tokens {
		link, err := h.happLink(ctx, cfg, token)
		if err != nil {
			return nil, err
		}
		if link == "" {
			link = subpage.ImportLink(apps[i], cfg.SubBase+"/"+token, cfg.Brand)
		}
		out[token] = link
	}
	return out, nil
}

// ImportAddress is the page that opens app with the subscription of token (importApp), whose
// group is group (domain.UserGroup). address is "" when that page would not open: apps are then
// the ids of those it opens for.
func (h *Handler) ImportAddress(ctx context.Context, token string, group int64, app string) (address string, apps []string, err error) {
	cfg, err := h.cfg(ctx)
	if err != nil {
		return "", nil, err
	}
	if cfg.SubBase == "" {
		return "", nil, errNoSubBase
	}
	for _, a := range h.importApps(ctx, cfg.forGroup(group).Config) {
		if a.ID == app {
			return cfg.SubBase + "/" + token + "?" + importParam + "=" + app, nil, nil
		}
		apps = append(apps, a.ID)
	}
	return "", apps, nil
}
