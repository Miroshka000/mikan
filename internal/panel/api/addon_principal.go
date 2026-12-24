package api

import (
	"context"
	"net/http"
	"reflect"
	"slices"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
)

// An addon's request reaches the very handlers the admin's session, a key and a support
// operator share, once addonauth.Decide let its scope in. The scope is of the operation, while
// some operations take fields or answer data wider than their scope: what follows keeps an
// addon to what its grant opens (spec §4.3, §6.3). Its session is the zero one (AdminID 0).

// Scopes whose fields the handlers check beyond the operation's own scope.
const (
	scopeTrafficControl = "traffic-control:write"
	scopePages          = "pages:write"
	scopeUsersRead      = "users:read"
	scopeUsersLink      = "users.link:read"
	scopeUsersCreate    = "users:create"
)

// budgetTariffs is the allowlist budget of users:create: the tariffs it creates on.
const budgetTariffs = "tariffs"

// addonSessionFields are the fields of requireSession that spec §6.3 opens to an addon, by the
// scope that opens them: an inbound's addresses (its hosts) and the site's page, both ov only.
// Every other field requireSession keeps from a key stays the admin's.
var addonSessionFields = map[string]string{"address": scopeTrafficControl, "host_id": scopeTrafficControl, "html": scopePages}

// Fields of a body an addon may set, by operation (§4.3): the rest are other scopes'
// (users:grant, users:moderate, users.fields:write, traffic-control:write) or the admin's,
// contact among them (class admin).
var (
	addonUserWriteFields  = []string{"name", "tags", "folder_id"}
	addonUserCreateFields = []string{"name", "tariff_id", "folder_id", "tags", "count", "name_pattern", "start"}
	addonInboundFields    = []string{"port", "enabled", "server_name"}
	addonTemplateFields   = []string{"name", "name_pattern", "tariff_id", "traffic_limit", "device_limit", "device_mode", "ip_limit", "speed_limit", "reset_strategy", "term_days",
		"starts_on_connect", "folder_id", "group_id", "tags"}
)

// addonGranted: the installation's grant holds the scope.
func addonGranted(p v3auth.Principal, scope string) bool {
	_, ok := p.Grant[scope]
	return ok
}

// addonSessionField is requireSession for an addon: a field §6.3 opens to its scope, or none.
func addonSessionField(p v3auth.Principal, field string) error {
	if scope, open := addonSessionFields[field]; open && addonGranted(p, scope) {
		return nil
	}
	return addonNever("body." + field)
}

// addonNever refuses an addon a field no scope opens to it on this operation.
func addonNever(location string) error {
	return addonProblem(addonauth.CodeScopeNever, &huma.ErrorDetail{Location: location, Message: string(addonauth.CodeScopeNever)})
}

func addonProblem(code addonauth.Code, detail *huma.ErrorDetail) *v3auth.Problem {
	// The hint of errors.yaml goes in English: the addon's author reads it, not the admin.
	p := v3auth.NewProblem(code, spec.LangEn)
	p.Errors = []*huma.ErrorDetail{detail}
	return p
}

// addonTariffAllowed refuses an addon a subscription on a tariff off its users:create list
// (operations/users.yaml): an empty list allows none.
func addonTariffAllowed(ctx context.Context, tariffID int64) error {
	p, ok := v3auth.PrincipalOf(ctx)
	if !ok || slices.Contains(p.Allowlists[scopeUsersCreate][budgetTariffs], tariffID) {
		return nil
	}
	return addonPastBudget("body.tariff_id", budgetTariffs)
}

// addonPastBudget refuses an addon a call past a budget that is no window (an allowlist, a
// cap): budget_exhausted with the budget, at location. It is 403, not the 429 of a spent
// window: no window reopens what the admin did not allow.
func addonPastBudget(location, budget string) *v3auth.Problem {
	refusal := addonProblem(addonauth.CodeBudgetExhausted, &huma.ErrorDetail{Location: location, Message: string(addonauth.CodeBudgetExhausted), Value: budget})
	refusal.Status, refusal.Title = http.StatusForbidden, http.StatusText(http.StatusForbidden)
	return refusal
}

// addonFieldsOnly refuses an addon's body that sets a field outside open and those the call was let
// through with by their own scopes (Principal.BodyFields); anyone else passes.
// body is the request's Body struct: a field is set when it is not its zero value, so a
// required field must be listed in open for the addon to call the operation at all.
func addonFieldsOnly(ctx context.Context, body any, open []string) error {
	p, ok := v3auth.PrincipalOf(ctx)
	if !ok {
		return nil
	}
	if name := setFieldOutside(reflect.ValueOf(body), slices.Concat(open, p.BodyFields)); name != "" {
		return addonNever("body." + name)
	}
	return nil
}

// setFieldOutside is the JSON name of the first set field of the struct v not in open,
// embedded structs' fields included; "" when there is none.
func setFieldOutside(v reflect.Value, open []string) string {
	t := v.Type()
	for i := range t.NumField() {
		f, value := t.Field(i), v.Field(i)
		if f.Anonymous && f.Type.Kind() == reflect.Struct {
			if name := setFieldOutside(value, open); name != "" {
				return name
			}
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if !value.IsZero() && !slices.Contains(open, name) {
			return name
		}
	}
	return ""
}

// peopleClasses are the classes that show who a subscriber is: pii, and the credential of
// users.link:read, as the subscription under the link has their name, traffic and term.
var peopleClasses = []spec.FieldClass{spec.FieldPii, spec.FieldCredential}

// addonHidesPeople: an addon that calls under a scope whose permission opens none of peopleClasses
// searches no one by name and sees no one's, as an operator who may not see the subscribers
// (hidesPeople). What another scope of its grant opens is for the operations of that scope.
func addonHidesPeople(p v3auth.Principal) bool {
	open, err := v3auth.OpenClasses(p, p.Scope)
	return err != nil || !slices.ContainsFunc(open, func(c spec.FieldClass) bool { return slices.Contains(peopleClasses, c) })
}

// peopleDenied is the refusal of what hidesPeople closes, in the caller's terms.
func peopleDenied(ctx context.Context) error {
	if p, ok := v3auth.PrincipalOf(ctx); ok {
		return addonProblem(addonauth.CodeScopeDenied, &huma.ErrorDetail{Location: "fields", Message: string(addonauth.CodeScopeDenied), Value: p.Scope})
	}
	return huma.Error403Forbidden("support_denied")
}

// addonAuditActor is who an addon's line of the journal names: the installation, with the
// build that acted (§6.9). The line carries no admin id: the admin who approved the grant
// did not make the change.
func addonAuditActor(p v3auth.Principal) map[string]any {
	return map[string]any{"actor": p.Actor(), "addon_ref": p.Ref, "addon_version": p.Version}
}
