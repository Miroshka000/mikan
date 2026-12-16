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
	for id, reg := range ops {
		if !seen[id] {
			t.Errorf("%s (%s %s): not in spec/addons/operations; give it a scope or a never reason", id, reg.Method, reg.Path)
		}
	}
}
