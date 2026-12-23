package addonapi

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// testDoc has a schema read and written alike (Tag), one that differs (Card, for its note and
// through Owner), one no operation of an addon reaches (Hidden) and a list inside itself (Tree).
const testDoc = `{
 "openapi": "3.1.0", "info": {"title": "mikan", "version": "1", "description": "Bearer mk_"},
 "security": [{"apiKey": []}],
 "paths": {
  "/cards/{id}": {
   "get": {"operationId": "get-card", "x-mikan-scope": "cards:read", "x-session-only": true, "security": [{"session": []}],
    "parameters": [{"name": "sort", "in": "query", "schema": {"type": "string", "enum": ["a", "b"]}}],
    "responses": {"200": {"description": "OK", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/Card"}}}},
     "default": {"description": "Error", "content": {"application/problem+json": {"schema": {"$ref": "#/components/schemas/Error"}}}}}},
   "put": {"operationId": "put-card", "x-mikan-scope": "cards:write", "x-mikan-body-scopes": {"note": "cards.notes:write"},
    "requestBody": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/Card"}}}},
    "responses": {"200": {"description": "OK", "content": {"application/json": {"schema": {"type": "array", "items": {"$ref": "#/components/schemas/Card"}}}}}}},
   "delete": {"operationId": "drop-card", "x-mikan-never": "platform",
    "responses": {"200": {"description": "OK", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/Hidden"}}}}}}},
  "/session": {"post": {"operationId": "create-addon-session", "x-mikan-addon-only": true, "security": [{}],
    "responses": {"200": {"description": "OK", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/Error"}}}}}}},
  "/unmarked": {"get": {"operationId": "unmarked", "responses": {}}}
 },
 "components": {"securitySchemes": {"session": {"type": "apiKey", "in": "cookie", "name": "c"}}, "schemas": {
  "Card": {"type": "object", "additionalProperties": false, "required": ["id", "name", "note", "owner", "state", "tag"], "properties": {
   "id": {"type": "integer", "minimum": 9007199254740993}, "name": {"type": "string"}, "note": {"type": "string"}, "link": {"type": "string"}, "unknown": {"type": "string"},
   "owner": {"$ref": "#/components/schemas/Owner"}, "tag": {"$ref": "#/components/schemas/Tag"},
   "state": {"type": ["string", "null"], "enum": ["on", "off", null]}, "tree": {"type": "object", "additionalProperties": {"$ref": "#/components/schemas/Tree"}},
   "inline": {"type": "object", "properties": {"secret": {"type": "string"}}}}},
  "Owner": {"type": "object", "required": ["phone"], "properties": {"phone": {"type": "string"}}},
  "Tag": {"type": "object", "required": ["title"], "properties": {"title": {"type": "string", "enum": ["x"]}}},
  "Tree": {"type": "object", "properties": {"leaves": {"type": "array", "items": {"$ref": "#/components/schemas/Tree"}}}},
  "Error": {"type": "object", "required": ["detail"], "properties": {"detail": {"type": "string"}}},
  "Hidden": {"type": "object"}}}}`

var testRules = Rules{Classes: map[string]map[string]string{
	"Card":  {"id": "public", "name": "pii", "note": "admin", "link": "credential", "owner": "public", "tag": "public", "state": "public", "tree": "public", "inline": "public"},
	"Owner": {"phone": "secret"},
	"Tag":   {"title": "public"},
	"Tree":  {"leaves": "public"},
}}

