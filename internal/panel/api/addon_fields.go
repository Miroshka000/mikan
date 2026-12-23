package api

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/activity"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/db"
)

// The fields of a subscription other scopes open (spec §4.3): those of a body, each decided under a
// scope of its own, and the admin's own fields, whose class the admin sets.

// Scopes of the admin's own fields.
const (
	scopeFieldsRead  = "users.fields:read"
	scopeFieldsWrite = "users.fields:write"
)

// fieldsOperation is the operation that shows the admin's own fields: a permission that opens it for a
// subscription is one of users.fields:read that covers it.
const fieldsOperation = "list-custom-fields"

// Classes of the admin's own fields (custom_fields.class).
const (
	fieldPublic = string(spec.FieldPublic)
	fieldPII    = string(spec.FieldPii)
	fieldAdmin  = string(spec.FieldAdmin)
)

// everyFieldClass is what the admin sees of his fields.
var everyFieldClass = []string{fieldPublic, fieldPII, fieldAdmin}

// bodyFields are the names of the fields a JSON body sets as the contract spells those of mark's
// BodyScopes: the decoder takes a name in any case. A body that is no JSON object sets none.
func bodyFields(raw []byte, mark addonauth.Mark) []string {
	var set map[string]json.RawMessage
	if json.Unmarshal(raw, &set) != nil {
		return nil
	}
	names := make([]string, 0, len(set))
	for name := range set {
		for field := range mark.BodyScopes {
			if strings.EqualFold(field, name) {
				name = field
				break
			}
		}
		names = append(names, name)
	}
	return names
}

// calledScopes are the scopes a call is decided under by the fields its body sets, and those of the
// fields another scope opens. The operation's own scope comes first; it stays out of a change of an
// object that sets other scopes' fields alone.
func calledScopes(mark addonauth.Mark, set []string) (scopes, fields []string) {
	own := mark.Object == nil || len(set) == 0
	others := map[string]bool{}
	for _, name := range set {
		scope, other := mark.BodyScopes[name]
		if !other {
			own = true
			continue
		}
		others[scope] = true
		fields = append(fields, name)
	}
	if own {
		scopes = append(scopes, mark.Scope)
	}
	return append(scopes, slices.Sorted(maps.Keys(others))...), fields
}

// decidedByBody: the grant of p has a scope that may open a change of an object by its body alone, so
// the body is to be read first (addonByBody).
func decidedByBody(p v3auth.Principal, mark addonauth.Mark) bool {
	if mark.Object == nil || len(mark.BodyScopes) == 0 {
		return false
	}
	return addonGranted(p, mark.Scope) || slices.ContainsFunc(slices.Collect(maps.Values(mark.BodyScopes)), func(scope string) bool { return addonGranted(p, scope) })
}

// addonByBody decides the call in under every scope its body raw takes: the grant, the object and the
// presence of a budget of each, before anything is written or spent. false: the request is answered.
func (h *handlers) addonByBody(ctx huma.Context, in admission, mark addonauth.Mark, raw []byte) (admission, bool) {
	if len(mark.BodyScopes) == 0 {
		return in, true
	}
	in.scopes, in.p.BodyFields = calledScopes(mark, bodyFields(raw, mark))
	in.silent = mark.Object != nil
	for i, scope := range in.scopes {
		req := addonRequest(ctx, in.p, scope)
		if mark.Object == nil && scope != mark.Scope {
			req.Object = &addonauth.ObjectMatch{Selectors: []addonauth.Selector{addonauth.SelectorOwn}} // what it is about to make
		} else if err := h.addonObject(ctx, in.p, mark, &req); err != nil {
			h.addonFail(ctx, "addon object", err)
			return in, false
		}
		if d := addonauth.Decide(req); !d.Allowed {
			h.addonRefuse(ctx, decisionProblem(d, addonLang(ctx)), 0)
			return in, false
		}
		if i == 0 {
			in.p.Scope, in.p.Selector = scope, activity.SelectorOf(in.p.Grant[scope].Objects, req.Object)
		}
		in.silent = in.silent && len(spec.Scopes[scope].Objects) == 0
	}
	return in, true
}

// addonFieldClasses are the classes of the admin's own fields the grant of p opens under scope.
func addonFieldClasses(p v3auth.Principal, scope string) []string {
	if !addonGranted(p, scope) {
		return nil
	}
	if slices.Contains(p.Grant[scope].Fields, addonauth.ClassPII) {
		return []string{fieldPublic, fieldPII}
	}
	return []string{fieldPublic}
}

