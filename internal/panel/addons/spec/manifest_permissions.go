package spec

import (
	"errors"
	"fmt"
	"maps"
	"math/big"
	"regexp"
	"slices"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// permissions takes the permissions the manifest asks (§4.1). The limits stay as asked: the
// defaults are WithDefaults'.
func (c *manifestCheck) permissions() *InstallError {
	for i, p := range c.m.Permissions {
		at := fmt.Sprintf("/permissions/%d", i)
		if slices.ContainsFunc(c.m.Permissions[:i], func(o manifest.Permission) bool { return o.Scope == p.Scope }) {
			return invalid(at+"/scope", "the scope %s repeats: one permission holds all of a scope", p.Scope)
		}
		scope, known := Scopes[p.Scope]
		if !known {
			if !p.Optional {
				return invalid(at+"/scope", "there is no scope %s", p.Scope)
			}
			c.unsupported = append(c.unsupported, Inactive{Scope: p.Scope, Reason: InactiveUnsupported})
			continue
		}
		asked, e := askedPermission(at, scope, p)
		if e != nil {
			return e
		}
		danger := permissionDanger(scope, objectsOf(scope, asked), asked.Fields, c.env.Tier, c.devMode)
		if danger >= DangerSens && !shown(p.Why) {
			return invalid(at+"/why", "%s is %s here, so say in ru or en why the addon needs it", p.Scope, danger)
		}
		c.asked.Permissions = append(c.asked.Permissions, asked)
		if p.Optional {
			c.optional = append(c.optional, p.Scope)
		}
	}
	return c.neededScopes()
}

// neededScopes wants beside a permission the scopes its own does nothing without (§4.3). One the
// admin may leave out stands only beside what he may leave out as well, as the two go together.
func (c *manifestCheck) neededScopes() *InstallError {
	for i, p := range c.m.Permissions {
		at := fmt.Sprintf("/permissions/%d/scope", i)
		for _, needed := range Scopes[p.Scope].Requires {
			if !asksScope(c.asked, needed) {
				return invalid(at, "%s does nothing without the scope %s, which the manifest does not ask", p.Scope, needed)
			}
			if !p.Optional && slices.Contains(c.optional, needed) {
				return invalid(at, "%s does nothing without the scope %s, which is optional: make it optional as well", p.Scope, needed)
			}
		}
	}
	return nil
}

// askedPermission reads the permission at the pointer by its scope of the catalogue.
func askedPermission(at string, scope Scope, p manifest.Permission) (Permission, *InstallError) {
	out := Permission{Scope: p.Scope, Objects: Selector(p.Objects), Refs: slices.Clone(p.Refs)}
	if out.Objects != "" && !slices.Contains(scope.Objects, out.Objects) {
		return out, invalid(at+"/objects", "%s has no selector %s", p.Scope, p.Objects)
	}
	for i, f := range p.Fields {
		class := FieldClass(f)
		if !slices.Contains(scope.OptionalFields, class) {
			return out, invalid(fmt.Sprintf("%s/fields/%d", at, i), "%s does not give fields of the class %s", p.Scope, f)
		}
		out.Fields = append(out.Fields, class)
	}
	switch takesRefs := slices.Contains(scope.Objects, SelectorRefs); {
	case takesRefs && len(p.Refs) == 0:
		return out, invalid(at+"/refs", "%s names the addons whose events it reads", p.Scope)
	case !takesRefs && len(p.Refs) > 0:
		return out, invalid(at+"/refs", "%s takes no refs", p.Scope)
	}
	for _, name := range slices.Sorted(maps.Keys(p.Limits)) {
		n, err := askedLimit(scope, name, p.Limits[name])
		if err != nil {
			return out, invalid(at+"/limits/"+name, "%v", err)
		}
		if out.Limits == nil {
			out.Limits = make(map[string]int64, len(p.Limits))
		}
		out.Limits[name] = n
	}
	return out, nil
}

// askedLimit is the number a manifest asks for a budget of the scope, at most the scope's own
// maximum (§4.6).
func askedLimit(scope Scope, name string, asked manifest.Limit) (int64, error) {
	i := slices.IndexFunc(scope.Limits, func(l ScopeLimit) bool { return l.Name == name })
	if i < 0 {
		return 0, fmt.Errorf("%s has no budget %s", scope.Name, name)
	}
	budget := Budgets[name]
	if budget.Kind == budgetAllowlist || budget.Kind == budgetRange {
		return 0, fmt.Errorf("the admin picks %s at the consent, a manifest asks no number for it", name)
	}
	n := asked.N
	if asked.Size != "" {
		if budget.Unit != unitBytes {
			return 0, fmt.Errorf("%s is a number of %s, not a size", name, budget.Unit)
		}
		var err error
		if n, err = sizeBytes(asked.Size); err != nil {
			return 0, err
		}
	}
	if most := scope.Limits[i].Max; n < 0 || most.Set && n > most.N {
		return 0, fmt.Errorf("%s allows %s up to %d", scope.Name, name, most.N)
	}
	return n, nil
}

// sizeText is a size of a manifest, such as 1.5GiB, as its schema has it.
var sizeText = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)(B|KiB|MiB|GiB|TiB)$`)

// sizeTextMax bounds the text of a size: a number of a larger one is no budget, and the exact
// arithmetic on it is work the manifest would order.
const sizeTextMax = 32

// sizeShifts are the powers of two of the units of a size.
var sizeShifts = map[string]uint{"B": 0, "KiB": 10, "MiB": 20, "GiB": 30, "TiB": 40}

// sizeBytes is a size in bytes. A part of a byte is dropped: what an addon asks is a ceiling.
func sizeBytes(text string) (int64, error) {
	if len(text) > sizeTextMax {
		return 0, fmt.Errorf("a size is at most %d characters", sizeTextMax)
	}
	parts := sizeText.FindStringSubmatch(text)
	if parts == nil {
		return 0, errors.New("want a size such as 1.5GiB")
	}
	size, ok := new(big.Rat).SetString(parts[1])
	if !ok {
		return 0, errors.New("want a size such as 1.5GiB")
	}
	size.Mul(size, new(big.Rat).SetInt(new(big.Int).Lsh(big.NewInt(1), sizeShifts[parts[2]])))
	bytes := new(big.Int).Quo(size.Num(), size.Denom())
	if !bytes.IsInt64() {
		return 0, errors.New("the size is out of range")
	}
	return bytes.Int64(), nil
}
