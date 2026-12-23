package api

import (
	"fmt"
	"maps"
	"net/http"
	"slices"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"
)

// addonMarkKey is the key of op.Metadata that holds the operation's addonauth.Mark for the
// addon middleware.
const addonMarkKey = "addonMark"

// newMarkedAPI is humago.New whose every operation passes through markForAddons and is routed
// only with its mark. huma calls OnAddOperation only for an operation it documents: one with
// Hidden would skip the hook, and a Group with a prefix marks its copies rather than the one it
// routes. markedAdapter, which every registration goes through, refuses both, so an
// unmarked route cannot be served. The addon middleware (step 4 of §19) must refuse an
// operation without the mark all the same (scope_never), not let it through.
func newMarkedAPI(mux *http.ServeMux, config huma.Config) huma.API {
	adapter := &markedAdapter{Adapter: humago.NewAdapter(mux, "")}
	api := huma.NewAPI(config, adapter)
	// huma's own routes (the document, docs, schemas when the config has them) are routed by
	// NewAPI itself and are no operations of /api/v1.
	adapter.armed = true
	oapi := api.OpenAPI()
	oapi.OnAddOperation = append(oapi.OnAddOperation, markForAddons, hidePasswords)
	return api
}

// markedAdapter routes, once armed, only operations markForAddons has marked.
type markedAdapter struct {
	huma.Adapter
	armed bool
}

func (a *markedAdapter) Handle(op *huma.Operation, handler func(huma.Context)) {
	if _, ok := op.Metadata[addonMarkKey].(addonauth.Mark); a.armed && !ok {
		panic(fmt.Sprintf("operation %s is routed without its addon mark: register it on the API itself, not Hidden and not through a Group", op.OperationID))
	}
	a.Adapter.Handle(op, handler)
}

// markForAddons gives an operation its mark from the contract (spec/addons/operations, or
// addon_api.yaml for an addon-only one) as it is registered. One the contract neither scopes
// nor marks never does not start: a new route stays closed to addons until someone decides
// which it is (deny by default, spec §6.2). An addon-only operation may go without a scope:
// any installation with a live token calls it (the session, the inbox, KV).
// The mark is bound by operationId, so the route must be the contract's too: a method or a
// path changed under the same id would keep a mark decided for another operation.
func markForAddons(_ *huma.OpenAPI, op *huma.Operation) {
	mark, ok := addonauth.MarkOf(op.OperationID)
	if !ok || !decided(mark) {
		panic(fmt.Sprintf("operation %s needs exactly one of scope and never in spec/addons/operations, then go run ./spec/addons/cmd/addongen", op.OperationID))
	}
	if op.Method != mark.Method || op.Path != mark.Path {
		panic(fmt.Sprintf("operation %s is %s %s, spec/addons/operations says %s %s", op.OperationID, op.Method, op.Path, mark.Method, mark.Path))
	}
	if mark.Object != nil && !hasParam(op, mark.Object.From, mark.Object.Name) {
		panic(fmt.Sprintf("operation %s has no %s parameter %s that spec/addons/operations names its object by", op.OperationID, mark.Object.From, mark.Object.Name))
	}
	// Operations share their maps (sessionOnly, sessionOnlyExt): a mark written into one
	// would land on every operation of that map.
	op.Metadata = withEntries(op.Metadata, map[string]any{addonMarkKey: mark})
	op.Extensions = withEntries(op.Extensions, markExtensions(mark))
}

// hidePasswords marks an operation that takes the password of the admin, or a code of his app: no refusal
// quotes its body (secretBody).
func hidePasswords(oapi *huma.OpenAPI, op *huma.Operation) {
	body := jsonBodySchema(op)
	if body != nil && body.Ref != "" {
		body = oapi.Components.Schemas.SchemaFromRef(body.Ref)
	}
	if body != nil && (body.Properties["password"] != nil || body.Properties["totp"] != nil) {
		op.Metadata = withEntries(op.Metadata, secretBody)
	}
}

// decided: the contract says who may call the operation, a scope or never, or it is an
// addon-only one, which is never never.
func decided(m addonauth.Mark) bool {
	if m.AddonOnly {
		return m.Never == ""
	}
	return (m.Scope == "") != (m.Never == "")
}

// hasParam: the operation takes the parameter name in (path or query).
func hasParam(op *huma.Operation, in, name string) bool {
	return slices.ContainsFunc(op.Parameters, func(p *huma.Param) bool { return p.In == in && p.Name == name })
}

// markExtensions are the x-mikan-* extensions of the OpenAPI document (§6.2).
func markExtensions(m addonauth.Mark) map[string]any {
	if m.Never != "" {
		return map[string]any{"x-mikan-never": m.Never}
	}
	ext := map[string]any{}
	if m.Scope != "" {
		ext["x-mikan-scope"] = m.Scope
	}
	if m.AddonOnly {
		ext["x-mikan-addon-only"] = true
	}
	if m.Object != nil {
		ext["x-mikan-object"] = map[string]string{"from": m.Object.From, "name": m.Object.Name, "resource": m.Object.Resource}
	}
	if m.Lists != "" {
		ext["x-mikan-lists"] = string(m.Lists)
	}
	if len(m.BodyScopes) > 0 {
		ext["x-mikan-body-scopes"] = m.BodyScopes
	}
	if m.Idempotency {
		ext["x-mikan-idempotency"] = "required"
	}
	if m.Interaction {
		ext["x-mikan-interaction"] = "required"
	}
	if len(m.Budget) > 0 {
		ext["x-mikan-budget"] = m.Budget
	}
	return ext
}

// withEntries is a copy of base with added over it.
func withEntries(base, added map[string]any) map[string]any {
	out := make(map[string]any, len(base)+len(added))
	maps.Copy(out, base)
	maps.Copy(out, added)
	return out
}
