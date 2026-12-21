package manifest

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

// rule is a node of manifest.schema.json: what a value at its place must be. A field left zero
// does not constrain. addongen writes the rules (zz_generated.go) and stops at a keyword this
// type has no field for, so no constraint of the schema is lost on the way here.
type rule struct {
	ref    string   // the rule of defs the value keeps as well
	types  []string // the JSON types it may have
	values []any    // enum, or const as the only one

	pattern              *pattern
	minLength, maxLength int // characters
	minimum, maximum     *float64

	fields               map[string]*rule // properties
	required             []string
	closed               bool  // no field beyond fields
	rest                 *rule // of a field beyond fields
	names                *rule // of every field's name
	minFields, maxFields int

	items              *rule
	minItems, maxItems int
	unique             bool

	allOf, anyOf, oneOf   []*rule
	when, then, otherwise *rule // if, then, else
}

// JSON types as the schema names them.
const (
	typeObject  = "object"
	typeArray   = "array"
	typeString  = "string"
	typeInteger = "integer"
	typeNumber  = "number"
	typeBoolean = "boolean"
)

// pattern is a pattern of the schema, compiled when it is first matched: the panel, the egress
// proxy and every addon import this package, and most of what runs reads no manifest.
type pattern struct {
	text     string
	compiled func() *regexp.Regexp
}

func newPattern(text string) *pattern {
	return &pattern{text: text, compiled: sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(text) })}
}

func bound(n float64) *float64 { return &n }

// fault is the first constraint of the schema a value breaks.
type fault struct {
	at      string // JSON pointer of the value, or of the field that is missing
	reason  string
	rule    *rule
	keyword string // of JSON Schema, such as maxItems
}

func (r *rule) broken(at, keyword, reason string) *fault {
	return &fault{at: at, reason: reason, rule: r, keyword: keyword}
}

// pointerEscaper writes a key as a token of a JSON pointer (RFC 6901, 3).
var pointerEscaper = strings.NewReplacer("~", "~0", "/", "~1")

// join is the JSON pointer of the field key of the object at the pointer at.
func join(at, key string) string { return at + "/" + pointerEscaper.Replace(key) }

// joinIndex is the JSON pointer of the item i of the array at the pointer at.
func joinIndex(at string, i int) string { return at + "/" + strconv.Itoa(i) }

// check holds v, a value addontrust.DecodeStrict read into an empty interface, to the rule and
// returns the first constraint it breaks, in one order for one document: a field by its name,
// an unknown one before a missing one. at is the pointer of v.
func (r *rule) check(v any, at string) *fault {
	if f := r.checkKind(v, at); f != nil {
		return f
	}
	var f *fault
	switch v := v.(type) {
	case string:
		f = r.checkString(v, at)
	case json.Number:
		f = r.checkNumber(v, at)
	case []any:
		f = r.checkArray(v, at)
	case map[string]any:
		f = r.checkObject(v, at)
	}
	if f != nil {
		return f
	}
	if r.ref != "" {
		if f := defs[r.ref].check(v, at); f != nil {
			return f
		}
	}
	return r.checkCombined(v, at)
}

// checkKind checks what does not depend on the value's type: the type itself, enum and const.
func (r *rule) checkKind(v any, at string) *fault {
	if len(r.types) > 0 && !slices.ContainsFunc(r.types, func(t string) bool { return hasType(v, t) }) {
		reason := "want " + strings.Join(r.types, " or ")
		if _, isNumber := v.(json.Number); isNumber && slices.Contains(r.types, typeInteger) {
			reason += " of 64 bits, written without a fraction, an exponent or a minus zero"
		}
		return r.broken(at, "type", reason)
	}
	// A number is one of them as it is written: 3.0 is no 3 in a signed document.
	if len(r.values) > 0 && !slices.Contains(r.values, v) {
		return r.broken(at, "enum", "want "+oneOfValues(r.values))
	}
	return nil
}

