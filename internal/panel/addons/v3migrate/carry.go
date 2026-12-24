package v3migrate

import (
	"slices"

	"mikan/internal/panel/addons/spec"
)

// Need is a permission the manifest of a version asks.
type Need struct {
	spec.Permission
	// Optional: the addon works without it.
	Optional bool
}

// NeedsOf are the permissions a manifest asks of this panel, in its order. What waits for a later
// phase is not among them (spec.Checked).
func NeedsOf(c spec.Checked) []Need {
	out := make([]Need, 0, len(c.Grant.Permissions))
	for _, p := range c.Grant.Permissions {
		out = append(out, Need{Permission: p, Optional: slices.Contains(c.Optional, p.Scope)})
	}
	return out
}

// Carried is what goes over to v3 of the rights an addon had.
type Carried struct {
	// Granted are the permissions of the new grant in the order of the manifest, each with its selector
	// and its numbers.
	Granted []spec.Permission
	// Missing are the scopes the addon does not work without that are not given just as it asks, and what
	// else it asks that nobody approved: with any of them the installation waits for the admin
	// (pending_consent).
	Missing []string
	// Withheld is all the manifest asks beyond the grant.
	Withheld []spec.DiffEntry
	// Narrowed is what the rights opened and the grant does not have, for the audit of the move: what
	// the addon could do in v2 and cannot in v3.
	Narrowed []spec.DiffEntry
	// Unknown are the rights that are none of protocol 2. They open nothing.
	Unknown []string
}

// Carry is what an addon gets of its manifest for v3 without a new consent (§16.7): the permissions
// asked, none wider than what the rights approved in v2 open by the table, nor than the ceiling,
// without which nothing is given. The tier is the one the manifest was checked for.
func Carry(asked []Need, v2 []string, ceiling []spec.Permission, tier spec.Tier) Carried {
	opened, unknown := openedBy(v2)
	// Two rights may open one scope in two ways, so what each opens below the ceiling stands by itself:
	// which of them serves the manifest is for the last Cap to tell.
	var allowed []spec.Permission
	for _, most := range ceiling {
		below, _ := spec.Cap(opened, []spec.Permission{most}, tier)
		allowed = append(allowed, below...)
	}
	out := ceiled(asked, allowed, tier)
	out.Narrowed, out.Unknown = beyond(out.Granted, opened, tier), unknown
	return out
}

// ceiled is what an addon the server did not have gets of its manifest without a consent: none of the
// permissions asked wider than the ceiling (§16.3).
func ceiled(asked []Need, ceiling []spec.Permission, tier spec.Tier) Carried {
	perms := make([]spec.Permission, 0, len(asked))
	for _, n := range asked {
		perms = append(perms, spec.Settled(n.Permission, tier))
	}
	granted, short := spec.Cap(perms, ceiling, tier)
	out := Carried{Granted: granted, Withheld: beyond(granted, perms, tier)}
	for _, n := range asked {
		if !n.Optional && slices.Contains(short, n.Scope) {
			out.Missing = append(out.Missing, n.Scope)
		}
	}
	return out
}

// besides is what g, which a manifest asks, has besides its permissions and the contributions of points: a
// host, a page, a secret. No right of v2 stands for any of it.
func besides(g spec.Grant, points []string, tier spec.Tier) []spec.DiffEntry {
	most := spec.Grant{Permissions: g.Permissions, ContactsWindowDays: g.ContactsWindowDays, Runtime: g.Runtime, PublisherFP: g.PublisherFP, Contributes: points}
	d := spec.Diff(g, most, tier)
	return slices.Concat(d.Removed, d.Narrowed)
}

// beyond is what the permissions have that the granted do not, each once: the whole of a scope that is
// not granted, or what is less in one that is.
func beyond(granted, perms []spec.Permission, tier spec.Tier) []spec.DiffEntry {
	var out []spec.DiffEntry
	for _, p := range perms {
		var held []spec.Permission
		if i := slices.IndexFunc(granted, func(g spec.Permission) bool { return g.Scope == p.Scope }); i >= 0 {
			held = granted[i : i+1]
		}
		d := spec.Diff(spec.Grant{Permissions: []spec.Permission{p}}, spec.Grant{Permissions: held}, tier)
		for _, e := range slices.Concat(d.Removed, d.Narrowed) {
			if !slices.Contains(out, e) {
				out = append(out, e)
			}
		}
	}
	return out
}
