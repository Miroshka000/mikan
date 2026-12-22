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
// fields under any scope (v3auth.Projector), and one that answers with an image, a file or a
// text hands the body in full (writeProjected), so its scope reads: the consent window pairs
// what the scope reads with every way out of the grant (§4.2, И6). A scope that changes data
// and answers nothing, such as users:delete, stays a change alone.
func TestAddonAnswersReadByTheirScope(t *testing.T) {
	ops := registeredOps(t)
	// The rule holds to the real document, or the loop below would check nothing.
	card := ops["update-user"]
	if card == nil {
		t.Fatal("update-user is not registered")
	}
	if _, answers := answersData(card); !answers {
		t.Fatal("update-user answers no object with a named schema")
	}
	for _, id := range slices.Sorted(maps.Keys(ops)) {
		mark, ok := addonauth.MarkOf(id)
		if !ok || mark.Scope == "" || spec.ScopeReads(mark.Scope) {
			continue
		}
		if status, answers := answersData(ops[id]); answers {
			t.Errorf("%s answers %d with data, but %s does not read: move it to the reads of scopeFlows (addons/spec/channels.go)",
				id, status, mark.Scope)
		}
	}
}

// The guard above sees every success that reaches the addon: a JSON object the projection
// cuts down, and a body writeProjected passes as it is (an image, a text, a file). A JSON
// answer of no named schema, or none at all, hands the addon nothing.
func TestAnswersDataSeesEveryAnswerThatReachesAddon(t *testing.T) {
	cases := []struct {
		name    string
		op      *huma.Operation
		reaches bool
	}{
		{"JSON of a named schema", answering("200", namedJSON()), true},
		{"an image", answering("200", rawBody("image/png")), true},
		{"a text", answering("201", rawBody("text/plain")), true},
		{"a file", answering("200", rawBody("application/octet-stream")), true},
		{"JSON of no named schema", answering("200", map[string]*huma.MediaType{"application/json": {Schema: &huma.Schema{Type: "object"}}}), false},
		{"no body", answering("204", nil), false},
		{"an image of a failure", answering("404", rawBody("image/png")), false},
	}
	for _, c := range cases {
		if _, got := answersData(c.op); got != c.reaches {
			t.Errorf("%s: the guard sees it %v, the addon gets it %v", c.name, got, c.reaches)
		}
	}
}

// A success goes to the addon one way, by what its operation documents (§6.4): a body that is not
// JSON as it is, for it has no fields to cut, and JSON through the projection. One with nothing in
// it, and a refusal, have nothing to project.
func TestAnswerGoesAsIsOrThroughTheProjection(t *testing.T) {
	for _, c := range []struct {
		name            string
		op              *huma.Operation
		status          int
		body            string
		asIs, projected bool
	}{
		{"an image", answering("200", rawBody("image/png")), http.StatusOK, "\x89PNG", true, false},
		{"a text", answering("201", rawBody("text/plain")), http.StatusCreated, "ok", true, false},
		{"a file", answering("200", rawBody("application/octet-stream")), http.StatusOK, "\x00\x01", true, false},
		{"JSON of a named schema", answering("200", namedJSON()), http.StatusOK, `{"id": 1}`, false, true},
		{"JSON of a named schema, nothing written", answering("200", namedJSON()), http.StatusOK, " \n", false, false},
		{"no body", answering("204", nil), http.StatusNoContent, "", false, false},
		{"a refusal of an operation that answers JSON", answering("200", namedJSON()), http.StatusForbidden, `{"detail": "scope_denied"}`, false, false},
	} {
		asIs, projected := answersAsIs(c.op, c.status), projectable(c.op, c.status, []byte(c.body))
		if asIs != c.asIs || projected != c.projected {
			t.Errorf("%s: as it is %t, projected %t; want %t and %t", c.name, asIs, projected, c.asIs, c.projected)
		}
	}
}

// answering is an operation that documents content for status alone.
func answering(status string, content map[string]*huma.MediaType) *huma.Operation {
	return &huma.Operation{Responses: map[string]*huma.Response{status: {Content: content}}}
}

// rawBody is a documented body of a type that is not JSON.
func rawBody(contentType string) map[string]*huma.MediaType {
	return map[string]*huma.MediaType{contentType: {}}
}

// namedJSON is a documented JSON body of a named schema.
func namedJSON() map[string]*huma.MediaType {
	return map[string]*huma.MediaType{"application/json": {Schema: &huma.Schema{Ref: "#/components/schemas/Card"}}}
}

// What an operation the panel registers changes, its scope does (spec.ScopeMutates), by which a
// support operator is held back from the pages of an addon (§8.6). And a scope that changes nothing
// reads (spec.ScopeReads, held to the answers by TestAddonAnswersReadByTheirScope): one that did
// neither would open nothing.
func TestAddonChangesAreOfScopesThatMutate(t *testing.T) {
	ops := registeredOps(t)
	changes := 0
	for _, id := range slices.Sorted(maps.Keys(ops)) {
		mark, ok := addonauth.MarkOf(id)
		if !ok || mark.Scope == "" {
			continue
		}
		if mutates(ops[id].Method) && mark.Idempotency {
			changes++
			if !spec.ScopeMutates(mark.Scope) {
				t.Errorf("%s changes something, and %s is taken for a read: go run ./spec/addons/cmd/addongen", id, mark.Scope)
			}
		}
		if !spec.ScopeMutates(mark.Scope) && !spec.ScopeReads(mark.Scope) {
			t.Errorf("%s: %s neither reads nor changes anything", id, mark.Scope)
		}
	}
	if changes == 0 {
		t.Error("no operation changes anything: the rule was held to nothing")
	}
}

// answersData is the first 2xx status op answers with a body the addon gets: JSON whose schema
// leads to a named schema (the projection cuts it down) or a body writeProjected passes as it is.
func answersData(op *huma.Operation) (int, bool) {
	for status := http.StatusOK; status < http.StatusMultipleChoices; status++ {
		if v3auth.NamesSchema(v3auth.ResponseSchema(op, status)) || answersAsIs(op, status) {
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
