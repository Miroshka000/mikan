package v3auth

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"
)

const testSchemaPrefix = "#/components/schemas/"

func schemaRef(name string) *huma.Schema { return &huma.Schema{Ref: testSchemaPrefix + name} }

func objectSchema(props map[string]*huma.Schema) *huma.Schema {
	return &huma.Schema{Type: huma.TypeObject, Properties: props}
}

var (
	strSchema = &huma.Schema{Type: huma.TypeString}
	numSchema = &huma.Schema{Type: huma.TypeInteger}
)

// testRegistry holds schemas named as in fields.yaml, so the generated classes apply; the
// shapes are the test's own, to reach every form the projection walks.
func testRegistry() huma.Registry {
	reg := huma.NewMapRegistry(testSchemaPrefix, huma.DefaultSchemaNamer)
	schemas := reg.Map()
	schemas["UserView"] = objectSchema(map[string]*huma.Schema{
		"id": numSchema, "name": strSchema, "contact": strSchema, "note": strSchema, "sub_url": strSchema,
		"inbounds":      {Type: huma.TypeArray, Items: numSchema},
		"custom_fields": {Type: huma.TypeObject, AdditionalProperties: strSchema},
		"telegram":      schemaRef("TelegramLink"),
		"legacy":        schemaRef("LegacyLinks"),
		// fields.yaml classes next_tariff public; inline here, so its fields have no class.
		"next_tariff":   objectSchema(map[string]*huma.Schema{"tariff_id": numSchema}),
		"not_in_fields": strSchema,
	})
	schemas["TelegramLink"] = objectSchema(map[string]*huma.Schema{"id": numSchema, "name": strSchema, "username": strSchema})
	schemas["LegacyLinks"] = objectSchema(map[string]*huma.Schema{"source": strSchema, "url": strSchema})
	schemas["ListUsersOutputBody"] = objectSchema(map[string]*huma.Schema{
		"items": {Type: huma.TypeArray, Items: schemaRef("UserView")},
		"total": numSchema,
		// A map of objects: its values are projected by their schema.
		"group_counts": {Type: huma.TypeObject, AdditionalProperties: schemaRef("TelegramLink")},
	})
	schemas["BoundDeviceView"] = objectSchema(map[string]*huma.Schema{"id": numSchema, "hwid": strSchema, "name": strSchema, "last_ip": strSchema})
	schemas["NotInFieldsYAML"] = objectSchema(map[string]*huma.Schema{"id": numSchema})
	return reg
}

func projPrincipal(grant addonauth.Grant) Principal {
	return Principal{IID: "i-1", Grant: grant}
}

func grantWith(scope string, fields ...addonauth.FieldClass) addonauth.Grant {
	return addonauth.Grant{scope: {Objects: []addonauth.Selector{addonauth.SelectorAll}, Fields: fields}}
}

const userJSON = `{"id":7,"name":"Ann","contact":"ann@example.com","note":"VIP <3","sub_url":"https://s/x",
"inbounds":[1,2],"custom_fields":{"k":"v"},"telegram":{"id":42,"name":"Ann","username":"ann"},
"legacy":{"source":"marzban","url":"https://old/x"},"next_tariff":{"tariff_id":3},"not_in_fields":"x"}`

// project runs the projection and decodes the answer for comparison.
func projectJSON(t *testing.T, p Principal, scope string, schema *huma.Schema, body string) any {
	t.Helper()
	out, err := NewProjector(testRegistry()).Project(p, scope, schema, []byte(body))
	if err != nil {
		t.Fatalf("Project: %v", err)
	}
	var got any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("answer %s: %v", out, err)
	}
	return got
}

