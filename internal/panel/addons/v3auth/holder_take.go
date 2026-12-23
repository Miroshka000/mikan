package v3auth

import (
	"errors"
	"maps"
	"slices"

	"mikan/internal/panel/addons/spec"
)

// ScopeBotHolder is the scope of the one holder of the bot (§8.2).
const ScopeBotHolder = scopeBotHolder

// botScopes change hands together with the bot: none does anything for an addon that does not hold it.
var botScopes = []string{scopeBotHolder, ScopeBotNotices, scopeBotChats}

const scopeBotChats = "bot:chats"

// OfBot: scope changes hands together with the bot.
func OfBot(scope string) bool { return slices.Contains(botScopes, scope) }

// BotRights are the scopes of the bot a grant holds, with the budgets of each.
type BotRights map[string]map[string]int64

// HoldsBot: the grant g, nil without one, has bot:holder.
func (g *GrantRecord) HoldsBot() bool { return g != nil && g.holds(scopeBotHolder) }

// HasChats: the grant g, nil without one, has bot:chats.
func (g *GrantRecord) HasChats() bool { return g != nil && g.holds(scopeBotChats) }

// BotRights are those of g.
func (g GrantRecord) BotRights() BotRights {
	rights := BotRights{}
	for _, scope := range botScopes {
		if p, held := g.Permissions[scope]; held {
			rights[scope] = p.Limits
		}
	}
	return rights
}

// WithoutBot is g once another installation took the bot: its scopes join those the admin did not give,
// and the events they read go with them.
func (g GrantRecord) WithoutBot() GrantRecord {
	out := g.withOwnScopes()
	denied := slices.Clone(g.DeniedOptional)
	for _, scope := range botScopes {
		if out.holds(scope) {
			out.dropScope(scope)
			denied = append(denied, scope)
		}
	}
	out.Events = slices.DeleteFunc(slices.Clone(g.Events), func(event string) bool { return slices.Contains(botScopes, spec.EventScope(event)) })
	out.DeniedOptional = sortedSet(denied)
	return out.withoutUnmet()
}

// LacksBot: g does not hold a scope of the bot that the addon does not work without by body, the manifest
// of its build, so its installation waits for the admin (pending_consent). What a manifest this panel no
// longer takes asks is not known, and counts as such a scope.
func (g GrantRecord) LacksBot(iid string, body []byte) (bool, error) {
	m, err := InstalledManifest(iid, body)
	var refused *spec.InstallError
	switch {
	case errors.As(err, &refused):
		return !g.holds(scopeBotHolder), nil
	case err != nil:
		return false, err
	}
	for _, p := range m.Permissions {
		if !p.Optional && slices.Contains(botScopes, p.Scope) && !g.holds(p.Scope) {
			return true, nil
		}
	}
	return false, nil
}

// TakeHolder decides the raise that gives the installation the bot, bot:holder with what goes with it: as
// the manifest asks them or, with held, those it held before, within what the manifest asks. The change is
// Nothing for a grant that has them all. ErrNotOffered: the manifest does not ask to hold the bot. The other
// refusals are Edit's.
func (t *GrantTerms) TakeHolder(held BotRights) (EditedGrant, error) {
	if t.refused != nil {
		return EditedGrant{}, t.refused
	}
	if t.offers.asked(scopeBotHolder) == nil {
		return EditedGrant{}, ErrNotOffered
	}
	edit := GrantEdit{Scopes: map[string]ScopeEdit{}}
	for _, scope := range botScopes {
		asked := t.offers.asked(scope)
		limits, had := held[scope]
		if asked == nil || held != nil && !had || t.offers.grant.holds(scope) {
			continue
		}
		within := maps.Clone(limits)
		for name, n := range within {
			within[name] = min(n, asked.Limits[name])
		}
		edit.Scopes[scope] = ScopeEdit{Limits: within}
	}
	taking := *t
	taking.takesBot = true
	return taking.Edit(edit, nil)
}
