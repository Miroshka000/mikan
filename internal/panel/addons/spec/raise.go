package spec

import (
	"reflect"
	"slices"
	"strings"
)

// RaiseDanger is the level the admin confirms when he raises a grant assessed as before to one
// assessed as after (Р10): that of each permission the change adds or makes another, with the
// rules of combinations over it, which one scope may apply to another (K2, K5), and that of the
// whole grant when the change lifts it. A permission left as it was counts in none, as he
// confirmed it when he gave it; 0 when nothing changes.
func RaiseDanger(before, after Assessment) Danger {
	var d Danger
	for _, p := range after.Permissions {
		if !slices.ContainsFunc(before.Permissions, func(was AssessedPermission) bool { return reflect.DeepEqual(was, p) }) {
			d = max(d, p.Danger)
		}
	}
	if after.Danger > before.Danger {
		d = max(d, after.Danger)
	}
	return d
}

// EventScope is the scope that reads an event a manifest subscribes to (§7.1, §7.4), "" for one
// the panel does not know. A grant gets the events of the subscription its scopes read.
func EventScope(name string) string {
	if strings.HasPrefix(name, foreignEvents) {
		return foreignEventsScope
	}
	return EventTypes[name].Scope
}
