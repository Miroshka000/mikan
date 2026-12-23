package api

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/addonapi"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
)

// openAPIDoc is what the tests read of a reduced document.
type openAPIDoc struct {
	Paths      map[string]map[string]openAPIOp `json:"paths"`
	Components struct {
		Schemas         map[string]*openAPISchema `json:"schemas"`
		SecuritySchemes json.RawMessage           `json:"securitySchemes"`
	} `json:"components"`
}

type openAPIOp struct {
	OperationID string `json:"operationId"`
	Scope       string `json:"x-mikan-scope"`
	Never       string `json:"x-mikan-never"`
	Responses   map[string]struct {
		Content map[string]struct {
			Schema *openAPISchema `json:"schema"`
		} `json:"content"`
	} `json:"responses"`
}

type openAPISchema struct {
	Ref                  string                    `json:"$ref"`
	Class                string                    `json:"x-mikan-class"`
	Items                *openAPISchema            `json:"items"`
	Properties           map[string]*openAPISchema `json:"properties"`
	Required             []string                  `json:"required"`
	AdditionalProperties json.RawMessage           `json:"additionalProperties"`
}

func (d openAPIDoc) ops() map[string]openAPIOp {
	out := map[string]openAPIOp{}
	for _, item := range d.Paths {
		for _, op := range item {
			out[op.OperationID] = op
		}
	}
	return out
}

