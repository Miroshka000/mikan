package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"mikan/internal/panel/addons/addonapi"
	addonspec "mikan/spec/addons"
)

const (
	// sdkRuntimeGroup is the tag of the addon's own operations: the runtime and the layers of an SDK
	// call them, so a client has them in its table and not as methods.
	sdkRuntimeGroup = "addon"
	// openAPIClasses is how fields.yaml names a schema of the OpenAPI document.
	openAPIClasses = "openapi."
	schemaRef      = "#/components/schemas/"

	jsonType  = "application/json"
	bytesType = "application/octet-stream"
)

// sdkModel is the addon API as the clients of every language are written from it.
type sdkModel struct {
	Operations []sdkOperation // by operationId, those of sdkRuntimeGroup among them
	Types      []sdkType      // by name: what the operations of the clients take and answer
}

// sdkOperation is an operation an addon may call.
type sdkOperation struct {
	addonAuthOperation
	Group string // its tag in the document
	Since string // the minor of the addon API that opened it to addons
	Event bool   // its scope takes the selector event
	// Quiet are the fields of the body whose scopes have no objects: by an answer to a change of them
	// alone the panel would tell of an object the grant does not open, so there is none.
	Quiet []string

	PathParams []sdkField // in the order of the path
	Query      []sdkField
	// Body is sdkNone without one, sdkRaw for bytes. An optional body may be left out as a whole.
	Body         sdkValue
	BodyOptional bool
	Answer       sdkValue // sdkNone for an answer without a body, sdkRaw for one that is no JSON
}

// sdkType is a named schema.
type sdkType struct {
	Name   string
	Fields []sdkField // by name
}

// sdkField is a field of a type or a parameter. One that is not Required may be absent, and an
// absent field says something else than an empty one: a client must keep the two apart.
type sdkField struct {
	Name     string
	Value    sdkValue
	Required bool
	Class    string // of an answer's field; "" in what only requests carry
}

// sdkKind is the kind of a value.
type sdkKind string

const (
	sdkNone   sdkKind = ""
	sdkRaw    sdkKind = "raw" // a body as it is, not JSON
	sdkAny    sdkKind = "any" // JSON of any form
	sdkString sdkKind = "string"
	sdkInt    sdkKind = "int" // up to 64 bits
	sdkFloat  sdkKind = "float"
	sdkBool   sdkKind = "bool"
	sdkTime   sdkKind = "time"  // RFC 3339
	sdkBytes  sdkKind = "bytes" // base64 in JSON
	sdkList   sdkKind = "list"
	sdkMap    sdkKind = "map" // by a string
	sdkObject sdkKind = "object"
)

// sdkValue is the type of a value.
type sdkValue struct {
	Kind     sdkKind
	Elem     *sdkValue // of a list or a map
	Object   string    // the name of an object's type
	Enum     []string  // the values known today, as JSON has them; a client takes any other too
	Nullable bool
}

// sdkDocument is the OpenAPI document addonapi.Reduce leaves.
type sdkDocument struct {
	Paths      map[string]map[string]sdkDocOperation `json:"paths"`
	Components struct {
		Schemas map[string]*sdkSchema `json:"schemas"`
	} `json:"components"`
}

type sdkDocOperation struct {
	ID          string         `json:"operationId"`
	Tags        []string       `json:"tags"`
	Parameters  []sdkParameter `json:"parameters"`
	RequestBody *struct {
		sdkContent
		Required bool `json:"required"`
	} `json:"requestBody"`
	Responses map[string]sdkContent `json:"responses"`
}

type sdkParameter struct {
	Name     string     `json:"name"`
	In       string     `json:"in"`
	Required bool       `json:"required"`
	Schema   *sdkSchema `json:"schema"`
}

type sdkContent struct {
	Content map[string]struct {
		Schema *sdkSchema `json:"schema"`
	} `json:"content"`
}

