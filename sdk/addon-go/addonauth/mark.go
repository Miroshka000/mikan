package addonauth

// Mark is how the contract marks one operation of /api/v1 (§6.2). The panel writes it into
// its OpenAPI document as x-mikan-* extensions and keeps it on the operation, so that the
// addon middleware reads the same table Decide does.
type Mark struct {
	Method      string // the route the contract knows the operation by
	Path        string
	Scope       string // "" for a never operation
	Never       string // the reason of never.yaml; "" for an operation with a scope
	Object      *ObjectRef
	Idempotency bool     // Idempotency-Key required (§6.7)
	Interaction bool     // Mikan-Interaction required (§4.7)
	Budget      []string // body fields the panel spends budgets by (§4.6)
}

// ObjectRef says where an operation's single object comes from: the path or query parameter
// Name holds the id of a Resource.
type ObjectRef struct {
	From     string
	Name     string
	Resource string
}

// MarkOf is the mark of an operation by its operationId; false when the contract does not
// know it, which closes it to addons (§6.2).
func MarkOf(operationID string) (Mark, bool) {
	op, ok := operations[operationID]
	if !ok {
		return Mark{}, false
	}
	m := Mark{Method: op.method, Path: op.path, Scope: op.scope, Never: op.never, Idempotency: op.idempotency, Interaction: op.interaction, Budget: op.bodyBudgets}
	if op.object != nil {
		m.Object = &ObjectRef{From: op.object.from, Name: op.object.name, Resource: op.object.resource}
	}
	return m, true
}
