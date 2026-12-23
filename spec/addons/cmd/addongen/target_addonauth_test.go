package main

import (
	"testing"

	addonspec "mikan/spec/addons"
)

// An operation whose objects the contract leaves unsaid is a contract error, not a quiet allow.
func TestCheckOperationObjects(t *testing.T) {
	c, err := addonspec.Load()
	if err != nil {
		t.Fatal(err)
	}
	userState := addonspec.Operation{Op: "get-user-state", Method: "GET", Path: "/api/v1/users/{id}/state", Scope: "users:read"}
	list := addonspec.Operation{Op: "list-x", Method: "GET", Path: "/api/v1/x", Scope: "users:read", Lists: "users"}
	refused := map[string]addonAuthOperation{
		"a list without lists:":               {Operation: with(list, func(o *addonspec.Operation) { o.Lists = "" })},
		"an unknown value of lists:":          {Operation: with(list, func(o *addonspec.Operation) { o.Lists = "user" })},
		"lists: of another scope's objects":   {Operation: with(list, func(o *addonspec.Operation) { o.Lists = "payments" })},
		"lists: beside object:":               {Operation: withObject(userState, func(o *addonspec.Operation) { o.Lists = "users" })},
		"lists: inside an interaction":        {Operation: list, interaction: true},
		"lists: under a scope without them":   {Operation: with(list, func(o *addonspec.Operation) { o.Scope = "service:read" })},
		"lists: of a never operation":         {Operation: with(list, func(o *addonspec.Operation) { o.Scope, o.Never = "", "server" })},
		"a path object under lists: none":     {Operation: with(userState, func(o *addonspec.Operation) { o.Lists = addonspec.ListsNone })},
		"a body field of an unknown scope":    {Operation: withObject(userState, func(o *addonspec.Operation) { o.BodyScopes = map[string]string{"disabled": "users:disable"} })},
		"a body field of the operation's own": {Operation: withObject(userState, func(o *addonspec.Operation) { o.BodyScopes = map[string]string{"name": "users:read"} })},
		"a path object without object:":       {Operation: userState},
		"a required class not optional":       {Operation: withObject(userState, func(o *addonspec.Operation) { o.RequiresFields = []string{"credential"} })},
		"an excluded selector not listed":     {Operation: withObject(userState, func(o *addonspec.Operation) { o.ExcludedObjects = []string{"event"} })},
	}
	for name, op := range refused {
		if err := checkOperationObjects(c, op); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	allowed := map[string]addonAuthOperation{
		"a list":                    {Operation: list},
		"a list of a node's people": {Operation: with(userState, func(o *addonspec.Operation) { o.Lists = "users" })},
		"with object:":              {Operation: withObject(userState, func(*addonspec.Operation) {})},
		"inside an interaction":     {Operation: userState, interaction: true},
		"a scope without objects":   {Operation: addonspec.Operation{Op: "x", Path: "/api/v1/service/{key}", Scope: "service:read"}},
	}
	for name, op := range allowed {
		if err := checkOperationObjects(c, op); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func withObject(op addonspec.Operation, change func(*addonspec.Operation)) addonspec.Operation {
	op.Object = &addonspec.ObjectRef{From: "path", Name: "id", Resource: "user"}
	return with(op, change)
}

func with(op addonspec.Operation, change func(*addonspec.Operation)) addonspec.Operation {
	change(&op)
	return op
}