// sdkSchema is a JSON Schema of the document, by what a type depends on.
type sdkSchema struct {
	Ref             string                `json:"$ref"`
	Type            json.RawMessage       `json:"type"` // a name or a list of them
	Format          string                `json:"format"`
	ContentEncoding string                `json:"contentEncoding"`
	Enum            []json.RawMessage     `json:"x-mikan-enum"`
	Class           string                `json:"x-mikan-class"`
	Items           *sdkSchema            `json:"items"`
	Additional      json.RawMessage       `json:"additionalProperties"`
	Properties      map[string]*sdkSchema `json:"properties"`
	Required        []string              `json:"required"`
	OneOf           json.RawMessage       `json:"oneOf"`
	AnyOf           json.RawMessage       `json:"anyOf"`
	AllOf           json.RawMessage       `json:"allOf"`
}

// loadSDKModel is the model of the contract c and the panel's committed OpenAPI document.
func loadSDKModel(c *addonspec.Contract) (*sdkModel, error) {
	root, err := findRepoRoot()
	if err != nil {
		return nil, err
	}
	doc, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(openAPIFile)))
	if err != nil {
		return nil, fmt.Errorf("read the OpenAPI document: %w", err)
	}
	m, err := buildSDKModel(c, doc, os.DirFS(filepath.Join(root, "spec", "addons")))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", openAPIFile, err)
	}
	return m, nil
}

// buildSDKModel joins the forms of the OpenAPI document doc with the marks of the contract. The
// marks in the document are not read: the panel writes them there from tables this generator
// makes, so after a change of the contract they are a run behind. released is spec/addons, whose
// history tells since when an operation is open.
func buildSDKModel(c *addonspec.Contract, doc []byte, released fs.FS) (*sdkModel, error) {
	marks, err := addonAuthOperations(c)
	if err != nil {
		return nil, err
	}
	since, err := operationsSince(c, released)
	if err != nil {
		return nil, err
	}
	reduced, err := addonapi.Reduce(doc, addonapi.Rules{Classes: sdkClasses(c)}, addonapi.Filter{})
	if err != nil {
		return nil, err
	}
	var d sdkDocument
	if err := json.Unmarshal(reduced, &d); err != nil {
		return nil, err
	}
	m, types := &sdkModel{}, &sdkTypes{schemas: d.Components.Schemas, found: map[string]sdkType{}}
	for path, item := range d.Paths {
		for method, op := range item {
			mark := marks[op.ID]
			// The contract has closed or moved it since the document was written. A refusal here would
			// keep back the tables the next document is made with; the panel's tests hold the routes
			// to the contract.
			if since[op.ID] == "" || mark.Path != path || !strings.EqualFold(mark.Method, method) {
				continue
			}
			out := sdkOperation{addonAuthOperation: mark, Since: since[op.ID],
				Event: slices.Contains(c.Scopes.Scopes.Items[mark.Scope].Objects.Allowed, "event"), Quiet: quietFields(c, mark)}
			if err := types.operation(&out, op); err != nil {
				return nil, fmt.Errorf("%s: %w", op.ID, err)
			}
			m.Operations = append(m.Operations, out)
		}
	}
	if err := types.finish(); err != nil {
		return nil, err
	}
	slices.SortFunc(m.Operations, func(a, b sdkOperation) int { return strings.Compare(a.Op, b.Op) })
	for _, name := range slices.Sorted(maps.Keys(types.found)) {
		m.Types = append(m.Types, types.found[name])
	}
	return m, nil
}

// quietFields are the sdkOperation.Quiet of the operation of mark.
func quietFields(c *addonspec.Contract, mark addonAuthOperation) []string {
	if mark.Object == nil {
		return nil
	}
	var out []string
	for _, field := range slices.Sorted(maps.Keys(mark.BodyScopes)) {
		if len(c.Scopes.Scopes.Items[mark.BodyScopes[field]].Objects.Allowed) == 0 {
			out = append(out, field)
		}
	}
	return out
}

