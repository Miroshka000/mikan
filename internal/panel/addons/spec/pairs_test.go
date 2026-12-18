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

// The §3.1 example as the release of v3 installs it: the reads go to the egress host, the
// admin page's frame and the days the add-on grants; links of bot.links lead nowhere while no
// way to send a message is granted (§8.3).
func TestPairsOfTheReferralsExample(t *testing.T) {
	to := []Channel{{Kind: ChannelEgress, Target: "api.acme.dev"}, {Kind: ChannelFrames, Target: "ui.pages"},
		{Kind: ChannelWrites, Target: "users:grant"}}
	want := []Pair{
		{Scope: "users:read", Objects: SelectorSubject, To: to},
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
		Payment:   PaymentHosts{API: []string{"api.yookassa.ru"}, Checkout: []string{"yoomoney.ru"}},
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
		{Field: "crm", Extension: ExtensionEgress, Host: "crm.example.com"},
		{Field: "shop", Extension: ExtensionLinks, Host: "shop.example.com"},
		{Field: "crm_backup", Extension: ExtensionEgress, Host: "crm.example.com"},
	}
	got := Pairs(a, hosts)
	want := []Channel{{Kind: ChannelEgress, Target: "crm.example.com"}, {Kind: ChannelMessages, Target: "bot:chats"},
		{Kind: ChannelLinks, Target: "shop.example.com"}}
	if len(got) != 1 || !slices.Equal(got[0].To, want) {
		t.Errorf("pairs %+v", got)
	}
	unset := Pairs(a, nil)
	wantUnset := []Channel{{Kind: ChannelSettingsEgress}, {Kind: ChannelMessages, Target: "bot:chats"}, {Kind: ChannelSettingsLinks}}
	if len(unset) != 1 || !slices.Equal(unset[0].To, wantUnset) {
		t.Errorf("pairs before the admin set hosts %+v", unset)
	}
}

// What reads data: every read scope, the bot holder that gets private messages, the notices
// of the holder and the hooks that get their input (§7.5, §7.6, §8.2).
func TestPairsReads(t *testing.T) {
	g := Grant{Permissions: []Permission{
		{Scope: "catalog:read"}, {Scope: "bot:holder"}, {Scope: "bot:notices"}, {Scope: "hooks:before.invoice"},
		{Scope: "users:grant"}, {Scope: "alerts:send"}}}
	var reads []string
	for _, p := range Pairs(assess(t, g, TierOfficial), nil) {
		reads = append(reads, p.Scope)
	}
	want := []string{"catalog:read", "bot:holder", "bot:notices", "hooks:before.invoice"}
	if !slices.Equal(reads, want) {
		t.Errorf("reads %v, want %v", reads, want)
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
