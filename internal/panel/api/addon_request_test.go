package api

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/audit"
	"mikan/internal/panel/auth"
	"mikan/internal/panel/store/db"
)

var (
	testAccess = v3auth.AccessPrefix + strings.Repeat("a", v3auth.TokenChars)
	testPeer   = netip.MustParseAddr("192.0.2.1") // httptest's RemoteAddr
	errNoCall  = errors.New("not called in these tests")
)

const (
	testInteraction = "itx_live"
	testAccount     = "acc_subject"
)

type fakeTokens struct {
	peers []netip.Addr
	// grant, if set, is the installation's in place of testPrincipal's.
	grant addonauth.Grant
	err   error // what every check of a token fails with, if set
}

func (f *fakeTokens) Authenticate(_ context.Context, token string, peer netip.Addr) (v3auth.Principal, error) {
	f.peers = append(f.peers, peer)
	if f.err != nil {
		return v3auth.Principal{}, f.err
	}
	if token != testAccess {
		return v3auth.Principal{}, v3auth.NewProblem(addonauth.CodeUnauthorized, spec.LangEn)
	}
	p := testPrincipal()
	if f.grant != nil {
		p.Grant = f.grant
	}
	return p, nil
}

func (f *fakeTokens) Interaction(_ context.Context, _ v3auth.Principal, token string) (v3auth.Interaction, error) {
	switch token {
	case testInteraction:
		return v3auth.Interaction{Account: testAccount}, nil
	case "itx_old":
		return v3auth.Interaction{}, v3auth.NewProblem(addonauth.CodeInteractionExpired, spec.LangEn)
	}
	return v3auth.Interaction{}, v3auth.NewProblem(addonauth.CodeInteractionRequired, spec.LangEn)
}

func (f *fakeTokens) Exchange(context.Context, string, netip.Addr) (v3auth.Session, error) {
	return v3auth.Session{}, errNoCall
}

func (f *fakeTokens) Refuse(context.Context, string, netip.Addr, addonauth.Code) error {
	return errNoCall
}

func (f *fakeTokens) AuthenticateBot(context.Context, string, netip.Addr) (v3auth.Principal, error) {
	return v3auth.Principal{}, errNoCall
}

type fakeLimits struct{ deny bool }

func (f *fakeLimits) Allow(string, int64, bool, time.Time) (string, time.Duration) {
	if f.deny {
		return "rps", 1500 * time.Millisecond
	}
	return "", 0
}

func (f *fakeLimits) AllowHolder(string, int64, time.Time) (string, time.Duration) {
	return f.Allow("", 0, false, time.Time{})
}

func (f *fakeLimits) AllowUngiven(string, int64, time.Time) (string, time.Duration) {
	return f.Allow("", 0, false, time.Time{})
}

func (f *fakeLimits) AllowLocal(int, bool, time.Time) (string, time.Duration) {
	return f.Allow("", 0, false, time.Time{})
}

func (f *fakeLimits) AllowSession(string, time.Time) (string, time.Duration) { return "", 0 }

// fakeObjects: the user "7" is the installation's own, or opened by the selector by; any other
// matches nothing.
type fakeObjects struct {
	calls int
	by    addonauth.Selector
}

func (f *fakeObjects) Match(_ context.Context, _ v3auth.Principal, q v3auth.ObjectQuery) (addonauth.ObjectMatch, error) {
	f.calls++
	if q.ID == "7" {
		return addonauth.ObjectMatch{Selectors: []addonauth.Selector{cmp.Or(f.by, addonauth.SelectorOwn)}}, nil
	}
	return addonauth.ObjectMatch{}, nil
}

func (f *fakeObjects) ListFilter(context.Context, v3auth.Principal, string) (v3auth.ListFilter, error) {
	return v3auth.ListFilter{}, errNoCall
}

type fakeIdempotency struct {
	kept map[string]v3auth.IdempotencyRecord
}

