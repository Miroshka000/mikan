package spec

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// The paths of contributes the check goes by itself.
const (
	hooksPath     = "hooks"
	holderPath    = "bot.holder"
	linksPath     = "bot.links"
	paymentPath   = "payment"
	subscribePath = "events.subscribe"
)

// The events of other addons, x.<ns>.<name>.<type>, and the scope that reads them (§7.4).
const (
	foreignEvents      = "x."
	foreignEventsScope = "events.x:read"
)

// contributions takes what the manifest contributes by its paths, and the hosts of bot.links and
// of a payment adapter (§8.3, §8.14).
func (c *manifestCheck) contributions() *InstallError {
	for _, path := range c.m.Contributes.Unsupported {
		c.unsupported = append(c.unsupported, Inactive{Point: path, Reason: InactiveUnsupported})
	}
	c.asked.Contributes = slices.Clone(c.m.Contributes.Paths)
	if slices.Contains(c.asked.Contributes, holderPath) && !asksScope(c.asked, holderScope) {
		return invalid("/contributes/bot/holder", "the holder of the bot needs the scope %s", holderScope)
	}
	var e *InstallError
	if bot := c.m.Contributes.Bot; bot != nil {
		if c.asked.LinkHosts, e = hostNames("/contributes/bot/links", bot.Links, manifest.NormalizeHost); e != nil {
			return e
		}
	}
	if pay := c.m.Contributes.Payment; pay != nil {
		c.asked.Payment.Capabilities = slices.Clone(pay.Capabilities)
		if c.asked.Payment.API, e = hostNames("/contributes/payment/api_hosts", pay.APIHosts, reachableHost); e != nil {
			return e
		}
		// A buyer may be led to Telegram: a provider's checkout may be a bot.
		c.asked.Payment.Checkout, e = hostNames("/contributes/payment/checkout_hosts", pay.CheckoutHosts, manifest.NormalizeHost)
	}
	return e
}

// subscription takes the events the addon subscribes to (§7.1), each with the scope that reads
// it, and keeps in events those the panel delivers now.
func (c *manifestCheck) subscription() *InstallError {
	if c.m.Contributes.Events == nil {
		return nil
	}
	for i, name := range c.m.Contributes.Events.Subscribe {
		scope, err := c.subscribedScope(name)
		if err != nil {
			return invalid(fmt.Sprintf("/contributes/events/subscribe/%d", i), "%v", err)
		}
		if EventTypes[name].Phase <= OpenPhase && scopeOpen(Scopes[scope]) {
			c.events = append(c.events, name)
		}
	}
	return nil
}

// subscribedScope is the scope of the manifest that reads an event of the subscription.
func (c *manifestCheck) subscribedScope(name string) (string, error) {
	if rest, foreign := strings.CutPrefix(name, foreignEvents); foreign {
		parts := strings.SplitN(rest, ".", 3) // ns, name, and a type or *
		if len(parts) < 3 {
			return "", errors.New("name the addon: x.<ns>.<name>.<type>, or x.<ns>.<name>.* for all of its events")
		}
		ref := parts[0] + "/" + parts[1]
		if !slices.ContainsFunc(c.asked.Permissions, func(p Permission) bool {
			return p.Scope == foreignEventsScope && slices.Contains(p.Refs, ref)
		}) {
			return "", fmt.Errorf("the events of %s need the scope %s with %s in its refs", ref, foreignEventsScope, ref)
		}
		return foreignEventsScope, nil
	}
	t, ok := EventTypes[name]
	switch {
	case !ok:
		return "", fmt.Errorf("the panel has no event %s to subscribe to", name)
	case !asksScope(c.asked, t.Scope):
		return "", fmt.Errorf("%s needs the scope %s", name, t.Scope)
	}
	return t.Scope, nil
}
