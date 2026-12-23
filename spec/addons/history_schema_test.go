package addonspec

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strings"
)

// The breaking change detector for JSON Schemas: a manifest or a document that passed the
// released schema must pass the current one (§14.2). The two schemas are walked together
// from the root, through $ref and allOf, and every keyword that refuses more is reported.

// schemaDiff walks a released schema and the current one side by side.
type schemaDiff struct {
	r        *breakReport
	file     string
	old, cur *jsonSchema
	// seen are the pairs of $ref already compared: recursive schemas end there.
	seen map[string]bool
}

// schema reports what the current schema refuses that the released one took.
func (r *breakReport) schema(file string, released, current json.RawMessage) {
	old, errOld := decodeJSON(released)
	cur, errCur := decodeJSON(current)
	if errOld != nil || errCur != nil {
		r.addf("%s: unreadable: %v %v", file, errOld, errCur)
		return
	}
	d := &schemaDiff{r: r, file: file, old: &jsonSchema{file, old}, cur: &jsonSchema{file, cur}, seen: map[string]bool{}}
	d.compare("", old, cur)
}

// compare reports at the pointer at what cur refuses that old took.
func (d *schemaDiff) compare(at string, old, cur any) {
	if old == false || cur == true {
		return
	}
	if cur == false {
		d.addf(at, "takes nothing now")
		return
	}
	o, oRef := flattenSchema(old, d.old, 0)
	c, cRef := flattenSchema(cur, d.cur, 0)
	if oRef != "" || cRef != "" {
		pair := oRef + " → " + cRef
		if d.seen[pair] {
			return
		}
		d.seen[pair] = true
	}
	if old == true && constrains(c) {
		d.addf(at, "took anything, now constrained")
		return
	}
	d.values(at, o, c)
	d.bounds(at, o, c)
	d.object(at, o, c)
	d.arrays(at, o, c)
	d.alternatives(at, o, c)
	d.conditions(at, o, c)
}

// constrains reports a node with a keyword beyond annotations.
func constrains(n map[string]any) bool {
	for k := range n {
		if !slices.Contains(schemaAnnotations, k) {
			return true
		}
	}
	return false
}

func (d *schemaDiff) addf(at, format string, args ...any) {
	d.r.addf("%s %s: %s", d.file, orSlash(at), fmt.Sprintf(format, args...))
}

func orSlash(at string) string {
	if at == "" {
		return "/"
	}
	return at
}

// flattenDepth bounds a chain of $ref and allOf: a schema that refers to itself directly
// would otherwise never end.
const flattenDepth = 16

// flattenSchema is a schema node with its $ref and allOf merged in: the constraints that
// apply at that point. ref is the node's own $ref, by which recursion is stopped.
func flattenSchema(node any, s *jsonSchema, depth int) (map[string]any, string) {
	n, isMap := node.(map[string]any)
	if !isMap || depth > flattenDepth {
		return map[string]any{}, ""
	}
	out := map[string]any{}
	for k, v := range n {
		if k != "$ref" && k != "allOf" {
			out[k] = v
		}
	}
	ref, _ := n["$ref"].(string)
	if ref != "" {
		if target, err := s.resolve(strings.TrimPrefix(ref, "#")); err == nil {
			flat, _ := flattenSchema(target, s, depth+1)
			mergeSchema(out, flat)
		}
	}
	subs, _ := n["allOf"].([]any)
	for _, sub := range subs {
		flat, _ := flattenSchema(sub, s, depth+1)
		mergeSchema(out, flat)
	}
	return out, ref
}

// mergeSchema adds src's constraints to dst: required and properties add up, any other
// keyword dst has stays.
func mergeSchema(dst, src map[string]any) {
	for k, v := range src {
		switch k {
		case "required":
			have, _ := dst[k].([]any)
			for _, name := range v.([]any) {
				if !slices.Contains(have, name) {
					have = append(have, name)
				}
			}
			dst[k] = have
		case "properties":
			props, _ := dst[k].(map[string]any)
			merged := maps.Clone(v.(map[string]any))
			maps.Copy(merged, props)
			dst[k] = merged
		default:
			if _, has := dst[k]; !has {
				dst[k] = v
			}
		}
	}
}

// values compares what a value may be: its types, enum, const and pattern.
func (d *schemaDiff) values(at string, o, c map[string]any) {
	if lost := lostValues(schemaList(o["type"]), schemaList(c["type"])); len(lost) > 0 {
		d.addf(at, "type narrowed: %v dropped", lost)
	}
	if lost := lostValues(schemaList(o["enum"]), schemaList(c["enum"])); len(lost) > 0 {
		d.addf(at, "enum narrowed: %v dropped", lost)
	}
	for _, kw := range []string{"const", "pattern"} {
		ov, oHas := o[kw]
		cv, cHas := c[kw]
		if cHas && (!oHas || !sameJSON(ov, cv)) {
			d.addf(at, "%s became %v (was %v)", kw, cv, ov)
		}
	}
	if o["uniqueItems"] != true && c["uniqueItems"] == true {
		d.addf(at, "uniqueItems became true")
	}
}

