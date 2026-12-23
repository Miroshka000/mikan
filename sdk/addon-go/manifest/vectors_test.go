package manifest

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// fixtures holds the manifests this package, the schema's own tests (spec/addons) and the
// marketplace's validators agree on.
const fixtures = "../../../testdata/addons-v3/manifests"

// manifestCase is a case of a table of invalid/: a valid manifest with an edit.
type manifestCase struct {
	Rule    string                     `json:"rule"`
	Name    string                     `json:"name"`
	Base    string                     `json:"base"`
	Set     map[string]json.RawMessage `json:"set"`
	Drop    []string                   `json:"drop"`
	Pointer string                     `json:"pointer"`
	Code    string                     `json:"code"`
}

func (c manifestCase) String() string { return c.Rule + c.Name }

func readFixture(t testing.TB, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(fixtures, filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// readCases reads a table of invalid/, base and code filled in.
func readCases(t *testing.T, name string) []manifestCase {
	t.Helper()
	var table struct {
		Cases []manifestCase `json:"cases"`
	}
	if err := json.Unmarshal(readFixture(t, "invalid/"+name), &table); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if len(table.Cases) == 0 {
		t.Fatalf("%s has no cases", name)
	}
	for i := range table.Cases {
		c := &table.Cases[i]
		if c.Base == "" {
			c.Base = "full"
		}
		if c.Code == "" {
			c.Code = CodeInvalid
		}
	}
	return table.Cases
}

// document is the case's manifest as a decoded value.
func (c manifestCase) document(t *testing.T) any {
	t.Helper()
	doc := decodeTree(t, readFixture(t, "valid/"+c.Base+".json"))
	for _, pointer := range slices.Sorted(maps.Keys(c.Set)) {
		value := decodeTree(t, c.Set[pointer])
		if pointer == "" {
			return value
		}
		edit(t, doc, pointer, func(parent map[string]any, key string) { parent[key] = value },
			func(parent []any, i int) { parent[i] = value })
	}
	for _, pointer := range c.Drop {
		edit(t, doc, pointer, func(parent map[string]any, key string) { delete(parent, key) },
			func([]any, int) { t.Fatalf("%s: drop takes fields of objects, not %s", c, pointer) })
	}
	return doc
}

// edit calls inObject or inArray for the place pointer names in doc.
func edit(t *testing.T, doc any, pointer string, inObject func(map[string]any, string), inArray func([]any, int)) {
	t.Helper()
	tokens := strings.Split(pointer, "/")[1:]
	for i, token := range tokens {
		key := strings.NewReplacer("~1", "/", "~0", "~").Replace(token)
		last := i == len(tokens)-1
		switch parent := doc.(type) {
		case map[string]any:
			if last {
				inObject(parent, key)
			}
			doc = parent[key]
		case []any:
			n, err := strconv.Atoi(key)
			if err != nil || n >= len(parent) {
				t.Fatalf("no %s in the manifest", pointer)
			}
			if last {
				inArray(parent, n)
			}
			doc = parent[n]
		default:
			t.Fatalf("no %s in the manifest", pointer)
		}
	}
}

func encode(t testing.TB, doc any) []byte {
	t.Helper()
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// checkRefusal wants Parse to refuse the manifest of the case as the case says.
func (c manifestCase) checkRefusal(t *testing.T, doc any) {
	t.Helper()
	m, err := Parse(encode(t, doc))
	var e *Error
	if m != nil || !errors.As(err, &e) {
		t.Errorf("%s: %v, want a refusal", c, err)
		return
	}
	if e.Code != c.Code || e.Pointer != c.Pointer {
		t.Errorf("%s: %s at %q (%s), want %s at %q", c, e.Code, e.Pointer, e.Reason, c.Code, c.Pointer)
	}
}

func TestValidManifestsParse(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(fixtures, "valid", "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no valid manifests (%v)", err)
	}
	for _, f := range files {
		if _, err := Parse(readFixture(t, "valid/"+filepath.Base(f))); err != nil {
			t.Errorf("%s: %v", filepath.Base(f), err)
		}
	}
}

// Each case of schema.json breaks the constraint its rule names, at its pointer.
func TestSchemaRefusals(t *testing.T) {
	paths := rulePaths()
	for _, c := range readCases(t, "schema.json") {
		doc := c.document(t)
		f := schema.check(doc, "")
		if f == nil {
			t.Errorf("%s: the schema takes it", c)
			continue
		}
		if got, want := f.constraint(paths), c.constraint(); got != want || f.at != c.Pointer {
			t.Errorf("%s: %s at %q (%s), want it at %q", c, got, f.at, f.reason, c.Pointer)
			continue
		}
		c.checkRefusal(t, doc)
	}
}

// constraint is the rule without the note that tells cases of one constraint apart; const is
// an enum of one value here.
func (c manifestCase) constraint() string {
	rule, _, _ := strings.Cut(c.Rule, " (")
	if head, ok := strings.CutSuffix(rule, "/const"); ok {
		return head + "/enum"
	}
	return rule
}

// constraint is what broke as the schema's own pointer to it.
func (f *fault) constraint(paths map[*rule]string) string {
	name := paths[f.rule] + "/" + f.keyword
	if f.keyword == "required" {
		name += f.at[strings.LastIndex(f.at, "/"):]
	}
	return name
}

// rulePaths are the schema's pointers of the rules generated from it.
func rulePaths() map[*rule]string {
	paths := map[*rule]string{}
	namePaths(paths, "", schema)
	for name, def := range defs {
		namePaths(paths, "/$defs/"+name, def)
	}
	return paths
}

func namePaths(paths map[*rule]string, at string, r *rule) {
	if r == nil {
		return
	}
	paths[r] = at
	for name, field := range r.fields {
		namePaths(paths, at+"/properties/"+name, field)
	}
	for kw, sub := range map[string]*rule{"items": r.items, "additionalProperties": r.rest, "propertyNames": r.names,
		"if": r.when, "then": r.then, "else": r.otherwise} {
		namePaths(paths, at+"/"+kw, sub)
	}
	for kw, subs := range map[string][]*rule{"allOf": r.allOf, "anyOf": r.anyOf, "oneOf": r.oneOf} {
		for i, sub := range subs {
			namePaths(paths, fmt.Sprintf("%s/%s/%d", at, kw, i), sub)
		}
	}
}

// constraints are what the rule itself refuses, by the schema's names.
func (r *rule) constraints() []string {
	var out []string
	for name, set := range map[string]bool{
		"type": len(r.types) > 0, "enum": len(r.values) > 0, "pattern": r.pattern != nil,
		"minLength": r.minLength > 0, "maxLength": r.maxLength > 0, "minimum": r.minimum != nil, "maximum": r.maximum != nil,
		"additionalProperties": r.closed, "minProperties": r.minFields > 0, "maxProperties": r.maxFields > 0,
		"minItems": r.minItems > 0, "maxItems": r.maxItems > 0, "uniqueItems": r.unique,
		"anyOf": len(r.anyOf) > 0, "oneOf": len(r.oneOf) > 0,
	} {
		if set {
			out = append(out, name)
		}
	}
	for _, name := range r.required {
		out = append(out, "required/"+name)
	}
	return out
}

// neverFirst are the constraints no manifest breaks first: a condition and the alternatives of
// anyOf choose without refusing, and of a oneOf the type, the constants and the required fields
// of a form say which form a value is, so a value that breaks them is refused as none of the
// forms. runtime has a type of its own, which refuses before its forms are looked at, and a
// field's name is always a string.
func neverFirst(paths map[*rule]string) map[string]bool {
	out := map[string]bool{"/$defs/runtime/oneOf": true}
	for r := range paths {
		if r.names != nil {
			out[paths[r.names]+"/type"], out[paths[r.names.resolved()]+"/type"] = true, true
		}
		for _, form := range r.oneOf {
			at := paths[form.resolved()]
			out[paths[form]+"/enum"], out[at+"/type"] = true, true
			for _, field := range form.fields {
				out[paths[field]+"/enum"] = len(field.values) == 1
			}
			for _, name := range tellingFields(form) {
				out[at+"/required/"+name] = true
			}
		}
		for _, chooser := range append(slices.Clone(r.anyOf), r.when) {
			if chooser != nil {
				choosesOnly(out, paths, paths[chooser])
			}
		}
	}
	return out
}

// tellingFields are the required fields of a form that say a value is meant as it: the one that
// is a constant (runtime.type), else all of them (the key of an inject).
func tellingFields(form *rule) []string {
	for _, name := range form.required {
		if f := form.fields[name]; f != nil && len(f.values) == 1 && f.values[0] != true {
			return []string{name}
		}
	}
	return form.required
}

// choosesOnly marks every constraint of the rule at the pointer at and under it.
func choosesOnly(out map[string]bool, paths map[*rule]string, at string) {
	for sub, subAt := range paths {
		if subAt == at || strings.HasPrefix(subAt, at+"/") {
			for _, name := range sub.constraints() {
				out[subAt+"/"+name] = true
			}
		}
	}
}

// Every constraint of the schema has a case that breaks it, and every place of the schema a
// value in the valid manifests: a constraint added to the schema wants its vector.
func TestEveryConstraintHasAVector(t *testing.T) {
	paths := rulePaths()
	broken := neverFirst(paths)
	for _, c := range readCases(t, "schema.json") {
		broken[c.constraint()] = true
	}
	met := map[*rule]bool{}
	for _, base := range []string{"full", "wasm", "local-external"} {
		meet(met, schema, decodeTree(t, readFixture(t, "valid/"+base+".json")))
	}
	for r, at := range paths {
		for _, name := range r.constraints() {
			if !broken[at+"/"+name] {
				t.Errorf("no case in invalid/schema.json breaks %s/%s", at, name)
			}
		}
		if !met[r] {
			t.Errorf("no valid manifest has a value at %s", at)
		}
	}
}

// meet marks the rules that v, a valid value of r, is checked by.
func meet(met map[*rule]bool, r *rule, v any) {
	if r == nil {
		return
	}
	met[r] = true
	if r.ref != "" {
		meet(met, defs[r.ref], v)
	}
	for _, sub := range slices.Concat(r.allOf, r.anyOf, r.oneOf, []*rule{r.when, r.then, r.otherwise}) {
		if sub != nil && sub.check(v, "") == nil {
			meet(met, sub, v)
		}
	}
	switch v := v.(type) {
	case []any:
		for _, item := range v {
			meet(met, r.items, item)
		}
	case map[string]any:
		for name, value := range v {
			meet(met, r.names, name)
			if field, ok := r.fields[name]; ok {
				meet(met, field, value)
			} else {
				meet(met, r.rest, value)
			}
		}
	}
}

// Each case of rules.json passes the schema, but for a key of contributes it does not have,
// and breaks a rule of this package.
func TestRuleRefusals(t *testing.T) {
	for _, c := range readCases(t, "rules.json") {
		doc := c.document(t)
		unknownKey := strings.HasPrefix(c.Pointer, pointerContributes+"/") && strings.Count(c.Pointer, "/") == 2
		if f := schema.check(doc, ""); f != nil && !unknownKey {
			t.Errorf("%s: the schema refuses it at %q (%s), so it belongs in schema.json", c, f.at, f.reason)
			continue
		}
		c.checkRefusal(t, doc)
	}
}