// fieldsOf are the values of the admin's own fields of the subscription id as ctx's caller sees them.
// For an addon that is a second permission beside the call's own: users.fields:read has selectors and
// classes of its own.
func (h *handlers) fieldsOf(ctx context.Context, id int64) (map[int64]map[string]string, error) {
	ids := []int64{id}
	p, addon := v3auth.PrincipalOf(ctx)
	if !addon {
		return userFields(ctx, h.d.Store.Q, ids, everyFieldClass)
	}
	if !v3auth.ShowsFieldValues(p, p.Scope) {
		return nil, nil
	}
	match, err := h.d.AddonGate.Objects.Match(ctx, p, v3auth.ObjectQuery{Scope: scopeFieldsRead,
		Ref: addonauth.ObjectRef{Resource: v3auth.ResourceUser}, ID: strconv.FormatInt(id, 10)})
	if err != nil {
		return nil, err
	}
	if !addonauth.Decide(addonauth.Request{Operation: fieldsOperation, Tier: p.Tier, DevMode: p.DevMode, Grant: p.Grant, Object: &match}).Allowed {
		return nil, nil
	}
	return h.addonFieldValues(ctx, p, ids, &match)
}

// addonFieldValues are the values p sees of the subscriptions ids, which its users.fields:read opens:
// match says by what for a single one, nil for a page. Those with personal data are counted as read
// under that scope: the projection counts what the scope of the call opens.
func (h *handlers) addonFieldValues(ctx context.Context, p v3auth.Principal, ids []int64, match *addonauth.ObjectMatch) (map[int64]map[string]string, error) {
	rows, err := h.d.Store.Q.UserFieldValues(ctx, db.UserFieldValuesParams{Ids: ids, Classes: addonFieldClasses(p, scopeFieldsRead)})
	if err != nil {
		return nil, err
	}
	personal := map[int64]bool{}
	for _, r := range rows {
		if r.Class == fieldPII {
			personal[r.UserID] = true
		}
	}
	h.d.AddonGate.Activity.Read(p.IID, scopeFieldsRead, activity.SelectorOf(p.Grant[scopeFieldsRead].Objects, match), len(personal))
	return fieldsByUser(rows), nil
}

// fieldsOfPage is fieldsOf for the subscriptions of a list. subject opens single objects only (§4.1),
// so it shows no values here.
func (h *handlers) fieldsOfPage(ctx context.Context, ids []int64) (map[int64]map[string]string, error) {
	p, addon := v3auth.PrincipalOf(ctx)
	if !addon {
		return userFields(ctx, h.d.Store.Q, ids, everyFieldClass)
	}
	if !v3auth.ShowsFieldValues(p, p.Scope) ||
		!addonauth.Decide(addonauth.Request{Operation: fieldsOperation, Tier: p.Tier, DevMode: p.DevMode, Grant: p.Grant}).Allowed {
		return nil, nil
	}
	opens, err := h.d.AddonGate.Objects.ListFilter(ctx, p, scopeFieldsRead)
	if err != nil {
		return nil, err
	}
	if !opens.All {
		if ids, err = h.openUsersOf(ctx, opens, ids); err != nil || len(ids) == 0 {
			return nil, err
		}
	}
	return h.addonFieldValues(ctx, p, ids, nil)
}

// checkUserFields is checkFieldValues for a subscription. To an addon a field of class admin is none
// at all, like one of the nodes, and one of class pii takes users.fields:write with pii.
func (h *handlers) checkUserFields(ctx context.Context, in map[string]string) ([]domain.FieldChange, error) {
	p, addon := v3auth.PrincipalOf(ctx)
	if !addon {
		return checkFieldValues(ctx, h.d.Store.Q, "user", in, nil)
	}
	open := addonFieldClasses(p, scopeFieldsWrite)
	return checkFieldValues(ctx, h.d.Store.Q, "user", in, func(f db.CustomField) error {
		switch {
		case slices.Contains(open, f.Class):
			return nil
		case f.Class == fieldPII:
			return addonProblem(addonauth.CodeScopeDenied, &huma.ErrorDetail{Location: "body.custom_fields." + f.Key,
				Message: string(addonauth.CodeScopeDenied), Value: scopeFieldsWrite})
		}
		return errNoSuchField
	})
}
