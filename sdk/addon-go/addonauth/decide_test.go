package addonauth

import (
	"net/http"
	"testing"
)

func perm(objects ...Selector) Permission { return Permission{Objects: objects} }

// changes is perm with a budget of changes.
func changes(objects ...Selector) Permission {
	return Permission{Objects: objects, Limits: map[string]int64{"changes_per_day": 1}}
}

func object(selectors ...Selector) *ObjectMatch { return &ObjectMatch{Selectors: selectors} }

// everything is a grant an official addon could hold at most for the operations below.
var everything = Grant{
	"users:read":      {Objects: []Selector{SelectorAll}, Fields: []FieldClass{ClassPII}},
	"users:write":     perm(SelectorAll),
	"users:create":    {Limits: map[string]int64{"users_per_day": 10}},
	"users.link:read": perm(SelectorAll),
	"accounts:read":   perm(SelectorSubject),
}

func TestDecideRefuses(t *testing.T) {
	tests := []struct {
		name   string
		req    Request
		code   Code
		status int
		value  string
	}{
		{"never, even for official", Request{Operation: "create-api-key", Tier: TierOfficial, Grant: everything},
			CodeScopeNever, http.StatusForbidden, "admin_credentials"},
		{"never by an OpenAPI tag", Request{Operation: "login", Tier: TierCore, Grant: everything},
			CodeScopeNever, http.StatusForbidden, "admin_credentials"},
		{"unknown operation", Request{Operation: "no-such-operation", Tier: TierOfficial, Grant: everything},
			CodeScopeDenied, http.StatusForbidden, ""},
		{"scope out of the grant", Request{Operation: "get-user", Tier: TierCommunity, Grant: Grant{"users:write": perm(SelectorAll)}, Object: object(SelectorAll)},
			CodeScopeDenied, http.StatusForbidden, "users:read"},
		{"tier below the scope", Request{Operation: "user-happ-link", Tier: TierCommunity, Grant: everything, Object: object()},
			CodeTierDenied, http.StatusForbidden, "users.link:read"},
		{"ov scope at local without developer mode", Request{Operation: "user-happ-link", Tier: TierLocal, Grant: everything, Object: object()},
			CodeTierDenied, http.StatusForbidden, "users.link:read"},
		{"developer mode is for local only", Request{Operation: "user-happ-link", Tier: TierCommunity, DevMode: true, Grant: everything, Object: object()},
			CodeTierDenied, http.StatusForbidden, "users.link:read"},
		{"object out of the selector answers 404", Request{Operation: "get-user", Tier: TierCommunity, Grant: Grant{"users:read": perm(SelectorSubject)}, Object: object(SelectorContacts)},
			CodeObjectDenied, http.StatusNotFound, ""},
		{"an object operation without the object's match", Request{Operation: "get-user", Tier: TierCommunity, Grant: Grant{"users:read": perm(SelectorSubject)}},
			CodeObjectDenied, http.StatusNotFound, ""},
		{"a selector the scope does not allow widens nothing", Request{Operation: "get-user", Tier: TierCommunity, Grant: Grant{"users:read": perm(SelectorGranted)}, Object: object(SelectorGranted)},
			CodeObjectDenied, http.StatusNotFound, ""},
		{"no lists under subject", Request{Operation: "list-users", Tier: TierCommunity, Grant: Grant{"users:read": perm(SelectorSubject)}},
			CodeObjectDenied, http.StatusForbidden, ""},
		{"no lists under event", Request{Operation: "batch-get-users", Tier: TierCommunity, Grant: Grant{"users:read": perm(SelectorEvent)}},
			CodeObjectDenied, http.StatusForbidden, ""},
		{"a node's total is open to all alone", Request{Operation: "node-traffic", Tier: TierCommunity, Grant: Grant{"traffic:read": perm(SelectorOwn, SelectorSegment)}},
			CodeObjectDenied, http.StatusForbidden, ""},
		{"the order of the whole catalog is open to all alone", Request{Operation: "order-tariffs", Tier: TierCommunity, Grant: Grant{"catalog:write": {Objects: []Selector{SelectorOwn}, Limits: map[string]int64{"changes_per_day": 5}}}, HasIdempotencyKey: true},
			CodeObjectDenied, http.StatusForbidden, ""},
		{"a setting with a selector the scope does not allow", Request{Operation: "get-traffic-detail", Tier: TierOfficial, Grant: Grant{"traffic.detail:read": perm(SelectorOwn)}},
			CodeObjectDenied, http.StatusForbidden, ""},
		{"a scope that opens nothing of the operation", Request{Operation: "update-user", Scope: "users:grant", Tier: TierOfficial, Grant: Grant{"users:grant": perm(SelectorAll), "users:write": perm(SelectorAll)}, Object: object(), HasIdempotencyKey: true},
			CodeScopeDenied, http.StatusForbidden, "users:grant"},
		{"a body field's scope out of the grant", Request{Operation: "update-user", Scope: "users:moderate", Tier: TierCommunity, Grant: everything, Object: object(), HasIdempotencyKey: true},
			CodeScopeDenied, http.StatusForbidden, "users:moderate"},
		{"a body field's scope has its own selector", Request{Operation: "update-user", Scope: "users.fields:write", Tier: TierCommunity, Grant: Grant{"users:write": perm(SelectorAll), "users.fields:write": changes(SelectorOwn)}, Object: object(SelectorSegment), HasIdempotencyKey: true},
			CodeObjectDenied, http.StatusNotFound, ""},
		{"a body field's scope has its own budget", Request{Operation: "update-user", Scope: "org:write", Tier: TierCommunity, Grant: Grant{"org:write": {}}, Object: object(), HasIdempotencyKey: true},
			CodeBudgetExhausted, http.StatusForbidden, "changes_per_day"},
		{"a body field of a create without what it makes", Request{Operation: "create-user", Scope: "users.fields:write", Tier: TierCommunity, Grant: Grant{"users.fields:write": changes(SelectorAll)}, HasIdempotencyKey: true},
			CodeObjectDenied, http.StatusForbidden, ""},
		{"pii without the field in the grant", Request{Operation: "get-user", Tier: TierCommunity, Grant: Grant{"users:read": perm(SelectorAll)}, Object: object(), Fields: []FieldClass{ClassPII}},
			CodeScopeDenied, http.StatusForbidden, "users:read"},
		{"credential only through its own scope", Request{Operation: "get-user", Tier: TierOfficial, Grant: everything, Object: object(), Fields: []FieldClass{ClassCredential}},
			CodeScopeDenied, http.StatusForbidden, "users:read"},
		{"admin is granted to no one", Request{Operation: "get-user", Tier: TierOfficial, Grant: Grant{"users:read": {Objects: []Selector{SelectorAll}, Fields: []FieldClass{ClassAdmin}}}, Object: object(), Fields: []FieldClass{ClassAdmin}},
			CodeScopeDenied, http.StatusForbidden, "users:read"},
		{"a subscription's state names its object", Request{Operation: "get-user-reissue-state", Tier: TierCommunity, Grant: Grant{"users:read": perm(SelectorOwn)}},
			CodeObjectDenied, http.StatusNotFound, ""},
		{"a balance by tg_id needs pii in the grant", Request{Operation: "get-balance", Tier: TierCommunity, Grant: Grant{"balance:read": perm(SelectorAll)}, Object: object()},
			CodeScopeDenied, http.StatusForbidden, "balance:read"},
		{"own does not open a balance by tg_id, whatever the object", Request{Operation: "get-balance", Tier: TierCommunity, Grant: Grant{"balance:read": {Objects: []Selector{SelectorOwn}, Fields: []FieldClass{ClassPII}}}, Object: object(SelectorOwn)},
			CodeObjectDenied, http.StatusForbidden, ""},
		{"a balance out of the rest of the selectors answers 404", Request{Operation: "get-balance", Tier: TierCommunity, Grant: Grant{"balance:read": {Objects: []Selector{SelectorOwn, SelectorSegment}, Fields: []FieldClass{ClassPII}}}, Object: object(SelectorOwn)},
			CodeObjectDenied, http.StatusNotFound, ""},
		{"a restricted scope still checks the object", Request{Operation: "delete-campaign", Tier: TierCommunity, Grant: Grant{"campaigns:write": changes(SelectorOwn)}, Object: object(), HasIdempotencyKey: true},
			CodeObjectDenied, http.StatusNotFound, ""},
		{"a global scope still wants the grant", Request{Operation: "node-health", Tier: TierCommunity, Grant: everything, Object: object()},
			CodeScopeDenied, http.StatusForbidden, "nodes:read"},
		{"a global scope still wants the tier", Request{Operation: "put-node-routing", Tier: TierCommunity, Grant: Grant{"traffic-control:write": {}}, Object: object(), HasIdempotencyKey: true},
			CodeTierDenied, http.StatusForbidden, "traffic-control:write"},
		{"a global scope still wants the idempotency key", Request{Operation: "run-node-speedtest", Tier: TierCommunity, Grant: Grant{"nodes.check:run": {Limits: map[string]int64{"checks_per_day": 5}}}, Object: object()},
			CodeIdempotencyRequired, http.StatusPreconditionRequired, ""},
		{"a global scope still wants the budget", Request{Operation: "run-node-speedtest", Tier: TierCommunity, Grant: Grant{"nodes.check:run": {}}, Object: object(), HasIdempotencyKey: true},
			CodeBudgetExhausted, http.StatusForbidden, "checks_per_day"},
		{"account operation without an interaction", Request{Operation: "get-account", Tier: TierCommunity, Grant: everything},
			CodeInteractionRequired, http.StatusForbidden, ""},
		{"mutation without an idempotency key", Request{Operation: "update-user", Tier: TierCommunity, Grant: everything, Object: object(SelectorOwn)},
			CodeIdempotencyRequired, http.StatusPreconditionRequired, ""},
		{"a zero budget closes the operation", Request{Operation: "update-user", Tier: TierCommunity, Grant: everything, Object: object(SelectorOwn), HasIdempotencyKey: true},
			CodeBudgetExhausted, http.StatusForbidden, "changes_per_day"},
		{"a tier-bound budget binds that tier", Request{Operation: "transfer-user", Tier: TierCommunity, Grant: Grant{"accounts:link": perm(SelectorSubject)}, HasInteraction: true, HasIdempotencyKey: true},
			CodeBudgetExhausted, http.StatusForbidden, "transfers_per_day"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Decide(tt.req)
			want := Decision{Code: tt.code, Status: tt.status, Value: tt.value}
			if got != want {
				t.Errorf("Decide = %+v, want %+v", got, want)
			}
		})
	}
}