// sdkClasses are the classes of the document's schemas, as addonapi.Rules has them.
func sdkClasses(c *addonspec.Contract) map[string]map[string]string {
	out := map[string]map[string]string{}
	for key, classes := range c.Fields {
		if name, ok := strings.CutPrefix(key, openAPIClasses); ok {
			out[name] = classes
		}
	}
	return out
}

// sdkTypes collects the named schemas the operations of the clients reach.
type sdkTypes struct {
	schemas map[string]*sdkSchema
	found   map[string]sdkType
	queue   []string
}

// operation fills in what op takes and answers. An operation of the runtime keeps its place in the
// table alone.
func (t *sdkTypes) operation(out *sdkOperation, op sdkDocOperation) error {
	if len(op.Tags) != 1 {
		return fmt.Errorf("the tags %v: a client groups by one", op.Tags)
	}
	out.Group = op.Tags[0]
	if out.Group == sdkRuntimeGroup {
		return nil
	}
	if err := t.parameters(out, op.Parameters); err != nil {
		return err
	}
	if op.RequestBody != nil {
		body, err := t.content(op.RequestBody.sdkContent)
		if err != nil {
			return fmt.Errorf("the body: %w", err)
		}
		out.Body, out.BodyOptional = body, !op.RequestBody.Required
	}
	answered := false
	for _, status := range slices.Sorted(maps.Keys(op.Responses)) {
		if !strings.HasPrefix(status, "2") {
			continue
		}
		answer, err := t.content(op.Responses[status])
		if err != nil {
			return fmt.Errorf("the answer %s: %w", status, err)
		}
		if answered && !reflect.DeepEqual(answer, out.Answer) {
			return errors.New("two successes of two types: a method of a client has one type of answer, so give them one status or one schema")
		}
		out.Answer, answered = answer, true
	}
	if !answered {
		return errors.New("no success among its answers")
	}
	return nil
}

func (t *sdkTypes) parameters(out *sdkOperation, params []sdkParameter) error {
	inPath := map[string]sdkField{}
	for _, p := range params {
		v, err := t.value(p.Schema)
		if err != nil {
			return fmt.Errorf("the parameter %s: %w", p.Name, err)
		}
		if !slices.Contains([]sdkKind{sdkString, sdkInt, sdkBool}, v.Kind) {
			return fmt.Errorf("the parameter %s: a client writes no %s into an address", p.Name, v.Kind)
		}
		f := sdkField{Name: p.Name, Value: v, Required: p.Required}
		switch p.In {
		case "path":
			inPath[p.Name] = f
		case "query":
			out.Query = append(out.Query, f)
		default:
			return fmt.Errorf("the parameter %s in %s: the clients have no place for one", p.Name, p.In)
		}
	}
	for part := range strings.SplitSeq(out.Path, "/") {
		name, ok := strings.CutPrefix(part, "{")
		if !ok {
			continue
		}
		f, ok := inPath[strings.TrimSuffix(name, "}")]
		if !ok {
			return fmt.Errorf("no parameter for %s of the path", part)
		}
		out.PathParams = append(out.PathParams, f)
	}
	if len(out.PathParams) != len(inPath) {
		return errors.New("a parameter of the path the path does not have")
	}
	return nil
}

// content is the type of a body: its schema when it is JSON, sdkRaw for anything else.
func (t *sdkTypes) content(c sdkContent) (sdkValue, error) {
	media, ok := c.Content[jsonType]
	switch {
	case len(c.Content) == 0:
		return sdkValue{}, nil
	case !ok:
		return sdkValue{Kind: sdkRaw}, nil
	case len(c.Content) > 1:
		return sdkValue{}, errors.New("JSON and something else")
	}
	return t.value(media.Schema)
}

// sdkTypeName is the name of a schema's type: the document names the body of an operation written in
// place by the operationId, Enable-promocodeRequest.
func sdkTypeName(schema string) string { return goName("", schema) }