func (f *fakeIdempotency) Stored(_ context.Context, _ *db.Queries, iid, key string, _ time.Time) (v3auth.IdempotencyRecord, bool, error) {
	rec, ok := f.kept[iid+key]
	return rec, ok, nil
}

func (f *fakeIdempotency) Reserve(_ context.Context, _ *db.Queries, rec v3auth.IdempotencyRecord) (bool, error) {
	if _, taken := f.kept[rec.IID+rec.Key]; taken {
		return false, nil
	}
	f.kept[rec.IID+rec.Key] = rec
	return true, nil
}

func (f *fakeIdempotency) Finish(_ context.Context, _ *db.Queries, iid, key string, status int, body []byte) error {
	rec := f.kept[iid+key]
	rec.Status, rec.Body = status, bytes.Clone(body)
	f.kept[iid+key] = rec
	return nil
}

func (f *fakeIdempotency) Release(_ context.Context, _ *db.Queries, iid, key string) error {
	delete(f.kept, iid+key)
	return nil
}

func (f *fakeIdempotency) KeptBytes(context.Context, string) (int64, error) { return 0, nil }

// fakeJournal counts the lines of the actions.
type fakeJournal struct{ opened int }

func (f *fakeJournal) Open(context.Context, *db.Queries, time.Time, audit.Entry) (int64, error) {
	f.opened++
	return int64(f.opened), nil
}

func (f *fakeJournal) Fill(context.Context, *db.Queries, int64, audit.Entry) error { return nil }

// fakeBudgets counts by scope and budget, as addon_budget_use does.
type fakeBudgets struct{ used map[string]int64 }

func (f *fakeBudgets) Spend(_ context.Context, _ *db.Queries, s v3auth.BudgetSpend) (bool, error) {
	counter := s.Scope + " " + s.Budget
	if f.used[counter]+s.Amount > s.Limit {
		return false, nil
	}
	f.used[counter] += s.Amount
	return true, nil
}

func (f *fakeBudgets) Refund(_ context.Context, _ *db.Queries, s v3auth.BudgetSpend) error {
	counter := s.Scope + " " + s.Budget
	f.used[counter] = max(0, f.used[counter]-s.Amount)
	return nil
}

func testPrincipal() v3auth.Principal {
	own := []addonauth.Selector{addonauth.SelectorOwn}
	return v3auth.Principal{IID: "inst1", Ref: "acme/bot", Version: "1.0.0", Tier: addonauth.TierCommunity, Grant: addonauth.Grant{
		"users:read":    {Objects: own},
		"users:write":   {Objects: own, Limits: map[string]int64{"changes_per_day": 2}},
		"accounts:read": {Objects: []addonauth.Selector{addonauth.SelectorSubject}},
		"users:grant":   {Objects: own, Limits: map[string]int64{"days_per_day": 30}},
	}}
}

type addonWorld struct {
	h           *handlers
	addon, main http.Handler
	gate        *AddonGate
	tokens      *fakeTokens
	limits      *fakeLimits
	objects     *fakeObjects
	budgets     *fakeBudgets
	logs        bytes.Buffer // what the panel logs, down to the debug lines
	runs        int          // actions the handlers ran
	// updateUser, if set, is what update-user does before it answers: a refusal it returns
	// is the handler's.
	updateUser func(ctx context.Context) error
	// extendUser is the same of extend-user, an operation of a body budget.
	extendUser func(ctx context.Context) error
}

type userPathInput struct {
	ID int64 `path:"id"`
}

type userPatchInput struct {
	ID   int64 `path:"id"`
	Body struct {
		Name string `json:"name"`
	}
}

type accountInput struct {
	Account string `path:"account"`
}

type okOutput struct {
	Body struct {
		Run int `json:"run"`
	}
}

