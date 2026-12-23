package v3migrate

import (
	"slices"

	"mikan/internal/panel/addons/spec"
)

// right is a right of protocol 2 with the permissions that take its place.
type right struct {
	name  string
	opens []spec.Permission
}

// personal is the class of fields a right opens where v2 gave the addon the whole subscriber.
var personal = []spec.FieldClass{spec.FieldPii}

// rights are the twelve rights of protocol 2 and what each opens in v3 (§16.9.1). The field v2 of
// scopes.yaml names the scopes alone; whom each is over and which classes come along is here. A budget
// is the default of its scope, as v2 had none.
var rights = []right{
	{"bot", []spec.Permission{
		{Scope: "bot:holder", Objects: spec.SelectorBotContacts},
		{Scope: "bot:notices", Objects: spec.SelectorBotContacts},
		// The methods of the bot that took no right of their own: the brand, the tariffs, and of an
		// account its offers and whether it is in the channel. accounts:read tells more of an account
		// than that; the official bot has always had users:read, which opens it as well.
		{Scope: "service:read"},
		{Scope: "catalog:read"},
		{Scope: "accounts:read", Objects: spec.SelectorSubject},
		{Scope: "alerts:send"},
	}},
	{"users:read", []spec.Permission{
		{Scope: "users:read", Objects: spec.SelectorSubject, Fields: personal},
		{Scope: "accounts:read", Objects: spec.SelectorSubject},
		{Scope: "devices:read", Objects: spec.SelectorSubject, Fields: personal},
	}},
	{"users:write", []spec.Permission{
		{Scope: "accounts:act", Objects: spec.SelectorSubject},
		{Scope: "accounts:link", Objects: spec.SelectorSubject},
	}},
	{"users:all", []spec.Permission{{Scope: "users:read", Objects: spec.SelectorAll}}},
	{"users:grant", []spec.Permission{{Scope: "users:grant", Objects: spec.SelectorAll}}},
	{"nodes:read", []spec.Permission{{Scope: "nodes:read"}}},
	{"inbounds:read", []spec.Permission{{Scope: "inbounds:read"}}},
	{"inbounds:write", []spec.Permission{{Scope: "inbounds:write"}}},
	{"billing:invoice", []spec.Permission{
		{Scope: "billing:invoice", Objects: spec.SelectorSubject},
		{Scope: "catalog:read"},
	}},
	// There is no events.promo:read: v2 had no event of a promo code.
	{"events", []spec.Permission{
		{Scope: "events.payments:read", Objects: spec.SelectorAll},
		{Scope: "events.users:read", Objects: spec.SelectorAll},
		{Scope: "events.devices:read", Objects: spec.SelectorAll},
		{Scope: "events.nodes:read", Objects: spec.SelectorAll},
	}},
	{"kv", nil}, // an addon's own storage needs no scope
	{"ui", nil}, // pages are a contribution of the manifest, contributes.ui.pages
}

// openedBy are the permissions the rights open, one after another in the order of the table, and
// those of the rights that are none of protocol 2, each once.
func openedBy(v2 []string) (opened []spec.Permission, unknown []string) {
	for _, r := range rights {
		if slices.Contains(v2, r.name) {
			opened = append(opened, r.opens...)
		}
	}
	for _, name := range v2 {
		known := slices.ContainsFunc(rights, func(r right) bool { return r.name == name })
		if !known && !slices.Contains(unknown, name) {
			unknown = append(unknown, name)
		}
	}
	return opened, unknown
}
