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

// sensitiveName is the name of a field that may hold an address, a port, a credential, who a
// person is or a text with any of them. ip is a word of the name (skipped holds no address); the
// last names are whole ones (auto_port and listeners say neither a port nor where the server
// listens).
var sensitiveName = regexp.MustCompile(`address|host|key|token|secret|password|uuid|url|config|body|(^|_)ip(s|v4|v6)?(_|$)|` +
	`^(ports?|servers?|server_names?|dest|domains?|networks|snis?|listen|link|error|username|note|` +
	`tg_id|tg_username|user_name|device_name|label|photo|description|text|agent)$`)

// Every schema an addon's answers reach through fields it may see is in fields.yaml with each
// of its fields (§4.5: x-mikan-class on every field an addon sees), and every such answer names
// a schema the projection goes by. A new field or a new answer stays closed to addons until it
// is classed: this test fails and says which.
func TestAddonAnswersAreClassed(t *testing.T) {
	gaps := map[string]bool{}
	for _, w := range walkAnswers(t) {
		maps.Copy(gaps, w.gaps)
	}
	for _, gap := range slices.Sorted(maps.Keys(gaps)) {
		t.Errorf("%s: class it in spec/addons/fields.yaml, then go run ./spec/addons/cmd/addongen", gap)
	}
}

// walkAnswers walks the answers of every operation open to addons, by its scope; "" has the
// addon's own operations, which need none.
func walkAnswers(t *testing.T) map[string]*classWalk {
	t.Helper()
	api := registeredAPI(t)
	walks := map[string]*classWalk{}
	for id, op := range operationsOf(api) {
		mark, ok := op.Metadata[addonMarkKey].(addonauth.Mark)
		if !ok {
			t.Errorf("%s has no mark of the contract", id)
		}
		if !ok || mark.Never != "" {
			continue
		}
		if walks[mark.Scope] == nil {
			walks[mark.Scope] = &classWalk{registry: api.OpenAPI().Components.Schemas, whole: mark.Scope == "", seen: map[string]bool{}, gaps: map[string]bool{}}
		}
		walks[mark.Scope].operation(op)
	}
	return walks
}

// classWalk collects the schemas an addon's answers reach, and what of them has no class.
type classWalk struct {
	registry huma.Registry
	// whole: the answers have no scope to be projected by and go out as they are
	// (addonProjected), so a field of a class no addon sees would go out all the same.
	whole bool
	seen  map[string]bool
	gaps  map[string]bool
}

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

// A public field is seen by every addon of the answer's scope, so one named as an address, a
// secret or a person's data says in openSensitiveFile why it is none or why the scope is meant to
// see it: the other tests catch a wrong class only by the values their worlds have. An exception
// for one scope of the official and verified addons ends where another scope reaches the schema.
func TestAddonOpenSensitiveFieldsHaveReasons(t *testing.T) {
	reasons, open, walks := readOpenSensitive(t), openSensitiveFields(), walkAnswers(t)
	for _, field := range open {
		if reasons[field].why == "" {
			t.Errorf("%s is public in fields.yaml while its name says an address, a secret or a person's data: give it a stricter class, or its reason in %s", field, openSensitiveFile)
		}
	}
	for _, field := range slices.Sorted(maps.Keys(reasons)) {
		if !slices.Contains(open, field) {
			t.Errorf("%s: %s is no public field with such a name, drop the line", openSensitiveFile, field)
		}
		only := reasons[field].scope
		if only == "" {
			continue
		}
		if tiers := spec.Scopes[only].Tiers; len(tiers) == 0 || slices.Contains(tiers, spec.TierCommunity) || slices.Contains(tiers, spec.TierLocal) {
			t.Errorf("%s: %s is an exception for %s, which is no scope of the official and verified addons alone", openSensitiveFile, field, only)
		}
		schema, _, _ := strings.Cut(field, ".")
		for scope, w := range walks {
			if scope != only && w.seen[schema] {
				t.Errorf("%s is open for %s alone (%s), and an answer under %q reaches it", field, only, openSensitiveFile, scope)
			}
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

// openReason is why a field is public; scope is the one scope it is an exception for, if any.
type openReason struct{ scope, why string }

// readOpenSensitive is openSensitiveFile by field: a line a field, "Schema.field: why" or
// "Schema.field @scope: why".
func readOpenSensitive(t *testing.T) map[string]openReason {
	t.Helper()
	b, err := os.ReadFile(openSensitiveFile)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]openReason{}
	for line := range strings.Lines(string(b)) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		what, why, _ := strings.Cut(line, ": ")
		field, scope, _ := strings.Cut(what, " @")
		if _, twice := out[field]; twice {
			t.Errorf("%s: %s is listed twice", openSensitiveFile, field)
		}
		out[field] = openReason{scope: scope, why: why}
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
	out, _, err := v3auth.NewProjector(api.OpenAPI().Components.Schemas).Project(p, "users:read", v3auth.ResponseSchema(op, http.StatusOK), body)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"id":"u1","state":"active"}`; string(out) != want {
		t.Errorf("got %s, want %s", out, want)
	}
}