func newAddonWorld(t *testing.T) *addonWorld {
	t.Helper()
	w := &addonWorld{tokens: &fakeTokens{}, limits: &fakeLimits{}, objects: &fakeObjects{}, budgets: &fakeBudgets{used: map[string]int64{}}}
	host := v3store.NewHostTable()
	host.Run("inst1", v3store.HostRuntime{Epoch: 1, Addr: testPeer}, "", "")
	w.gate = &AddonGate{Peers: host, Tokens: w.tokens, Limits: w.limits, Objects: w.objects, Idempotency: &fakeIdempotency{kept: map[string]v3auth.IdempotencyRecord{}},
		Budgets: w.budgets, Journal: &fakeJournal{}, Tx: func(_ context.Context, fn func(q *db.Queries) error) error { return fn(nil) }}
	mux := http.NewServeMux()
	api := newMarkedAPI(mux, Config("test"))
	log := slog.New(slog.NewTextHandler(&w.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	h := &handlers{d: Deps{AddonGate: w.gate, Log: log, Now: func() time.Time { return time.Unix(1_800_000_000, 0) }}, api: api}
	api.UseMiddleware(h.middleware)
	ok := func() *okOutput {
		w.runs++
		out := &okOutput{}
		out.Body.Run = w.runs
		return out
	}
	huma.Register(api, huma.Operation{OperationID: "list-api-keys", Method: http.MethodGet, Path: "/api/v1/api-keys"},
		func(context.Context, *struct{}) (*okOutput, error) { return ok(), nil })
	huma.Register(api, huma.Operation{OperationID: "get-user", Method: http.MethodGet, Path: "/api/v1/users/{id}"},
		func(context.Context, *userPathInput) (*okOutput, error) { return ok(), nil })
	huma.Register(api, huma.Operation{OperationID: "update-user", Method: http.MethodPatch, Path: "/api/v1/users/{id}"},
		func(ctx context.Context, _ *userPatchInput) (*okOutput, error) {
			if w.updateUser != nil {
				if err := w.updateUser(ctx); err != nil {
					return nil, err
				}
			}
			return ok(), nil
		})
	huma.Register(api, huma.Operation{OperationID: "extend-user", Method: http.MethodPost, Path: "/api/v1/users/{id}/extend"},
		func(ctx context.Context, _ *userPathInput) (*okOutput, error) {
			if w.extendUser != nil {
				if err := w.extendUser(ctx); err != nil {
					return nil, err
				}
			}
			return ok(), nil
		})
	huma.Register(api, huma.Operation{OperationID: "get-account", Method: http.MethodGet, Path: "/api/v1/accounts/{account}"},
		func(context.Context, *accountInput) (*okOutput, error) { return ok(), nil })
	w.h, w.main = h, mux
	w.addon = http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		mux.ServeHTTP(rw, r.WithContext(v3auth.WithAddonListener(r.Context())))
	})
	return w
}

type addonAnswer struct {
	status     int
	detail     string
	value      string
	hint       string
	retryAfter string
	body       string
}

// unfilledHint is a {name} the panel should have filled from errors[0].value.
var unfilledHint = regexp.MustCompile(`(?:^|[^{])\{[a-z_]+\}`)

// call sends a request; headers go in pairs of name and value.
func call(h http.Handler, method, path, body string, headers ...string) addonAnswer {
	if body != "" {
		headers = append([]string{"Content-Type", "application/json"}, headers...)
	}
	return send(h, method, path, strings.NewReader(body), headers...)
}

// send is call with a body of any reader, one that is still being written too.
func send(h http.Handler, method, path string, body io.Reader, headers ...string) addonAnswer {
	r := httptest.NewRequest(method, path, body)
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	raw, _ := io.ReadAll(rec.Body)
	var p v3auth.Problem
	_ = json.Unmarshal(raw, &p)
	a := addonAnswer{status: rec.Code, detail: p.Detail, hint: p.Hint, retryAfter: rec.Header().Get("Retry-After"), body: string(raw)}
	if len(p.Errors) > 0 {
		a.value, _ = p.Errors[0].Value.(string)
	}
	return a
}