// schemaConditions are the keywords of a condition, if with its branches.
var schemaConditions = []string{"if", "then", "else"}

// conditions reports a condition that appeared or changed. What its branches refuse of what the
// released schema took is not worked out, so any change of one but its removal is a break.
func (d *schemaDiff) conditions(at string, o, c map[string]any) {
	for _, kw := range schemaConditions {
		cv, cHas := c[kw]
		ov, oHas := o[kw]
		if !cHas || oHas && sameJSON(ov, cv) {
			continue
		}
		was := "nothing"
		if oHas {
			was = jsonText(ov)
		}
		d.addf(at, "%s became %s (was %s)", kw, jsonText(cv), was)
	}
}

// schemaList reads a keyword that is a value or a list of them; nil is "anything".
func schemaList(v any) []any {
	switch x := v.(type) {
	case nil:
		return nil
	case []any:
		return x
	}
	return []any{v}
}

// lostValues are the values of old that cur does not have; a cur of nil takes anything.
func lostValues(old, cur []any) []any {
	if cur == nil {
		return nil
	}
	if old == nil {
		return []any{"anything"}
	}
	var lost []any
	for _, v := range old {
		if !slices.ContainsFunc(cur, func(c any) bool { return sameJSON(v, c) || v == "integer" && c == "number" }) {
			lost = append(lost, v)
		}
	}
	return lost
}

// schemaFloors and schemaCeilings are the numeric bounds: a floor may only go down, a ceiling up.
var (
	schemaFloors   = []string{"minimum", "minLength", "minItems", "minProperties"}
	schemaCeilings = []string{"maximum", "maxLength", "maxItems", "maxProperties"}
)

func (d *schemaDiff) bounds(at string, o, c map[string]any) {
	for _, kw := range slices.Concat(schemaFloors, schemaCeilings) {
		cv, cHas := c[kw].(json.Number)
		if !cHas {
			continue
		}
		ov, oHas := o[kw].(json.Number)
		if !oHas {
			d.addf(at, "%s %s is new", kw, cv)
			continue
		}
		oldN, _ := new(big.Rat).SetString(ov.String())
		curN, _ := new(big.Rat).SetString(cv.String())
		narrower := curN.Cmp(oldN) > 0
		if slices.Contains(schemaCeilings, kw) {
			narrower = curN.Cmp(oldN) < 0
		}
		if narrower {
			d.addf(at, "%s moved from %s to %s", kw, ov, cv)
		}
	}
}

// object compares the keywords of an object: required fields, its properties and what it
// takes beyond them.
func (d *schemaDiff) object(at string, o, c map[string]any) {
	oldReq, curReq := schemaList(o["required"]), schemaList(c["required"])
	for _, name := range curReq {
		if !slices.Contains(oldReq, name) {
			d.addf(at, "%v became required", name)
		}
	}
	oldProps, _ := o["properties"].(map[string]any)
	curProps, _ := c["properties"].(map[string]any)
	for _, name := range slices.Sorted(maps.Keys(oldProps)) {
		cur, kept := curProps[name]
		if !kept {
			cur = additionalOf(c)
		}
		d.compare(at+"/properties/"+name, oldProps[name], cur)
	}
	d.compare(at+"/additionalProperties", additionalOf(o), additionalOf(c))
	d.compareChild(at, "propertyNames", o, c)
	d.dependencies(at, o, c)
}

// additionalOf is what an object takes beyond its properties: anything when unset.
func additionalOf(n map[string]any) any {
	if v, ok := n["additionalProperties"]; ok {
		return v
	}
	return true
}

func (d *schemaDiff) compareChild(at, kw string, o, c map[string]any) {
	ov, oHas := o[kw]
	cv, cHas := c[kw]
	switch {
	case !cHas:
	case !oHas:
		d.compare(at+"/"+kw, true, cv)
	default:
		d.compare(at+"/"+kw, ov, cv)
	}
}

// dependencies reports a field that now needs another one with it.
func (d *schemaDiff) dependencies(at string, o, c map[string]any) {
	oldDeps, _ := o["dependentRequired"].(map[string]any)
	curDeps, _ := c["dependentRequired"].(map[string]any)
	for _, name := range slices.Sorted(maps.Keys(curDeps)) {
		had := schemaList(oldDeps[name])
		for _, need := range schemaList(curDeps[name]) {
			if !slices.Contains(had, need) {
				d.addf(at, "%s now needs %v", name, need)
			}
		}
	}
}

func (d *schemaDiff) arrays(at string, o, c map[string]any) {
	d.compareChild(at, "items", o, c)
}

