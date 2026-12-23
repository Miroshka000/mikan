package addonauth

import (
	"maps"
	"net/http"
	"slices"
)

// Grant is an installation's approved permissions by scope (§4.1).
type Grant map[string]Permission

// Permission is one approved scope: its selectors, the field classes over the scope's base
// and the per-window limits of its counted budgets, by budget name.
type Permission struct {
	Objects []Selector
	Fields  []FieldClass
	Limits  map[string]int64
}

// ObjectMatch is what the middleware found out about the one object a call names: the
// selectors it belongs to (the live interaction's subject, a contact, own, in the segment,
// the event's object, a granted chat and so on). SelectorAll needs no listing.
type ObjectMatch struct {
	Selectors []Selector
}

// Request is one call of an installation.
type Request struct {
	Operation string // operationId
	// Scope is the scope to decide under: "" for the operation's own, or one of its BodyScopes.
	// On a create Object is then the object it makes, which is SelectorOwn.
	Scope   string
	Tier    Tier
	DevMode bool // the owner's developer mode is on for this local installation (§2.8)
	Grant   Grant
	// Object is nil when the call names no object: a list, a create or an account
	// operation, whose account the interaction fixes.
	Object            *ObjectMatch
	Fields            []FieldClass // classes asked for over the scope's base
	HasInteraction    bool         // Mikan-Interaction is set; its liveness is the caller's check
	HasIdempotencyKey bool
}

// Decision is the answer. A refusal carries its code, the HTTP status and errors[0].value.
type Decision struct {
	Allowed bool
	Code    Code
	Status  int
	Value   string // the scope, the never reason or the budget, as errors.yaml says
}

// listClosed are the selectors that open single objects only: a list under them would be
// a way to enumerate what the subject or the event does not name (§4.1, §4.7).
var listClosed = []Selector{SelectorSubject, SelectorEvent}

var allowed = Decision{Allowed: true}

// Decide applies §6.3 never, §6.2 deny by default, the tier (§2.5, §2.8), the grant,
// field classes and objects (§4.1, §4.7), interaction (§4.7), idempotency (§6.7) and the
// presence of a budget limit (§4.6), in this order. Spending a budget is the panel's
// conditional UPDATE in the action's transaction, not this check.
func Decide(r Request) Decision {
	if reason, ok := neverOperations[r.Operation]; ok {
		return refuse(CodeScopeNever, reason)
	}
	op, ok := operations[r.Operation]
	if !ok {
		return refuse(CodeScopeDenied, "")
	}
	scope := op.scope
	if r.Scope != "" && r.Scope != scope {
		if !slices.Contains(slices.Collect(maps.Values(op.bodyScopes)), r.Scope) {
			return refuse(CodeScopeDenied, r.Scope)
		}
		scope = r.Scope
	}
	if scope != "" {
		if d := decideScope(r, op, scope); !d.Allowed {
			return d
		}
	}
	if op.interaction && !r.HasInteraction {
		return refuse(CodeInteractionRequired, "")
	}
	if op.idempotency && !r.HasIdempotencyKey {
		return refuse(CodeIdempotencyRequired, "")
	}
	if op.idempotency && scope != "" {
		return decideBudget(r, scope)
	}
	return allowed
}

// decideScope checks the parts that hang on scope, the operation's or one of its body fields'.
func decideScope(r Request, op operationRule, scope string) Decision {
	rule, ok := scopes[scope]
	if !ok {
		return refuse(CodeScopeDenied, scope)
	}
	if !tierAllowed(rule, r.Tier, r.DevMode) {
		return refuse(CodeTierDenied, scope)
	}
	perm, ok := r.Grant[scope]
	if !ok {
		return refuse(CodeScopeDenied, scope)
	}
	if !fieldsAllowed(rule, perm, r.Fields) || !fieldsHeld(perm, op.requiredFields) {
		return refuse(CodeScopeDenied, scope)
	}
	return decideObject(r, op, rule, perm)
}