func expect(t *testing.T, name string, got addonAnswer, status int, detail string) {
	t.Helper()
	if got.status != status || got.detail != detail {
		t.Errorf("%s: %d %q, want %d %q (%s)", name, got.status, got.detail, status, detail, got.body)
	}
	if unfilledHint.MatchString(got.hint) {
		t.Errorf("%s: the hint keeps its placeholder: %q", name, got.hint)
	}
}

const bearerAccess = "Bearer "

// On the addon listener only a live mat_ gets in; the admin's credentials are refused there
// whatever they are, and the client is the socket, whatever X-Forwarded-For says (§5.2, §5.3).
func TestAddonListenerCredentials(t *testing.T) {
	w := newAddonWorld(t)
	path := "/api/v1/users/7"
	expect(t, "nothing", call(w.addon, http.MethodGet, path, ""), http.StatusUnauthorized, "unauthorized")
	expect(t, "admin cookie", call(w.addon, http.MethodGet, path, "", "Cookie", auth.CookieName+"=s", "Authorization", bearerAccess+testAccess),
		http.StatusForbidden, "admin_credential_refused")
	expect(t, "mk_ key", call(w.addon, http.MethodGet, path, "", "Authorization", bearerAccess+apiKeyPrefix+"x"), http.StatusForbidden, "admin_credential_refused")
	expect(t, "ms_ token", call(w.addon, http.MethodGet, path, "", "Authorization", bearerAccess+"ms_x"), http.StatusForbidden, "admin_credential_refused")
	expect(t, "short mat_", call(w.addon, http.MethodGet, path, "", "Authorization", bearerAccess+"mat_short"), http.StatusUnauthorized, "unauthorized")
	expect(t, "bootstrap", call(w.addon, http.MethodGet, path, "", "Authorization", v3auth.BootstrapScheme+"mab_x"), http.StatusUnauthorized, "unauthorized")
	unknown := v3auth.AccessPrefix + strings.Repeat("b", v3auth.TokenChars)
	expect(t, "unknown mat_", call(w.addon, http.MethodGet, path, "", "Authorization", bearerAccess+unknown), http.StatusUnauthorized, "unauthorized")
	if w.runs != 0 {
		t.Fatalf("a refused request ran the handler %d times", w.runs)
	}
	got := call(w.addon, http.MethodGet, path, "", "Authorization", bearerAccess+testAccess, "X-Forwarded-For", "198.51.100.1")
	expect(t, "live mat_", got, http.StatusOK, "")
	if last := w.tokens.peers[len(w.tokens.peers)-1]; last != testPeer {
		t.Errorf("the token was checked against %v, not the socket's %v", last, testPeer)
	}
	w.limits.deny = true
	got = call(w.addon, http.MethodGet, path, "", "Authorization", bearerAccess+testAccess)
	expect(t, "rate", got, http.StatusTooManyRequests, "rate_limited")
	if got.retryAfter != "2" {
		t.Errorf("Retry-After %q, want 2", got.retryAfter)
	}
}

// A request its client hung up on while the token was read is no fault of the panel's: whoever
// reaches the listener could fill the log with errors otherwise, without a token at all.
func TestAddonThatHangsUpIsNoErrorOfThePanel(t *testing.T) {
	for level, err := range map[string]error{
		"DEBUG": fmt.Errorf("read the token: %w", context.Canceled),
		"ERROR": errors.New("connection refused"),
	} {
		w := newAddonWorld(t)
		w.tokens.err = err
		got := call(w.addon, http.MethodGet, "/api/v1/users/7", "", "Authorization", bearerAccess+testAccess)
		if logs := w.logs.String(); got.status != http.StatusInternalServerError || strings.Count(logs, "level=") != 1 || !strings.Contains(logs, "level="+level) {
			t.Errorf("%v: %d, logged %q, want one line of %s", err, got.status, logs, level)
		}
	}
}