func decodeJSON(t *testing.T, s string) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestProjectByFieldClass(t *testing.T) {
	cases := []struct {
		name  string
		grant addonauth.Grant
		scope string
		want  string
	}{
		{
			// public only: pii, credential and admin go, a field without a class too, and an
			// inline object under an open field keeps none of its unclassed fields.
			name: "public", grant: grantWith("users:read"), scope: "users:read",
			want: `{"id":7,"inbounds":[1,2],"next_tariff":{}}`,
		},
		{
			// pii opens the name and the Telegram link with its nested pii fields; the
			// credential and the admin's fields stay closed.
			name: "pii", grant: grantWith("users:read", addonauth.ClassPII), scope: "users:read",
			want: `{"id":7,"name":"Ann","inbounds":[1,2],"next_tariff":{},"telegram":{"id":42,"name":"Ann","username":"ann"}}`,
		},
		{
			// A grant cannot open what the scope does not offer: credential is only the base of
			// users.link:read, admin and secret are nobody's.
			name: "classes the scope does not offer", scope: "users:read",
			grant: grantWith("users:read", addonauth.ClassCredential, addonauth.ClassAdmin, addonauth.ClassSecret),
			want:  `{"id":7,"inbounds":[1,2],"next_tariff":{}}`,
		},
		{
			// users.link:read is the credential's own scope: links, nested ones too, but no pii.
			name: "credential", grant: grantWith("users.link:read"), scope: "users.link:read",
			want: `{"id":7,"inbounds":[1,2],"next_tariff":{},"sub_url":"https://s/x","legacy":{"source":"marzban","url":"https://old/x"}}`,
		},
		{
			// The class follows the answer's scope, not every scope of the grant.
			name: "credential of another scope", scope: "users:read",
			grant: addonauth.Grant{"users:read": {}, "users.link:read": {}},
			want:  `{"id":7,"inbounds":[1,2],"next_tariff":{}}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := projectJSON(t, projPrincipal(tc.grant), tc.scope, schemaRef("UserView"), userJSON)
			if want := decodeJSON(t, tc.want); !reflect.DeepEqual(got, want) {
				t.Errorf("got %v\nwant %v", got, want)
			}
		})
	}
}

func TestProjectNeverSecret(t *testing.T) {
	body := `{"id":1,"hwid":"abc","name":"phone","last_ip":"10.0.0.1"}`
	got := projectJSON(t, projPrincipal(grantWith("devices:read", addonauth.ClassPII, addonauth.ClassSecret)), "devices:read", schemaRef("BoundDeviceView"), body)
	if want := decodeJSON(t, `{"id":1,"name":"phone","last_ip":"10.0.0.1"}`); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestProjectNested(t *testing.T) {
	p := projPrincipal(grantWith("users:read"))
	t.Run("list in an object", func(t *testing.T) {
		body := `{"items":[` + userJSON + `,null],"total":2,"group_counts":{"a":{"id":1,"name":"x"},"b":null}}`
		got := projectJSON(t, p, "users:read", schemaRef("ListUsersOutputBody"), body)
		want := decodeJSON(t, `{"items":[{"id":7,"inbounds":[1,2],"next_tariff":{}},null],"total":2,"group_counts":{"a":{},"b":null}}`)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("got %v\nwant %v", got, want)
		}
	})
	t.Run("list at the top", func(t *testing.T) {
		got := projectJSON(t, p, "users:read", &huma.Schema{Type: huma.TypeArray, Items: schemaRef("UserView")}, `[`+userJSON+`]`)
		if want := decodeJSON(t, `[{"id":7,"inbounds":[1,2],"next_tariff":{}}]`); !reflect.DeepEqual(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	})
	t.Run("map at the top", func(t *testing.T) {
		schema := &huma.Schema{Type: huma.TypeObject, AdditionalProperties: schemaRef("TelegramLink")}
		got := projectJSON(t, projPrincipal(grantWith("users:read", addonauth.ClassPII)), "users:read", schema, `{"k":{"id":1,"extra":2}}`)
		if want := decodeJSON(t, `{"k":{"id":1}}`); !reflect.DeepEqual(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	})
	t.Run("schema fields.yaml does not know", func(t *testing.T) {
		got := projectJSON(t, p, "users:read", schemaRef("NotInFieldsYAML"), `{"id":1}`)
		if want := decodeJSON(t, `{}`); !reflect.DeepEqual(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	})
}

func TestProjectRefuses(t *testing.T) {
	pr := NewProjector(testRegistry())
	cases := []struct {
		name   string
		p      Principal
		scope  string
		schema *huma.Schema
		body   string
		is     error
	}{
		{name: "no schema", p: projPrincipal(grantWith("users:read")), scope: "users:read", body: `{"id":1}`, is: ErrUnclassedAnswer},
		{name: "free-form answer", p: projPrincipal(grantWith("users:read")), scope: "users:read", schema: &huma.Schema{Type: huma.TypeObject}, body: `{"id":1}`, is: ErrUnclassedAnswer},
		{name: "scope not granted", p: projPrincipal(grantWith("users.link:read")), scope: "users:read", schema: schemaRef("UserView"), body: `{"id":1}`, is: errScopeNotGranted},
		{name: "scope not in the catalogue", p: projPrincipal(grantWith("users:nothing")), scope: "users:nothing", schema: schemaRef("UserView"), body: `{"id":1}`},
		{name: "body is not the schema", p: projPrincipal(grantWith("users:read")), scope: "users:read", schema: schemaRef("UserView"), body: `[1]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := pr.Project(tc.p, tc.scope, tc.schema, []byte(tc.body))
			if err == nil {
				t.Fatalf("Project gave %s, want an error", out)
			}
			if tc.is != nil && !errors.Is(err, tc.is) {
				t.Errorf("error %v, want %v", err, tc.is)
			}
		})
	}
}

func TestProjectKeepsAnEmptyBody(t *testing.T) {
	out, err := NewProjector(testRegistry()).Project(projPrincipal(grantWith("users:read")), "users:read", nil, nil)
	if err != nil || len(out) != 0 {
		t.Errorf("Project(empty) = %q, %v", out, err)
	}
}

func TestProjectDoesNotEscapeHTML(t *testing.T) {
	out, err := NewProjector(testRegistry()).Project(projPrincipal(grantWith("users:read", addonauth.ClassPII)), "users:read", schemaRef("UserView"), []byte(`{"name":"a<b>&c"}`))
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != `{"name":"a<b>&c"}` {
		t.Errorf("got %s", out)
	}
}

func TestResponseSchema(t *testing.T) {
	user := schemaRef("UserView")
	op := &huma.Operation{Responses: map[string]*huma.Response{
		"200": {Content: map[string]*huma.MediaType{jsonContentType: {Schema: user}}},
		"202": {Content: map[string]*huma.MediaType{"image/png": {}}},
	}}
	if got := ResponseSchema(op, 200); got != user {
		t.Errorf("200: %v", got)
	}
	for _, status := range []int{201, 202} {
		if got := ResponseSchema(op, status); got != nil {
			t.Errorf("%d: %v, want nil", status, got)
		}
	}
}
