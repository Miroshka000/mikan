package api

import (
	"testing"

	addonspec "mikan/spec/addons"
)

// The addon contract's operation table (spec/addons/operations) covers every operation the
// panel registers exactly once, with the same method and path: a new operation without a
// scope or a never reason must not reach addons by default.
func TestAddonOperationTableCoversRegisteredOps(t *testing.T) {
	c, err := addonspec.Load()
	if err != nil {
		t.Fatal(err)
	}
	ops := registeredOps(t)
	seen := map[string]bool{}
	for _, f := range c.Operations {
		for _, op := range f.Operations {
			where := "spec/addons/operations/" + f.Name + " " + op.Op
			if seen[op.Op] {
				t.Errorf("%s: listed twice", where)
				continue
			}
			seen[op.Op] = true
			reg, ok := ops[op.Op]
			if !ok {
				t.Errorf("%s: the panel registers no such operation", where)
				continue
			}
			if reg.Method != op.Method || reg.Path != op.Path {
				t.Errorf("%s: %s %s, the panel has %s %s", where, op.Method, op.Path, reg.Method, reg.Path)
			}
		}
	}
	addonOnly := addonOnlyOps(c)
	for id, reg := range ops {
		if seen[id] {
			continue
		}
		op, ok := addonOnly[id]
		if !ok {
			t.Errorf("%s (%s %s): not in spec/addons/operations; give it a scope or a never reason", id, reg.Method, reg.Path)
			continue
		}
		if reg.Method != op.Method || reg.Path != op.Path {
			t.Errorf("spec/addons/addon_api.yaml %s: %s %s, the panel has %s %s", id, op.Method, op.Path, reg.Method, reg.Path)
		}
	}
}

// addonOnlyOps are the operations of addon_api.yaml by id: v3 adds them for addons only, so
// they are not in operations/, and the panel registers them as their steps land.
func addonOnlyOps(c *addonspec.Contract) map[string]addonspec.AddonAPIOperation {
	out := map[string]addonspec.AddonAPIOperation{}
	for _, area := range c.AddonAPI.Areas {
		for _, op := range area.Operations {
			out[op.Op] = op
		}
	}
	return out
}
