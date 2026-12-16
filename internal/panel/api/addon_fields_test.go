package api

import (
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
)

// unclassedSchemasFile lists what an addon's answer reaches and fields.yaml does not class
// yet. The projection cuts all of it (deny by default), so an addon gets those answers
// empty; the list only shrinks, and it must be empty for the v3 release (§4.5, §16.12).
const unclassedSchemasFile = "testdata/addon_unclassed_schemas.txt"

// neverOpenClasses close a field to every addon, so what lies under it is never projected.
var neverOpenClasses = []spec.FieldClass{spec.FieldAdmin, spec.FieldSecret}

// Every schema the answers of an operation with a scope reach through fields an addon may
// see is in fields.yaml with each of its fields (§4.5: x-mikan-class on every field an addon
// sees), and every such answer names a schema the projection goes by. A new field or a new
// answer stays closed to addons until it is classed: this test says which.
func TestAddonAnswersAreClassed(t *testing.T) {
	api := registeredAPI(t)
	ops := operationsOf(api)
	w := classWalk{registry: api.OpenAPI().Components.Schemas, seen: map[string]bool{}, gaps: map[string]bool{}}
	for _, id := range slices.Sorted(maps.Keys(ops)) {
		op := ops[id]
		if mark, ok := op.Metadata[addonMarkKey].(addonauth.Mark); !ok || mark.Scope == "" {
			continue
		}
		w.operation(op)
	}
	known := readUnclassed(t)
	got := slices.Sorted(maps.Keys(w.gaps))
	if !slices.Equal(got, known) {
		t.Errorf("unclassed for addons, beyond %s: %v\nclassed since: %v\nclass them in spec/addons/fields.yaml, or write the list:\n%s",
			unclassedSchemasFile, without(got, known), without(known, got), strings.Join(got, "\n"))
	}
}

// classWalk collects the schemas and fields an addon's answers reach without a class.
type classWalk struct {
	registry huma.Registry
	seen     map[string]bool
	gaps     map[string]bool
}

func (w classWalk) operation(op *huma.Operation) {
	for status := http.StatusOK; status < http.StatusMultipleChoices; status++ {
		s := v3auth.ResponseSchema(op, status)
		if s == nil {
			continue
		}
		if s.Ref == "" && s.Items == nil && !isMap(s) {
			w.gaps[op.OperationID+": answer without a named schema"] = true
			continue
		}
		w.field(op.OperationID, s)
	}
}

// field walks the value of a field an addon may see, where.
func (w classWalk) field(where string, s *huma.Schema) {
	switch {
	case s.Ref != "":
		w.schema(s.Ref)
	case s.Items != nil:
		w.field(where, s.Items)
	case isMap(s):
		w.field(where, s.AdditionalProperties.(*huma.Schema))
	case len(s.Properties) > 0:
		w.gaps[where+": inline object"] = true
	}
}

func (w classWalk) schema(ref string) {
	name := ref[strings.LastIndexByte(ref, '/')+1:]
	if w.seen[name] {
		return
	}
	w.seen[name] = true
	classes, ok := spec.FieldClasses["openapi."+name]
	if !ok {
		w.gaps[name] = true
		return
	}
	s := w.registry.SchemaFromRef(ref)
	for _, field := range slices.Sorted(maps.Keys(s.Properties)) {
		class, ok := classes[field]
		switch {
		case !ok:
			w.gaps[name+"."+field] = true
		case !slices.Contains(neverOpenClasses, class):
			w.field(name+"."+field, s.Properties[field])
		}
	}
}

func isMap(s *huma.Schema) bool {
	_, ok := s.AdditionalProperties.(*huma.Schema)
	return ok
}

// readUnclassed is the list of the file without its comments.
func readUnclassed(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(unclassedSchemasFile)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for line := range strings.Lines(string(b)) {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			out = append(out, line)
		}
	}
	return out
}

// without is a minus b.
func without(a, b []string) []string {
	return slices.DeleteFunc(slices.Clone(a), func(s string) bool { return slices.Contains(b, s) })
}

// The projection holds to the real document: an addon with users:read and no pii gets the
// card of a subscription without the name, the link and the admin's note.
func TestAddonProjectionOfTheUserCard(t *testing.T) {
	api := registeredAPI(t)
	op := operationsOf(api)["get-user"]
	if op == nil {
		t.Fatal("get-user is not registered")
	}
	body := []byte(`{"id":"u1","name":"Ann","note":"n","contact":"c","sub_url":"https://s/x","state":"active",` +
		`"telegram":{"id":42,"name":"Ann","username":"ann"},"legacy":{"source":"marzban","active":true,"url":"https://old/x"}}`)
	p := v3auth.Principal{IID: "i-1", Grant: addonauth.Grant{"users:read": {Objects: []addonauth.Selector{addonauth.SelectorAll}}}}
	out, err := v3auth.NewProjector(api.OpenAPI().Components.Schemas).Project(p, "users:read", v3auth.ResponseSchema(op, http.StatusOK), body)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"id":"u1","state":"active"}`; string(out) != want {
		t.Errorf("got %s, want %s", out, want)
	}
}
