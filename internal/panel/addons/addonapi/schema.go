package addonapi

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

const schemaRefPrefix = "#/components/schemas/"

// view is how a schema is seen: whole, or as an answer cut to its open classes, joined by commas.
type view string

const whole view = "whole"

const classSeparator = ","

// projected is the view of an answer with public and those of classes a grant may open.
func projected(classes []string) view {
	open := []string{classPublic}
	for _, class := range optionalClasses {
		if slices.Contains(classes, class) {
			open = append(open, class)
		}
	}
	return view(strings.Join(open, classSeparator))
}

func (v view) open() []string { return strings.Split(string(v), classSeparator) }

// suffix tells the variant of a schema seen as v from the narrower ones: its classes but public.
func (v view) suffix() string {
	var b strings.Builder
	for _, class := range v.open()[1:] {
		b.WriteString(strings.ToUpper(class[:1]) + class[1:])
	}
	return b.String()
}

// variant is a schema of the source document as it is seen somewhere.
type variant struct {
	schema string
	as     view
}

// components are the schemas the kept operations reach, each in the views it is reached in.
type components struct {
	source  map[string]object
	classes map[string]map[string]string
	parts   map[string][]string // Filter.Parts
	reached map[variant]object
	queue   []variant
	names   map[variant]string // what a ref is written with
}

func newComponents(source map[string]object, classes map[string]map[string]string, parts map[string][]string) *components {
	return &components{source: source, classes: classes, parts: parts, reached: map[variant]object{}, names: map[variant]string{}}
}

// ref is a $ref to a variant whose name is not known until every variant is.
type ref struct {
	to variant
	in *components
}

func (r ref) MarshalJSON() ([]byte, error) {
	return json.Marshal(schemaRefPrefix + r.in.names[r.to])
}

// namesSchema is v3auth.NamesSchema: an answer the projection has a schema to go by.
func namesSchema(schema any) bool {
	for {
		s, ok := schema.(object)
		if !ok {
			return false
		}
		if _, ok := s["$ref"]; ok {
			return true
		}
		if s["items"] != nil {
			schema = s["items"]
			continue
		}
		schema = s["additionalProperties"]
	}
}

// combinators hold schemas in a way v3auth.Projector does not follow.
var combinators = []string{"oneOf", "anyOf", "allOf", "not"}

// seen is the schema of a value seen as v. An answer goes the way of v3auth.Projector: a named
// schema by its classes, a list and a map by their elements, an inline object without fields.
func (c *components) seen(schema any, v view) (any, error) {
	s, ok := schema.(object)
	if !ok {
		return schema, nil
	}
	out := maps.Clone(s)
	if values, ok := s["enum"]; ok {
		delete(out, "enum")
		out[extEnum] = values
	}
	if v != whole {
		if i := slices.IndexFunc(combinators, func(k string) bool { return s[k] != nil }); i >= 0 {
			return nil, fmt.Errorf("%s in an answer: the projection does not cut it", combinators[i])
		}
	}
	if target, ok := s["$ref"].(string); ok {
		to := variant{schema: strings.TrimPrefix(target, schemaRefPrefix), as: v}
		if err := c.reach(to); err != nil {
			return nil, err
		}
		out["$ref"] = ref{to: to, in: c}
		return out, nil
	}
	if v != whole && s["properties"] != nil {
		return object{"type": "object"}, nil
	}
	return out, c.seeInside(out, v)
}

// seeInside replaces the schemas s holds with what is seen of them as v.
func (c *components) seeInside(s object, v view) error {
	for _, key := range []string{"items", "additionalProperties", "not"} {
		if s[key] == nil {
			continue
		}
		inner, err := c.seen(s[key], v)
		if err != nil {
			return err
		}
		s[key] = inner
	}
	for _, key := range combinators {
		list, ok := s[key].([]any)
		if !ok {
			continue
		}
		out := make([]any, len(list))
		for i, one := range list {
			inner, err := c.seen(one, v)
			if err != nil {
				return err
			}
			out[i] = inner
		}
		s[key] = out
	}
	if fields, ok := s["properties"].(object); ok {
		out, err := eachOf(fields, func(field any) (any, error) { return c.seen(field, v) })
		if err != nil {
			return err
		}
		s["properties"] = out
	}
	return nil
}

// reach notes a variant to be written out, once.
func (c *components) reach(v variant) error {
	if _, ok := c.reached[v]; ok {
		return nil
	}
	if _, ok := c.source[v.schema]; !ok {
		return fmt.Errorf("no schema %s in the document", v.schema)
	}
	c.reached[v] = nil
	c.queue = append(c.queue, v)
	return nil
}

