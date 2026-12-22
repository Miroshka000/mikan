package main

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	addonspec "mikan/spec/addons"
)

// sdkTestDoc is a document of ten operations with every form a client knows; the emitters of each
// language are held to what they write from it.
const sdkTestDoc = "testdata/sdk/openapi.json"

// sdkTestContract is the contract with the operations of sdkTestDoc in place of its own.
func sdkTestContract(t *testing.T) *addonspec.Contract {
	t.Helper()
	c, err := addonspec.Load()
	if err != nil {
		t.Fatal(err)
	}
	c.Fields = map[string]map[string]string{
		"openapi.Thing": {"id": "public", "name": "pii", "note": "admin", "till": "public", "state": "public", "tags": "public",
			"part": "public", "owner_ip": "pii", "parent": "public"},
		"openapi.Part": {"weight": "public", "limits": "public", "icon": "public", "extra": "public", "on": "public"},
	}
	one := &addonspec.ObjectRef{From: "path", Name: "id", Resource: "user"}
	part := &addonspec.ObjectRef{From: "path", Name: "thing_id", Resource: "user"}
	c.Operations = []addonspec.OperationsFile{{Operations: []addonspec.Operation{
		{Op: "list-things", Method: "GET", Path: "/things", Scope: "users:read", Lists: "users"},
		{Op: "create-thing", Method: "POST", Path: "/things", Scope: "users:write", Lists: addonspec.ListsNone, Idempotency: "required",
			BodyScopes: map[string]string{"fields": "users.fields:write"}},
		{Op: "get-thing", Method: "GET", Path: "/things/{id}", Scope: "users:read", Object: one},
		{Op: "delete-thing", Method: "DELETE", Path: "/things/{id}", Scope: "users:write", Object: one, Idempotency: "required"},
		{Op: "update-part", Method: "PATCH", Path: "/things/{thing_id}/parts/{type}", Scope: "users:write", Object: part, Idempotency: "required"},
		{Op: "get-thing-image", Method: "GET", Path: "/things/{id}/image", Scope: "users:read", Object: one},
		{Op: "put-thing-image", Method: "PUT", Path: "/things/{id}/image", Scope: "users:write", Object: one, Idempotency: "required"},
		{Op: "grant-thing", Method: "POST", Path: "/things/{id}/grant", Scope: "users:grant", Object: one, Idempotency: "required"},
	}}}
	c.AddonAPI.Areas = []addonspec.AddonAPIArea{{Operations: []addonspec.AddonAPIOperation{
		{Op: "act-account", Method: "POST", Path: "/accounts/{account}/act", Scope: "accounts:act", Interaction: "required", Rate: addonspec.RateRead},
		{Op: "get-addon-state", Method: "GET", Path: "/addon/state"},
	}}}
	return c
}

