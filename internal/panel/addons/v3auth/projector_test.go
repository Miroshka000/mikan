package v3auth

import (
	"encoding/json"
	"errors"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/spec"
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
		"online_ips":    {Type: huma.TypeArray, Items: strSchema},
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
	schemas["UserOnlineView"] = objectSchema(map[string]*huma.Schema{"node_id": numSchema, "online_ips": {Type: huma.TypeArray, Items: strSchema}})
	schemas["Account"] = objectSchema(map[string]*huma.Schema{"lang": strSchema, "subscriptions": {Type: huma.TypeArray, Items: schemaRef("AccountSubscription")}})
	schemas["AccountSubscription"] = objectSchema(map[string]*huma.Schema{"user": numSchema, "name": strSchema, "devices": {Type: huma.TypeArray, Items: schemaRef("AccountDevice")}})
	schemas["AccountDevice"] = objectSchema(map[string]*huma.Schema{"id": numSchema, "name": strSchema})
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
	out, _, err := NewProjector(testRegistry()).Project(p, scope, schema, []byte(body))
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
			want: `{"id":7,"inbounds":[1,2],"custom_fields":{},"next_tariff":{}}`,
		},
		{
			// pii opens the name and the Telegram link with its nested pii fields; the
			// credential and the admin's fields stay closed.
			name: "pii", grant: grantWith("users:read", addonauth.ClassPII), scope: "users:read",
			want: `{"id":7,"name":"Ann","inbounds":[1,2],"custom_fields":{},"next_tariff":{},"telegram":{"id":42,"name":"Ann","username":"ann"}}`,
		},
		{
			// A grant cannot open what the scope does not offer: credential is only the base of
			// users.link:read, admin and secret are nobody's.
			name: "classes the scope does not offer", scope: "users:read",
			grant: grantWith("users:read", addonauth.ClassCredential, addonauth.ClassAdmin, addonauth.ClassSecret),
			want:  `{"id":7,"inbounds":[1,2],"custom_fields":{},"next_tariff":{}}`,
		},
		{
			// users.link:read is the credential's own scope: links, nested ones too, but no pii.
			name: "credential", grant: grantWith("users.link:read"), scope: "users.link:read",
			want: `{"id":7,"inbounds":[1,2],"custom_fields":{},"next_tariff":{},"sub_url":"https://s/x","legacy":{"source":"marzban","url":"https://old/x"}}`,
		},
		{
			// The class follows the answer's scope, not every scope of the grant.
			name: "credential of another scope", scope: "users:read",
			grant: addonauth.Grant{"users:read": {}, "users.link:read": {}},
			want:  `{"id":7,"inbounds":[1,2],"custom_fields":{},"next_tariff":{}}`,
		},
		{
			// The admin's own fields show in the reads of users:read alone, by a scope of their own.
			name: "the admin's own fields", scope: "users:read",
			grant: addonauth.Grant{"users:read": {}, "users.fields:read": {}},
			want:  `{"id":7,"inbounds":[1,2],"custom_fields":{"k":"v"},"next_tariff":{}}`,
		},
		{
			name: "the admin's own fields in a change", scope: "users:write",
			grant: addonauth.Grant{"users:write": {}, "users.fields:read": {}},
			want:  `{"id":7,"inbounds":[1,2],"custom_fields":{},"next_tariff":{}}`,
		},
		{
			// Its pii is that of the fields, no name of a subscriber.
			name: "pii of the fields' scope", grant: grantWith("users.fields:write", addonauth.ClassPII), scope: "users.fields:write",
			want: `{"id":7,"inbounds":[1,2],"custom_fields":{},"next_tariff":{}}`,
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

// A device goes out by the installation's handle alone: a HWID a handler left in its place does not.
func TestProjectDeviceHandles(t *testing.T) {
	handle := DeviceHandle(NewHandleKey(), "phone-0123456789")
	for value, passes := range map[string]bool{`"` + handle + `"`: true, `""`: true, `"phone-0123456789"`: false, `"hwid_phone"`: false, `7`: false} {
		want := `{"id":1}`
		if passes {
			want = `{"id":1,"hwid":` + value + `}`
		}
		got := projectJSON(t, projPrincipal(grantWith("devices:read")), "devices:read", schemaRef("BoundDeviceView"), `{"id":1,"hwid":`+value+`}`)
		if !reflect.DeepEqual(got, decodeJSON(t, want)) {
			t.Errorf("%s: got %v, want %s", value, got, want)
		}
	}
}

func TestProjectNeverSecret(t *testing.T) {
	body := `{"id":1,"hwid":"abc","name":"phone","last_ip":"10.0.0.1"}`
	got := projectJSON(t, projPrincipal(grantWith("devices:read", addonauth.ClassPII, addonauth.ClassSecret)), "devices:read", schemaRef("BoundDeviceView"), body)
	if want := decodeJSON(t, `{"id":1,"name":"phone","last_ip":"10.0.0.0/24"}`); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// Outside traffic.detail:read an address of class pii reaches an addon only as its network:
// /24 of IPv4, /48 of IPv6 (§9.1, §9.4). What is no address does not reach it at all.
func TestProjectCutsIPsToNetworks(t *testing.T) {
	devices := projPrincipal(grantWith("devices:read", addonauth.ClassPII))
	users := projPrincipal(grantWith("users:read", addonauth.ClassPII))
	lastIP := func(v string) string { return `{"id":1,"last_ip":` + v + `}` }
	onlineIPs := func(v string) string { return `{"id":7,"online_ips":` + v + `}` }
	cases := []struct {
		name, scope, schema string
		p                   Principal
		body, want          string
	}{
		{"IPv4", "devices:read", "BoundDeviceView", devices, lastIP(`"203.0.113.45"`), lastIP(`"203.0.113.0/24"`)},
		{"IPv6", "devices:read", "BoundDeviceView", devices, lastIP(`"2001:db8:1234:5678::9"`), lastIP(`"2001:db8:1234::/48"`)},
		{"IPv4 in IPv6", "devices:read", "BoundDeviceView", devices, lastIP(`"::ffff:203.0.113.45"`), lastIP(`"203.0.113.0/24"`)},
		{"IPv6 with a zone", "devices:read", "BoundDeviceView", devices, lastIP(`"fe80::1:2:3:4%eth0"`), lastIP(`"fe80::/48"`)},
		{"no address", "devices:read", "BoundDeviceView", devices, lastIP(`"router.example"`), `{"id":1}`},
		{"address and port", "devices:read", "BoundDeviceView", devices, lastIP(`"203.0.113.45:443"`), `{"id":1}`},
		{"empty", "devices:read", "BoundDeviceView", devices, lastIP(`""`), `{"id":1}`},
		{"a network cut already", "devices:read", "BoundDeviceView", devices, lastIP(`"203.0.113.0/24"`), lastIP(`"203.0.113.0/24"`)},
		{"a smaller network", "devices:read", "BoundDeviceView", devices, lastIP(`"203.0.113.128/25"`), `{"id":1}`},
		{"an address with a mask", "devices:read", "BoundDeviceView", devices, lastIP(`"203.0.113.45/24"`), `{"id":1}`},
		{"no string", "devices:read", "BoundDeviceView", devices, lastIP(`7`), `{"id":1}`},
		{"null", "devices:read", "BoundDeviceView", devices, lastIP(`null`), lastIP(`null`)},
		{"list", "users:read", "UserView", users, onlineIPs(`["198.51.100.77","198.51.100.78","2001:db8:1234:5678::9"]`),
			onlineIPs(`["198.51.100.0/24","198.51.100.0/24","2001:db8:1234::/48"]`)},
		{"list with what is no address", "users:read", "UserView", users, onlineIPs(`["x","198.51.100.77",5,null,"",["10.0.0.1"]]`),
			onlineIPs(`["198.51.100.0/24"]`)},
		{"empty list", "users:read", "UserView", users, onlineIPs(`[]`), onlineIPs(`[]`)},
		{"list of no list", "users:read", "UserView", users, onlineIPs(`{"a":"198.51.100.77"}`), `{"id":7}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := projectJSON(t, tc.p, tc.scope, schemaRef(tc.schema), tc.body)
			if want := decodeJSON(t, tc.want); !reflect.DeepEqual(got, want) {
				t.Errorf("got %v, want %v", got, want)
			}
		})
	}
}

// traffic.detail:read is the consent to see online IPs: its answers keep the addresses whole,
// while the same grant's other scopes cut them.
func TestProjectKeepsIPsUnderTrafficDetail(t *testing.T) {
	grant := grantWith("traffic.detail:read")
	grant["users:read"] = addonauth.Permission{Objects: []addonauth.Selector{addonauth.SelectorAll}, Fields: []addonauth.FieldClass{addonauth.ClassPII}}
	ips := `["198.51.100.77","2001:db8:1234:5678::9"]`
	online := `{"node_id":1,"online_ips":` + ips + `}`
	if got := projectJSON(t, projPrincipal(grant), "traffic.detail:read", schemaRef("UserOnlineView"), online); !reflect.DeepEqual(got, decodeJSON(t, online)) {
		t.Errorf("traffic.detail:read: got %v, want the addresses whole", got)
	}
	want := decodeJSON(t, `{"id":7,"online_ips":["198.51.100.0/24","2001:db8:1234::/48"]}`)
	if got := projectJSON(t, projPrincipal(grant), "users:read", schemaRef("UserView"), `{"id":7,"online_ips":`+ips+`}`); !reflect.DeepEqual(got, want) {
		t.Errorf("users:read beside traffic.detail:read: got %v, want %v", got, want)
	}
}

// A schema of the parts opens by its own scope's classes besides the answer's, when the grant has that
// scope for the interlocutor; one part opens nothing of another under it, nor of the rest.
func TestProjectParts(t *testing.T) {
	perm := func(object addonauth.Selector, fields ...addonauth.FieldClass) addonauth.Permission {
		return addonauth.Permission{Objects: []addonauth.Selector{object}, Fields: fields}
	}
	account := perm(addonauth.SelectorSubject)
	closed := `{"lang":"ru","subscriptions":[{"user":1,"devices":[{"id":7}]}]}`
	for name, c := range map[string]struct {
		grant addonauth.Grant
		want  string
	}{
		"the answer's scope alone":     {addonauth.Grant{"accounts:read": account}, closed},
		"the part's scope without pii": {addonauth.Grant{"accounts:read": account, "users:read": perm(addonauth.SelectorSubject)}, closed},
		"of other objects": {addonauth.Grant{"accounts:read": account, "users:read": perm(addonauth.SelectorOwn, addonauth.ClassPII),
			"devices:read": perm(addonauth.SelectorContacts, addonauth.ClassPII)}, closed},
		"the subscription": {addonauth.Grant{"accounts:read": account, "users:read": perm(addonauth.SelectorSubject, addonauth.ClassPII)},
			`{"lang":"ru","subscriptions":[{"user":1,"name":"Ann","devices":[{"id":7}]}]}`},
		"the device": {addonauth.Grant{"accounts:read": account, "devices:read": perm(addonauth.SelectorAll, addonauth.ClassPII)},
			`{"lang":"ru","subscriptions":[{"user":1,"devices":[{"id":7,"name":"Ann's phone"}]}]}`},
	} {
		got := projectJSON(t, projPrincipal(c.grant), "accounts:read", schemaRef("Account"),
			`{"lang":"ru","subscriptions":[{"user":1,"name":"Ann","devices":[{"id":7,"name":"Ann's phone"}]}]}`)
		if want := decodeJSON(t, c.want); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %v, want %v", name, got, want)
		}
	}
}

// ipFieldName is how fields.yaml names a field of IP addresses: ip or ips as a word of the
// snake_case name (ip, last_ip, online_ips, ip_from).
var ipFieldName = regexp.MustCompile(`(^|_)ips?(_|$)`)

// Every field of class pii named as an address is in ipFields, so a new one is cut to its
// network rather than sent whole; every row of ipFields is such a field of fields.yaml, so a
// rename there does not leave the table pointing at nothing (§9.4). The projector reads the
// OpenAPI schemas only, so the model.* keys are not its to check.
func TestIPFieldsCoverEveryAddress(t *testing.T) {
	for key, fields := range spec.FieldClasses {
		if !strings.HasPrefix(key, schemaKeyPrefix) {
			continue
		}
		for name, class := range fields {
			if class == spec.FieldPii && ipFieldName.MatchString(name) && !slices.Contains(ipFields[key], name) {
				t.Errorf("%s.%s: an address of class pii that ipFields does not cut", key, name)
			}
		}
	}
	for key, names := range ipFields {
		for _, name := range names {
			if spec.FieldClasses[key][name] != spec.FieldPii {
				t.Errorf("ipFields: %s.%s is no field of class pii in fields.yaml", key, name)
			}
		}
	}
}

func TestProjectNested(t *testing.T) {
	p := projPrincipal(grantWith("users:read"))
	t.Run("list in an object", func(t *testing.T) {
		body := `{"items":[` + userJSON + `,null],"total":2,"group_counts":{"a":{"id":1,"name":"x"},"b":null}}`
		got := projectJSON(t, p, "users:read", schemaRef("ListUsersOutputBody"), body)
		want := decodeJSON(t, `{"items":[{"id":7,"inbounds":[1,2],"custom_fields":{},"next_tariff":{}},null],"total":2,"group_counts":{"a":{},"b":null}}`)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("got %v\nwant %v", got, want)
		}
	})
	t.Run("list at the top", func(t *testing.T) {
		got := projectJSON(t, p, "users:read", &huma.Schema{Type: huma.TypeArray, Items: schemaRef("UserView")}, `[`+userJSON+`]`)
		if want := decodeJSON(t, `[{"id":7,"inbounds":[1,2],"custom_fields":{},"next_tariff":{}}]`); !reflect.DeepEqual(got, want) {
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

// The objects with personal data are counted by what is left of the answer: each of a list, once
// however many of its fields and parts have some.
func TestProjectCountsPersonalObjects(t *testing.T) {
	pii := grantWith("users:read", addonauth.ClassPII)
	list := func(users ...string) string { return `{"items":[` + strings.Join(users, ",") + `],"total":1}` }
	account := grantWith("accounts:read")
	account["users:read"], account["devices:read"] = pii["users:read"], grantWith("devices:read", addonauth.ClassPII)["devices:read"]
	for _, c := range []struct {
		name         string
		grant        addonauth.Grant
		scope        string
		schema, body string
		want         int
	}{
		{"a list", pii, "users:read", "ListUsersOutputBody", list(userJSON, userJSON, `{"id":3}`), 2},
		{"a list without pii", grantWith("users:read"), "users:read", "ListUsersOutputBody", list(userJSON, userJSON), 0},
		{"fields that say nothing", pii, "users:read", "ListUsersOutputBody", list(`{"id":3,"name":"","online_ips":[],"telegram":{"id":0,"name":""}}`), 0},
		{"a part alone", pii, "users:read", "UserView", `{"id":3,"telegram":{"id":42}}`, 1},
		{"a link", grantWith("users.link:read"), "users.link:read", "UserView", userJSON, 1},
		{"subscriptions with devices", account, "accounts:read", "Account",
			`{"subscriptions":[{"user":1,"name":"Phone","devices":[{"id":1,"name":"Pixel"},{"id":2,"name":"iPad"}]},{"user":2,"name":"TV"}]}`, 2},
	} {
		_, got, err := NewProjector(testRegistry()).Project(projPrincipal(c.grant), c.scope, schemaRef(c.schema), []byte(c.body))
		if err != nil || got != c.want {
			t.Errorf("%s: %d objects, %v, want %d", c.name, got, err, c.want)
		}
	}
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
			out, _, err := pr.Project(tc.p, tc.scope, tc.schema, []byte(tc.body))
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
	out, _, err := NewProjector(testRegistry()).Project(projPrincipal(grantWith("users:read")), "users:read", nil, nil)
	if err != nil || len(out) != 0 {
		t.Errorf("Project(empty) = %q, %v", out, err)
	}
}

func TestProjectDoesNotEscapeHTML(t *testing.T) {
	out, _, err := NewProjector(testRegistry()).Project(projPrincipal(grantWith("users:read", addonauth.ClassPII)), "users:read", schemaRef("UserView"), []byte(`{"name":"a<b>&c"}`))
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
