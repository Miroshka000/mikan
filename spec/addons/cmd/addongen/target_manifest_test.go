package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	addonspec "mikan/spec/addons"
)

// manifestRulesOf writes the contract's schema after edit has changed it.
func manifestRulesOf(t *testing.T, edit func(root map[string]any)) (string, error) {
	t.Helper()
	c, err := addonspec.Load()
	if err != nil {
		t.Fatal(err)
	}
	var root map[string]any
	if err := json.Unmarshal(c.ManifestSchema, &root); err != nil {
		t.Fatal(err)
	}
	edit(root)
	schema, err := json.Marshal(root)
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	err = writeManifestRules(&b, schema)
	return b.String(), err
}

// at is the object of the schema path names.
func at(t *testing.T, root map[string]any, path ...string) map[string]any {
	t.Helper()
	for _, name := range path {
		next, ok := root[name].(map[string]any)
		if !ok {
			t.Fatalf("the schema has no %v", path)
		}
		root = next
	}
	return root
}

// A constraint the package would not check stops the generator: an unknown keyword, a bound a
// rule reads as none, a reference to nothing, a pattern Go does not compile.
func TestManifestRulesRefuseWhatTheyCannotHold(t *testing.T) {
	for name, edit := range map[string]func(t *testing.T, root map[string]any){
		"an unknown keyword": func(t *testing.T, root map[string]any) {
			at(t, root, "properties", "egress")["contains"] = map[string]any{}
		},
		"an unknown keyword of a definition": func(t *testing.T, root map[string]any) {
			at(t, root, "$defs", "secret", "properties", "hosts")["prefixItems"] = []any{}
		},
		"a largest count of 0": func(t *testing.T, root map[string]any) { at(t, root, "properties", "permissions")["maxItems"] = 0 },
		"a count below 0":      func(t *testing.T, root map[string]any) { at(t, root, "$defs", "ports")["minItems"] = -1 },
		"a bound that is text": func(t *testing.T, root map[string]any) { at(t, root, "$defs", "ports", "items")["minimum"] = "1" },
		"a missing definition": func(t *testing.T, root map[string]any) { delete(at(t, root, "$defs"), "sha256") },
		"another file's rule": func(t *testing.T, root map[string]any) {
			at(t, root, "properties", "version")["$ref"] = "trust.json#/$defs/semver"
		},
		"a lookahead":      func(t *testing.T, root map[string]any) { at(t, root, "$defs", "ns")["pattern"] = "^(?=a)" },
		"the schema false": func(t *testing.T, root map[string]any) { at(t, root, "properties")["homepage"] = false },
		"no type":          func(t *testing.T, root map[string]any) { at(t, root, "$defs", "ns")["type"] = []any{} },
		"an empty enum": func(t *testing.T, root map[string]any) {
			at(t, root, "$defs", "secret", "properties", "delivery")["enum"] = []any{}
		},
		"a default nobody fills": func(t *testing.T, root map[string]any) {
			at(t, root, "$defs", "permission", "properties", "optional")["default"] = true
		},
		"a default that is gone": func(t *testing.T, root map[string]any) {
			delete(at(t, root, "properties", "contacts", "properties", "window_days"), "default")
		},
		"two defaults of the ports": func(t *testing.T, root map[string]any) {
			at(t, root, "$defs", "settingField", "properties", "x-mikan-egress-ports")["default"] = []any{465}
		},
	} {
		if got, err := manifestRulesOf(t, func(root map[string]any) { edit(t, root) }); err == nil {
			t.Errorf("%s: written, %d bytes", name, len(got))
		}
	}
}

// The rules carry the schema's constraints and none of its annotations.
func TestManifestRules(t *testing.T) {
	got, err := manifestRulesOf(t, func(map[string]any) {})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"ports": {items: &rule{maximum: bound(65535), minimum: bound(1), types: []string{"integer"}, }, maxItems: 8, minItems: 1, types: []string{"array"}, unique: true, }`,
		`otherwise: &rule{required: []string{"publisher"}, }`,
		`"default": {}`,
		"var defaultPorts = []int{443}",
		"const defaultWindowDays = 30",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %s", want)
		}
	}
	for _, annotation := range []string{"$comment", "description:", "settingRef names a field"} {
		if strings.Contains(got, annotation) {
			t.Errorf("the rules carry %q", annotation)
		}
	}
}

func TestAPIVersion(t *testing.T) {
	if major, minor, err := apiVersion("3.12"); err != nil || major != 3 || minor != 12 {
		t.Errorf("%d.%d (%v)", major, minor, err)
	}
	for _, bad := range []string{"", "3", "3.x", "x.1", "3.1.0"} {
		if _, _, err := apiVersion(bad); err == nil {
			t.Errorf("%q: read", bad)
		}
	}
}
