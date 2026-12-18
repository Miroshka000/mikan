package spec

import (
	"slices"
	"strings"
)

// ChannelKind is a kind of way data leaves the panel (§4.2).
type ChannelKind string

const (
	// ChannelEgress is a host the addon connects to: of egress, of a payment adapter's
	// api_hosts or one the admin entered in a settings field with x-mikan-egress.
	ChannelEgress ChannelKind = "egress"
	// ChannelSettingsEgress stands for the hosts of settings fields with x-mikan-egress until
	// the admin enters one.
	ChannelSettingsEgress ChannelKind = "settings_egress"
	// ChannelLinks is a host a link in the bot's messages leads to (bot.links, x-mikan-links)
	// or a payment adapter's checkout host, where the panel sends a buyer.
	ChannelLinks ChannelKind = "links"
	// ChannelSettingsLinks stands for the hosts of settings fields with x-mikan-links.
	ChannelSettingsLinks ChannelKind = "settings_links"
	// ChannelMessages are the bot's messages: by a scope, or the bot router's replies.
	ChannelMessages ChannelKind = "messages"
	// ChannelNotify is the delivery of notify.channel: the addon gets the recipient and the text.
	ChannelNotify ChannelKind = "notify"
	// ChannelRoutes are the public routes on the addons domain.
	ChannelRoutes ChannelKind = "routes"
	// ChannelEvents are the x.* events the addon publishes for other addons.
	ChannelEvents ChannelKind = "events"
	// ChannelFrames are the addon's frames: admin pages and slots, the Mini App. A frame can
	// leave its page, and CSP does not close WebRTC and DNS (§8.6).
	ChannelFrames ChannelKind = "frames"
	// ChannelWrites is a scope that changes data, which shows outside the panel in more ways
	// than can be listed: the name of a subscription in its headers, a price, a promo code.
	ChannelWrites ChannelKind = "writes"
	// ChannelContribution is a contribution of no other kind.
	ChannelContribution ChannelKind = "contribution"
)

// RouterTarget is the target of the bot router's replies (§8.1): bot.commands, bot.menu,
// bot.deeplinks, bot.callbacks and bot.input answer through it.
const RouterTarget = "bot.router"

// Scopes the channels and the pairs name by themselves.
const (
	holderScope  = "bot:holder"
	noticesScope = "bot:notices"
)

// Channel is one way out of the panel: its kind and the host, scope or path it goes by.
// Objects is who a scope's messages go to, when the scope has a choice of selectors.
type Channel struct {
	Kind    ChannelKind
	Target  string
	Objects Selector
}

// String is the channel as an error names it.
func (c Channel) String() string {
	if c.Target == "" {
		return string(c.Kind)
	}
	return string(c.Kind) + " " + c.Target
}

// messageScopes are the scopes that send the bot's messages: to the subject or contacts,
// to granted chats, a panel broadcast, the holder's private chats.
var messageScopes = []string{"bot:send", "bot:chats", "bot:broadcast", holderScope}

// contributionChannels place every path of contributes: its channel, or none for one that
// carries nothing out by itself. The holder writes as its scope does and the router's points
// all reply; the bundle is the pages'. Links count with a way to send them and a payment
// adapter's hosts by Payment; hooks, jobs and subscribed events carry nothing out, and their
// scopes say what they do. A test holds this table to Contributions.
var contributionChannels = map[string]Channel{
	"bot.holder":        {Kind: ChannelMessages, Target: holderScope},
	"bot.commands":      {Kind: ChannelMessages, Target: RouterTarget},
	"bot.menu":          {Kind: ChannelMessages, Target: RouterTarget},
	"bot.deeplinks":     {Kind: ChannelMessages, Target: RouterTarget},
	"bot.callbacks":     {Kind: ChannelMessages, Target: RouterTarget},
	"bot.input":         {Kind: ChannelMessages, Target: RouterTarget},
	"notify.channels":   {Kind: ChannelNotify, Target: "notify.channels"},
	"routes":            {Kind: ChannelRoutes, Target: "routes"},
	"events.publish":    {Kind: ChannelEvents, Target: "events.publish"},
	"ui.pages":          {Kind: ChannelFrames, Target: "ui.pages"},
	"ui.bundle":         {Kind: ChannelFrames, Target: "ui.pages"},
	"ui.slots":          {Kind: ChannelFrames, Target: "ui.slots"},
	"bot.miniapp":       {Kind: ChannelFrames, Target: "bot.miniapp"},
	"identity":          {Kind: ChannelContribution, Target: "identity"},
	"transform.policy":  {Kind: ChannelContribution, Target: "transform.policy"},
	"transform.servers": {Kind: ChannelContribution, Target: "transform.servers"},
	"transform.formats": {Kind: ChannelContribution, Target: "transform.formats"},
	"node.protocol":     {Kind: ChannelContribution, Target: "node.protocol"},
	"node.data":         {Kind: ChannelContribution, Target: "node.data"},
	"bot.links":         {}, "payment": {}, "hooks": {}, "jobs": {}, "events.subscribe": {},
}