// Without a gate no addon gets in at all.
func TestAddonListenerWithoutGate(t *testing.T) {
	mux := http.NewServeMux()
	api := newMarkedAPI(mux, Config("test"))
	h := &handlers{d: Deps{Log: slog.New(slog.DiscardHandler), Now: time.Now}, api: api}
	api.UseMiddleware(h.middleware)
	huma.Register(api, huma.Operation{OperationID: "get-user", Method: http.MethodGet, Path: "/api/v1/users/{id}"},
		func(context.Context, *userPathInput) (*okOutput, error) { return &okOutput{}, nil })
	addon := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		mux.ServeHTTP(rw, r.WithContext(v3auth.WithAddonListener(r.Context())))
	})
	expect(t, "no gate", call(addon, http.MethodGet, "/api/v1/users/7", "", "Authorization", bearerAccess+testAccess), http.StatusUnauthorized, "unauthorized")
}

// On the main listener an addon's token answers wrong_listener before any lookup, and an
// addon-only operation does so to every caller (§5.3).
func TestAddonTokensOnMainListener(t *testing.T) {
	w := newAddonWorld(t)
	for _, authz := range []string{bearerAccess + testAccess, v3auth.BootstrapScheme + "mab_x", bearerAccess + "12:mbt_x"} {
		expect(t, authz, call(w.main, http.MethodGet, "/api/v1/users/7", "", "Authorization", authz), http.StatusUnauthorized, "wrong_listener")
	}
	expect(t, "addon-only op", call(w.main, http.MethodGet, "/api/v1/accounts/"+testAccount, ""), http.StatusUnauthorized, "wrong_listener")
	if len(w.tokens.peers) != 0 || w.runs != 0 {
		t.Fatal("the main listener looked an addon's token up or ran the handler")
	}
}

// The mark decides: never answers scope_never, a scope the grant lacks scope_denied without
// looking the object up, an object out of reach 404 (§6.2, §6.3, §4.7).
func TestAddonMarkDecides(t *testing.T) {
	w := newAddonWorld(t)
	authz := []string{"Authorization", bearerAccess + testAccess}
	got := call(w.addon, http.MethodGet, "/api/v1/api-keys", "", authz...)
	expect(t, "never", got, http.StatusForbidden, "scope_never")
	if got.value != "admin_credentials" {
		t.Errorf("never value %q", got.value)
	}
	expect(t, "own user", call(w.addon, http.MethodGet, "/api/v1/users/7", "", authz...), http.StatusOK, "")
	expect(t, "someone else's user", call(w.addon, http.MethodGet, "/api/v1/users/8", "", authz...), http.StatusNotFound, "object_denied")
	// An operation whose handlers do not tell what they spend of a body budget is closed (addonReckons).
	was := reckonedOps["extend-user"]
	delete(reckonedOps, "extend-user")
	t.Cleanup(func() { reckonedOps["extend-user"] = was })
	expect(t, "body budget", call(w.addon, http.MethodPost, "/api/v1/users/7/extend", "{}", append(authz, idempotencyHeader, "k")...), http.StatusForbidden, "scope_denied")
	if w.runs != 1 {
		t.Fatalf("handlers ran %d times, want 1", w.runs)
	}
}

func TestAddonScopeOutsideGrantSkipsObject(t *testing.T) {
	w := newAddonWorld(t)
	gate := w.gate
	gate.Tokens = grantless{w.tokens}
	got := call(w.addon, http.MethodGet, "/api/v1/users/7", "", "Authorization", bearerAccess+testAccess)
	expect(t, "no users:read", got, http.StatusForbidden, "scope_denied")
	if got.value != "users:read" || w.objects.calls != 0 {
		t.Errorf("value %q, object lookups %d", got.value, w.objects.calls)
	}
}

// grantless authenticates as fakeTokens with users:read taken out of the grant.
type grantless struct{ *fakeTokens }

func (g grantless) Authenticate(ctx context.Context, token string, peer netip.Addr) (v3auth.Principal, error) {
	p, err := g.fakeTokens.Authenticate(ctx, token, peer)
	delete(p.Grant, "users:read")
	return p, err
}

