// Package addonauth decides whether an addon installation may call an operation of the
// panel API: by the operation's scope or never mark, the installation's tier and grant, the
// object it names, the field classes it asks for and the headers it sends (spec §4, §6).
// The panel's middleware and the SDK's ctx.Can() share it, so both answer the same.
//
// The tables in zz_generated.go come from spec/addons through go run ./spec/addons/cmd/addongen.
package addonauth

// Tier is where an installation comes from (§2.5): core, official, verified, community, local.
type Tier string

// Selector names a set of objects a permission opens (§4.1): subject, contacts, own, segment,
// all, event and the scope-specific ones of scopes.yaml.
type Selector string

// FieldClass is the class of a field (§9.1): public, pii, credential, admin, secret.
type FieldClass string

// ListKind says what an operation that names no object reaches: the objects of one kind, which
// the panel filters by the grant's selectors, all of them at once, or none.
type ListKind string

// Code is a machine error code of errors.yaml, the detail of an RFC 9457 answer.
type Code string

// scopeRule is one scope of scopes.yaml as the decision needs it.
type scopeRule struct {
	objects       []Selector // selectors a permission of the scope may use; empty: no objects
	defaultObject Selector   // "" when the scope has no objects
	baseField     FieldClass
	optional      []FieldClass // classes a permission may add over the base
	tiers         []Tier
	devMode       bool     // local gets the scope while the owner's developer mode is on (§2.8)
	phase         string   // phase of the release plan in which the scope opens (§19)
	budgets       []string // windowed budgets of budgets.yaml that apply to the scope
}

// objectRef says where an operation's single object comes from.
type objectRef struct {
	from     string // path or query
	name     string // the parameter
	resource string
}

// operationRule is one operation of /api/v1 from operations/*.yaml or addon_api.yaml.
type operationRule struct {
	method string
	path   string
	scope  string // "" with never set, or an addon operation open to any live token
	never  string // the reason of never.yaml; "" when the operation has a scope
	object *objectRef
	fields []FieldClass // classes the answer may carry over the scope's base
	// requiredFields must be in the permission for the call to be taken: the object's key
	// itself is of that class, so 200 or 404 alone would disclose it.
	requiredFields  []FieldClass
	excludedObjects []Selector // selectors of the scope that do not open this operation
	// lists is set on an operation of a scope with selectors that names no object outside an
	// interaction, and only there: the generator holds it.
	lists       ListKind
	bodyScopes  map[string]string // body field -> the scope that opens it instead of scope
	idempotency bool              // Idempotency-Key required (§6.7)
	interaction bool              // Mikan-Interaction required (§4.7)
	bodyBudgets []string          // body fields the panel spends budgets by (§4.6)
	addonOnly   bool              // from addon_api.yaml: not a route of the panel before v3
}

// budgetRule is one budget of budgets.yaml.
type budgetRule struct {
	unit    string
	window  string // 1s, 1m, 1h, 1d; "" for a quota, cap, range or list
	counter string // memory, tx, size or meter
	kind    string // "" for a counter; allowlist, range, cap or quota
	applies []string
	tiers   []Tier // tiers the budget binds; empty: every tier
	phase   string
}