// value is the type of a schema. A form it does not know is refused rather than given as any
// JSON: a client could not change it later without breaking who uses it.
func (t *sdkTypes) value(s *sdkSchema) (sdkValue, error) {
	if s == nil {
		return sdkValue{}, errors.New("no schema")
	}
	if s.OneOf != nil || s.AnyOf != nil || s.AllOf != nil {
		return sdkValue{}, errors.New("oneOf, anyOf and allOf have no type in the clients")
	}
	if s.Ref != "" {
		name := strings.TrimPrefix(s.Ref, schemaRef)
		t.queue = append(t.queue, name)
		return sdkValue{Kind: sdkObject, Object: sdkTypeName(name)}, nil
	}
	name, nullable, err := s.typeName()
	if err != nil {
		return sdkValue{}, err
	}
	v := sdkValue{Nullable: nullable}
	for _, one := range s.Enum {
		if text := string(one); text != "null" {
			v.Enum = append(v.Enum, text)
		}
	}
	switch name {
	case "":
		v.Kind = sdkAny
	case "string":
		v.Kind = sdkString
		if s.Format == "date-time" {
			v.Kind = sdkTime
		}
		if s.ContentEncoding == "base64" {
			v.Kind = sdkBytes
		}
	case "integer":
		v.Kind = sdkInt
	case "number":
		v.Kind = sdkFloat
	case "boolean":
		v.Kind = sdkBool
	case "array":
		v.Kind = sdkList
		v.Elem, err = t.elem(s.Items)
	case "object":
		err = t.inline(&v, s)
	default:
		err = fmt.Errorf("the type %q", name)
	}
	return v, err
}

// inline is an object without a name: a map, or JSON of any form.
func (t *sdkTypes) inline(v *sdkValue, s *sdkSchema) error {
	v.Kind = sdkAny
	if len(s.Properties) > 0 {
		return errors.New("an object with fields and without a name")
	}
	if !bytes.HasPrefix(bytes.TrimSpace(s.Additional), []byte("{")) {
		return nil
	}
	var of sdkSchema
	if err := json.Unmarshal(s.Additional, &of); err != nil {
		return err
	}
	v.Kind = sdkMap
	var err error
	v.Elem, err = t.elem(&of)
	return err
}

func (t *sdkTypes) elem(s *sdkSchema) (*sdkValue, error) {
	v, err := t.value(s)
	return &v, err
}

// typeName is the one type of s besides null.
func (s *sdkSchema) typeName() (name string, nullable bool, err error) {
	if s.Type == nil || json.Unmarshal(s.Type, &name) == nil {
		return name, false, nil
	}
	var names []string
	if err := json.Unmarshal(s.Type, &names); err != nil {
		return "", false, err
	}
	others := slices.DeleteFunc(slices.Clone(names), func(n string) bool { return n == "null" })
	if len(others) != 1 {
		return "", false, fmt.Errorf("the types %v", names)
	}
	return others[0], len(others) < len(names), nil
}

// finish reads the schemas the operations named, and those these name.
func (t *sdkTypes) finish() error {
	for len(t.queue) > 0 {
		name := t.queue[0]
		t.queue = t.queue[1:]
		if _, done := t.found[name]; done {
			continue
		}
		s := t.schemas[name]
		if s == nil {
			return fmt.Errorf("no schema %s", name)
		}
		if kind, nullable, err := s.typeName(); err != nil || kind != "object" || nullable {
			return fmt.Errorf("the schema %s is no object", name)
		}
		out := sdkType{Name: sdkTypeName(name)}
		for _, field := range slices.Sorted(maps.Keys(s.Properties)) {
			v, err := t.value(s.Properties[field])
			if err != nil {
				return fmt.Errorf("%s.%s: %w", name, field, err)
			}
			out.Fields = append(out.Fields, sdkField{Name: field, Value: v, Required: slices.Contains(s.Required, field), Class: s.Properties[field].Class})
		}
		t.found[name] = out
	}
	return nil
}
