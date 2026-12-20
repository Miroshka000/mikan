package api

import (
	"maps"
	"net/http"
	"slices"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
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

// An operation that answers with JSON of a named schema hands the addon that object's public
// fields under any scope (v3auth.Projector), so its scope reads: the consent window pairs what
// the scope reads with every way out of the grant (§4.2, И6). A scope that changes data and
// answers nothing, such as users:delete, stays a change alone.
func TestAddonAnswersReadByTheirScope(t *testing.T) {
	ops := registeredOps(t)
	// The rule holds to the real document, or the loop below would check nothing.
	card := ops["update-user"]
	if card == nil {
		t.Fatal("update-user is not registered")
	}
	if _, answers := answersObject(card); !answers {
		t.Fatal("update-user answers no object with a named schema")
	}
	for _, id := range slices.Sorted(maps.Keys(ops)) {
		mark, ok := addonauth.MarkOf(id)
		if !ok || mark.Scope == "" || spec.ScopeReads(mark.Scope) {
			continue
		}
		if status, answers := answersObject(ops[id]); answers {
			t.Errorf("%s answers %d with an object, but %s does not read: move it to the reads of scopeFlows (addons/spec/channels.go)",
				id, status, mark.Scope)
		}
	}
}

// answersObject is the first 2xx status op answers with JSON the projection hands an addon:
// one whose schema leads to a named schema.
func answersObject(op *huma.Operation) (int, bool) {
	for status := http.StatusOK; status < http.StatusMultipleChoices; status++ {
		if v3auth.NamesSchema(v3auth.ResponseSchema(op, status)) {
			return status, true
		}
	}
	return 0, false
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
