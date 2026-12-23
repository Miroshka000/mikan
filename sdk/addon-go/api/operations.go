package api

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
)

// Operations are the operations of the addon API the SDK knows, by operationId: those of the areas
// and those of the runtime.
func Operations() []Operation {
	out := make([]Operation, 0, len(operations))
	for _, id := range slices.Sorted(maps.Keys(operations)) {
		op, _ := OperationOf(id)
		out = append(out, op)
	}
	return out
}

// OperationOf is an operation by its operationId; false when the SDK does not know it.
func OperationOf(id string) (Operation, bool) {
	op, ok := operations[id]
	if !ok {
		return Operation{}, false
	}
	out := *op
	out.BodyScopes = maps.Clone(op.BodyScopes)
	return out, true
}

// scopesOf are the scopes a call of op with body takes, as the panel decides it.
func scopesOf(op *Operation, body []byte) []string {
	if op.Scope == "" {
		return nil
	}
	var fields map[string]json.RawMessage
	if len(op.BodyScopes) == 0 || json.Unmarshal(body, &fields) != nil {
		return []string{op.Scope}
	}
	taken := map[string]bool{}
	for field := range fields {
		scope := op.BodyScopes[field]
		if scope == "" {
			scope = op.Scope
		}
		taken[scope] = true
	}
	if len(taken) == 0 {
		return []string{op.Scope}
	}
	return slices.Sorted(maps.Keys(taken))
}

// pointerTo calls an operation that answers an object, or bytes. It gives nil for a success without
// an answer.
func pointerTo[T any](ctx context.Context, c *Client, id string, r Request) (*T, error) {
	out := new(T)
	answered, err := c.do(ctx, operations[id], r, out)
	if err != nil || !answered {
		return nil, err
	}
	return out, nil
}

// valueOf calls an operation that answers a list or a map.
func valueOf[T any](ctx context.Context, c *Client, id string, r Request) (T, error) {
	var out, none T
	if err := c.Do(ctx, operations[id], r, &out); err != nil {
		return none, err
	}
	return out, nil
}
