package manifest

import (
	"errors"
	"regexp/syntax"
	"slices"
	"strings"
	"testing"
	"time"
)

// form reads settings as a manifest of a local addon holds them.
func form(t testing.TB, settings string) *Settings {
	t.Helper()
	doc := decodeTree(t, readFixture(t, "valid/local-external.json")).(map[string]any)
	doc["settings"] = decodeTree(t, []byte(settings))
	return mustParse(t, encode(t, doc)).Settings
}

// oneField is a form of the one field x, its title given.
func oneField(field string) string {
	return `{"type": "object", "properties": {"x": {"title": {"en": "X"}, ` + field + `}}}`
}

func TestAllGoesOverEveryField(t *testing.T) {
	s := form(t, `{"type": "object", "properties": {
		"b": {"title": {"en": "B"}, "type": "array", "items": {"type": "array", "items": {"type": "object", "properties": {"z": {"title": {"en": "Z"}, "type": "string"}}}}},
		"a": {"title": {"en": "A"}, "type": "object", "properties": {"y": {"title": {"en": "Y"}, "type": "integer"}}}}}`)
	var pointers []string
	for at, f := range s.All() {
		if f == nil {
			t.Errorf("%s: no field", at)
		}
		pointers = append(pointers, at)
	}
	want := []string{
		"/settings/properties/a", "/settings/properties/a/properties/y",
		"/settings/properties/b", "/settings/properties/b/items", "/settings/properties/b/items/items",
		"/settings/properties/b/items/items/properties/z",
	}
	if !slices.Equal(pointers, want) {
		t.Errorf("%v, want %v", pointers, want)
	}
	for range s.All() {
		break // a caller may stop at any field
	}
	for range (*Settings)(nil).All() {
		t.Error("a manifest without a form has a field")
	}
}

// ValidateSchema answers for a form made by hand too, and its nil is a nil error.
func TestValidateSchemaByHand(t *testing.T) {
	good := &Settings{Type: "object", Properties: map[string]*Field{"x": {Type: typeString, Pattern: "^a+$", Default: "aa"}}}
	if err := good.ValidateSchema(); err != nil {
		t.Errorf("%v", err)
	}
	if err := (*Settings)(nil).ValidateSchema(); err != nil {
		t.Errorf("no form: %v", err)
	}
	good.Properties["x"].Default = "b"
	var e *Error
	if err := good.ValidateSchema(); !errors.As(err, &e) || e.Code != CodeInvalid || e.Pointer != "/settings/properties/x/default" {
		t.Errorf("%v, want the default refused", err)
	}
}

// A default the panel cannot offer yet is no fault of the manifest: a later panel offers it.
func TestDefaultOfAnUnavailableKind(t *testing.T) {
	for _, kind := range unavailableRefs {
		form(t, oneField(`"type": "integer", "x-mikan-ref": "`+kind+`", "default": 5`))
	}
}

// A default list or object goes by the rules of its items and fields, null is none.
func TestDefaultsThatFit(t *testing.T) {
	for _, field := range []string{
		`"type": "array", "items": {"type": "string", "format": "host"}, "default": []`,
		`"type": "array", "items": {"type": "integer", "maximum": 3}, "default": [1, 2, 3]`,
		`"type": "object", "properties": {"y": {"type": "string", "title": {"en": "Y"}}}, "required": ["y"], "default": {"y": ""}`,
		`"type": "number", "default": 7`,
		`"type": "string", "default": null`,
		`"enum": [1, 2.5, "a"], "default": 2.5`,
		`"type": "string", "format": "url", "default": "http://127.0.0.1:3000/"`,
	} {
		form(t, oneField(field))
	}
}

