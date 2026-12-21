package addonspec

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"math/big"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

// jsonSchema checks a value against the part of JSON Schema 2020-12 the contract's schemas
// use. A keyword outside that part is an error, not a pass: the module takes no validator
// library, and a schema quietly half-checked would let the docs drift from it.
type jsonSchema struct {
	name string
	root any
}

// schemaAnnotations are keywords that do not constrain a value.
var schemaAnnotations = []string{"$schema", "$id", "$comment", "title", "description", "default", "examples", "$defs"}

// elision marks a value the docs shortened, such as sha256:4b1d…: it stands for a valid value,
// so the checks of its text are skipped and its type is still checked.
const elision = "…"

func parseSchema(t *testing.T, name string, raw []byte) *jsonSchema {
	t.Helper()
	v, err := decodeJSON(raw)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return &jsonSchema{name: name, root: v}
}

// decodeJSON keeps numbers exact: an integer keyword must not pass a fraction.
func decodeJSON(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, fmt.Errorf("text after the JSON value")
	}
	return v, nil
}

// validate lists what is wrong with v under the schema at pointer, one line each.
func (s *jsonSchema) validate(v any, pointer string) []string {
	node, err := s.resolve(pointer)
	if err != nil {
		return []string{err.Error()}
	}
	return s.check(v, node, "")
}

// resolve follows a JSON pointer inside the schema: "" is the root, "/$defs/x" a definition.
func (s *jsonSchema) resolve(pointer string) (any, error) {
	node := s.root
	if pointer == "" {
		return node, nil
	}
	for _, part := range strings.Split(strings.TrimPrefix(pointer, "/"), "/") {
		part = strings.NewReplacer("~1", "/", "~0", "~").Replace(part)
		switch n := node.(type) {
		case map[string]any:
			next, ok := n[part]
			if !ok {
				return nil, fmt.Errorf("%s: no %s", s.name, pointer)
			}
			node = next
		case []any:
			i, err := strconv.Atoi(part)
			if err != nil || i < 0 || i >= len(n) {
				return nil, fmt.Errorf("%s: no %s", s.name, pointer)
			}
			node = n[i]
		default:
			return nil, fmt.Errorf("%s: no %s", s.name, pointer)
		}
	}
	return node, nil
}

// check applies one schema node to v; at is v's pointer for the messages.
func (s *jsonSchema) check(v, node any, at string) []string {
	switch n := node.(type) {
	case bool:
		if !n {
			return []string{at + ": the schema allows nothing here"}
		}
		return nil
	case map[string]any:
		var out []string
		for _, kw := range slices.Sorted(maps.Keys(n)) {
			out = append(out, s.keyword(kw, n[kw], n, v, at)...)
		}
		return out
	}
	return []string{fmt.Sprintf("%s: schema node %T", at, node)}
}

// keyword applies one keyword of node; node is passed for the keywords that read a sibling.
func (s *jsonSchema) keyword(kw string, arg any, node map[string]any, v any, at string) []string {
	if slices.Contains(schemaAnnotations, kw) {
		return nil
	}
	obj, isObj := v.(map[string]any)
	arr, isArr := v.([]any)
	switch kw {
	case "$ref":
		return s.checkRef(arg, v, at)
	case "allOf", "anyOf", "oneOf":
		return s.checkCombined(kw, arg.([]any), v, at)
	case "if":
		return s.checkConditional(arg, node, v, at)
	case "then", "else":
		return nil // the if beside them applies them
	case "type":
		return checkType(arg, v, at)
	case "const":
		return checkConst(arg, v, at)
	case "enum":
		return checkEnum(arg, v, at)
	case "properties", "additionalProperties", "required", "dependentRequired", "propertyNames", "minProperties", "maxProperties":
		if !isObj {
			return nil
		}
		return s.objectKeyword(kw, arg, node, obj, at)
	case "items", "minItems", "maxItems", "uniqueItems":
		if !isArr {
			return nil
		}
		return s.arrayKeyword(kw, arg, arr, at)
	case "pattern", "minLength", "maxLength":
		return checkString(kw, arg, v, at)
	case "minimum":
		return checkBound(arg, v, at, -1)
	case "maximum":
		return checkBound(arg, v, at, 1)
	}
	return []string{fmt.Sprintf("%s: keyword %q is not supported by the test's validator", at, kw)}
}