func readOpenAPI(t *testing.T, body []byte) openAPIDoc {
	t.Helper()
	var doc openAPIDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

// principalOfEveryScope is a grant of every scope of the catalogue with fields among the optional classes
// it offers, for every object.
func principalOfEveryScope(fields ...addonauth.FieldClass) v3auth.Principal {
	p := v3auth.Principal{IID: "i-1", Tier: addonauth.TierOfficial, Grant: addonauth.Grant{}}
	for name, scope := range spec.Scopes {
		perm := addonauth.Permission{Limits: map[string]int64{}}
		if len(scope.Objects) > 0 {
			perm.Objects = []addonauth.Selector{addonauth.SelectorAll}
		}
		for _, f := range scope.OptionalFields {
			if slices.Contains(fields, addonauth.FieldClass(f)) {
				perm.Fields = append(perm.Fields, addonauth.FieldClass(f))
			}
		}
		for _, l := range scope.Limits {
			perm.Limits[l.Name] = 1
		}
		p.Grant[name] = perm
	}
	return p
}

// The document an addon reads and the answers it gets do not part: for each operation of a scope
// and each set of classes, the fields the document names are the ones the projection leaves of an
// answer with every field, and it requires none that the projection may drop.
func TestAddonOpenAPIIsWhatTheProjectionLeaves(t *testing.T) {
	api := registeredAPI(t)
	registry := api.OpenAPI().Components.Schemas
	mixed := principalOfEveryScope(addonauth.ClassPII)
	for i, scope := range slices.Sorted(maps.Keys(mixed.Grant)) {
		if i%2 == 0 {
			perm := mixed.Grant[scope]
			perm.Fields = nil
			mixed.Grant[scope] = perm
		}
	}
	for name, p := range map[string]v3auth.Principal{"public alone": principalOfEveryScope(), "with pii": principalOfEveryScope(addonauth.ClassPII), "pii under some scopes": mixed} {
		var docs addonDocs
		made, err := docs.of(api, p)
		if err != nil {
			t.Fatal(err)
		}
		doc, seen := readOpenAPI(t, made.body), 0
		described := doc.ops()
		for id, op := range operationsOf(api) {
			mark, _ := op.Metadata[addonMarkKey].(addonauth.Mark)
			if mark.Scope == "" {
				continue
			}
			for status := http.StatusOK; status < http.StatusMultipleChoices; status++ {
				schema := v3auth.ResponseSchema(op, status)
				if schema == nil {
					continue
				}
				got, ok := described[id]
				if !ok {
					if addonMayCall(op, p) {
						t.Errorf("%s: %s is not in the document", name, id)
					}
					continue
				}
				seen++
				w := answerWalk{t: t, doc: doc, where: name + ": " + id}
				described := got.Responses[strconv.Itoa(status)].Content["application/json"].Schema
				// An address the panel cannot read is dropped from the answer: the fields are
				// compared with one it can, the required ones hold with either.
				for ip, exact := range map[string]bool{"198.51.100.7": true, "": false} {
					out, _, err := v3auth.NewProjector(registry).Project(p, mark.Scope, schema, fullAnswer(t, registry, schema, ip))
					if err != nil {
						t.Fatalf("%s: %s: %v", name, id, err)
					}
					w.exact = exact
					w.value(described, out, "")
				}
			}
		}
		if seen < 100 {
			t.Errorf("%s: only %d answers compared", name, seen)
		}
	}
}

// fullAnswer is an answer by schema with every field, each string the given one. A schema inside
// itself is null.
func fullAnswer(t *testing.T, registry huma.Registry, schema *huma.Schema, text string) []byte {
	t.Helper()
	var value func(s *huma.Schema, within []string) any
	value = func(s *huma.Schema, within []string) any {
		if s.Ref != "" {
			if slices.Contains(within, s.Ref) {
				return nil
			}
			return value(registry.SchemaFromRef(s.Ref), append(slices.Clone(within), s.Ref))
		}
		switch values, isMap := s.AdditionalProperties.(*huma.Schema); {
		case s.Items != nil:
			return []any{value(s.Items, within)}
		case isMap:
			return map[string]any{"key": value(values, within)}
		case len(s.Properties) > 0:
			fields := map[string]any{}
			for name, field := range s.Properties {
				fields[name] = value(field, within)
				if name == "hwid" { // the handlers put the device's handle there, and nothing else passes
					fields[name] = v3auth.DeviceHandle(make([]byte, v3auth.HandleKeyBytes), "phone")
				}
			}
			return fields
		case s.Type == huma.TypeString:
			return text
		}
		return 1
	}
	body, err := json.Marshal(value(schema, nil))
	if err != nil {
		t.Fatal(err)
	}
	return body
}

// answerWalk compares an answer with its schema in the document.
type answerWalk struct {
	t     *testing.T
	doc   openAPIDoc
	where string
	exact bool // the answer has every field the document names
}

func (w answerWalk) value(s *openAPISchema, raw json.RawMessage, at string) {
	if s == nil {
		w.t.Fatalf("%s%s: no schema", w.where, at)
	}
	if string(raw) == "null" {
		return
	}
	for s.Ref != "" {
		s = w.doc.Components.Schemas[strings.TrimPrefix(s.Ref, "#/components/schemas/")]
	}
	var values *openAPISchema
	_ = json.Unmarshal(s.AdditionalProperties, &values)
	switch {
	case s.Items != nil:
		var list []json.RawMessage
		if err := json.Unmarshal(raw, &list); err != nil {
			w.t.Fatalf("%s%s: %v", w.where, at, err)
		}
		for _, one := range list {
			w.value(s.Items, one, at+"[]")
		}
	case s.Properties != nil:
		w.object(s, raw, at)
	case values != nil:
		var m map[string]json.RawMessage
		if err := json.Unmarshal(raw, &m); err != nil {
			w.t.Fatalf("%s%s: %v", w.where, at, err)
		}
		for _, one := range m {
			w.value(values, one, at+"{}")
		}
	}
}

func (w answerWalk) object(s *openAPISchema, raw json.RawMessage, at string) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		w.t.Fatalf("%s%s: %v", w.where, at, err)
	}
	if got, want := slices.Sorted(maps.Keys(s.Properties)), slices.Sorted(maps.Keys(fields)); w.exact && !slices.Equal(got, want) {
		w.t.Errorf("%s%s: the document has %v, the answer %v", w.where, at, got, want)
	}
	for _, name := range s.Required {
		if _, ok := fields[name]; !ok {
			w.t.Errorf("%s%s: %s is required and not in the answer", w.where, at, name)
		}
	}
	for name, one := range fields {
		field := s.Properties[name]
		if field == nil {
			w.t.Errorf("%s%s: %s is not in the document", w.where, at, name)
			continue
		}
		if field.Class == "" {
			w.t.Errorf("%s%s.%s has no class", w.where, at, name)
		}
		w.value(field, one, at+"."+name)
	}
}