// schemas are the components.schemas of the reduced document.
func (c *components) schemas() (object, error) {
	for len(c.queue) > 0 {
		v := c.queue[0]
		c.queue = c.queue[1:]
		var err error
		if v.as == whole {
			var s any
			s, err = c.seen(c.source[v.schema], whole)
			c.reached[v], _ = s.(object)
		} else {
			c.reached[v], err = c.answer(v)
		}
		if err != nil {
			return nil, fmt.Errorf("addonapi: schema %s: %w", v.schema, err)
		}
	}
	kept, err := c.assignNames()
	if err != nil {
		return nil, err
	}
	out := make(object, len(kept))
	for _, v := range kept {
		name := c.names[v]
		if _, taken := out[name]; taken {
			return nil, fmt.Errorf("addonapi: two schemas would be named %s", name)
		}
		out[name] = c.reached[v]
		if v.as != whole {
			c.markClasses(v)
		}
	}
	return out, nil
}

// answer is a named schema as an answer has it: the fields of the open classes, of which only
// the public ones always come (a client must live without the others: a grant may be narrowed,
// and an address the panel cannot cut to its network is dropped).
func (c *components) answer(v variant) (object, error) {
	source := c.source[v.schema]
	if i := slices.IndexFunc(combinators, func(k string) bool { return source[k] != nil }); i >= 0 {
		return nil, fmt.Errorf("%s in an answer: the projection does not cut it", combinators[i])
	}
	fields, _ := source["properties"].(object)
	classes, open := c.classes[v.schema], slices.Concat(v.as.open(), projected(c.parts[v.schema]).open())
	kept := object{}
	for name, field := range fields {
		if !slices.Contains(open, classes[name]) {
			continue
		}
		s, err := c.seen(field, v.as)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		kept[name] = s
	}
	out := object{"type": "object", "properties": kept}
	for _, key := range []string{"description", "additionalProperties"} {
		if value, ok := source[key]; ok {
			out[key] = value
		}
	}
	if _, ok := out["additionalProperties"].(object); ok {
		// Values beside the named fields have no class, so an answer never carries them.
		out["additionalProperties"] = false
	}
	required, _ := source["required"].([]any)
	required = slices.DeleteFunc(slices.Clone(required), func(name any) bool {
		field, _ := name.(string)
		return classes[field] != classPublic
	})
	if len(required) > 0 {
		out["required"] = required
	}
	return out, nil
}

// markClasses writes the class of each field of an answer on it.
func (c *components) markClasses(v variant) {
	fields, _ := c.reached[v]["properties"].(object)
	for name, field := range fields {
		if s, ok := field.(object); ok {
			s[extClass] = c.classes[v.schema][name]
		}
	}
}

// assignNames names the variants and returns one for each name. Variants of a schema that come
// out the same share its name, and so does the only answer there is. The variant of a request
// that differs from the answer's gets the suffix In; answers that differ among themselves get
// the classes that tell them apart, UserView and UserViewPii.
func (c *components) assignNames() ([]variant, error) {
	prints, err := c.fingerprints()
	if err != nil {
		return nil, err
	}
	bySchema := map[string][][]variant{} // the variants of a schema, those that are the same together
	for _, v := range slices.SortedFunc(maps.Keys(c.reached), narrowestFirst) {
		groups := bySchema[v.schema]
		i := slices.IndexFunc(groups, func(g []variant) bool { return prints[g[0]] == prints[v] })
		if i < 0 {
			bySchema[v.schema] = append(groups, []variant{v})
			continue
		}
		groups[i] = append(groups[i], v)
	}
	var kept []variant
	for schema, groups := range bySchema {
		answers := 0
		for _, g := range groups {
			if g[0].as != whole {
				answers++
			}
		}
		for _, g := range groups {
			name := schema
			switch {
			case g[0].as == whole && answers > 0:
				name += "In"
			case g[0].as != whole && answers > 1:
				name += g[0].as.suffix()
			}
			for _, v := range g {
				c.names[v] = name
			}
			kept = append(kept, g[0])
		}
	}
	return kept, nil
}

// narrowestFirst orders the variants: answers with fewer classes first, the whole schema last,
// so that a group of the same ones is led by its narrowest answer.
func narrowestFirst(a, b variant) int {
	rank := func(v variant) int {
		if v.as == whole {
			return len(optionalClasses) + 2
		}
		return len(v.as.open())
	}
	return cmp.Or(cmp.Compare(a.schema, b.schema), cmp.Compare(rank(a), rank(b)), cmp.Compare(a.as, b.as))
}

// fingerprints are equal for the variants of a schema that say the same all the way down: each
// round takes in the prints of the schemas one step further, until no more variants part.
func (c *components) fingerprints() (map[variant]string, error) {
	for v := range c.reached {
		c.names[v] = v.schema
	}
	for parted := 0; ; {
		prints, distinct := make(map[variant]string, len(c.reached)), map[string]bool{}
		for v, s := range c.reached {
			text, err := json.Marshal(s)
			if err != nil {
				return nil, err
			}
			sum := sha256.Sum256(text)
			prints[v] = v.schema + hex.EncodeToString(sum[:])
			distinct[prints[v]] = true
		}
		c.names = prints
		if len(distinct) == parted {
			return prints, nil
		}
		parted = len(distinct)
	}
}