// The cost of a pattern is never below what Go compiles, so the budget holds what it says.
func TestPatternCostBoundsTheProgram(t *testing.T) {
	for _, text := range []string{
		`a`, ``, `^$`, `^[a-z]{1,64}$`, `^\S`, `(a|b|c)+`, `(?i)abc`, `[[:alpha:]]*\d?`, `\p{L}{3,}`, `(((x?){2}){3}){4}`,
		`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`,
		`(abc){1000}`, `\Qa.b`, `^a|^b`, `x{0,1000}`, `(a{10}b{10}){100}`, `(?:a*)*`, `(a|)+`, `[^\x00-\x{10FFFF}]`, `(?s).{500}`, `a{0}`, `(a|b){0,3}c{2}`,
	} {
		cost, _, err := patternCost(text)
		if err != nil {
			t.Errorf("%s: %v", text, err)
			continue
		}
		re, err := syntax.Parse(notOnePass+text, syntax.Perl)
		if err != nil {
			t.Fatal(err)
		}
		prog, err := syntax.Compile(re.Simplify())
		if err != nil {
			t.Fatal(err)
		}
		if cost < len(prog.Inst) {
			t.Errorf("%s: cost %d, the program has %d instructions", text, cost, len(prog.Inst))
		}
		if cost > 3*len(prog.Inst) {
			t.Errorf("%s: cost %d for a program of %d instructions: a form would be refused for nothing", text, cost, len(prog.Inst))
		}
	}
}

// A manifest as full of patterns as it may be is refused at once: each asks for as large a
// program as RE2 lets it, which together would be gigabytes.
func TestPatternBudgetBoundsTheWork(t *testing.T) {
	var fields strings.Builder
	for i := range 60 {
		if i > 0 {
			fields.WriteString(", ")
		}
		fields.WriteString(`"f` + number(i).String() + `": {"type": "string", "title": {"en": "F"}, "pattern": "(` + strings.Repeat("a", 500) + `){1000}"}`)
	}
	doc := decodeTree(t, readFixture(t, "valid/local-external.json")).(map[string]any)
	doc["settings"] = decodeTree(t, []byte(`{"type": "object", "properties": {`+fields.String()+`}}`))
	started := time.Now()
	e := refusal(t, encode(t, doc))
	if !strings.HasSuffix(e.Pointer, "/pattern") || !strings.Contains(e.Reason, "too large") {
		t.Errorf("%+v", e)
	}
	if took := time.Since(started); took > time.Second {
		t.Errorf("refused in %v", took)
	}
	// Patterns such as forms have are far from the budget, all 64 fields of them.
	fields.Reset()
	for i := range 64 {
		if i > 0 {
			fields.WriteString(", ")
		}
		fields.WriteString(`"f` + number(i).String() + `": {"type": "string", "title": {"en": "F"}, "pattern": "^[a-z0-9-]{1,64}$"}`)
	}
	form(t, `{"type": "object", "properties": {`+fields.String()+`}}`)
}

// A manifest is a stranger's until the admin approves it: what it makes the panel do on
// reading it stays bounded, whatever patterns, lists and defaults it puts together.
func TestHostileFormsAreReadQuickly(t *testing.T) {
	slow := strings.Repeat("(?:a?){1000}", 4) + "b" // a thread for every a? at every character
	list := func(item string, n int) string {
		return "[" + strings.TrimSuffix(strings.Repeat(item+", ", n), ", ") + "]"
	}
	enum := make([]string, 256)
	for i := range enum {
		enum[i] = number(i).String()
	}
	for name, field := range map[string]string{
		"a slow pattern on a long default": `"type": "string", "pattern": "` + slow + `", "default": "` + strings.Repeat("a", 60000) + `"`,
		"a slow pattern on many items":     `"type": "array", "items": {"type": "string", "pattern": "` + slow + `"}, "default": ` + list(`"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"`, 1600),
		"a large pattern on many items":    `"type": "array", "items": {"type": "string", "pattern": "^x|(` + strings.Repeat("a", 450) + `){40}"}, "default": ` + list(`"x"`, 12000),
		"a long enum on many items":        `"type": "array", "items": {"enum": [` + strings.Join(enum, ", ") + `]}, "default": ` + list(`255`, 12000),
		"a long address":                   `"type": "string", "format": "email", "default": "` + strings.Repeat("a ", 30000) + `"`,
	} {
		doc := decodeTree(t, readFixture(t, "valid/local-external.json")).(map[string]any)
		doc["settings"] = decodeTree(t, []byte(oneField(field)))
		body := encode(t, doc)
		if len(body) > MaxBytes {
			t.Fatalf("%s: %d bytes, over the limit", name, len(body))
		}
		started := time.Now()
		_, err := Parse(body)
		var e *Error
		if err != nil && (!errors.As(err, &e) || !strings.HasPrefix(e.Pointer, "/settings/properties/x/default")) {
			t.Errorf("%s: %v", name, err)
		}
		if took := time.Since(started); took > 3*time.Second {
			t.Errorf("%s: read in %v", name, took)
		}
	}
}
