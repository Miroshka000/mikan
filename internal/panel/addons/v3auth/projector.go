package v3auth

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/spec"
)

// schemaKeyPrefix is how fields.yaml names an OpenAPI schema: its fields go by JSON name.
const schemaKeyPrefix = "openapi."

// jsonContentType is the only answer a projection reads; images and text carry no fields.
const jsonContentType = "application/json"

// ErrUnclassedAnswer: the answer's schema leads to no named schema of the OpenAPI document,
// so no field of it has a class and nothing of it may reach an addon.
var ErrUnclassedAnswer = errors.New("v3auth: the answer has no named schema to project by")

// errScopeNotGranted: the projection was asked for a scope the grant lacks, which Decide
// should have refused before the operation ran.
var errScopeNotGranted = errors.New("v3auth: the scope is not in the grant")

// neverOpen are the classes no grant opens to any addon (§9.1).
var neverOpen = []spec.FieldClass{spec.FieldAdmin, spec.FieldSecret}

// Projector cuts an answer to an addon down to the field classes its grant opens (§6.4,
// §9.1): public under any scope, the scope's base class, the optional classes the grant asked
// for (pii with fields: [pii]; credential only as the base of users.link:read and the like);
// admin and secret never. A field without a class in fields.yaml (spec.FieldClasses) is
// dropped, so a field added later stays closed until someone classes it. A field's class
// bounds the whole value: an object or a list under it is projected again by its own schema.
// It runs on the JSON the operation wrote, by the OpenAPI schema of that answer, for an
// addon's request only: the admin's session, mk_ keys and support get the answer as it is.
type Projector struct {
	registry huma.Registry
}

// NewProjector projects by the schemas of the API's OpenAPI document
// (api.OpenAPI().Components.Schemas), whose names are the openapi.* keys of fields.yaml.
func NewProjector(registry huma.Registry) *Projector {
	return &Projector{registry: registry}
}

// ResponseSchema is the JSON schema of op's answer with status; nil when the operation
// documents none, or only a body that is not JSON (an image, a file).
func ResponseSchema(op *huma.Operation, status int) *huma.Schema {
	resp, ok := op.Responses[strconv.Itoa(status)]
	if !ok || resp == nil {
		return nil
	}
	media, ok := resp.Content[jsonContentType]
	if !ok || media == nil {
		return nil
	}
	return media.Schema
}

// Project is body with only the fields p may see under scope, the scope the operation's mark
// names; schema is the answer's (ResponseSchema). An empty body stays empty. An answer whose
// schema names no schema of the document is ErrUnclassedAnswer: it has no field with a class.
func (pr *Projector) Project(p Principal, scope string, schema *huma.Schema, body []byte) ([]byte, error) {
	if len(bytes.TrimSpace(body)) == 0 {
		return body, nil
	}
	if !namesSchema(schema) {
		return nil, ErrUnclassedAnswer
	}
	open, err := openClasses(p, scope)
	if err != nil {
		return nil, err
	}
	out, err := projection{registry: pr.registry, open: open}.value(body, schema)
	if err != nil {
		return nil, fmt.Errorf("v3auth: projection of the answer under %s: %w", scope, err)
	}
	return out, nil
}

// namesSchema: an answer's schema leads to a named schema of the document, directly, as the
// items of a list or as the values of a map.
func namesSchema(s *huma.Schema) bool {
	for s != nil {
		if s.Ref != "" {
			return true
		}
		if s.Items != nil {
			s = s.Items
			continue
		}
		s = mapValues(s)
	}
	return false
}