func TestDecideAllows(t *testing.T) {
	tests := []struct {
		name string
		req  Request
	}{
		{"object under the selector", Request{Operation: "get-user", Tier: TierCommunity, Grant: Grant{"users:read": perm(SelectorContacts)}, Object: object(SelectorSubject, SelectorContacts)}},
		{"all reaches any object", Request{Operation: "get-user", Tier: TierCommunity, Grant: Grant{"users:read": perm(SelectorAll)}, Object: object()}},
		{"pii with the field in the grant", Request{Operation: "get-user", Tier: TierCommunity, Grant: everything, Object: object(), Fields: []FieldClass{ClassPII, ClassPublic}}},
		{"a list under segment", Request{Operation: "list-users", Tier: TierCommunity, Grant: Grant{"users:read": perm(SelectorSegment)}}},
		{"a batch by ids under contacts", Request{Operation: "batch-get-users", Tier: TierCommunity, Grant: Grant{"users:read": perm(SelectorContacts)}}},
		{"a node's total under all", Request{Operation: "node-traffic", Tier: TierCommunity, Grant: Grant{"traffic:read": perm(SelectorAll)}}},
		{"no objects in the answer: any selector", Request{Operation: "get-traffic-detail", Tier: TierOfficial, Grant: Grant{"traffic.detail:read": perm(SelectorSubject)}}},
		{"a setting of the bot under the holder's only selector", Request{Operation: "get-bot-config", Tier: TierCommunity, Grant: Grant{"bot:holder": perm(SelectorBotContacts)}}},
		{"the operation's own scope by its name", Request{Operation: "get-user", Scope: "users:read", Tier: TierCommunity, Grant: Grant{"users:read": perm(SelectorAll)}, Object: object()}},
		{"a body field under its scope alone", Request{Operation: "update-user", Scope: "users.fields:write", Tier: TierCommunity, Grant: Grant{"users.fields:write": changes(SelectorOwn)}, Object: object(SelectorOwn), HasIdempotencyKey: true}},
		{"a body field of a create, whose object is own", Request{Operation: "create-user", Scope: "users.fields:write", Tier: TierCommunity, Grant: Grant{"users.fields:write": changes(SelectorOwn)}, Object: object(SelectorOwn), HasIdempotencyKey: true}},
		{"ov scope at local in developer mode", Request{Operation: "user-happ-link", Tier: TierLocal, DevMode: true, Grant: everything, Object: object()}},
		{"ov scope for official", Request{Operation: "user-happ-link", Tier: TierOfficial, Grant: everything, Object: object()}},
		{"a subscription's state under own", Request{Operation: "get-user-reissue-state", Tier: TierCommunity, Grant: Grant{"users:read": perm(SelectorOwn)}, Object: object(SelectorOwn)}},
		{"a subscription's state of the subject", Request{Operation: "get-user-unbind-state", Tier: TierCommunity, Grant: Grant{"users:read": perm(SelectorSubject)}, Object: object(SelectorSubject)}},
		{"a balance by tg_id with pii", Request{Operation: "get-balance", Tier: TierCommunity, Grant: Grant{"balance:read": {Objects: []Selector{SelectorAll}, Fields: []FieldClass{ClassPII}}}, Object: object()}},
		{"account operation with an interaction", Request{Operation: "get-account", Tier: TierCommunity, Grant: everything, HasInteraction: true}},
		{"mutation with a key and a budget", Request{Operation: "create-user", Tier: TierCommunity, Grant: everything, HasIdempotencyKey: true}},
		{"event's object once per event", Request{Operation: "extend-user", Tier: TierCommunity, Grant: Grant{"users:grant": {Objects: []Selector{SelectorEvent}, Limits: map[string]int64{"days_per_day": 30}}}, Object: object(SelectorEvent), HasIdempotencyKey: true}},
		{"official transfers without a budget", Request{Operation: "transfer-user", Tier: TierOfficial, Grant: Grant{"accounts:link": perm(SelectorSubject)}, HasInteraction: true, HasIdempotencyKey: true}},
		{"addon operation open to any live token", Request{Operation: "poll-addon-inbox", Tier: TierCommunity}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Decide(tt.req); got != allowed {
				t.Errorf("Decide = %+v, want allowed", got)
			}
		})
	}
}

