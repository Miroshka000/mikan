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
	// Narrowed is what the manifest asks beyond them, for the audit: a scope that is not given, then
	// what is less in one that is.
	Narrowed []spec.DiffEntry
	// Missing are the scopes the addon does not work without that are not given just as it asks: with
	// any of them the installation waits for the admin (pending_consent).
	Missing []string
	// Unknown are the rights that are none of protocol 2. They open nothing.
	Unknown []string
}

// Carry is what an addon gets of its manifest for v3 without a new consent (§16.7): the permissions
// asked, none wider than what the rights v2 approved open by the table, nor than the ceiling. No
// ceiling allows nothing. The tier is the one the manifest was checked for.
func Carry(asked []Need, v2 []string, ceiling []spec.Permission, tier spec.Tier) Carried {
	opened, unknown := openedBy(v2)
	// Two rights may open one scope in two ways, so what each opens below the ceiling stands by itself:
	// which of them serves the manifest is for the last Cap to tell.
	var allowed []spec.Permission
	for _, most := range ceiling {
		below, _ := spec.Cap(opened, []spec.Permission{most}, tier)
		allowed = append(allowed, below...)
	}
	perms := make([]spec.Permission, 0, len(asked))
	for _, n := range asked {
		perms = append(perms, spec.Settled(n.Permission, tier))
	}
	granted, short := spec.Cap(perms, allowed, tier)
	out := Carried{Granted: granted, Unknown: unknown}
	for _, n := range asked {
		if !n.Optional && slices.Contains(short, n.Scope) {
			out.Missing = append(out.Missing, n.Scope)
		}
	}
	d := spec.Diff(spec.Grant{Permissions: perms}, spec.Grant{Permissions: granted}, tier)
	out.Narrowed = slices.Concat(d.Removed, d.Narrowed)
	return out
}