// openClasses are the field classes p sees under scope.
func openClasses(p Principal, scope string) ([]spec.FieldClass, error) {
	sc, ok := spec.Scopes[scope]
	if !ok {
		return nil, fmt.Errorf("v3auth: scope %q is not in the catalogue", scope)
	}
	perm, ok := p.Grant[scope]
	if !ok {
		return nil, fmt.Errorf("%w: %s", errScopeNotGranted, scope)
	}
	open := []spec.FieldClass{spec.FieldPublic, sc.BaseFields}
	for _, asked := range perm.Fields {
		// A class the scope does not offer is not opened even if the grant names it: the
		// grant is checked at consent, the catalogue is what the field classes mean.
		if c := spec.FieldClass(asked); slices.Contains(sc.OptionalFields, c) {
			open = append(open, c)
		}
	}
	return slices.DeleteFunc(open, func(c spec.FieldClass) bool { return slices.Contains(neverOpen, c) }), nil
}

// schemaName is the name of a schema of the document from its $ref.
func schemaName(ref string) string {
	return ref[strings.LastIndexByte(ref, '/')+1:]
}

// mapValues is the schema of a map's values; nil when s is no map with a value schema.
func mapValues(s *huma.Schema) *huma.Schema {
	values, _ := s.AdditionalProperties.(*huma.Schema)
	return values
}

// projection is one answer's walk: the classes open to the addon over the document's schemas.
type projection struct {
	registry huma.Registry
	open     []spec.FieldClass
}

// value projects raw by schema s: a named schema by its classes, a list or a map element by
// element. Anything else (a number, a string, a free-form object) is kept whole: the class of
// the field it sits in has already let it through.
func (pj projection) value(raw json.RawMessage, s *huma.Schema) (json.RawMessage, error) {
	if s == nil || isNull(raw) {
		return raw, nil
	}
	switch {
	case s.Ref != "":
		return pj.object(raw, s.Ref)
	case s.Items != nil:
		return pj.list(raw, s.Items)
	case mapValues(s) != nil:
		return pj.mapOf(raw, mapValues(s))
	case len(s.Properties) > 0:
		// An inline object has no name in fields.yaml, so none of its fields has a class.
		return json.RawMessage("{}"), nil
	}
	return raw, nil
}

// object keeps the fields of the named schema whose class is open, each projected by its own
// schema; a schema fields.yaml does not know keeps no field at all.
func (pj projection) object(raw json.RawMessage, ref string) (json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, fmt.Errorf("%s: %w", schemaName(ref), err)
	}
	classes := spec.FieldClasses[schemaKeyPrefix+schemaName(ref)]
	schema := pj.registry.SchemaFromRef(ref)
	kept := make(map[string]json.RawMessage, len(fields))
	for name, v := range fields {
		class, ok := classes[name]
		if !ok || !slices.Contains(pj.open, class) {
			continue
		}
		projected, err := pj.value(v, fieldSchema(schema, name))
		if err != nil {
			return nil, fmt.Errorf("%s.%s: %w", schemaName(ref), name, err)
		}
		kept[name] = projected
	}
	return marshal(kept)
}

// list projects every element by the items' schema.
func (pj projection) list(raw json.RawMessage, items *huma.Schema) (json.RawMessage, error) {
	var elems []json.RawMessage
	if err := json.Unmarshal(raw, &elems); err != nil {
		return nil, err
	}
	for i, e := range elems {
		projected, err := pj.value(e, items)
		if err != nil {
			return nil, fmt.Errorf("[%d]: %w", i, err)
		}
		elems[i] = projected
	}
	return marshal(elems)
}

// mapOf projects every value of a map by the values' schema; the keys are data, not fields.
func (pj projection) mapOf(raw json.RawMessage, values *huma.Schema) (json.RawMessage, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	for k, v := range m {
		projected, err := pj.value(v, values)
		if err != nil {
			return nil, fmt.Errorf("[%q]: %w", k, err)
		}
		m[k] = projected
	}
	return marshal(m)
}

// fieldSchema is the schema of a field of s; nil keeps its value whole.
func fieldSchema(s *huma.Schema, name string) *huma.Schema {
	if s == nil {
		return nil
	}
	return s.Properties[name]
}

func isNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

// marshal writes JSON as huma does, without escaping <, > and & in strings.
func marshal(v any) (json.RawMessage, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(b.Bytes(), "\n"), nil
}