func (s *jsonSchema) objectKeyword(kw string, arg any, node, obj map[string]any, at string) []string {
	switch kw {
	case "properties":
		return s.checkProperties(arg.(map[string]any), obj, at)
	case "additionalProperties":
		props, _ := node["properties"].(map[string]any)
		return s.checkAdditional(arg, props, obj, at)
	case "required":
		return checkRequired(arg.([]any), obj, at)
	case "dependentRequired":
		var out []string
		for name, needs := range arg.(map[string]any) {
			if _, present := obj[name]; present {
				out = append(out, checkRequired(needs.([]any), obj, at)...)
			}
		}
		return out
	case "propertyNames":
		return s.checkPropertyNames(arg, obj, at)
	case "minProperties":
		return checkMin(arg, len(obj), at, "properties")
	}
	return checkMax(arg, len(obj), at, "properties")
}

func (s *jsonSchema) arrayKeyword(kw string, arg any, arr []any, at string) []string {
	switch kw {
	case "items":
		var out []string
		for i, item := range arr {
			out = append(out, s.check(item, arg, fmt.Sprintf("%s/%d", at, i))...)
		}
		return out
	case "minItems":
		return checkMin(arg, len(arr), at, "items")
	case "maxItems":
		return checkMax(arg, len(arr), at, "items")
	}
	return checkUnique(arg, arr, at)
}

func (s *jsonSchema) checkRef(arg, v any, at string) []string {
	ref, _ := arg.(string)
	if !strings.HasPrefix(ref, "#") {
		return []string{fmt.Sprintf("%s: $ref %q leaves the file", at, ref)}
	}
	node, err := s.resolve(strings.TrimPrefix(ref, "#"))
	if err != nil {
		return []string{at + ": " + err.Error()}
	}
	return s.check(v, node, at)
}

// checkCombined applies allOf (every one), anyOf (at least one) or oneOf (exactly one).
func (s *jsonSchema) checkCombined(kw string, subs []any, v any, at string) []string {
	var all, first []string
	matched := 0
	for _, sub := range subs {
		errs := s.check(v, sub, at)
		all = append(all, errs...)
		if len(errs) == 0 {
			matched++
		} else if first == nil {
			first = errs
		}
	}
	switch {
	case kw == "allOf":
		return all
	case kw == "anyOf" && matched > 0, kw == "oneOf" && matched == 1:
		return nil
	}
	return []string{fmt.Sprintf("%s: matches %d of %s (first miss: %v)", at, matched, kw, first)}
}

// checkConditional applies then to a value that passes if, and else to any other.
func (s *jsonSchema) checkConditional(cond any, node map[string]any, v any, at string) []string {
	branch := "then"
	if len(s.check(v, cond, at)) > 0 {
		branch = "else"
	}
	sub, ok := node[branch]
	if !ok {
		return nil
	}
	return s.check(v, sub, at)
}

func checkType(arg, v any, at string) []string {
	want := []string{}
	switch a := arg.(type) {
	case string:
		want = append(want, a)
	case []any:
		for _, t := range a {
			want = append(want, t.(string))
		}
	}
	got := jsonType(v)
	if slices.Contains(want, got) || got == "integer" && slices.Contains(want, "number") {
		return nil
	}
	return []string{fmt.Sprintf("%s: type %s, want %v", at, got, want)}
}

// jsonType names v's JSON type; a number without a fraction is an integer.
func jsonType(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case string:
		return "string"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	case json.Number:
		if _, ok := new(big.Int).SetString(x.String(), 10); ok {
			return "integer"
		}
		return "number"
	}
	return fmt.Sprintf("%T", v)
}

func checkConst(arg, v any, at string) []string {
	if sameJSON(arg, v) {
		return nil
	}
	return []string{fmt.Sprintf("%s: %v is not the const %v", at, v, arg)}
}

func checkEnum(arg, v any, at string) []string {
	for _, e := range arg.([]any) {
		if sameJSON(e, v) {
			return nil
		}
	}
	return []string{fmt.Sprintf("%s: %v is not one of %v", at, v, arg)}
}