// hasType says whether v is of the JSON type t. An integer is one every reader of a signed
// document takes for one (trust.yaml, strict_json) and that fits 64 bits; a number fits a float.
func hasType(v any, t string) bool {
	switch v := v.(type) {
	case map[string]any:
		return t == typeObject
	case []any:
		return t == typeArray
	case string:
		return t == typeString
	case bool:
		return t == typeBoolean
	case json.Number:
		return t == typeInteger && isInteger(v) || t == typeNumber && isFloat(v)
	}
	return false
}

func isInteger(n json.Number) bool {
	text := n.String()
	_, err := strconv.ParseInt(text, 10, 64)
	return err == nil && text != "-0"
}

func isFloat(n json.Number) bool {
	_, err := strconv.ParseFloat(n.String(), 64)
	return err == nil
}

func (r *rule) checkString(s, at string) *fault {
	length := utf8.RuneCountInString(s)
	switch {
	case length < r.minLength:
		return r.broken(at, "minLength", fmt.Sprintf("want at least %d characters, got %d", r.minLength, length))
	case r.maxLength > 0 && length > r.maxLength:
		return r.broken(at, "maxLength", fmt.Sprintf("want at most %d characters, got %d", r.maxLength, length))
	case r.pattern != nil && !r.pattern.compiled().MatchString(s):
		return r.broken(at, "pattern", "does not match "+r.pattern.text)
	}
	return nil
}

// checkNumber checks the bounds. A number no float holds has none to be checked against: it is
// refused by its type wherever the schema has one.
func (r *rule) checkNumber(n json.Number, at string) *fault {
	x, err := n.Float64()
	if err != nil {
		return nil
	}
	switch {
	case r.minimum != nil && x < *r.minimum:
		return r.broken(at, "minimum", fmt.Sprintf("want at least %v", *r.minimum))
	case r.maximum != nil && x > *r.maximum:
		return r.broken(at, "maximum", fmt.Sprintf("want at most %v", *r.maximum))
	}
	return nil
}

func (r *rule) checkArray(list []any, at string) *fault {
	switch {
	case len(list) < r.minItems:
		return r.broken(at, "minItems", fmt.Sprintf("want at least %d items, got %d", r.minItems, len(list)))
	case r.maxItems > 0 && len(list) > r.maxItems:
		return r.broken(at, "maxItems", fmt.Sprintf("want at most %d items, got %d", r.maxItems, len(list)))
	}
	if r.items != nil {
		for i, item := range list {
			if f := r.items.check(item, joinIndex(at, i)); f != nil {
				return f
			}
		}
	}
	if i := repeatedValue(list); r.unique && i >= 0 {
		return r.broken(joinIndex(at, i), "uniqueItems", "the item repeats")
	}
	return nil
}

func (r *rule) checkObject(obj map[string]any, at string) *fault {
	names := slices.Sorted(maps.Keys(obj))
	if f := r.checkNames(names, at); f != nil {
		return f
	}
	for _, name := range r.required {
		if _, ok := obj[name]; !ok {
			return r.broken(join(at, name), "required", "the field is required")
		}
	}
	switch {
	case len(obj) < r.minFields:
		return r.broken(at, "minProperties", fmt.Sprintf("want at least %d fields, got %d", r.minFields, len(obj)))
	case r.maxFields > 0 && len(obj) > r.maxFields:
		return r.broken(at, "maxProperties", fmt.Sprintf("want at most %d fields, got %d", r.maxFields, len(obj)))
	}
	for _, name := range names {
		field := r.fields[name]
		if field == nil {
			field = r.rest
		}
		if field == nil {
			continue
		}
		if f := field.check(obj[name], join(at, name)); f != nil {
			return f
		}
	}
	return nil
}

// checkNames refuses a field the object does not have and a name its names rule refuses.
func (r *rule) checkNames(names []string, at string) *fault {
	for _, name := range names {
		if _, known := r.fields[name]; r.closed && !known {
			return r.broken(join(at, name), "additionalProperties", "unknown field")
		}
		if r.names == nil {
			continue
		}
		if f := r.names.check(name, join(at, name)); f != nil {
			f.reason = "the field's name: " + f.reason
			return f
		}
	}
	return nil
}