func reduced(t *testing.T, f Filter) (doc object, schemas map[string]object) {
	t.Helper()
	out, err := Reduce([]byte(testDoc), testRules, f)
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		Components struct {
			Schemas map[string]object `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(out, &d); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "9007199254740993") && len(d.Components.Schemas["Card"]) > 0 {
		t.Error("a number of the document changed")
	}
	return doc, d.Components.Schemas
}

func fieldsOf(schema object) []string {
	fields, _ := schema["properties"].(object)
	return slices.Sorted(maps.Keys(fields))
}

func at(v any, path ...string) any {
	for _, key := range path {
		o, _ := v.(object)
		v = o[key]
	}
	return v
}

func TestReduceOfEveryScope(t *testing.T) {
	doc, schemas := reduced(t, Filter{})
	if got, want := slices.Sorted(maps.Keys(schemas)), []string{"Card", "CardIn", "Error", "Owner", "OwnerIn", "Tag", "Tree"}; !slices.Equal(got, want) {
		t.Fatalf("schemas %v, want %v", got, want)
	}
	card := schemas["Card"]
	if got, want := fieldsOf(card), []string{"id", "inline", "link", "name", "owner", "state", "tag", "tree"}; !slices.Equal(got, want) {
		t.Errorf("an answer has %v, want %v", got, want)
	}
	for _, c := range []struct {
		what      string
		got, want any
	}{
		{"an answer requires", card["required"], []any{"id", "owner", "state", "tag"}},
		{"a request requires", schemas["CardIn"]["required"], []any{"id", "name", "note", "owner", "state", "tag"}},
		{"a request has", len(fieldsOf(schemas["CardIn"])), 10},
		{"the owner in a request", at(schemas["CardIn"], "properties", "owner", "$ref"), "#/components/schemas/OwnerIn"},
		{"the owner in an answer", len(fieldsOf(schemas["Owner"])), 0},
		{"the class of a field", at(card, "properties", "name", extClass), "pii"},
		{"a class in a request", at(schemas["CardIn"], "properties", "name", extClass), nil},
		{"an open list", at(card, "properties", "state"), object{"type": []any{"string", "null"}, extEnum: []any{"on", "off", nil}, extClass: "public"}},
		{"an inline object", at(card, "properties", "inline"), object{"type": "object", extClass: "public"}},
		{"the credential", doc["security"], []any{object{"addonToken": []any{}}}},
		{"the handshake's", at(doc, "paths", "/session", "post", "security"), []any{object{"addonBootstrap": []any{}}}},
		{"an operation's own", at(doc, "paths", "/cards/{id}", "get", "security"), nil},
		{"the mark of a session", at(doc, "paths", "/cards/{id}", "get", extSessionOnly), nil},
		{"what is never open", at(doc, "paths", "/cards/{id}", "delete"), nil},
		{"what is not marked", at(doc, "paths", "/unmarked"), nil},
	} {
		if !reflect.DeepEqual(c.got, c.want) {
			t.Errorf("%s: %v, want %v", c.what, c.got, c.want)
		}
	}
	param := at(doc, "paths", "/cards/{id}", "get", "parameters").([]any)[0]
	if got := at(param, "schema"); !reflect.DeepEqual(got, object{"type": "string", extEnum: []any{"a", "b"}}) {
		t.Errorf("a parameter's list: %v", got)
	}
}

func TestReduceToAGrant(t *testing.T) {
	const card = "/cards/{id}"
	// The answers of the two scopes part by the name alone; what both show the same is one schema.
	doc, schemas := reduced(t, Filter{Scopes: map[string][]string{"cards:read": nil, "cards:write": {"pii", "admin", "secret"}}})
	if got, want := slices.Sorted(maps.Keys(schemas)), []string{"Card", "CardIn", "CardPii", "Error", "Owner", "OwnerIn", "Tag", "Tree"}; !slices.Equal(got, want) {
		t.Fatalf("schemas %v, want %v", got, want)
	}
	if got := fieldsOf(schemas["Card"]); slices.Contains(got, "name") || slices.Contains(got, "link") {
		t.Errorf("public alone has %v", got)
	}
	if got := fieldsOf(schemas["CardPii"]); !slices.Contains(got, "name") || slices.Contains(got, "note") || slices.Contains(got, "link") {
		t.Errorf("with pii: %v", got)
	}
	if got := at(doc, "paths", card, "put", "responses", "200", "content", jsonContentType, "schema", "items", "$ref"); got != "#/components/schemas/CardPii" {
		t.Errorf("put-card answers %v", got)
	}

	doc, schemas = reduced(t, Filter{Scopes: map[string][]string{"cards:read": nil, "cards:write": nil}, Allows: func(id string) bool { return id != "put-card" }})
	if at(doc, "paths", card, "put") != nil || at(doc, "paths", card, "get") == nil || schemas["CardIn"] != nil {
		t.Errorf("an operation the grant refuses: %v, schemas %v", at(doc, "paths"), slices.Sorted(maps.Keys(schemas)))
	}

	doc, schemas = reduced(t, Filter{Scopes: map[string][]string{}})
	if at(doc, "paths", card) != nil || at(doc, "paths", "/session") == nil || len(schemas) != 1 {
		t.Errorf("no scope: %v, schemas %v", at(doc, "paths"), slices.Sorted(maps.Keys(schemas)))
	}
}

// A part another scope opens has its fields in every answer it stands in, and opens nothing under it.
// A scope that opens a field of the body opens the operation, and its answer with the scope's classes.
func TestReduceByTheBody(t *testing.T) {
	doc, schemas := reduced(t, Filter{Scopes: map[string][]string{"cards.notes:write": {"pii"}}})
	if got := fieldsOf(schemas["Card"]); at(doc, "paths", "/cards/{id}", "put") == nil || !slices.Contains(got, "name") || slices.Contains(got, "link") {
		t.Errorf("put-card answers %v", got)
	}
	if got := at(doc, "paths", "/cards/{id}", "get"); got != nil {
		t.Errorf("get-card is open: %v", got)
	}
}

func TestReduceWithParts(t *testing.T) {
	_, schemas := reduced(t, Filter{Scopes: map[string][]string{"cards:read": nil}, Parts: map[string][]string{"Card": {"pii", "admin"}}})
	if got := fieldsOf(schemas["Card"]); !slices.Contains(got, "name") || slices.Contains(got, "note") || slices.Contains(got, "link") {
		t.Errorf("the part has %v", got)
	}
	if got := at(schemas["Card"], "required"); !reflect.DeepEqual(got, []any{"id", "owner", "state", "tag"}) {
		t.Errorf("the part requires %v", got)
	}
	_, schemas = reduced(t, Filter{Scopes: map[string][]string{"cards:read": nil}, Parts: map[string][]string{"Tag": {"pii"}}})
	if got := fieldsOf(schemas["Card"]); slices.Contains(got, "name") {
		t.Errorf("another's part opens %v", got)
	}
}

// What the projection would not cut, or has no classes to cut by, is a mistake in the panel's
// document rather than something to show an addon.
func TestReduceRefusesWhatItCannotFollow(t *testing.T) {
	const answer = `"schema": {"$ref": "#/components/schemas/Card"}`
	for name, c := range map[string][2]string{
		"an answer without a named schema": {answer, `"schema": {"type": "object"}`},
		"a choice in an answer":            {`"note": {"type": "string"}, "link": {"type": "string"}`, `"note": {}, "link": {"oneOf": [{"type": "string"}]}`},
		"a schema that is not there":       {`"items": {"$ref": "#/components/schemas/Tree"}`, `"items": {"$ref": "#/components/schemas/Gone"}`},
		"a name taken":                     {`"Hidden": {"type": "object"}`, `"CardIn": {"type": "object"}`},
	} {
		doc := strings.Replace(testDoc, c[0], c[1], 1)
		if name == "a name taken" {
			doc = strings.Replace(doc, `#/components/schemas/Hidden`, `#/components/schemas/CardIn`, 1)
			doc = strings.Replace(doc, `"x-mikan-never": "platform"`, `"x-mikan-addon-only": true`, 1)
		}
		if doc == testDoc {
			t.Fatalf("%s: the document did not change", name)
		}
		if out, err := Reduce([]byte(doc), testRules, Filter{}); err == nil {
			t.Errorf("%s: reduced to %d bytes", name, len(out))
		}
	}
}