// sameJSON compares two decoded values, numbers by value.
func sameJSON(a, b any) bool {
	na, aNum := a.(json.Number)
	nb, bNum := b.(json.Number)
	if aNum && bNum {
		ra, okA := new(big.Rat).SetString(na.String())
		rb, okB := new(big.Rat).SetString(nb.String())
		return okA && okB && ra.Cmp(rb) == 0
	}
	return reflect.DeepEqual(a, b)
}

func (s *jsonSchema) checkProperties(props, obj map[string]any, at string) []string {
	var out []string
	for _, name := range slices.Sorted(maps.Keys(obj)) {
		if sub, ok := props[name]; ok {
			out = append(out, s.check(obj[name], sub, at+"/"+name)...)
		}
	}
	return out
}

func (s *jsonSchema) checkAdditional(arg any, props, obj map[string]any, at string) []string {
	var out []string
	for _, name := range slices.Sorted(maps.Keys(obj)) {
		if _, declared := props[name]; declared {
			continue
		}
		out = append(out, s.check(obj[name], arg, at+"/"+name)...)
	}
	return out
}

func checkRequired(names []any, obj map[string]any, at string) []string {
	var out []string
	for _, name := range names {
		if _, ok := obj[name.(string)]; !ok {
			out = append(out, fmt.Sprintf("%s: %s is required", at, name))
		}
	}
	return out
}

func (s *jsonSchema) checkPropertyNames(arg any, obj map[string]any, at string) []string {
	var out []string
	for _, name := range slices.Sorted(maps.Keys(obj)) {
		out = append(out, s.check(name, arg, at+"/"+name+" (name)")...)
	}
	return out
}

func checkUnique(arg any, arr []any, at string) []string {
	if arg != true {
		return nil
	}
	for i := range arr {
		for j := i + 1; j < len(arr); j++ {
			if sameJSON(arr[i], arr[j]) {
				return []string{fmt.Sprintf("%s: items %d and %d repeat", at, i, j)}
			}
		}
	}
	return nil
}

func checkMin(arg any, n int, at, what string) []string {
	if limit := schemaInt(arg); n < limit {
		return []string{fmt.Sprintf("%s: %d %s, want at least %d", at, n, what, limit)}
	}
	return nil
}

func checkMax(arg any, n int, at, what string) []string {
	if limit := schemaInt(arg); n > limit {
		return []string{fmt.Sprintf("%s: %d %s, want at most %d", at, n, what, limit)}
	}
	return nil
}

func schemaInt(arg any) int {
	n, err := strconv.Atoi(arg.(json.Number).String())
	if err != nil {
		panic(err) // a bound of the contract's own schema; the schema tests read it first
	}
	return n
}

// checkString applies pattern, minLength or maxLength. A string the docs shortened with
// the elision mark stands for a valid one: its text is not checked.
func checkString(kw string, arg, v any, at string) []string {
	s, isString := v.(string)
	if !isString || strings.Contains(s, elision) {
		return nil
	}
	switch kw {
	case "minLength":
		return checkMin(arg, utf8.RuneCountInString(s), at, "characters")
	case "maxLength":
		return checkMax(arg, utf8.RuneCountInString(s), at, "characters")
	}
	re, err := compilePattern(arg.(string))
	if err != nil {
		return []string{fmt.Sprintf("%s: pattern %q: %v", at, arg, err)}
	}
	if !re.MatchString(s) {
		return []string{fmt.Sprintf("%s: %q does not match %s", at, s, arg)}
	}
	return nil
}

// compiledPatterns keeps the patterns the validator has met: a schema has a few, and some
// tests hold thousands of documents to them.
var compiledPatterns sync.Map // string -> *regexp.Regexp

func compilePattern(text string) (*regexp.Regexp, error) {
	if re, ok := compiledPatterns.Load(text); ok {
		return re.(*regexp.Regexp), nil
	}
	re, err := regexp.Compile(text)
	if err == nil {
		compiledPatterns.Store(text, re)
	}
	return re, err
}

// checkBound compares a number with minimum (sign -1) or maximum (sign 1).
func checkBound(arg, v any, at string, sign int) []string {
	n, isNum := v.(json.Number)
	if !isNum {
		return nil
	}
	have, _ := new(big.Rat).SetString(n.String())
	limit, _ := new(big.Rat).SetString(arg.(json.Number).String())
	if have.Cmp(limit) == sign {
		return []string{fmt.Sprintf("%s: %s is beyond the bound %s", at, n, arg)}
	}
	return nil
}

