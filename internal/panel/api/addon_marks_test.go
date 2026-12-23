package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	addonspec "mikan/spec/addons"
)

// Registering an operation the contract would not mark as it stands does not start the panel.
func TestAddonMarksRefuseARegistration(t *testing.T) {
	getUser := mustMark(t, "get-user")
	tests := []struct {
		name string
		op   huma.Operation
		want string
	}{
		{"unknown to the contract", huma.Operation{OperationID: "no-such-operation", Method: http.MethodGet, Path: "/api/v1/no-such"},
			"no-such-operation needs exactly one of scope and never"},
		{"another method", huma.Operation{OperationID: "get-user", Method: http.MethodDelete, Path: getUser.Path},
			"get-user is DELETE /api/v1/users/{id}, spec/addons/operations says GET /api/v1/users/{id}"},
		{"another path", huma.Operation{OperationID: "get-user", Method: getUser.Method, Path: "/api/v1/users/{user}"},
			"get-user is GET /api/v1/users/{user}, spec/addons/operations says GET /api/v1/users/{id}"},
		{"no parameter for the object", huma.Operation{OperationID: "get-user", Method: getUser.Method, Path: getUser.Path},
			"get-user has no path parameter id"},
		{"hidden, so never marked", huma.Operation{OperationID: "list-users", Method: http.MethodGet, Path: "/api/v1/users", Hidden: true},
			"list-users is routed without its addon mark"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := newMarkedAPI(http.NewServeMux(), huma.DefaultConfig("test", "1"))
			msg := panicOf(func() {
				huma.Register(api, tt.op, func(context.Context, *struct{}) (*struct{}, error) { return nil, nil })
			})
			if !strings.Contains(msg, tt.want) {
				t.Errorf("panic %q, want %q", msg, tt.want)
			}
		})
	}
}

// A mark written into one operation stays on it: operations share their Metadata and
// Extensions maps, and a shared map must not carry the mark of the last one registered.
func TestAddonMarksDoNotLeakThroughSharedMaps(t *testing.T) {
	api := newMarkedAPI(http.NewServeMux(), huma.DefaultConfig("test", "1"))
	shared, sharedExt := map[string]any{"sessionOnly": true}, map[string]any{"x-session-only": true}
	for _, id := range []string{"create-api-key", "list-users"} {
		m := mustMark(t, id)
		huma.Register(api, huma.Operation{OperationID: id, Method: m.Method, Path: m.Path, Metadata: shared, Extensions: sharedExt},
			func(context.Context, *struct{}) (*struct{}, error) { return nil, nil })
	}
	if len(shared) != 1 || len(sharedExt) != 1 {
		t.Errorf("the shared maps were written: %v %v", shared, sharedExt)
	}
}

func mustMark(t *testing.T, id string) addonauth.Mark {
	t.Helper()
	m, ok := addonauth.MarkOf(id)
	if !ok {
		t.Fatalf("%s is not in the contract", id)
	}
	return m
}

// panicOf is the message f panics with, "" when it returns.
func panicOf(f func()) (msg string) {
	defer func() {
		if r := recover(); r != nil {
			msg = fmt.Sprint(r)
		}
	}()
	f()
	return ""
}

// The exported document marks every operation with exactly one of x-mikan-scope and
// x-mikan-never, its route and x-mikan-* are what spec/addons/operations says, and every
// operation of the contract is registered (spec §4.5, §6.2). An operation of addon_api.yaml
// is marked x-mikan-addon-only, with its scope when it has one.
func TestAddonMarksFollowTheContract(t *testing.T) {
	c, err := addonspec.Load()
	if err != nil {
		t.Fatal(err)
	}
	exported := exportedMarks(t)
	for _, op := range c.AllOperations() {
		got, ok := exported[op.Op]
		if !ok {
			t.Errorf("%s of spec/addons/operations is not registered", op.Op)
			continue
		}
		delete(exported, op.Op)
		if want := op.Method + " " + op.Path; got.route != want {
			t.Errorf("%s: registered as %s, the contract says %s", op.Op, got.route, want)
		}
		if _, scoped := got.marks["x-mikan-scope"]; scoped == (got.marks["x-mikan-never"] != nil) {
			t.Errorf("%s: needs exactly one of x-mikan-scope and x-mikan-never, has %v", op.Op, got.marks)
		}
		if want := jsonOf(t, contractExtensions(op)); !reflect.DeepEqual(got.marks, want) {
			t.Errorf("%s: x-mikan-* are %v, the contract says %v", op.Op, got.marks, want)
		}
	}
	addonOnly := addonOnlyOps(c)
	for id, got := range exported {
		op, ok := addonOnly[id]
		if !ok {
			t.Errorf("%s is registered but not in spec/addons/operations", id)
			continue
		}
		if want := jsonOf(t, addonOnlyExtensions(op)); !reflect.DeepEqual(got.marks, want) {
			t.Errorf("%s: x-mikan-* are %v, addon_api.yaml says %v", id, got.marks, want)
		}
	}
}

