package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// ruleWriter writes nodes of manifest.schema.json as literals of the type rule of
// sdk/addon-go/manifest, and collects the defaults the nodes name, by their pointers.
type ruleWriter struct {
	b        bytes.Buffer
	defs     map[string]any
	defaults map[string]any
}

// The keywords of the schema by how a rule holds them. One that is in none of them has no field
// in rule, and rule stops the generator at it.
var (
	ruleAnnotations = []string{"$schema", "$id", "$comment", "$defs", "title", "description", "examples"}
	// ruleCounts are the fields for bounds that count something.
	ruleCounts = map[string]string{
		"minLength": "minLength", "maxLength": "maxLength", "minItems": "minItems", "maxItems": "maxItems",
		"minProperties": "minFields", "maxProperties": "maxFields",
	}
	ruleBounds   = map[string]string{"minimum": "minimum", "maximum": "maximum"}
	ruleChildren = map[string]string{
		"items": "items", "propertyNames": "names", "additionalProperties": "rest",
		"if": "when", "then": "then", "else": "otherwise",
	}
	ruleLists = map[string]string{"allOf": "allOf", "anyOf": "anyOf", "oneOf": "oneOf"}
)

// rule writes the node at the pointer at as {…}: the schema true constrains nothing.
func (w *ruleWriter) rule(at string, node any) error {
	if node == true {
		w.b.WriteString("{}")
		return nil
	}
	obj, ok := node.(map[string]any)
	if !ok {
		return fmt.Errorf("%s: want a schema, got %v", at, node)
	}
	w.b.WriteString("{")
	for _, kw := range slices.Sorted(maps.Keys(obj)) {
		if err := w.keyword(at, kw, obj[kw]); err != nil {
			return err
		}
	}
	w.b.WriteString("}")
	return nil
}

func (w *ruleWriter) keyword(at, kw string, arg any) error {
	if slices.Contains(ruleAnnotations, kw) {
		return nil
	}
	if field, ok := ruleCounts[kw]; ok {
		return w.count(at, kw, field, arg)
	}
	if field, ok := ruleChildren[kw]; ok {
		return w.child(at+"/"+kw, field, arg)
	}
	if field, ok := ruleLists[kw]; ok {
		return w.list(at+"/"+kw, field, arg)
	}
	switch kw {
	case "default":
		w.defaults[at] = arg
		return nil
	case "$ref":
		return w.ref(at, arg)
	case "type", "required":
		return w.names(at, kw, arg)
	case "const":
		return w.values(at, []any{arg})
	case "enum":
		list, _ := arg.([]any)
		return w.values(at, list)
	case "pattern":
		return w.pattern(at, arg)
	case "minimum", "maximum":
		n, ok := arg.(json.Number)
		if !ok {
			return fmt.Errorf("%s: %s %v is no number", at, kw, arg)
		}
		fmt.Fprintf(&w.b, "%s: bound(%s), ", ruleBounds[kw], n)
		return nil
	case "uniqueItems":
		fmt.Fprintf(&w.b, "unique: %t, ", arg == true)
		return nil
	case "properties":
		return w.properties(at+"/properties", arg)
	}
	return fmt.Errorf("%s: sdk/addon-go/manifest checks no keyword %q", at, kw)
}

// count writes a bound that counts. A largest count of 0 would read as none in a rule.
func (w *ruleWriter) count(at, kw, field string, arg any) error {
	n, _ := arg.(json.Number)
	count, err := strconv.Atoi(n.String())
	if err != nil || count < 0 || count == 0 && strings.HasPrefix(kw, "max") {
		return fmt.Errorf("%s: %s %v: want a whole number, above 0 for a maximum", at, kw, arg)
	}
	fmt.Fprintf(&w.b, "%s: %d, ", field, count)
	return nil
}

// child writes a schema under a keyword. additionalProperties alone may be false, which closes
// the object.
func (w *ruleWriter) child(at, field string, arg any) error {
	if field == "rest" && arg == false {
		w.b.WriteString("closed: true, ")
		return nil
	}
	fmt.Fprintf(&w.b, "%s: &rule", field)
	if err := w.rule(at, arg); err != nil {
		return err
	}
	w.b.WriteString(", ")
	return nil
}

func (w *ruleWriter) list(at, field string, arg any) error {
	subs, _ := arg.([]any)
	if len(subs) == 0 {
		return fmt.Errorf("%s: want a list of schemas", at)
	}
	fmt.Fprintf(&w.b, "%s: []*rule{\n", field)
	for i, sub := range subs {
		if err := w.rule(fmt.Sprintf("%s/%d", at, i), sub); err != nil {
			return err
		}
		w.b.WriteString(",\n")
	}
	w.b.WriteString("}, ")
	return nil
}

func (w *ruleWriter) properties(at string, arg any) error {
	props, ok := arg.(map[string]any)
	if !ok {
		return fmt.Errorf("%s: want an object", at)
	}
	w.b.WriteString("fields: map[string]*rule{\n")
	for _, name := range slices.Sorted(maps.Keys(props)) {
		fmt.Fprintf(&w.b, "%q: ", name)
		if err := w.rule(at+"/"+name, props[name]); err != nil {
			return err
		}
		w.b.WriteString(",\n")
	}
	w.b.WriteString("}, ")
	return nil
}

func (w *ruleWriter) ref(at string, arg any) error {
	text, _ := arg.(string)
	name, ok := strings.CutPrefix(text, "#/$defs/")
	if _, known := w.defs[name]; !ok || !known {
		return fmt.Errorf("%s: $ref %v names no definition of the schema", at, arg)
	}
	fmt.Fprintf(&w.b, "ref: %q, ", name)
	return nil
}

// names writes type, a name or a list of them, or required.
func (w *ruleWriter) names(at, kw string, arg any) error {
	field := kw
	if kw == "type" {
		field = "types"
		if one, isString := arg.(string); isString {
			arg = []any{one}
		}
	}
	list, _ := arg.([]any)
	names := make([]string, 0, len(list))
	for _, v := range list {
		name, isString := v.(string)
		if !isString {
			return fmt.Errorf("%s: %s %v: want names", at, kw, arg)
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return fmt.Errorf("%s: %s %v: want names", at, kw, arg)
	}
	fmt.Fprintf(&w.b, "%s: %s, ", field, panelStrings(names))
	return nil
}

// values writes enum, or const as the one value.
func (w *ruleWriter) values(at string, list []any) error {
	if len(list) == 0 {
		return fmt.Errorf("%s: an enum without values", at)
	}
	w.b.WriteString("values: []any{")
	for _, v := range list {
		switch v := v.(type) {
		case string:
			fmt.Fprintf(&w.b, "%q, ", v)
		case bool:
			fmt.Fprintf(&w.b, "%t, ", v)
		case json.Number:
			fmt.Fprintf(&w.b, "json.Number(%q), ", v)
		default:
			return fmt.Errorf("%s: the value %v is neither a string, nor a number, nor a boolean", at, v)
		}
	}
	w.b.WriteString("}, ")
	return nil
}

func (w *ruleWriter) pattern(at string, arg any) error {
	text, _ := arg.(string)
	if _, err := regexp.Compile(text); err != nil || text == "" {
		return fmt.Errorf("%s: pattern %v: %w", at, arg, err)
	}
	fmt.Fprintf(&w.b, "pattern: newPattern(%#q), ", text)
	return nil
}