// alternatives compares oneOf and anyOf by position: a dropped alternative takes away what
// only it took.
func (d *schemaDiff) alternatives(at string, o, c map[string]any) {
	for _, kw := range []string{"oneOf", "anyOf"} {
		oldAlts, curAlts := schemaList(o[kw]), schemaList(c[kw])
		if curAlts == nil {
			continue
		}
		if oldAlts == nil {
			d.addf(at, "%s is new", kw)
			continue
		}
		if len(curAlts) < len(oldAlts) {
			d.addf(at, "%s has %d alternatives, was %d", kw, len(curAlts), len(oldAlts))
		}
		for i := range min(len(oldAlts), len(curAlts)) {
			d.compare(fmt.Sprintf("%s/%s/%d", at, kw, i), oldAlts[i], curAlts[i])
		}
	}
}

// ── the schemas of signed documents ─────────────────────────────────────────────────

// frozenSchema reports each change of a trust schema but its annotations. A signed document
// is one file that every panel and host reads, the released ones too, and parses strictly
// (§2.3): a schema that takes more lets the marketplace publish what they refuse, one that
// refuses more breaks the documents already out. A new shape comes with a new format and a
// new file, as a new document of trust.yaml beside the released one.
func (r *breakReport) frozenSchema(file string, released, current json.RawMessage) {
	old, errOld := decodeJSON(released)
	cur, errCur := decodeJSON(current)
	if errOld != nil || errCur != nil {
		r.addf("%s: unreadable: %v %v", file, errOld, errCur)
		return
	}
	f := &frozenDiff{r: r, file: file}
	f.node("", old, cur)
}

// frozenDiff walks two versions of a schema keyword by keyword.
type frozenDiff struct {
	r    *breakReport
	file string
}

// Keywords whose value is no constraint by itself: a map of names (to schemas, or to the
// names a field needs), one schema, or a list of schemas.
var (
	schemaNameMaps   = []string{"properties", "$defs", "dependentRequired"}
	schemaChildren   = append([]string{"items", "additionalProperties", "propertyNames"}, schemaConditions...)
	schemaChildLists = []string{"allOf", "anyOf", "oneOf"}
)

// node compares two schemas; annotations do not count, $defs do as their names are
// referred to.
func (f *frozenDiff) node(at string, old, cur any) {
	o, oMap := old.(map[string]any)
	c, cMap := cur.(map[string]any)
	if !oMap || !cMap {
		f.value(at, old, cur)
		return
	}
	for _, kw := range unionKeys(o, c) {
		if kw == "$defs" || !slices.Contains(schemaAnnotations, kw) {
			f.member(at+"/"+kw, kw, o, c, f.compareFor(kw))
		}
	}
}

// compareFor is how the values of a keyword compare.
func (f *frozenDiff) compareFor(kw string) func(at string, old, cur any) {
	switch {
	case slices.Contains(schemaNameMaps, kw):
		return func(at string, old, cur any) { f.names(at, kw, old, cur) }
	case slices.Contains(schemaChildren, kw):
		return f.node
	case slices.Contains(schemaChildLists, kw):
		return f.list
	}
	return f.value
}

// member reports a key present on one side alone and compares one present on both.
func (f *frozenDiff) member(at, key string, o, c map[string]any, compare func(at string, old, cur any)) {
	old, inOld := o[key]
	cur, inCur := c[key]
	switch {
	case !inOld:
		f.r.addf("%s %s: added", f.file, at)
	case !inCur:
		f.r.addf("%s %s: removed", f.file, at)
	default:
		compare(at, old, cur)
	}
}

// names compares a map of names: each maps to a schema, or under dependentRequired to a list.
func (f *frozenDiff) names(at, kw string, old, cur any) {
	o, oMap := old.(map[string]any)
	c, cMap := cur.(map[string]any)
	if !oMap || !cMap {
		f.value(at, old, cur)
		return
	}
	compare := f.node
	if kw == "dependentRequired" {
		compare = f.value
	}
	for _, name := range unionKeys(o, c) {
		f.member(at+"/"+name, name, o, c, compare)
	}
}

// list compares lists of schemas item by item; lists of another length differ as a whole.
func (f *frozenDiff) list(at string, old, cur any) {
	o, oList := old.([]any)
	c, cList := cur.([]any)
	if !oList || !cList || len(o) != len(c) {
		f.value(at, old, cur)
		return
	}
	for i := range o {
		f.node(fmt.Sprintf("%s/%d", at, i), o[i], c[i])
	}
}

func (f *frozenDiff) value(at string, old, cur any) {
	if !sameJSON(old, cur) {
		f.r.addf("%s %s: changed from %s to %s", f.file, at, jsonText(old), jsonText(cur))
	}
}

// unionKeys are the keys of both maps, sorted.
func unionKeys(a, b map[string]any) []string {
	keys := slices.Collect(maps.Keys(a))
	for k := range b {
		if _, ok := a[k]; !ok {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	return keys
}

// jsonText writes a decoded value back as compact JSON for a message.
func jsonText(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}