// A scope without selectors opens every object of its resource: an object operation under
// it passes the object check with any match, and the rest of the checks still run.
func TestDecideGlobalScopeObjects(t *testing.T) {
	var found []string
	for id, op := range operations {
		rule, ok := scopes[op.scope]
		if op.object == nil || !ok || len(rule.objects) > 0 {
			continue
		}
		found = append(found, id)
		limits := map[string]int64{}
		for _, b := range rule.budgets {
			limits[b] = 1
		}
		req := Request{Operation: id, Tier: TierOfficial, Grant: Grant{op.scope: {Limits: limits}}, Object: object(),
			HasInteraction: true, HasIdempotencyKey: true}
		if got := Decide(req); got != allowed {
			t.Errorf("%s (%s): Decide = %+v, want allowed", id, op.scope, got)
		}
	}
	if len(found) == 0 {
		t.Fatal("no object operation under a scope without selectors")
	}
}

// The generated tables refer only to what they define, so no decision reads a zero rule.
func TestTablesAreClosed(t *testing.T) {
	for id, op := range operations {
		if (op.scope == "") == (op.never == "") && !op.addonOnly {
			t.Errorf("%s: needs exactly one of scope and never", id)
		}
		if _, ok := scopes[op.scope]; op.scope != "" && !ok {
			t.Errorf("%s: unknown scope %s", id, op.scope)
		}
	}
	for id := range neverOperations {
		if op, ok := operations[id]; ok && op.scope != "" {
			t.Errorf("%s: never.yaml closes it, operations/ gives it %s", id, op.scope)
		}
	}
	for name, rule := range scopes {
		for _, b := range rule.budgets {
			if _, ok := budgets[b]; !ok {
				t.Errorf("%s: unknown budget %s", name, b)
			}
		}
	}
	for code, status := range errorStatus {
		if status < 200 || status > 599 {
			t.Errorf("%s: status %d", code, status)
		}
	}
}
