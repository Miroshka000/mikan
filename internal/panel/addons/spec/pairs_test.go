package spec

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

func assess(t *testing.T, g Grant, tier Tier) Assessment {
	t.Helper()
	a, err := Assess(g, tier, false)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// §4.2: users:read{all, pii} and users:write{all} without egress. The name of a subscription
// is seen outside the panel, so the write is the way out the pair shows.
func TestPairsOfTheK1Example(t *testing.T) {
	g := Grant{Permissions: []Permission{
		{Scope: "users:read", Objects: SelectorAll, Fields: []FieldClass{FieldPii}},
		{Scope: "users:write", Objects: SelectorAll}}}
	got := Pairs(assess(t, g, TierCommunity), nil)
	want := []Pair{{Scope: "users:read", Objects: SelectorAll, Fields: []FieldClass{FieldPii},
		To: []Channel{{Kind: ChannelWrites, Target: "users:write"}}}}
	if !slices.EqualFunc(got, want, equalPair) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

// A change answers its addon with the object it changed: update-user with the card of the
// subscription. The scope reads that card, so it pairs with the grant's ways out (И6), its own
// change aside.
func TestPairsOfAWriteScopesAnswer(t *testing.T) {
	g := Grant{Permissions: []Permission{{Scope: "users:write", Objects: SelectorAll}},
		Egress: []EgressRule{{Host: "api.acme.dev"}}}
	want := []Pair{{Scope: "users:write", Objects: SelectorAll, To: []Channel{{Kind: ChannelEgress, Target: "api.acme.dev"}}}}
	if got := Pairs(assess(t, g, TierCommunity), nil); !slices.EqualFunc(got, want, equalPair) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

// By an event a change answers nothing of the object, so it reads nothing to pair (§4.1, И5); the
// change is a way out of the other reads all the same.
func TestAChangeByAnEventHasNoPair(t *testing.T) {
	g := Grant{Permissions: []Permission{{Scope: "users:grant", Objects: SelectorEvent}, {Scope: "users:read", Objects: SelectorOwn}},
		Egress: []EgressRule{{Host: "api.acme.dev"}}}
	want := []Pair{{Scope: "users:read", Objects: SelectorOwn,
		To: []Channel{{Kind: ChannelEgress, Target: "api.acme.dev"}, {Kind: ChannelWrites, Target: "users:grant"}}}}
	if got := Pairs(assess(t, g, TierCommunity), nil); !slices.EqualFunc(got, want, equalPair) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

// The §3.1 example as the release of v3 installs it: the reads go to the egress host, the
// admin page's frame and the days the add-on grants; the grant answers with the subscription it
// credited, which goes the same ways but its own change. Links of bot.links lead nowhere while
// no way to send a message is granted (§8.3).
func TestPairsOfTheReferralsExample(t *testing.T) {
	out := []Channel{{Kind: ChannelEgress, Target: "api.acme.dev"}, {Kind: ChannelFrames, Target: "ui.pages"}}
	to := append(slices.Clone(out), Channel{Kind: ChannelWrites, Target: "users:grant"})
	want := []Pair{
		{Scope: "users:read", Objects: SelectorSubject, To: to},
		{Scope: "users:grant", Objects: SelectorContacts, To: out},
		{Scope: "events.payments:read", Objects: SelectorContacts, To: to},
	}
	if got := Pairs(assess(t, referralsGrant(), TierCommunity), nil); !slices.EqualFunc(got, want, equalPair) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

// A grant with nothing that leaves the panel has no pairs.
func TestPairsWithoutChannels(t *testing.T) {
	g := Grant{Permissions: []Permission{{Scope: "users:read", Objects: SelectorAll, Fields: []FieldClass{FieldPii}}},
		Contributes: []string{"events.subscribe", "jobs", "hooks"}, SettingsExtensions: []string{"x-mikan-class"}}
	if got := Pairs(assess(t, g, TierOfficial), nil); len(got) != 0 {
		t.Errorf("pairs %+v", got)
	}
}

// Pairs show the selector a permission counts as: a segment on tags the add-on writes is all (K2).
func TestPairsShowTheSelectorAsItCounts(t *testing.T) {
	g := Grant{Permissions: []Permission{
		{Scope: "users:read", Objects: SelectorSegment, Segment: Segment{Tags: []string{"vip"}}},
		{Scope: "users:write"}}}
	got := Pairs(assess(t, g, TierCommunity), nil)
	if len(got) != 1 || got[0].Objects != SelectorAll {
		t.Errorf("pairs %+v", got)
	}
}

// Every way out of §4.2 the grant has is a channel, once each.
func TestChannels(t *testing.T) {
	g := Grant{
		Permissions: []Permission{
			{Scope: "bot:send", Objects: SelectorContacts}, {Scope: "bot:holder"}, {Scope: "bot:chats"},
			{Scope: "catalog:write"}, {Scope: "users:read"}, {Scope: "bot:notices"}},
		Egress:             []EgressRule{{Host: "api.acme.dev", Ports: []int{443, 8443}}, {Host: "cdn.acme.dev"}},
		SettingsExtensions: []string{ExtensionEgress, ExtensionLinks},
		Contributes: []string{"bot.holder", "bot.commands", "bot.input", "bot.links", "notify.channels", "routes",
			"events.publish", "events.subscribe", "ui.pages", "ui.bundle", "ui.slots", "bot.miniapp", "jobs", "identity"},
		LinkHosts: []string{"acme.dev"},
		Payment:   PaymentAdapter{API: []string{"api.yookassa.ru"}, Checkout: []string{"yoomoney.ru"}},
	}
	want := []Channel{
		{Kind: ChannelEgress, Target: "api.acme.dev"}, {Kind: ChannelEgress, Target: "cdn.acme.dev"},
		{Kind: ChannelEgress, Target: "api.yookassa.ru"}, {Kind: ChannelSettingsEgress},
		{Kind: ChannelMessages, Target: "bot:send", Objects: SelectorContacts}, {Kind: ChannelMessages, Target: "bot:holder"},
		{Kind: ChannelMessages, Target: "bot:chats"}, {Kind: ChannelMessages, Target: RouterTarget},
		{Kind: ChannelLinks, Target: "acme.dev"}, {Kind: ChannelLinks, Target: "yoomoney.ru"}, {Kind: ChannelSettingsLinks},
		{Kind: ChannelNotify, Target: "notify.channels"}, {Kind: ChannelRoutes, Target: "routes"},
		{Kind: ChannelEvents, Target: "events.publish"}, {Kind: ChannelFrames, Target: "ui.pages"},
		{Kind: ChannelFrames, Target: "ui.slots"}, {Kind: ChannelFrames, Target: "bot.miniapp"},
		{Kind: ChannelContribution, Target: "identity"}, {Kind: ChannelWrites, Target: "catalog:write"},
	}
	if got := assess(t, g, TierOfficial).Channels; !slices.Equal(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
}

// Links lead out only with a way to send them: the holder, granted chats or bot:send (§8.3);
// a payment adapter's checkout hosts are where the panel sends a buyer, so they always count.
func TestLinksNeedAWayToSendThem(t *testing.T) {
	g := Grant{Permissions: []Permission{{Scope: "users:read"}}, Contributes: []string{"bot.links"},
		LinkHosts: []string{"acme.dev"}, SettingsExtensions: []string{ExtensionLinks}}
	if got := assess(t, g, TierCommunity).Channels; len(got) != 0 {
		t.Errorf("channels %v", got)
	}
	g.Permissions = append(g.Permissions, Permission{Scope: "bot:chats"})
	got := assess(t, g, TierCommunity).Channels
	if !slices.Contains(got, Channel{Kind: ChannelLinks, Target: "acme.dev"}) || !slices.Contains(got, Channel{Kind: ChannelSettingsLinks}) {
		t.Errorf("channels %v", got)
	}
}

// The hosts the admin entered in settings fields stand for the field's channel (§3.3, §4.8).
func TestPairsTakeTheSettingsHosts(t *testing.T) {
	g := Grant{Permissions: []Permission{{Scope: "users:read", Objects: SelectorContacts}, {Scope: "bot:chats"}},
		SettingsExtensions: []string{ExtensionEgress, ExtensionLinks}}
	a := assess(t, g, TierCommunity)
	hosts := []SettingsHost{
		{Extension: ExtensionEgress, Host: "crm.example.com"},
		{Extension: ExtensionLinks, Host: "shop.example.com"},
		{Extension: ExtensionEgress, Host: "crm.example.com"},
	}
	got := Pairs(a, hosts)
	want := []Channel{{Kind: ChannelEgress, Target: "crm.example.com"}, {Kind: ChannelMessages, Target: "bot:chats"},
		{Kind: ChannelLinks, Target: "shop.example.com"}}
	if len(got) != 2 || !slices.Equal(got[0].To, want) { // bot:chats reads the chats' names
		t.Errorf("pairs %+v", got)
	}
	unset := Pairs(a, nil)
	wantUnset := []Channel{{Kind: ChannelSettingsEgress}, {Kind: ChannelMessages, Target: "bot:chats"}, {Kind: ChannelSettingsLinks}}
	if len(unset) != 2 || !slices.Equal(unset[0].To, wantUnset) {
		t.Errorf("pairs before the admin set hosts %+v", unset)
	}
}

// What reads data: every read scope, the bot holder that gets private messages, the notices
// of the holder, the hooks that get their input, the subscription links in the texts of
// notifications, the subscription a format renders, the results of node checks, the events
// of the orders billing:checkout makes and the object a change answers with (§4.3, §7.5,
// §7.6, §8.2, §8.8). A change that answers nothing reads nothing.
func TestPairsReads(t *testing.T) {
	g := Grant{Permissions: []Permission{
		{Scope: "catalog:read"}, {Scope: "bot:holder"}, {Scope: "bot:notices"}, {Scope: "hooks:before.invoice"},
		{Scope: "hooks:before.trial"}, {Scope: "notify:credentials"}, {Scope: "transform:format"},
		{Scope: "nodes.check:run"}, {Scope: "billing:checkout"}, {Scope: "users:grant"},
		{Scope: "users:delete"}, {Scope: "alerts:send"}, {Scope: "storage:series"}, {Scope: "net:via_node"}}}
	var reads []string
	for _, p := range Pairs(assess(t, g, TierOfficial), nil) {
		reads = append(reads, p.Scope)
	}
	want := []string{"catalog:read", "bot:holder", "bot:notices", "hooks:before.invoice", "hooks:before.trial",
		"notify:credentials", "transform:format", "nodes.check:run", "billing:checkout", "users:grant"}
	if !slices.Equal(reads, want) {
		t.Errorf("reads %v, want %v", reads, want)
	}
}

// ScopeReads is what pairs go by: a read by its name, a hook's input, the object a change
// answers with; a change that answers nothing, a channel and the addon's own storage read
// nothing.
func TestScopeReads(t *testing.T) {
	for scope, want := range map[string]bool{
		"users:read": true, "hooks:before.invoice": true, "users:write": true, "org:write": true,
		"users:delete": false, "bot:send": false, "alerts:send": false, "storage:series": false,
	} {
		if got := ScopeReads(scope); got != want {
			t.Errorf("ScopeReads(%s) = %t, want %t", scope, got, want)
		}
	}
}

// notify:credentials hands the addon subscription links in the texts it delivers (§8.8): it is
// a read that pairs with the hosts the texts go to, not a channel that changes data.
func TestPairsOfSubscriptionLinksInNotifications(t *testing.T) {
	g := Grant{Permissions: []Permission{{Scope: "notify:credentials"}, {Scope: "catalog:read"}},
		Egress: []EgressRule{{Host: "smtp.acme.dev", Ports: []int{465}}}, Contributes: []string{"notify.channels"}}
	to := []Channel{{Kind: ChannelEgress, Target: "smtp.acme.dev"}, {Kind: ChannelNotify, Target: "notify.channels"}}
	want := []Pair{{Scope: "notify:credentials", To: to}, {Scope: "catalog:read", To: to}}
	if got := Pairs(assess(t, g, TierOfficial), nil); !slices.EqualFunc(got, want, equalPair) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

// A scope reads the objects it changes: the input of a hook is the subject its decision patches,
// so its own change is no way out of what it reads. Other channels are.
func TestAHookDoesNotPairWithItsOwnChange(t *testing.T) {
	alone := Grant{Permissions: []Permission{{Scope: "hooks:before.invoice"}}}
	a := assess(t, alone, TierOfficial)
	if want := []Channel{{Kind: ChannelWrites, Target: "hooks:before.invoice"}}; !slices.Equal(a.Channels, want) {
		t.Errorf("channels %v, want %v", a.Channels, want)
	}
	if got := Pairs(a, nil); len(got) != 0 {
		t.Errorf("pairs %+v", got)
	}
	withEgress := Grant{Permissions: []Permission{{Scope: "hooks:before.invoice"}}, Egress: []EgressRule{{Host: "api.acme.dev"}}}
	want := []Pair{{Scope: "hooks:before.invoice", To: []Channel{{Kind: ChannelEgress, Target: "api.acme.dev"}}}}
	if got := Pairs(assess(t, withEgress, TierOfficial), nil); !slices.EqualFunc(got, want, equalPair) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

// The holder writes to others than whose messages it reads, so its messages stay in its pair (§8.2).
func TestTheHolderPairsWithItsMessages(t *testing.T) {
	got := Pairs(assess(t, Grant{Permissions: []Permission{{Scope: "bot:holder"}}}, TierOfficial), nil)
	want := []Pair{{Scope: "bot:holder", Objects: SelectorBotContacts, To: []Channel{{Kind: ChannelMessages, Target: "bot:holder"}}}}
	if !slices.EqualFunc(got, want, equalPair) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

// A scope is a channel by what it does: a hook that may only deny changes nothing, a series is
// the addon's own storage, a node check reports without addresses, egress through a node goes
// to egress's hosts (§8.12); alerts reach the admin's alert channels (§8.8).
func TestScopesThatAreNoChannelOfTheirOwn(t *testing.T) {
	quiet := []string{"hooks:before.trial", "hooks:before.free_plan", "hooks:before.device.bind", "hooks:before.user.remove",
		"hooks:before.tariff.switch", "storage:series", "nodes.check:run", "net:via_node", "notify:credentials", "transform:format"}
	for _, scope := range quiet {
		if got := assess(t, Grant{Permissions: []Permission{{Scope: scope}}}, TierOfficial).Channels; len(got) != 0 {
			t.Errorf("%s: channels %v", scope, got)
		}
	}
	got := assess(t, Grant{Permissions: []Permission{{Scope: "alerts:send"}}}, TierOfficial).Channels
	if want := []Channel{{Kind: ChannelAlerts, Target: "alerts:send"}}; !slices.Equal(got, want) {
		t.Errorf("alerts:send: channels %v, want %v", got, want)
	}
}

// Every scope is placed on purpose: a read by its name, any other in scopeFlows. A new scope
// fails here until its author decides; a scope whose base class is personal data or
// credentials, and every hook, hands the addon data.
func TestEveryScopeHasAFlow(t *testing.T) {
	for _, name := range ScopeNames {
		_, placed := scopeFlows[name]
		if read := strings.HasSuffix(name, ":read"); read == placed {
			t.Errorf("%s: a read is placed by its name, any other scope in scopeFlows (placed: %t)", name, placed)
		}
		s := Scopes[name]
		if (s.BaseFields == FieldPii || s.BaseFields == FieldCredential || s.Resource == "hook") && !flowOf(name).reads {
			t.Errorf("%s hands the addon data, but does not read", name)
		}
	}
	for name := range scopeFlows {
		if _, ok := Scopes[name]; !ok {
			t.Errorf("scopeFlows: unknown scope %s", name)
		}
	}
}

// The channel of a scope's messages has the selector as the scope counts: a broadcast to a
// segment on tags the add-on writes goes to all (K2, §4.1).
func TestMessagesCountTheSelectorAsK2Does(t *testing.T) {
	g := Grant{Permissions: []Permission{{Scope: "users:read"}, {Scope: "users:write", Objects: SelectorOwn},
		{Scope: "bot:broadcast", Objects: SelectorSegment, Segment: Segment{Tags: []string{"vip"}}}}}
	got := assess(t, g, TierOfficial).Channels
	if want := (Channel{Kind: ChannelMessages, Target: "bot:broadcast", Objects: SelectorAll}); !slices.Contains(got, want) {
		t.Errorf("channels %v, want %v among them", got, want)
	}
}

// Every path of contributes is placed on purpose: a channel of some kind, or quiet. A new
// point fails here until its author decides.
func TestEveryContributionHasAChannelRule(t *testing.T) {
	for _, path := range slices.Sorted(maps.Keys(Contributions)) {
		if _, ok := contributionChannels[path]; !ok {
			t.Errorf("contributes %s: no channel rule", path)
		}
	}
}

// §7.6: the refusal names every channel the anti-fraud hook may not have, not the first.
func TestAssessNamesEveryOutputChannel(t *testing.T) {
	g := Grant{Permissions: []Permission{{Scope: "hooks:before.trial"}},
		Egress: []EgressRule{{Host: "api.example.com"}}, Contributes: []string{"hooks", "events.publish"}}
	_, err := Assess(g, TierCommunity, false)
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{"egress api.example.com", "events events.publish"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%q does not name %s", err, want)
		}
	}
}

func equalPair(a, b Pair) bool {
	return a.Scope == b.Scope && a.Objects == b.Objects && slices.Equal(a.Fields, b.Fields) && slices.Equal(a.To, b.To)
}
