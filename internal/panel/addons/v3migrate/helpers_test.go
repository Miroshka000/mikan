package v3migrate

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"mikan/internal/panel/addons/spec"
)

// written is a permission in one line: its scope, whom it is over and its classes in braces, then its
// numbers.
func written(p spec.Permission) string {
	in := []string{}
	if p.Objects != "" {
		in = append(in, string(p.Objects))
	}
	for _, f := range p.Fields {
		in = append(in, string(f))
	}
	out := p.Scope
	if len(in) > 0 {
		out += "{" + strings.Join(in, " ") + "}"
	}
	for _, name := range slices.Sorted(maps.Keys(p.Limits)) {
		out += fmt.Sprintf(" %s=%d", name, p.Limits[name])
	}
	return out
}

func lines(perms []spec.Permission) []string {
	out := make([]string, 0, len(perms))
	for _, p := range perms {
		out = append(out, written(p))
	}
	return out
}