// ── the validator on its own ────────────────────────────────────────────────────

func TestJSONSchemaValidator(t *testing.T) {
	s := parseSchema(t, "test", []byte(`{
		"type": "object", "additionalProperties": false, "required": ["a"],
		"properties": {
			"a": {"type": "integer", "minimum": 1, "maximum": 3},
			"b": {"type": "string", "pattern": "^x+$", "maxLength": 3},
			"c": {"type": "array", "items": {"$ref": "#/$defs/d"}, "uniqueItems": true, "maxItems": 2},
			"e": {"oneOf": [{"const": 1}, {"type": "string"}]}
		},
		"$defs": {"d": {"enum": ["p", "q"]}}
	}`))
	for value, wantErrors := range map[string]int{
		`{"a": 2}`:                             0,
		`{"a": 2, "b": "xx", "c": ["p", "q"]}`: 0,
		`{"a": 2, "b": "x…long elided value"}`: 0,
		`{"a": 2, "e": "s"}`:                   0,
		`{"a": 2.5}`:                           1,
		`{"a": 4}`:                             1,
		`{}`:                                   1,
		`{"a": 1, "z": 1}`:                     1,
		`{"a": 1, "b": "xy"}`:                  1,
		`{"a": 1, "b": "xxxx"}`:                1,
		`{"a": 1, "c": ["p", "p"]}`:            1,
		`{"a": 1, "c": ["r"]}`:                 1,
		`{"a": 1, "c": ["p", "q", "p"]}`:       2,
		`{"a": 1, "e": true}`:                  1,
	} {
		v, err := decodeJSON([]byte(value))
		if err != nil {
			t.Fatal(err)
		}
		if got := s.validate(v, ""); len(got) != wantErrors {
			t.Errorf("%s: %d errors %q, want %d", value, len(got), got, wantErrors)
		}
	}
	unknown := parseSchema(t, "unknown", []byte(`{"format": "email"}`))
	if got := unknown.validate("a", ""); len(got) != 1 {
		t.Errorf("an unsupported keyword passed: %q", got)
	}
}

func TestJSONSchemaDependentRequired(t *testing.T) {
	s := parseSchema(t, "dependent", []byte(`{"dependentRequired": {"doc": ["doc_sha256"]}}`))
	for value, wantErrors := range map[string]int{`{}`: 0, `{"doc": "d", "doc_sha256": "s"}`: 0, `{"doc": "d"}`: 1, `{"doc_sha256": "s"}`: 0} {
		v, err := decodeJSON([]byte(value))
		if err != nil {
			t.Fatal(err)
		}
		if got := s.validate(v, ""); len(got) != wantErrors {
			t.Errorf("%s: %d errors %q, want %d", value, len(got), got, wantErrors)
		}
	}
}

func TestJSONSchemaConditional(t *testing.T) {
	s := parseSchema(t, "conditional", []byte(`{
		"if": {"properties": {"kind": {"const": "a"}}, "required": ["kind"]},
		"then": {"required": ["x"]},
		"else": {"required": ["y"]}
	}`))
	for value, wantErrors := range map[string]int{
		`{"kind": "a", "x": 1}`: 0, `{"kind": "a"}`: 1, `{"kind": "a", "y": 1}`: 1,
		`{"kind": "b", "y": 1}`: 0, `{"kind": "b"}`: 1, `{}`: 1, `{"y": 1}`: 0,
	} {
		v, err := decodeJSON([]byte(value))
		if err != nil {
			t.Fatal(err)
		}
		if got := s.validate(v, ""); len(got) != wantErrors {
			t.Errorf("%s: %d errors %q, want %d", value, len(got), got, wantErrors)
		}
	}
}

// ── the contract's own schemas ─────────────────────────────────────────────────

// contractSchemas are manifest.schema.json and trust/*.schema.json, parsed, by path.
func contractSchemas(t *testing.T, c *Contract) map[string]*jsonSchema {
	t.Helper()
	out := map[string]*jsonSchema{manifestSchemaFile: parseSchema(t, manifestSchemaFile, c.ManifestSchema)}
	for name, raw := range c.TrustSchemas {
		out[name] = parseSchema(t, name, raw)
	}
	return out
}

