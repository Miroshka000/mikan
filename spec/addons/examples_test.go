package addonspec

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Where the manifests authors copy live, seen from this package's directory.
const (
	sdkExamples = "../../sdk/*/examples/*/mikan.addon.json"
	authorDocs  = "../../site/src/content/docs/addons-v3/*.mdx"
)

// jsonBlock is a ```json block of a docs page, indented or not.
var jsonBlock = regexp.MustCompile("(?ms)^[ \t]*```json[^\n]*\n(.*?)\n[ \t]*```")

// manifestPart is a piece of a manifest an example shows and the schema node it must pass.
type manifestPart struct {
	pointer string
	value   any
}

// The manifests of the SDK examples and the manifest pieces of the author docs pass the
// schema: authors copy them, and the panel parses strictly what the docs teach.
func TestManifestExamplesPassSchema(t *testing.T) {
	s := parseSchema(t, "manifest.schema.json", load(t).ManifestSchema)
	sdk, err := filepath.Glob(sdkExamples)
	if err != nil || len(sdk) == 0 {
		t.Fatalf("no SDK example manifests at %s (%v)", sdkExamples, err)
	}
	for _, p := range sdk {
		v, err := decodeJSON(readFile(t, p))
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		reportSchema(t, p, s.validate(v, ""))
	}
	docs, err := filepath.Glob(authorDocs)
	if err != nil || len(docs) == 0 {
		t.Fatalf("no author docs at %s (%v)", authorDocs, err)
	}
	checked := 0
	for _, p := range docs {
		for i, m := range jsonBlock.FindAllStringSubmatch(strings.ReplaceAll(string(readFile(t, p)), "\r\n", "\n"), -1) {
			for _, part := range manifestParts(t, s, m[1]) {
				reportSchema(t, blockName(p, i, part.pointer), s.validate(part.value, part.pointer))
				checked++
			}
		}
	}
	if checked == 0 {
		t.Error("no manifest example found in the author docs")
	}
}

func readFile(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func reportSchema(t *testing.T, where string, errs []string) {
	t.Helper()
	for _, e := range errs {
		t.Errorf("%s: %s", where, e)
	}
}

// blockName names a block of a docs page and the part of the manifest it shows.
func blockName(p string, block int, pointer string) string {
	if pointer == "" {
		pointer = "the manifest"
	}
	return fmt.Sprintf("%s json block %d, %s", filepath.Base(p), block+1, pointer)
}

// manifestParts reads a JSON block of the docs as a manifest or a piece of one: a whole
// manifest, an object of top-level keys or the same keys written as members without braces,
// one permission, or settings fields written as members. Anything else is no manifest
// example; a block that names "manifest": 3 must parse, or it would be skipped silently.
func manifestParts(t *testing.T, s *jsonSchema, block string) []manifestPart {
	t.Helper()
	obj, ok := blockObject(block)
	if !ok {
		if strings.Contains(block, `"manifest": 3`) {
			t.Errorf("a manifest example does not parse: %.80s…", block)
		}
		return nil
	}
	if _, whole := obj["manifest"]; whole {
		return []manifestPart{{"", obj}}
	}
	if keysIn(obj, schemaProperties(s, "")) {
		return membersOf(obj, "/properties/")
	}
	if _, isPermission := obj["scope"]; isPermission && keysIn(obj, schemaProperties(s, "/$defs/permission")) {
		return []manifestPart{{"/$defs/permission", obj}}
	}
	if settingsFields(obj) {
		var out []manifestPart
		for _, name := range slices.Sorted(maps.Keys(obj)) {
			out = append(out, manifestPart{"/$defs/settingField", obj[name]})
		}
		return out
	}
	return nil
}

// blockObject parses a block as a JSON object, or as members of one written without braces.
func blockObject(block string) (map[string]any, bool) {
	for _, text := range []string{block, "{" + block + "}"} {
		if v, err := decodeJSON([]byte(text)); err == nil {
			obj, isObj := v.(map[string]any)
			return obj, isObj
		}
	}
	return nil, false
}

func schemaProperties(s *jsonSchema, pointer string) []string {
	node, err := s.resolve(pointer + "/properties")
	if err != nil {
		return nil
	}
	return slices.Collect(maps.Keys(node.(map[string]any)))
}

func keysIn(obj map[string]any, allowed []string) bool {
	for k := range obj {
		if !slices.Contains(allowed, k) {
			return false
		}
	}
	return len(obj) > 0
}

func membersOf(obj map[string]any, prefix string) []manifestPart {
	out := make([]manifestPart, 0, len(obj))
	for _, k := range slices.Sorted(maps.Keys(obj)) {
		out = append(out, manifestPart{prefix + k, obj[k]})
	}
	return out
}

// settingsFields reports members that read as fields of a settings form: each has a title
// and a type or an enum.
func settingsFields(obj map[string]any) bool {
	for _, v := range obj {
		field, isObj := v.(map[string]any)
		_, titled := field["title"]
		_, typed := field["type"]
		_, enum := field["enum"]
		if !isObj || !titled || !typed && !enum {
			return false
		}
	}
	return len(obj) > 0
}