// checkCombined applies allOf, anyOf, oneOf and if.
func (r *rule) checkCombined(v any, at string) *fault {
	for _, sub := range r.allOf {
		if f := sub.check(v, at); f != nil {
			return f
		}
	}
	if len(r.anyOf) > 0 && !slices.ContainsFunc(r.anyOf, func(sub *rule) bool { return sub.check(v, at) == nil }) {
		return r.broken(at, "anyOf", "want "+describe(r.anyOf))
	}
	if len(r.oneOf) > 0 {
		if f := r.checkOneOf(v, at); f != nil {
			return f
		}
	}
	if r.when == nil {
		return nil
	}
	branch := r.otherwise
	if r.when.check(v, at) == nil {
		branch = r.then
	}
	if branch == nil {
		return nil
	}
	return branch.check(v, at)
}

// checkOneOf wants v in exactly one of the forms. A v that fits none is refused for what is
// wrong with the form it was written as, when it tells one.
func (r *rule) checkOneOf(v any, at string) *fault {
	matched := 0
	faults := make([]*fault, len(r.oneOf))
	for i, form := range r.oneOf {
		if faults[i] = form.check(v, at); faults[i] == nil {
			matched++
		}
	}
	if matched == 1 {
		return nil
	}
	if matched == 0 {
		if i := meantForm(r.oneOf, v); i >= 0 {
			return faults[i]
		}
	}
	return r.broken(at, "oneOf", "want exactly one of "+describe(r.oneOf))
}

// meantForm is the index of the form v was written as, -1 when v does not tell one: the only
// one of v's type and with v's constants (runtime.type), or of those the only one whose
// required fields v has (the key of an inject).
func meantForm(forms []*rule, v any) int {
	var like []int
	for i, form := range forms {
		if form.resolved().looksLike(v) {
			like = append(like, i)
		}
	}
	if len(like) > 1 {
		like = slices.DeleteFunc(like, func(i int) bool { return !hasFields(v, forms[i].resolved().required) })
	}
	if len(like) != 1 {
		return -1
	}
	return like[0]
}

// resolved is the rule of defs r stands for, or r itself.
func (r *rule) resolved() *rule {
	if r.ref != "" {
		return defs[r.ref]
	}
	return r
}

// looksLike says whether v has the rule's type and the constants of the fields it holds.
func (r *rule) looksLike(v any) bool {
	if r.checkKind(v, "") != nil {
		return false
	}
	obj, _ := v.(map[string]any)
	for name, field := range r.fields {
		if value, ok := obj[name]; ok && len(field.values) > 0 && field.checkKind(value, "") != nil {
			return false
		}
	}
	return true
}

func hasFields(v any, names []string) bool {
	obj, _ := v.(map[string]any)
	return !slices.ContainsFunc(names, func(name string) bool { _, ok := obj[name]; return !ok })
}

// describe names alternatives for a refusal: by the fields each requires, else by its values,
// its definition or its types.
func describe(forms []*rule) string {
	names := make([]string, 0, len(forms))
	for _, form := range forms {
		switch {
		case len(form.required) > 0:
			names = append(names, strings.Join(form.required, " and "))
		case len(form.values) > 0:
			names = append(names, oneOfValues(form.values))
		case form.ref != "":
			names = append(names, form.ref)
		default:
			names = append(names, strings.Join(form.types, " or "))
		}
	}
	return strings.Join(names, ", ")
}

func oneOfValues(values []any) string {
	names := make([]string, 0, len(values))
	for _, v := range values {
		names = append(names, fmt.Sprint(v))
	}
	return strings.Join(names, " or ")
}

// repeatedValue is the index of the first item that repeats one before it, -1 when none does.
func repeatedValue(list []any) int {
	seen := make(map[string]bool, len(list))
	for i, v := range list {
		key := valueKey(v)
		if seen[key] {
			return i
		}
		seen[key] = true
	}
	return -1
}