// An account operation wants a live interaction whose subject is the account of the path.
func TestAddonInteraction(t *testing.T) {
	w := newAddonWorld(t)
	authz := []string{"Authorization", bearerAccess + testAccess}
	path := "/api/v1/accounts/" + testAccount
	expect(t, "none", call(w.addon, http.MethodGet, path, "", authz...), http.StatusForbidden, "interaction_required")
	expect(t, "unknown", call(w.addon, http.MethodGet, path, "", append(authz, v3auth.InteractionHeader, "itx_other")...), http.StatusForbidden, "interaction_required")
	expect(t, "expired", call(w.addon, http.MethodGet, path, "", append(authz, v3auth.InteractionHeader, "itx_old")...), http.StatusForbidden, "interaction_expired")
	expect(t, "another account", call(w.addon, http.MethodGet, "/api/v1/accounts/acc_other", "", append(authz, v3auth.InteractionHeader, testInteraction)...),
		http.StatusNotFound, "object_denied")
	expect(t, "subject", call(w.addon, http.MethodGet, path, "", append(authz, v3auth.InteractionHeader, testInteraction)...), http.StatusOK, "")
}

// A mutation runs once per Idempotency-Key and spends its budget; a replay gives the kept
// answer, another body under the key 422, a key in flight 409, the spent budget 429 (§6.7, §4.6).
func TestAddonIdempotencyAndBudget(t *testing.T) {
	w := newAddonWorld(t)
	authz := []string{"Authorization", bearerAccess + testAccess}
	path := "/api/v1/users/7"
	expect(t, "no key", call(w.addon, http.MethodPatch, path, `{"name":"a"}`, authz...), http.StatusPreconditionRequired, "idempotency_required")
	first := call(w.addon, http.MethodPatch, path, `{"name":"a"}`, append(authz, idempotencyHeader, "k1")...)
	expect(t, "first", first, http.StatusOK, "")
	replayed := call(w.addon, http.MethodPatch, path, `{"name":"a"}`, append(authz, idempotencyHeader, "k1")...)
	if replayed.status != http.StatusOK || replayed.body != first.body || w.runs != 1 {
		t.Errorf("replay: %d %s, runs %d", replayed.status, replayed.body, w.runs)
	}
	expect(t, "other body", call(w.addon, http.MethodPatch, path, `{"name":"b"}`, append(authz, idempotencyHeader, "k1")...), http.StatusUnprocessableEntity, "idempotency_mismatch")
	if !w.gate.claim("inst1", "k2") {
		t.Fatal("claim")
	}
	expect(t, "in flight", call(w.addon, http.MethodPatch, path, `{"name":"a"}`, append(authz, idempotencyHeader, "k2")...), http.StatusConflict, "idempotency_in_progress")
	w.gate.release("inst1", "k2")
	expect(t, "second", call(w.addon, http.MethodPatch, path, `{"name":"a"}`, append(authz, idempotencyHeader, "k2")...), http.StatusOK, "")
	var exhausted []v3auth.BudgetSpend
	w.gate.Exhausted = func(_ context.Context, s v3auth.BudgetSpend) { exhausted = append(exhausted, s) }
	got := call(w.addon, http.MethodPatch, path, `{"name":"a"}`, append(authz, idempotencyHeader, "k3")...)
	expect(t, "budget", got, http.StatusTooManyRequests, "budget_exhausted")
	if len(exhausted) != 1 || exhausted[0].IID != "inst1" || exhausted[0].Scope != "users:write" || exhausted[0].Budget != "changes_per_day" {
		t.Errorf("told of the used-up budgets %+v", exhausted)
	}
	if used := w.budgets.used["users:write changes_per_day"]; got.value != "changes_per_day" || got.retryAfter == "" || w.runs != 2 || used != 2 {
		t.Errorf("budget: value %q, Retry-After %q, runs %d, used %d", got.value, got.retryAfter, w.runs, used)
	}
	expect(t, "someone else's user", call(w.addon, http.MethodPatch, "/api/v1/users/8", `{"name":"a"}`, append(authz, idempotencyHeader, "k4")...),
		http.StatusNotFound, "object_denied")
}