// walkSchema calls visit on every object of the schema with its JSON pointer.
func walkSchema(node any, at string, visit func(at string, obj map[string]any)) {
	switch n := node.(type) {
	case map[string]any:
		visit(at, n)
		for _, k := range slices.Sorted(maps.Keys(n)) {
			walkSchema(n[k], at+"/"+k, visit)
		}
	case []any:
		for i, item := range n {
			walkSchema(item, fmt.Sprintf("%s/%d", at, i), visit)
		}
	}
}

// Every pattern of the schemas is RE2: Go's regexp, Rust's regex and the marketplace's
// stdlib validators read them, and none of them has lookahead.
func TestSchemaPatternsCompile(t *testing.T) {
	c := load(t)
	for name, s := range contractSchemas(t, c) {
		walkSchema(s.root, "", func(at string, obj map[string]any) {
			p, isString := obj["pattern"].(string)
			if !isString {
				return
			}
			if _, err := regexp.Compile(p); err != nil {
				t.Errorf("%s%s: %v", name, at, err)
			}
		})
	}
	for _, name := range c.Events.Types.Keys {
		if p := c.Events.Types.Items[name].Pattern; p != "" {
			if _, err := regexp.Compile(p); err != nil {
				t.Errorf("events.yaml types.%s: %v", name, err)
			}
		}
	}
}

// Every $ref points inside its own file, at something that is there.
func TestSchemaRefsResolve(t *testing.T) {
	for name, s := range contractSchemas(t, load(t)) {
		walkSchema(s.root, "", func(at string, obj map[string]any) {
			ref, isString := obj["$ref"].(string)
			if !isString {
				return
			}
			if !strings.HasPrefix(ref, "#/") {
				t.Errorf("%s%s: $ref %q leaves the file", name, at, ref)
				return
			}
			if _, err := s.resolve(strings.TrimPrefix(ref, "#")); err != nil {
				t.Errorf("%s%s: %v", name, at, err)
			}
		})
	}
}

// The schemas stand alone, so each one carries the definitions it needs; a definition of
// one name is the same in every file, or a key or a time would read differently by document.
func TestSchemaDefsAgree(t *testing.T) {
	type seen struct {
		file string
		def  any
	}
	first := map[string]seen{}
	schemas := contractSchemas(t, load(t))
	for _, name := range slices.Sorted(maps.Keys(schemas)) {
		defs, _ := schemas[name].root.(map[string]any)["$defs"].(map[string]any)
		for _, def := range slices.Sorted(maps.Keys(defs)) {
			prev, ok := first[def]
			if !ok {
				first[def] = seen{name, defs[def]}
				continue
			}
			if !reflect.DeepEqual(prev.def, defs[def]) {
				t.Errorf("$defs/%s of %s differs from %s", def, name, prev.file)
			}
		}
	}
}

// The manifest schema refuses what its patterns alone would let through: a host longer than
// DNS allows, with or without a mask, and a form field without a title. The items of an array
// field need no title, and a field takes the bounds the author docs show.
func TestManifestSchemaBounds(t *testing.T) {
	s := parseSchema(t, manifestSchemaFile, load(t).ManifestSchema)
	// dnsName is a valid name of 196+last characters: three labels of 63, then b… and com.
	dnsName := func(last int) string {
		return strings.Repeat(strings.Repeat("a", 63)+".", 3) + strings.Repeat("b", last) + ".com"
	}
	host := func(last int) string { return strconv.Quote(dnsName(last)) }
	mask := func(last int) string { return strconv.Quote("*." + dnsName(last)) }
	for _, tc := range []struct {
		name, pointer, value string
		valid                bool
	}{
		{"host of 253", "/$defs/hostname", host(57), true},
		{"host of 254", "/$defs/hostname", host(58), false},
		{"mask of 253", "/$defs/hostnameOrMask", mask(55), true},
		{"mask of 254", "/$defs/hostnameOrMask", mask(56), false},
		{"field without a title", "/$defs/settingProperty", `{"type": "string"}`, false},
		{"object field whose property has no title", "/$defs/settingProperty",
			`{"type": "object", "title": {"en": "Limits"}, "properties": {"days": {"type": "integer"}}}`, false},
		{"field with length bounds", "/$defs/settingProperty",
			`{"type": "string", "title": {"en": "Code"}, "minLength": 4, "maxLength": 16}`, true},
		{"array field with bounds and untitled items", "/$defs/settingProperty",
			`{"type": "array", "title": {"en": "Hosts"}, "minItems": 1, "maxItems": 4, "items": {"type": "string", "format": "host"}}`, true},
	} {
		v, err := decodeJSON([]byte(tc.value))
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if errs := s.validate(v, tc.pointer); (len(errs) == 0) != tc.valid {
			t.Errorf("%s: valid %t, want %t (%q)", tc.name, len(errs) == 0, tc.valid, errs)
		}
	}
}

