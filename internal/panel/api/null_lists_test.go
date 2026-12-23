package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/v3auth"
)

// wantLists fails for a list of an answer of panel that is null: the pages read every one as a list
// (Config), and a list of nothing takes the whole page down when it is none.
func wantLists(t *testing.T, panel huma.API, method, target string, got addonAnswer) {
	t.Helper()
	op := operationAt(panel, method, target)
	if op == nil || got.status < http.StatusOK || got.status >= http.StatusMultipleChoices || got.body == "" || answersAsIs(op, got.status) {
		return
	}
	var answer any
	if json.Unmarshal([]byte(got.body), &answer) != nil {
		return // a file, or a text
	}
	schema := v3auth.ResponseSchema(op, got.status)
	if schema == nil {
		return
	}
	for _, at := range nullLists(panel.OpenAPI().Components.Schemas, schema, answer, "") {
		t.Errorf("%s: the list %s is null", op.OperationID, at)
	}
}

// operationAt is the operation of panel a request goes to, nil for none.
func operationAt(panel huma.API, method, target string) *huma.Operation {
	u, err := url.Parse(target)
	if err != nil {
		return nil
	}
	parts := strings.Split(u.Path, "/")
	for _, op := range operationsOf(panel) {
		if op.Method == method && isAt(strings.Split(op.Path, "/"), parts) {
			return op
		}
	}
	return nil
}

func isAt(template, parts []string) bool {
	if len(template) != len(parts) {
		return false
	}
	for i, part := range template {
		if !strings.HasPrefix(part, "{") && part != parts[i] {
			return false
		}
	}
	return true
}

// nullLists are where v, an answer of schema s or a part of it, has null for a list.
func nullLists(schemas huma.Registry, s *huma.Schema, v any, at string) []string {
	if s.Ref != "" {
		s = schemas.SchemaFromRef(s.Ref)
	}
	var found []string
	switch v := v.(type) {
	case nil:
		if s.Type == huma.TypeArray && !s.Nullable {
			return []string{at}
		}
	case []any:
		for i, item := range v {
			if s.Items != nil {
				found = append(found, nullLists(schemas, s.Items, item, fmt.Sprintf("%s/%d", at, i))...)
			}
		}
	case map[string]any:
		others, _ := s.AdditionalProperties.(*huma.Schema)
		for name, value := range v {
			field := s.Properties[name]
			if field == nil {
				field = others
			}
			if field != nil {
				found = append(found, nullLists(schemas, field, value, at+"/"+name)...)
			}
		}
	}
	return found
}
