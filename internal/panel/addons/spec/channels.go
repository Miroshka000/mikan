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
	// ChannelAlerts are the addon's alerts, which the panel also delivers to the admin's alert
	// channels: a chat, a group with a topic, a Discord webhook (§8.8).
	ChannelAlerts ChannelKind = "alerts"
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

// scopeFlow is what a scope does with data: whether it hands the addon data a pair shows, and
// the kind of channel the scope is by itself, "" for none.
type scopeFlow struct {
	reads bool
	out   ChannelKind
}

// The flows most scopes have.
var (
	flowRead     = scopeFlow{reads: true}
	flowChange   = scopeFlow{out: ChannelWrites}
	flowMessages = scopeFlow{out: ChannelMessages}
	// flowReadChange reads the objects it changes: its own change is no way out of its read.
	flowReadChange = scopeFlow{reads: true, out: ChannelWrites}
)

// scopeFlows place every scope whose name does not end in :read, which hands the addon data
// and is no channel. A test holds this table to Scopes, so a new scope waits for its author, and
// another to the operations of the contract: what changes something by them has a channel here
// (ScopeMutates).
var scopeFlows = map[string]scopeFlow{
	// Changes seen outside the panel (§4.2) whose operations answer the addon nothing, or that
	// have no operation yet. An operation of one that answers data (an object, an image, a
	// text) fails TestAddonAnswersReadByTheirScope (api) until the scope moves to the reads below.
	"users.fields:write": flowChange, "users:delete": flowChange,
	"accounts:identity": flowChange,
	"balance:credit":    flowChange,
	"transform:policy":  flowChange, "transform:servers": flowChange, "node:protocol": flowChange, "node.data:write": flowChange,
	// A scope that answers with the object it changed reads it: the projection opens its public
	// fields under any scope (v3auth.Projector). update-user answers with the subscription,
	// create-group with the group; traffic-control:write and pages:write also read what they
	// change by their GETs. Of an account accounts:act and accounts:link answer little: which
	// subscription or device it was, and whether a campaign counted. billing:invoice answers with the
	// invoice, the top-up or the subscription it made. users:annotate reads back what the addon put itself.
	"users:write": flowReadChange, "users:create": flowReadChange, "users:grant": flowReadChange,
	"users:moderate": flowReadChange, "catalog:write": flowReadChange, "promo:write": flowReadChange,
	"campaigns:write": flowReadChange, "inbounds:write": flowReadChange, "traffic-control:write": flowReadChange,
	"pages:write": flowReadChange, "org:write": flowReadChange, "accounts:act": flowReadChange, "accounts:link": flowReadChange,
	"billing:invoice": flowReadChange, "users:annotate": flowReadChange,
	// The bot's messages; the holder also gets private messages and presses (§8.2), and bot:chats reads
	// the names of the chats granted to the addon (§8.9).
	"bot:send": flowMessages, "bot:chats": {reads: true, out: ChannelMessages}, "bot:broadcast": flowMessages,
	holderScope: {reads: true, out: ChannelMessages},
	// Data with no channel of its own: the bot's notices (§7.5), the subscription links in the
	// texts notify.channel delivers (§8.8), the subscription a format renders, the results of
	// node checks without addresses, the input of a hook that may only deny (§7.6).
	noticesScope: flowRead, "notify:credentials": flowRead, "transform:format": flowRead, "nodes.check:run": flowRead,
	"hooks:before.trial": flowRead, "hooks:before.free_plan": flowRead, "hooks:before.device.bind": flowRead,
	"hooks:before.user.remove": flowRead, "hooks:before.tariff.switch": flowRead,
	// Reads of what they change: a hook whose decision may patch a discount, tags or annotations
	// (points.yaml hooks.before); the events of the orders billing:checkout makes with its label.
	"hooks:before.invoice": flowReadChange, "hooks:before.promo.resolve": flowReadChange,
	"hooks:before.user.create": flowReadChange, "billing:checkout": flowReadChange,
	// The admin's alert channels (§8.8).
	"alerts:send": {out: ChannelAlerts},
	// Neither: series are the addon's own storage, and egress through a node goes only to the
	// hosts of egress (§8.12), which are channels themselves.
	"storage:series": {}, "net:via_node": {},
}

// flowOf is what a scope does with data: a read's by its name, any other scope's by scopeFlows.
func flowOf(scope string) scopeFlow {
	if strings.HasSuffix(scope, ":read") {
		return flowRead
	}
	return scopeFlows[scope]
}

// ScopeReads says whether a scope hands the addon data, which the consent window pairs with
// every way out of the grant (§4.2, И6).
func ScopeReads(scope string) bool {
	return flowOf(scope).reads
}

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
// messages and their links, contributions, then the scopes that are channels by themselves.
// perms are the grant's permissions with the selectors they count as (K2), so a channel of
// messages goes to whom the scope reaches. A scope the tier holds only without output
// channels is none itself (§7.6).
func channels(g Grant, perms []AssessedPermission, tier Tier, devMode bool) []Channel {
	var out channelList
	out.addEgress(g)
	out.addMessages(g, perms)
	out.addLinks(g)
	for _, path := range g.Contributes {
		if c, ok := contributionChannel(path); ok && c.Kind != ChannelMessages {
			out.add(c)
		}
	}
	for _, ap := range perms {
		kind := flowOf(ap.Scope).out
		if kind != "" && kind != ChannelMessages && !noOutputChannels(Scopes[ap.Scope], tier, devMode) {
			out.add(Channel{Kind: kind, Target: ap.Scope})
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
func (l *channelList) addMessages(g Grant, perms []AssessedPermission) {
	for _, ap := range perms {
		if flowOf(ap.Scope).out != ChannelMessages {
			continue
		}
		c := Channel{Kind: ChannelMessages, Target: ap.Scope}
		if len(Scopes[ap.Scope].Objects) > 1 {
			c.Objects = ap.Objects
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

// channelNames lists channels for an error.
func channelNames(cs []Channel) string {
	names := make([]string, len(cs))
	for i, c := range cs {
		names[i] = c.String()
	}
	return strings.Join(names, ", ")
}