// The schema alone asks publisher of every manifest but one under local/, the only one that may
// be unsigned (§2.5): the marketplace's CI and an author's editor read the schema and none of
// the panel's code.
func TestManifestSchemaPublisher(t *testing.T) {
	s := parseSchema(t, manifestSchemaFile, load(t).ManifestSchema)
	for ref, wantWithout := range map[string]bool{"acme/hello": false, "local/hello": true, "locals/hello": false, "acme/local": false} {
		doc := minimalManifest(t, ref)
		if errs := s.validate(doc, ""); (len(errs) == 0) != wantWithout {
			t.Errorf("%s without publisher: valid %t, want %t (%q)", ref, len(errs) == 0, wantWithout, errs)
		}
		doc["publisher"] = map[string]any{"ns": "acme", "key": exampleKey}
		if errs := s.validate(doc, ""); len(errs) > 0 {
			t.Errorf("%s with publisher: %q", ref, errs)
		}
	}
}

// exampleKey is the publisher's key of the SDK examples, whose private part nobody has.
const exampleKey = "ed25519:MCowBQYDK2VwAyEA2Ms8lqKe/oZm3IE5CoD2uJxTPbLoCRKlr6kJYrFnDDI="

// minimalManifest is a manifest of the required fields alone, without publisher.
func minimalManifest(t *testing.T, ref string) map[string]any {
	t.Helper()
	v, err := decodeJSON([]byte(`{"manifest": 3, "version": "1.0.0", "name": {"en": "Hello"}, "description": {"en": "Hello"},
		"engines": {"addon-api": ">=3.0 <4"}, "runtime": {"type": "external"}}`))
	if err != nil {
		t.Fatal(err)
	}
	doc := v.(map[string]any)
	doc["ref"] = ref
	return doc
}

// x-mikan-egress-ports is a list of ports beside x-mikan-egress: true and nowhere else (§3.3).
func TestManifestSchemaEgressPorts(t *testing.T) {
	s := parseSchema(t, manifestSchemaFile, load(t).ManifestSchema)
	for _, tc := range []struct {
		marks string
		valid bool
	}{
		{`"x-mikan-egress": true`, true},
		{`"x-mikan-egress": true, "x-mikan-egress-ports": [465]`, true},
		{`"x-mikan-egress": true, "x-mikan-egress-ports": [1, 443, 65535]`, true},
		{`"x-mikan-egress": true, "x-mikan-egress-ports": []`, false},
		{`"x-mikan-egress": true, "x-mikan-egress-ports": [0]`, false},
		{`"x-mikan-egress": true, "x-mikan-egress-ports": [65536]`, false},
		{`"x-mikan-egress": true, "x-mikan-egress-ports": [443, 443]`, false},
		{`"x-mikan-egress": true, "x-mikan-egress-ports": 443`, false},
		{`"x-mikan-egress": true, "x-mikan-egress-ports": ["443"]`, false},
		{`"x-mikan-egress": true, "x-mikan-egress-ports": [1, 2, 3, 4, 5, 6, 7, 8, 9]`, false},
		{`"x-mikan-egress-ports": [443]`, false},
		{`"x-mikan-egress": false, "x-mikan-egress-ports": [443]`, false},
		{`"x-mikan-links": true, "x-mikan-egress-ports": [443]`, false},
	} {
		v, err := decodeJSON([]byte(`{"type": "string", "format": "host", "title": {"en": "Host"}, ` + tc.marks + `}`))
		if err != nil {
			t.Fatalf("%s: %v", tc.marks, err)
		}
		if errs := s.validate(v, "/$defs/settingProperty"); (len(errs) == 0) != tc.valid {
			t.Errorf("%s: valid %t, want %t (%q)", tc.marks, len(errs) == 0, tc.valid, errs)
		}
	}
}
