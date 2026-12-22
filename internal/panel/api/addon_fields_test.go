package api

import (
	"maps"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
)

// openSensitiveFile lists the public fields with a sensitiveName, each with why any addon of the
// answer's scope may see it.
const openSensitiveFile = "testdata/addon_open_sensitive.txt"

// openAPIClassPrefix is how fields.yaml names a schema of the OpenAPI document.
const openAPIClassPrefix = "openapi."

// neverOpenClasses close a field to every addon, so what lies under it is never projected.
var neverOpenClasses = []spec.FieldClass{spec.FieldAdmin, spec.FieldSecret}

// sensitiveName is the name of a field that may hold an address, a port, a credential or a text
// with one. ip is a word of the name (description and skipped hold no address); the last names
// are whole ones (auto_port and listeners say neither a port nor where the server listens).
var sensitiveName = regexp.MustCompile(`address|host|key|token|secret|password|uuid|url|config|body|(^|_)ip(s|v4|v6)?(_|$)|` +
	`^(ports?|servers?|server_names?|dest|domains?|networks|snis?|listen|link|error|username|note)$`)

// Every schema an addon's answers reach through fields it may see is in fields.yaml with each
// of its fields (§4.5: x-mikan-class on every field an addon sees), and every such answer names
// a schema the projection goes by. A new field or a new answer stays closed to addons until it
// is classed: this test fails and says which.
func TestAddonAnswersAreClassed(t *testing.T) {
	api := registeredAPI(t)
	ops := operationsOf(api)
	projected := newClassWalk(api.OpenAPI().Components.Schemas)
	whole := newClassWalk(api.OpenAPI().Components.Schemas)
	whole.whole = true
	for _, id := range slices.Sorted(maps.Keys(ops)) {
		mark, ok := ops[id].Metadata[addonMarkKey].(addonauth.Mark)
		switch {
		case !ok:
			t.Errorf("%s has no mark of the contract", id)
		case mark.Never != "":
		case mark.Scope == "":
			whole.operation(ops[id])
		default:
			projected.operation(ops[id])
		}
	}
	for _, gap := range slices.Concat(projected.found(), whole.found()) {
		t.Errorf("%s: class it in spec/addons/fields.yaml, then go run ./spec/addons/cmd/addongen", gap)
	}
}

// classWalk collects the schemas and fields an addon's answers reach without a class.
type classWalk struct {
	registry huma.Registry
	// whole: the answers are of the addon's own operations, which have no scope to project by
	// (addonProjected), so a field of a class no addon sees would go out all the same.
	whole bool
	seen  map[string]bool
	gaps  map[string]bool
}

func newClassWalk(registry huma.Registry) *classWalk {
	return &classWalk{registry: registry, seen: map[string]bool{}, gaps: map[string]bool{}}
}

func (w *classWalk) found() []string { return slices.Sorted(maps.Keys(w.gaps)) }

func (w *classWalk) operation(op *huma.Operation) {
	for status := http.StatusOK; status < http.StatusMultipleChoices; status++ {
		s := v3auth.ResponseSchema(op, status)
		if s == nil {
			continue
		}
		if s.Ref == "" && s.Items == nil && !isMap(s) {
			w.gaps[op.OperationID+", an answer without a named schema"] = true
			continue
		}
		w.field(op.OperationID, s)
	}
}

// field walks the value of a field an addon may see, where.
func (w *classWalk) field(where string, s *huma.Schema) {
	switch {
	case s.Ref != "":
		w.schema(s.Ref)
	case s.Items != nil:
		w.field(where, s.Items)
	case isMap(s):
		w.field(where, s.AdditionalProperties.(*huma.Schema))
	case len(s.Properties) > 0:
		w.gaps[where+", an inline object"] = true
	}
}

func (w *classWalk) schema(ref string) {
	name := ref[strings.LastIndexByte(ref, '/')+1:]
	if w.seen[name] {
		return
	}
	w.seen[name] = true
	classes := spec.FieldClasses[openAPIClassPrefix+name]
	s := w.registry.SchemaFromRef(ref)
	for _, field := range slices.Sorted(maps.Keys(s.Properties)) {
		where := name + "." + field
		class, ok := classes[field]
		closed := slices.Contains(neverOpenClasses, class)
		switch {
		case !ok:
			w.gaps[where] = true
		case closed && w.whole:
			w.gaps[where+", "+string(class)+" in an answer that is not projected"] = true
		case !closed:
			w.field(where, s.Properties[field])
		}
	}
}

func isMap(s *huma.Schema) bool {
	_, ok := s.AdditionalProperties.(*huma.Schema)
	return ok
}

// A class is of a field there is: one left by a renamed field would read as a decision about
// the new name, which has none.
func TestAddonClassesAreOfRealFields(t *testing.T) {
	schemas := registeredAPI(t).OpenAPI().Components.Schemas.Map()
	for _, key := range slices.Sorted(maps.Keys(spec.FieldClasses)) {
		name, ok := strings.CutPrefix(key, openAPIClassPrefix)
		if !ok {
			continue
		}
		s := schemas[name]
		if s == nil {
			t.Errorf("fields.yaml %s: the OpenAPI document has no such schema", key)
			continue
		}
		for _, field := range slices.Sorted(maps.Keys(spec.FieldClasses[key])) {
			if s.Properties[field] == nil {
				t.Errorf("fields.yaml %s.%s: the schema has no such field", key, field)
			}
		}
	}
}

// A public field is seen by every addon of the answer's scope, so one named as an address or a
// secret says in openSensitiveFile why it is neither or why the scope is meant to see it: a leak
// by a wrong class makes no other test fail.
func TestAddonOpenSensitiveFieldsHaveReasons(t *testing.T) {
	reasons := readOpenSensitive(t)
	open := openSensitiveFields()
	for _, field := range open {
		if reasons[field] == "" {
			t.Errorf("%s is public in fields.yaml while its name says an address or a secret: give it a stricter class, or its reason in %s", field, openSensitiveFile)
		}
	}
	for _, field := range slices.Sorted(maps.Keys(reasons)) {
		if !slices.Contains(open, field) {
			t.Errorf("%s: %s is no public field named as an address or a secret, drop the line", openSensitiveFile, field)
		}
	}
}

// openSensitiveFields are the public fields of the OpenAPI schemas with a sensitiveName.
func openSensitiveFields() []string {
	var out []string
	for key, classes := range spec.FieldClasses {
		name, ok := strings.CutPrefix(key, openAPIClassPrefix)
		if !ok {
			continue
		}
		for field, class := range classes {
			if class == spec.FieldPublic && sensitiveName.MatchString(field) {
				out = append(out, name+"."+field)
			}
		}
	}
	slices.Sort(out)
	return out
}

// readOpenSensitive is openSensitiveFile as field to reason: a line a field, "Schema.field: why".
func readOpenSensitive(t *testing.T) map[string]string {
	t.Helper()
	b, err := os.ReadFile(openSensitiveFile)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for line := range strings.Lines(string(b)) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		field, reason, _ := strings.Cut(line, ":")
		if _, twice := out[field]; twice {
			t.Errorf("%s: %s is listed twice", openSensitiveFile, field)
		}
		out[field] = strings.TrimSpace(reason)
	}
	return out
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
