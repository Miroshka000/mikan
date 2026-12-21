package manifest

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// unions are the types with two forms in a manifest, which they read and write themselves;
// TestUnions checks them.
var unions = []reflect.Type{reflect.TypeFor[Value](), reflect.TypeFor[Limit](), reflect.TypeFor[Address]()}

// The types have the fields of the schema, by the same names and of matching types: a field
// one of them lacks would be lost on the way from the file to the panel.
func TestTypesMirrorTheSchema(t *testing.T) {
	mirrors(t, "", reflect.TypeFor[Manifest](), []*rule{schema}, map[reflect.Type]bool{})
}

// mirrors compares a type with the rules its values keep.
func mirrors(t *testing.T, at string, typ reflect.Type, rules []*rule, seen map[reflect.Type]bool) {
	t.Helper()
	rules = allRules(rules)
	if typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	if slices.Contains(unions, typ) || typ.Kind() == reflect.Interface {
		return
	}
	if got, want := jsonKinds(typ), schemaTypes(rules); !slices.ContainsFunc(want, func(w string) bool { return slices.Contains(got, w) }) {
		t.Errorf("%s: %s reads %v, the schema has %v", at, typ, got, want)
		return
	}
	switch typ.Kind() {
	case reflect.Struct:
		if !seen[typ] {
			seen[typ] = true
			mirrorsFields(t, at, typ, rules, seen)
		}
	case reflect.Slice:
		mirrors(t, at+"/items", typ.Elem(), pick(rules, func(r *rule) *rule { return r.items }), seen)
	case reflect.Map:
		mirrors(t, at+"/*", typ.Elem(), pick(rules, func(r *rule) *rule { return r.rest }), seen)
	}
}

func mirrorsFields(t *testing.T, at string, typ reflect.Type, rules []*rule, seen map[reflect.Type]bool) {
	t.Helper()
	inSchema := map[string]bool{}
	for _, r := range rules {
		for name := range r.fields {
			inSchema[name] = true
		}
	}
	for i := range typ.NumField() {
		name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
		if name == "-" {
			continue
		}
		if !inSchema[name] {
			t.Errorf("%s: %s.%s is %q, which the schema has not", at, typ, typ.Field(i).Name, name)
			continue
		}
		delete(inSchema, name)
		mirrors(t, at+"/"+name, typ.Field(i).Type, pick(rules, func(r *rule) *rule { return r.fields[name] }), seen)
	}
	if len(inSchema) > 0 {
		t.Errorf("%s: %s has no field for %v", at, typ, slices.Sorted(maps.Keys(inSchema)))
	}
}

// allRules are the rules with those they stand for or combine, but for the conditions.
func allRules(rules []*rule) []*rule {
	var out []*rule
	for _, r := range rules {
		out = append(out, r)
		if r.ref != "" {
			out = append(out, allRules([]*rule{defs[r.ref]})...)
		}
		out = append(out, allRules(slices.Concat(r.allOf, r.oneOf))...)
	}
	return out
}

func pick(rules []*rule, part func(*rule) *rule) []*rule {
	var out []*rule
	for _, r := range rules {
		if p := part(r); p != nil {
			out = append(out, p)
		}
	}
	return out
}

// schemaTypes are the types the rules name, or those of their constants.
func schemaTypes(rules []*rule) []string {
	var out []string
	for _, r := range rules {
		out = append(out, r.types...)
		for _, v := range r.values {
			for _, name := range []string{typeString, typeInteger, typeBoolean} {
				if hasType(v, name) {
					out = append(out, name)
				}
			}
		}
	}
	return out
}

// jsonKinds are the JSON types a Go type of the package reads.
func jsonKinds(typ reflect.Type) []string {
	switch typ.Kind() {
	case reflect.Struct, reflect.Map:
		return []string{typeObject}
	case reflect.Slice:
		return []string{typeArray}
	case reflect.String:
		return []string{typeString}
	case reflect.Bool:
		return []string{typeBoolean}
	case reflect.Int, reflect.Int64:
		return []string{typeInteger}
	case reflect.Float64:
		return []string{typeNumber}
	}
	return nil
}

func TestUnions(t *testing.T) {
	for _, tc := range []struct {
		text string
		into any
		want any
	}{
		{`"api.acme.dev"`, new(Value), &Value{Const: "api.acme.dev"}},
		{`{"setting":"crm_host"}`, new(Value), &Value{Setting: "crm_host"}},
		{`300`, new(Limit), &Limit{N: 300}},
		{`0`, new(Limit), &Limit{}},
		{`"1.5GiB"`, new(Limit), &Limit{Size: "1.5GiB"}},
		{`"email"`, new(Address), &Address{Email: true}},
		{`{"identity":"discord"}`, new(Address), &Address{Identity: "discord"}},
		{`{"field":"phone"}`, new(Address), &Address{Field: "phone"}},
	} {
		if err := json.Unmarshal([]byte(tc.text), tc.into); err != nil || !reflect.DeepEqual(tc.into, tc.want) {
			t.Errorf("%s: %+v (%v), want %+v", tc.text, tc.into, err, tc.want)
		}
		if got := string(encode(t, tc.into)); got != tc.text {
			t.Errorf("%+v is written %s, want %s", tc.into, got, tc.text)
		}
	}
	for _, bad := range []struct {
		text string
		into any
	}{{`"phone"`, new(Address)}, {`5`, new(Address)}, {`5`, new(Value)}, {`true`, new(Limit)}, {`1.5`, new(Limit)}} {
		if err := json.Unmarshal([]byte(bad.text), bad.into); err == nil {
			t.Errorf("%s: read as %+v", bad.text, bad.into)
		}
	}
}
