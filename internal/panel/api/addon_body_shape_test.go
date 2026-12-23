package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
)

// shapeProbe has each kind of value a body's schema may have.
type shapeProbe struct {
	_     struct{}              `additionalProperties:"true"`
	Items []shapeItem           `json:"items" maxItems:"3"`
	List  []string              `json:"list"`
	Names map[string]shapeItem  `json:"names" maxProperties:"2"`
	Texts map[string]shapeProbe `json:"texts"`
	Free  json.RawMessage       `json:"free"`
}

type shapeItem struct {
	A int `json:"a"`
	B int `json:"b"`
}

func shapeSchema() (huma.Registry, *huma.Schema) {
	schemas := huma.NewMapRegistry("#/components/schemas/", huma.DefaultSchemaNamer)
	return schemas, schemas.Schema(reflect.TypeFor[shapeProbe](), true, "")
}

// A body is refused for the first thing in it that would cost far more to refuse than to read, by
// the schema's word on it; what the schema leaves free is let through whatever it holds.
func TestBodyShapeFault(t *testing.T) {
	schemas, schema := shapeSchema()
	long := strings.Repeat("k", bodyNameMax+1)
	unknown := func(n int) string {
		fields := make([]string, n)
		for i := range fields {
			fields[i] = fmt.Sprintf(`"u%d": 0`, i)
		}
		return strings.Join(fields, ",")
	}
	const heavy, names = "expected a body of no more than 50000 values", "expected names of fields of no more than 256 bytes"
	for _, c := range []struct{ name, body, at, message string }{
		{"in bounds", ` { "items" : [ {"a": 1, "b": -2.5e3} , {} ] , "list" : ["x\"]", "\\"], "names": {"k": {}}, "n": null } `, "", ""},
		{"no JSON", `{"items": [{},{},{},{}`, "", ""},
		{"an array past its limit", `{"items": [{},{},{},{}]}`, "body.items", "expected array length <= 3"},
		{"by its name in another case", `{"ITEMS": [{},{},{},{}]}`, "body.ITEMS", "expected array length <= 3"},
		{"by its name escaped", `{"\u0069tems": [{},{},{},{}]}`, "body.items", "expected array length <= 3"},
		{"a map past its limit", `{"names": {"a": {}, "b": {}, "c": {}}}`, "body.names", "expected object with at most 2 properties"},
		{"a map in a map", `{"texts": {"ru": {"items": [{},{},{},{}]}}}`, "body.texts.ru.items", "expected array length <= 3"},
		{"a long name", `{"texts": {"` + long + `": {}}}`, "body.texts", names},
		{"a long name of an unknown field", `{"list": ["", {"` + long + `": 0}]}`, "body.list[1]", names},
		{"as many values as it takes", `{"list": ` + zeros(bodyWeightMax-7) + `}`, "", ""}, // the body, its five fields and the list
		{"one more", `{"list": ` + zeros(bodyWeightMax-6) + `}`, "body.list[49993]", heavy},
		{"values where none belong", `{"list": {"x": ` + zeros(bodyWeightMax) + `}}`, "body.list.x[49992]", heavy},
		{"as many unknown fields as a refusal names", `{"items": [{` + unknown(refusalDetailsMax) + `}]}`, "", ""},
		{"one unknown field more", `{"items": [{` + unknown(refusalDetailsMax+1) + `}]}`, "body.items[0]", "expected no more than 50 unknown fields"},
		{"unknown fields where any may be", `{` + unknown(refusalDetailsMax+1) + `}`, "", ""},
		{"free", `{"free": {"` + long + `": [` + zeros(2*bodyWeightMax) + `, "]\""]}, "items": []}`, "", ""},
		{"after what is free", `{"free": [[], "]\""], "items": [{},{},{},{}]}`, "body.items", "expected array length <= 3"},
	} {
		got := huma.ErrorDetail{}
		if f := bodyShapeFault(schemas, schema, []byte(c.body)); f != nil {
			got = *f
		}
		if got.Location != c.at || got.Message != c.message {
			t.Errorf("%s: %q at %q, want %q at %q", c.name, got.Message, got.Location, c.message, c.at)
		}
	}
}

// Whatever the body is, the walk ends, and one that finds no fault has gone over all of it.
func FuzzBodyShape(f *testing.F) {
	for _, seed := range []string{`{"items":[{"a":1},{}],"free":{"x":[1,"]"]},"\u0069tems":null}`, `[[],{},"\\\"",-1e9,true]`, `0`, ` "a" `, `{"texts":{"":{"list":["é"]}}}`} {
		f.Add([]byte(seed))
	}
	schemas, schema := shapeSchema()
	f.Fuzz(func(t *testing.T, body []byte) {
		_ = bodyShapeFault(schemas, schema, body)
		if !json.Valid(body) {
			return
		}
		w := bodyWalk{schemas: schemas, body: body}
		if w.value(schema) == nil && len(bytes.TrimSpace(body[w.pos:])) != 0 {
			t.Errorf("%q: stopped at %d", body, w.pos)
		}
	})
}

func TestNestedPast(t *testing.T) {
	for body, want := range map[string]bool{
		"0": false, `"[[["`: false, `[[1], {"a": {}}]`: true, `[[1], {"]": 2}, []]`: false, `[[], "\"[["]`: false,
	} {
		if got := nestedPast([]byte(body), 2); got != want {
			t.Errorf("%s: %v", body, got)
		}
	}
}
