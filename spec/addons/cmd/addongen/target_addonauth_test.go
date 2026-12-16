package main

import (
	"testing"

	addonspec "mikan/spec/addons"
)

// An operation the decision would take for a list is a contract error, not a quiet allow.
func TestCheckOperationObjects(t *testing.T) {
	c, err := addonspec.Load()
	if err != nil {
		t.Fatal(err)
	}
	userState := addonspec.Operation{Op: "get-user-state", Method: "GET", Path: "/api/v1/users/{id}/state", Scope: "users:read"}
	refused := map[string]addonAuthOperation{
		"a path object without object:":   {Operation: userState},
		"a required class not optional":   {Operation: withObject(userState, func(o *addonspec.Operation) { o.RequiresFields = []string{"credential"} })},
		"an excluded selector not listed": {Operation: withObject(userState, func(o *addonspec.Operation) { o.ExcludedObjects = []string{"event"} })},
	}
	for name, op := range refused {
		if err := checkOperationObjects(c, op); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	allowed := map[string]addonAuthOperation{
		"with object:":            {Operation: withObject(userState, func(*addonspec.Operation) {})},
		"inside an interaction":   {Operation: userState, interaction: true},
		"a scope without objects": {Operation: addonspec.Operation{Op: "x", Path: "/api/v1/service/{key}", Scope: "service:read"}},
	}
	for name, op := range allowed {
		if err := checkOperationObjects(c, op); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func withObject(op addonspec.Operation, change func(*addonspec.Operation)) addonspec.Operation {
	op.Object = &addonspec.ObjectRef{From: "path", Name: "id", Resource: "user"}
	change(&op)
	return op
}