func sdkTestModel(t *testing.T) *sdkModel {
	t.Helper()
	doc, err := os.ReadFile(sdkTestDoc)
	if err != nil {
		t.Fatal(err)
	}
	m, err := buildSDKModel(sdkTestContract(t), doc, fstest.MapFS{})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// What a client has no form for stops the generator and names the operation.
func TestSDKModelRefuses(t *testing.T) {
	doc, err := os.ReadFile(sdkTestDoc)
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct{ old, now, want string }{
		"a header":                 {`"name": "hidden", "in": "query"`, `"name": "hidden", "in": "header"`, "list-things"},
		"two successes":            {`"responses": {"201": {`, `"responses": {"200": {"description": "OK"}, "201": {`, "create-thing"},
		"a choice":                 {`"tags": {"type": "array", "items": {"type": "string"}}, "till"`, `"tags": {"oneOf": [{"type": "string"}]}, "till"`, "Create-thingRequest.tags"},
		"two types":                {`"type": ["string", "null"], "format": "date-time"}, "state"`, `"type": ["string", "integer"]}, "state"`, "Thing.till"},
		"an object without a name": {`"part": {"$ref": "#/components/schemas/Part"}}},`, `"part": {"type": "object", "properties": {"a": {"type": "string"}}}}},`, "Create-thingRequest.part"},
		"another path":             {`"/things/{id}/grant"`, `"/things/{id}/grants"`, "grant-thing"},
		"two tags":                 {`"tags": ["accounts"]`, `"tags": ["accounts", "bot"]`, "act-account"},
	} {
		changed := strings.Replace(string(doc), c.old, c.now, 1)
		if changed == string(doc) {
			t.Fatalf("%s: the document did not change", name)
		}
		if _, err := buildSDKModel(sdkTestContract(t), []byte(changed), fstest.MapFS{}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want an error of %s", name, err, c.want)
		}
	}
}

// An operation the contract has closed since the document was written is not in the clients: the
// document is made from the tables this generator writes, so it follows a run later.
func TestSDKModelFollowsTheContract(t *testing.T) {
	doc, err := os.ReadFile(sdkTestDoc)
	if err != nil {
		t.Fatal(err)
	}
	c := sdkTestContract(t)
	ops := c.Operations[0].Operations
	ops[0].Scope, ops[0].Lists, ops[0].Never = "", "", "server"
	c.Operations[0].Operations = slices.DeleteFunc(ops, func(op addonspec.Operation) bool { return op.Op == "get-thing" })
	m, err := buildSDKModel(c, doc, fstest.MapFS{})
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range m.Operations {
		if op.Op == "list-things" || op.Op == "get-thing" {
			t.Errorf("%s is open", op.Op)
		}
	}
	if len(m.Operations) != 8 { // of ten
		t.Errorf("%d operations, want 8", len(m.Operations))
	}
}

// An operation is of the first release that had it open; one no release has is of the minor the
// contract describes.
func TestOperationsSince(t *testing.T) {
	c, err := addonspec.Load()
	if err != nil {
		t.Fatal(err)
	}
	c.Features.AddonAPI = "3.10"
	history := fstest.MapFS{}
	for _, version := range []string{"3.0", "3.2", "3.9"} {
		err := fs.WalkDir(addonspec.Files(), ".", func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			b, err := fs.ReadFile(addonspec.Files(), p)
			text := strings.ReplaceAll(string(b), "\r\n", "\n")
			if version == "3.0" {
				text = strings.Replace(text, "op: extend-user\n", "op: extend-user-later\n", 1)
			}
			text = strings.Replace(text, "op: get-user\n", "op: get-user-later\n", 1)
			history["history/"+version+"/"+p] = &fstest.MapFile{Data: []byte(text)}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	since, err := operationsSince(c, history)
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"list-users": "3.0", "extend-user": "3.2", "get-user": "3.10", "extend-user-later": ""} {
		if since[id] != want {
			t.Errorf("%s: since %q, want %q", id, since[id], want)
		}
	}
	history["history/next/x"] = &fstest.MapFile{}
	if _, err := operationsSince(c, history); err == nil {
		t.Error("a folder that is no minor is taken")
	}
}

// A schema of an answer without a class comes out empty: the panel gives an addon nothing of it,
// and the client has a type without fields.
func TestSDKAnswersHaveFields(t *testing.T) {
	c, err := addonspec.Load()
	if err != nil {
		t.Fatal(err)
	}
	m, err := loadSDKModel(c)
	if err != nil {
		t.Fatal(err)
	}
	for _, typ := range m.Types {
		if len(typ.Fields) == 0 {
			t.Errorf("%s has no field an addon may see: class it in spec/addons/fields.yaml", typ.Name)
		}
	}
	groups := map[string]bool{}
	for _, op := range m.Operations {
		groups[op.Group] = true
	}
	if !groups["users"] || !groups[sdkRuntimeGroup] {
		t.Errorf("the tags %v", slices.Sorted(maps.Keys(groups)))
	}
}

// golden compares files with testdata/sdk/<dir>, and writes them there with -update.
func golden(t *testing.T, dir string, files map[string][]byte) {
	t.Helper()
	for p, got := range files {
		file := filepath.Join("testdata", "sdk", dir, filepath.Base(p)+".golden")
		if *updateSDKGolden {
			if err := os.WriteFile(file, got, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != strings.ReplaceAll(string(want), "\r\n", "\n") {
			t.Errorf("%s is another; look at it with go test ./spec/addons/cmd/addongen -run Golden -update and git diff", file)
		}
	}
}
