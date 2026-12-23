package addonauth

import (
	"maps"
	"slices"
)

// Mark is how the contract marks one operation of /api/v1 (§6.2). The panel writes it into
// its OpenAPI document as x-mikan-* extensions and keeps it on the operation, so that the
// addon middleware reads the same table Decide does.
type Mark struct {
	Method string // the route the contract knows the operation by
	Path   string
	Scope  string // "" for a never operation and for an addon-only one any installation may call
	Never  string // the reason of never.yaml; "" for an operation with a scope
	Object *ObjectRef
	// Lists is what an operation without an object reaches; "" for one with an object, inside an
	// interaction or of a scope without selectors. Under a kind of objects the caller filters the
	// answer by the grant's selectors: Decide only says that some of them open lists.
	Lists ListKind
	// BodyScopes are the body fields another scope opens, by field: a call that sets one is decided
	// under that scope too (Request.Scope), and under Scope only when it sets a field of its own.
	BodyScopes  map[string]string
	Idempotency bool // Idempotency-Key required (§6.7)
	Interaction bool // Mikan-Interaction required (§4.7)
	// Budget are the body fields the panel spends budgets by (§4.6), or what it reckons
	// itself: reset_bytes, the volume a traffic reset gives back.
	Budget []string
	// AddonOnly is an operation of addon_api.yaml: no route of the panel before v3, served
	// only on the addon listener (§5.3, §6.1).
	AddonOnly bool
}

// ObjectRef says where an operation's single object comes from: the path or query parameter
// Name holds the id of a Resource.
type ObjectRef struct {
	From     string
	Name     string
	Resource string
}

// MarkOf is the mark of an operation by its operationId; false when the contract does not
// know it, which closes it to addons (§6.2). The mark is the caller's own copy: editing it
// leaves the table, and every operation the panel marked from it, as they are.
func MarkOf(operationID string) (Mark, bool) {
	op, ok := operations[operationID]
	if !ok {
		return Mark{}, false
	}
	m := Mark{Method: op.method, Path: op.path, Scope: op.scope, Never: op.never, Lists: op.lists, BodyScopes: maps.Clone(op.bodyScopes),
		Idempotency: op.idempotency, Interaction: op.interaction, Budget: slices.Clone(op.bodyBudgets), AddonOnly: op.addonOnly}
	if op.object != nil {
		m.Object = &ObjectRef{From: op.object.from, Name: op.object.name, Resource: op.object.resource}
	}
	return m, true
}