// channels lists the ways data leaves the panel under the grant (§4.2), each once: hosts,
// messages and their links, contributions, then the scopes that change data. A scope the
// tier holds only without output channels is none itself (§7.6).
func channels(g Grant, tier Tier, devMode bool) []Channel {
	var out channelList
	out.addEgress(g)
	out.addMessages(g)
	out.addLinks(g)
	for _, path := range g.Contributes {
		if c, ok := contributionChannel(path); ok && c.Kind != ChannelMessages {
			out.add(c)
		}
	}
	for _, p := range g.Permissions {
		if writes(p.Scope) && !noOutputChannels(Scopes[p.Scope], tier, devMode) {
			out.add(Channel{Kind: ChannelWrites, Target: p.Scope})
		}
	}
	return out
}

// channelList keeps channels in order, each once.
type channelList []Channel

func (l *channelList) add(c Channel) {
	if !slices.Contains(*l, c) {
		*l = append(*l, c)
	}
}

func (l *channelList) addEgress(g Grant) {
	for _, r := range g.Egress {
		l.add(Channel{Kind: ChannelEgress, Target: r.Host})
	}
	for _, h := range g.Payment.API {
		l.add(Channel{Kind: ChannelEgress, Target: h})
	}
	if slices.Contains(g.SettingsExtensions, ExtensionEgress) {
		l.add(Channel{Kind: ChannelSettingsEgress})
	}
}

// addMessages adds the scopes that send messages, then the contributions that do.
func (l *channelList) addMessages(g Grant) {
	for _, p := range g.Permissions {
		if !slices.Contains(messageScopes, p.Scope) {
			continue
		}
		c := Channel{Kind: ChannelMessages, Target: p.Scope}
		if s := Scopes[p.Scope]; len(s.Objects) > 1 {
			c.Objects = objectsOf(s, p)
		}
		l.add(c)
	}
	for _, path := range g.Contributes {
		if c, ok := contributionChannel(path); ok && c.Kind == ChannelMessages {
			l.add(c)
		}
	}
}

// addLinks adds the hosts links may lead to. Those of bot.links and settings fields lead out
// only along with a way to send them (§8.3); a payment adapter's checkout hosts are where the
// panel itself sends a buyer.
func (l *channelList) addLinks(g Grant) {
	sends := slices.ContainsFunc(*l, func(c Channel) bool { return c.Kind == ChannelMessages })
	if sends {
		for _, h := range g.LinkHosts {
			l.add(Channel{Kind: ChannelLinks, Target: h})
		}
	}
	for _, h := range g.Payment.Checkout {
		l.add(Channel{Kind: ChannelLinks, Target: h})
	}
	if sends && slices.Contains(g.SettingsExtensions, ExtensionLinks) {
		l.add(Channel{Kind: ChannelSettingsLinks})
	}
}

// contributionChannel is the channel of a path of contributes, false for a quiet one. A path
// the table does not know is not quiet: it is a contribution of its own.
func contributionChannel(path string) (Channel, bool) {
	c, known := contributionChannels[path]
	if !known {
		return Channel{Kind: ChannelContribution, Target: path}, true
	}
	return c, c.Kind != ""
}

// reads says whether a scope hands the addon data a pair shows: a read, the holder's private
// messages and the bot's notices, or the input of a hook (§7.5, §7.6, §8.2).
func reads(scope string) bool {
	return strings.HasSuffix(scope, ":read") || strings.HasPrefix(scope, "hooks:") ||
		scope == holderScope || scope == noticesScope
}

// writes says whether a scope changes data rather than reads it or sends messages.
func writes(scope string) bool {
	return !strings.HasSuffix(scope, ":read") && scope != noticesScope && !slices.Contains(messageScopes, scope)
}

// channelNames lists channels for an error.
func channelNames(cs []Channel) string {
	names := make([]string, len(cs))
	for i, c := range cs {
		names[i] = c.String()
	}
	return strings.Join(names, ", ")
}