// Whatever the grant, the document has no operation that is never open, no field of a class no
// grant opens, and none of the admin's credentials (§6.3, §9.1).
func TestAddonOpenAPIHasNothingOfTheAdmins(t *testing.T) {
	api := registeredAPI(t)
	panel, err := json.Marshal(api.OpenAPI())
	if err != nil {
		t.Fatal(err)
	}
	full, err := addonapi.Reduce(panel, addonDocRules(), addonapi.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	doc := readOpenAPI(t, full)
	described := doc.ops()
	for id, op := range operationsOf(api) {
		mark, _ := op.Metadata[addonMarkKey].(addonauth.Mark)
		if _, ok := described[id]; ok != (mark.Never == "") {
			t.Errorf("%s (never %q): in the document %t", id, mark.Never, ok)
		}
	}
	for schema, s := range doc.Components.Schemas {
		for field, f := range s.Properties {
			if slices.Contains([]string{"admin", "secret"}, f.Class) {
				t.Errorf("%s.%s is of class %s", schema, field, f.Class)
			}
		}
	}
	for _, word := range []string{apiKeyPrefix, "ms_", "cookie", "Cookie"} {
		if strings.Contains(string(doc.Components.SecuritySchemes), word) {
			t.Errorf("the credentials name %s: %s", word, doc.Components.SecuritySchemes)
		}
	}
}

// The installation reads its own document: a grant narrowed counts from the next request, and an
// unchanged document is not sent again.
func TestAddonOpenAPIFollowsTheGrant(t *testing.T) {
	w := newV3World(t)
	read := func(headers ...string) addonAnswer { return w.addon(http.MethodGet, addonOpenAPIPath, "", headers...) }
	fields := func() map[string]*openAPISchema {
		got := read()
		expect(t, "the document", got, http.StatusOK, "")
		return readOpenAPI(t, []byte(got.body)).Components.Schemas["UserView"].Properties
	}
	w.grant(readUsers(addonauth.ClassPII), nil)
	if fields()["name"] == nil {
		t.Error("pii is granted and the name is not in the document")
	}
	w.grant(readUsers(), nil)
	if got := fields(); got["name"] != nil || got["id"] == nil {
		t.Errorf("narrowed to public: %v", slices.Sorted(maps.Keys(got)))
	}
	r := httptest.NewRequest(http.MethodGet, addonOpenAPIPath, http.NoBody)
	r.Header.Set("Authorization", bearerAccess+w.token)
	rec := httptest.NewRecorder()
	w.via(v3Peer, true).ServeHTTP(rec, r)
	if got := read("If-None-Match", `"old", W/`+rec.Header().Get("ETag")); got.status != http.StatusNotModified || got.body != "" {
		t.Errorf("unchanged: %d with %d bytes", got.status, len(got.body))
	}
	w.grant(map[string]v3store.StoredPermission{}, nil)
	if got := readOpenAPI(t, []byte(read().body)).ops(); got["get-user"].OperationID != "" || got["get-addon-openapi"].OperationID == "" {
		t.Errorf("without a scope: %v", slices.Sorted(maps.Keys(got)))
	}
	w.exec(`UPDATE addon_grants_v3 SET state = 'suspended', suspend_reason = 'admin', suspended_at = 1 WHERE iid = $1`, v3IID)
	expect(t, "a suspended grant", read(), http.StatusForbidden, "grant_suspended")
}

// The document is the addon listener's alone and its credentials the installation's.
func TestAddonOpenAPIIsTheAddonListeners(t *testing.T) {
	w := newV3World(t)
	expect(t, "the admin", w.admin(http.MethodGet, addonOpenAPIPath, ""), http.StatusUnauthorized, "wrong_listener")
	expect(t, "mk_ on the addon listener", call(w.via(v3Peer, true), http.MethodGet, addonOpenAPIPath, "", "Authorization", bearerAccess+apiKeyPrefix+strings.Repeat("k", 40)),
		http.StatusForbidden, "admin_credential_refused")
	expect(t, "no token", call(w.via(v3Peer, true), http.MethodGet, addonOpenAPIPath, ""), http.StatusUnauthorized, "unauthorized")
}

// What the grant holds yet never lets through is not promised (§4.6, §4.7).
func TestAddonOpenAPILeavesOutWhatIsAlwaysRefused(t *testing.T) {
	ops := operationsOf(registeredAPI(t))
	own := []addonauth.Selector{addonauth.SelectorOwn}
	for _, c := range []struct {
		name, op string
		grant    addonauth.Grant
		want     bool
	}{
		{"an object of its own", "get-user", addonauth.Grant{"users:read": {Objects: own}}, true},
		{"a list under own", "list-users", addonauth.Grant{"users:read": {Objects: own}}, true},
		{"a list under subject", "list-users", addonauth.Grant{"users:read": {Objects: []addonauth.Selector{addonauth.SelectorSubject}}}, false},
		{"a list under all", "list-users", addonauth.Grant{"users:read": {Objects: []addonauth.Selector{addonauth.SelectorAll}}}, true},
		{"a budget of zero", "update-user", addonauth.Grant{"users:write": {Objects: own}}, false},
		{"a field of its body alone", "update-user", addonauth.Grant{"users.fields:write": {Objects: own, Limits: fiveChanges}}, true},
		{"a field of the body of a create alone", "create-user", addonauth.Grant{"users.fields:write": {Objects: own, Limits: fiveChanges}}, false},
		{"a budget", "update-user", addonauth.Grant{"users:write": {Objects: own, Limits: map[string]int64{"changes_per_day": 5}}}, true},
		{"a scope its tier has not", "list-sub-snippets", addonauth.Grant{"traffic-control:write": {}}, false},
	} {
		if got := addonMayCall(ops[c.op], v3auth.Principal{Tier: addonauth.TierCommunity, Grant: c.grant}); got != c.want {
			t.Errorf("%s: %s allowed %t, want %t", c.name, c.op, got, c.want)
		}
	}
}
