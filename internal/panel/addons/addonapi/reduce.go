package addonapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

const jsonContentType = "application/json"

// object is a JSON object of the document.
type object = map[string]any

// Reduce is the panel's OpenAPI document doc with what f leaves an addon of it:
//   - the operations of a scope and the addon-only ones; those never open to an addon go, and the
//     schemas only they use go with them;
//   - an answer under a scope without the fields of the classes closed there and those without a
//     class; it requires only its public fields. An operation of no scope answers in full;
//   - lists of values as open ones (x-mikan-enum), and the addon's credentials as the document's.
//
// A schema that comes out differently where it stands is split: components.assignNames says how.
func Reduce(doc []byte, rules Rules, f Filter) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(doc))
	dec.UseNumber()
	var source struct {
		OpenAPI    string            `json:"openapi"`
		Info       object            `json:"info"`
		Paths      map[string]object `json:"paths"`
		Components struct {
			Schemas map[string]object `json:"schemas"`
		} `json:"components"`
	}
	if err := dec.Decode(&source); err != nil {
		return nil, fmt.Errorf("addonapi: the document: %w", err)
	}
	c := newComponents(source.Components.Schemas, rules.Classes, f.Parts)
	paths, err := reducePaths(source.Paths, c, f)
	if err != nil {
		return nil, err
	}
	schemas, err := c.schemas()
	if err != nil {
		return nil, err
	}
	return json.Marshal(object{
		"openapi":    source.OpenAPI,
		"info":       object{"title": source.Info["title"], "version": source.Info["version"], "description": description},
		"paths":      paths,
		"components": object{"schemas": schemas, "securitySchemes": securitySchemes()},
		"security":   requires(schemeAccess),
	})
}

func securitySchemes() object {
	return object{
		schemeAccess:    object{"type": "http", "scheme": "Bearer", "description": "Токен установки из create-addon-session: Authorization: Bearer mat_…"},
		schemeBootstrap: object{"type": "http", "scheme": "Bootstrap", "description": "Ключ запуска, который хост кладёт в контейнер: Authorization: Bootstrap mab_…"},
	}
}

func requires(scheme string) []any { return []any{object{scheme: []any{}}} }

func reducePaths(source map[string]object, c *components, f Filter) (object, error) {
	paths := object{}
	for path, item := range source {
		kept := object{}
		for method, v := range item {
			op, _ := v.(object)
			id, _ := op["operationId"].(string)
			as, ok := f.answersOf(op, id)
			if !ok {
				continue
			}
			reduced, err := reduceOperation(op, id, as, c)
			if err != nil {
				return nil, fmt.Errorf("addonapi: %s: %w", id, err)
			}
			kept[method] = reduced
		}
		if len(kept) > 0 {
			paths[path] = kept
		}
	}
	return paths, nil
}

// answersOf is how the answers of op go out under f; false: op is not in the document.
func (f Filter) answersOf(op object, id string) (view, bool) {
	scope, _ := op[extScope].(string)
	addonOnly, _ := op[extAddonOnly].(bool)
	if _, never := op[extNever]; never || id == "" || scope == "" && !addonOnly {
		return "", false
	}
	if f.Allows != nil && !f.Allows(id) {
		return "", false
	}
	if scope == "" {
		return whole, true
	}
	if f.Scopes == nil {
		return projected(optionalClasses), true
	}
	classes, granted := f.Scopes[scope]
	byBody, opened := f.opensBody(op)
	return projected(slices.Concat(classes, byBody)), granted || opened
}

// opensBody: a scope of f opens a field of the body of op, so op is called without its own scope too.
// The answer goes by the scopes the body needs, so classes are what any of them opens: a call with
// other fields may get less.
func (f Filter) opensBody(op object) (classes []string, opened bool) {
	fields, _ := op[extBodyScopes].(object)
	for _, scope := range fields {
		name, _ := scope.(string)
		if open, granted := f.Scopes[name]; granted {
			classes, opened = append(classes, open...), true
		}
	}
	return classes, opened
}

func reduceOperation(op object, id string, answers view, c *components) (object, error) {
	out := maps.Clone(op)
	delete(out, extSessionOnly)
	delete(out, "security")
	if id == sessionOp {
		out["security"] = requires(schemeBootstrap)
	}
	if params, ok := op["parameters"].([]any); ok {
		list := make([]any, len(params))
		for i, p := range params {
			param, err := c.withSchema(p, whole)
			if err != nil {
				return nil, err
			}
			list[i] = param
		}
		out["parameters"] = list
	}
	if body, ok := op["requestBody"].(object); ok {
		reduced, err := c.withContent(body, whole)
		if err != nil {
			return nil, err
		}
		out["requestBody"] = reduced
	}
	responses, err := reduceResponses(op, answers, c)
	if err != nil {
		return nil, err
	}
	out["responses"] = responses
	return out, nil
}

// reduceResponses: a success goes out as answers says, a refusal in full, as addonProjected of
// the panel's API has it.
func reduceResponses(op object, answers view, c *components) (object, error) {
	source, _ := op["responses"].(object)
	out := make(object, len(source))
	for status, v := range source {
		response, _ := v.(object)
		as := whole
		if strings.HasPrefix(status, "2") {
			as = answers
		}
		reduced, err := c.withContent(response, as)
		if err != nil {
			return nil, fmt.Errorf("answer %s: %w", status, err)
		}
		if headers, ok := response["headers"].(object); ok {
			if reduced["headers"], err = eachOf(headers, func(h any) (any, error) { return c.withSchema(h, whole) }); err != nil {
				return nil, fmt.Errorf("headers of %s: %w", status, err)
			}
		}
		out[status] = reduced
	}
	return out, nil
}

// withContent is a request's body or an answer with the schemas of its content seen as v. Only
// JSON has fields to cut: an image or a text goes as it is.
func (c *components) withContent(body object, v view) (object, error) {
	out := maps.Clone(body)
	content, ok := body["content"].(object)
	if !ok {
		return out, nil
	}
	reduced := make(object, len(content))
	for contentType, media := range content {
		as := v
		if contentType != jsonContentType {
			as = whole
		}
		if m, _ := media.(object); as != whole && !namesSchema(m["schema"]) {
			return nil, errors.New("no named schema to project by")
		}
		withSchema, err := c.withSchema(media, as)
		if err != nil {
			return nil, err
		}
		reduced[contentType] = withSchema
	}
	out["content"] = reduced
	return out, nil
}

// withSchema is a parameter, a header or a media type with its schema seen as v.
func (c *components) withSchema(holder any, v view) (any, error) {
	h, ok := holder.(object)
	if !ok || h["schema"] == nil {
		return holder, nil
	}
	schema, err := c.seen(h["schema"], v)
	if err != nil {
		return nil, err
	}
	out := maps.Clone(h)
	out["schema"] = schema
	return out, nil
}

func eachOf(source object, f func(any) (any, error)) (object, error) {
	out := make(object, len(source))
	for name, v := range source {
		reduced, err := f(v)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		out[name] = reduced
	}
	return out, nil
}