func tierAllowed(rule scopeRule, tier Tier, devMode bool) bool {
	if slices.Contains(rule.tiers, tier) {
		return true
	}
	return tier == TierLocal && rule.devMode && devMode
}

// fieldsAllowed: admin and secret are never optional, so they are never granted (§9.1).
func fieldsAllowed(rule scopeRule, perm Permission, asked []FieldClass) bool {
	for _, class := range asked {
		if class == rule.baseField {
			continue
		}
		if !slices.Contains(rule.optional, class) || !slices.Contains(perm.Fields, class) {
			return false
		}
	}
	return true
}

// fieldsHeld checks the classes an operation needs whatever the call asks for.
func fieldsHeld(perm Permission, required []FieldClass) bool {
	for _, class := range required {
		if !slices.Contains(perm.Fields, class) {
			return false
		}
	}
	return true
}

// decideObject answers 404 for an object out of reach, so that probing ids tells nothing
// of what exists; the code stays object_denied for the audit (§4.7). A scope without
// selectors (allowed: [] in scopes.yaml) opens every object of its resource.
func decideObject(r Request, op operationRule, rule scopeRule, perm Permission) Decision {
	if len(rule.objects) == 0 {
		return allowed
	}
	selectors := usableSelectors(rule, op, perm)
	if r.Object != nil || op.object != nil {
		// Only excluded selectors: the grant does not open the operation for any object,
		// so 403 tells nothing of the object (operations/*.yaml, excluded_objects).
		if len(selectors) == 0 && slices.ContainsFunc(perm.Objects, func(s Selector) bool {
			return slices.Contains(op.excludedObjects, s)
		}) {
			return refuse(CodeObjectDenied, "")
		}
		if r.Object != nil && objectMatches(selectors, r.Object.Selectors) {
			return allowed
		}
		return Decision{Code: CodeObjectDenied, Status: http.StatusNotFound}
	}
	if op.interaction {
		return allowed
	}
	if listOpens(op.lists, selectors) {
		return allowed
	}
	return refuse(CodeObjectDenied, "")
}

// listOpens: some selector opens a call that names no object. What the contract does not say lists
// of stays closed, the scope of a create's body field without its Object among it.
func listOpens(lists ListKind, selectors []Selector) bool {
	switch lists {
	case "":
		return false
	case ListsNone:
		return len(selectors) > 0
	case ListsAll:
		return slices.Contains(selectors, SelectorAll)
	default:
		return slices.ContainsFunc(selectors, func(s Selector) bool { return !slices.Contains(listClosed, s) })
	}
}

// usableSelectors drops a selector the scope does not allow, as a grant row the panel did
// not validate must not widen the scope, and one the operation excludes.
func usableSelectors(rule scopeRule, op operationRule, perm Permission) []Selector {
	var out []Selector
	for _, s := range perm.Objects {
		if slices.Contains(rule.objects, s) && !slices.Contains(op.excludedObjects, s) {
			out = append(out, s)
		}
	}
	return out
}

func objectMatches(granted, matched []Selector) bool {
	for _, s := range granted {
		if s == SelectorAll || slices.Contains(matched, s) {
			return true
		}
	}
	return false
}

// decideBudget wants a positive limit on at least one windowed budget of the scope that
// binds the tier: a zero default (users_per_day, changes_per_day) closes the operation
// until the admin raises it. That is 403 and not the 429 of a spent window: no window reopens
// what the admin did not give. Which budget a call spends is known from its body only.
func decideBudget(r Request, scope string) Decision {
	perm := r.Grant[scope]
	first := ""
	for _, name := range scopes[scope].budgets {
		b := budgets[name]
		if len(b.tiers) > 0 && !slices.Contains(b.tiers, r.Tier) {
			continue
		}
		if perm.Limits[name] > 0 {
			return allowed
		}
		if first == "" {
			first = name
		}
	}
	if first == "" {
		return allowed
	}
	return Decision{Code: CodeBudgetExhausted, Status: http.StatusForbidden, Value: first}
}

func refuse(code Code, value string) Decision {
	return Decision{Code: code, Status: errorStatus[code], Value: value}
}