// addonOnlyExtensions are the extensions of an operation of addon_api.yaml: addon-only, with
// its scope when it needs one.
func addonOnlyExtensions(op addonspec.AddonAPIOperation) map[string]any {
	ext := map[string]any{"x-mikan-addon-only": true}
	if op.Scope != "" {
		ext["x-mikan-scope"] = op.Scope
	}
	if op.Object != nil {
		ext["x-mikan-object"] = map[string]string{"from": op.Object.From, "name": op.Object.Name, "resource": op.Object.Resource}
	}
	if op.Lists != "" {
		ext["x-mikan-lists"] = op.Lists
	}
	if len(op.Budget) > 0 {
		ext["x-mikan-budget"] = op.Budget
	}
	if op.Idempotency != "" {
		ext["x-mikan-idempotency"] = op.Idempotency
	}
	if op.Interaction != "" {
		ext["x-mikan-interaction"] = op.Interaction
	}
	return ext
}

// The middleware finds the mark on the operation.
func TestAddonMarksAreInTheMetadata(t *testing.T) {
	for id, op := range registeredOps(t) {
		got, _ := op.Metadata[addonMarkKey].(addonauth.Mark)
		if want, _ := addonauth.MarkOf(id); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: metadata mark %+v, want %+v", id, got, want)
		}
	}
}

// exportedOperation is an operation of the exported document: its route ("GET /api/v1/...")
// and its x-mikan-* extensions as JSON reads them back.
type exportedOperation struct {
	route string
	marks map[string]any
}

// exportedMarks are the operations of the document the panel exports (cmd/mikan openapi)
// by operationId.
func exportedMarks(t *testing.T) map[string]exportedOperation {
	t.Helper()
	_, api, err := New(Deps{Now: time.Now})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(api.OpenAPI())
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Paths map[string]map[string]map[string]any `json:"paths"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	out := map[string]exportedOperation{}
	for path, item := range doc.Paths {
		for method, op := range item {
			id, _ := op["operationId"].(string)
			marks := map[string]any{}
			for key, v := range op {
				if strings.HasPrefix(key, "x-mikan-") {
					marks[key] = v
				}
			}
			out[id] = exportedOperation{route: strings.ToUpper(method) + " " + path, marks: marks}
		}
	}
	return out
}

// contractExtensions are the extensions an operation of spec/addons/operations should carry,
// built from the contract itself rather than from the generated tables.
func contractExtensions(op addonspec.Operation) map[string]any {
	if op.Never != "" {
		return map[string]any{"x-mikan-never": op.Never}
	}
	ext := map[string]any{"x-mikan-scope": op.Scope}
	if op.Object != nil {
		ext["x-mikan-object"] = map[string]string{"from": op.Object.From, "name": op.Object.Name, "resource": op.Object.Resource}
	}
	if op.Lists != "" {
		ext["x-mikan-lists"] = op.Lists
	}
	if len(op.BodyScopes) > 0 {
		ext["x-mikan-body-scopes"] = op.BodyScopes
	}
	if op.Idempotency != "" {
		ext["x-mikan-idempotency"] = op.Idempotency
	}
	if len(op.Budget) > 0 {
		ext["x-mikan-budget"] = op.Budget
	}
	return ext
}

func jsonOf(t *testing.T, v any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}
