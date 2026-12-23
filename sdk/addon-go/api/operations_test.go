package api

import (
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
)

// The table says of each operation what the panel decides by.
func TestOperationsAreTheContracts(t *testing.T) {
	ops := Operations()
	for _, op := range ops {
		mark, ok := addonauth.MarkOf(op.ID)
		if !ok || mark.Never != "" {
			t.Errorf("%s is not open to addons", op.ID)
			continue
		}
		if op.Method != mark.Method || op.Path != mark.Path || op.Scope != mark.Scope || op.Idempotency != mark.Idempotency ||
			op.Interaction != mark.Interaction || len(op.BodyScopes) != len(mark.BodyScopes) || op.Since == "" {
			t.Errorf("%+v, the contract has %+v", op, mark)
		}
	}
	if len(ops) < 200 {
		t.Errorf("%d operations", len(ops))
	}
	op, ok := OperationOf("extend-user")
	if _, other := OperationOf("delete-node"); !ok || !op.Event || !op.Idempotency || other {
		t.Errorf("extend-user %+v, and delete-node, which is closed: %v", op, other)
	}
}

func TestAreas(t *testing.T) {
	p := &panel{status: http.StatusOK, kind: "application/json"}
	c := clientOf(t, p, io.Discard)
	sent := func() string {
		body := ""
		if p.last.Body != nil {
			raw, _ := io.ReadAll(p.last.Body)
			body = string(raw)
		}
		return p.last.Method + " " + p.last.URL.RequestURI() + " " + body
	}
	// A value and a field of a later panel, an end there is not and a name the grant does not open.
	p.body = `{"id":7,"state":"frozen","expires_at":null,"tags":[],"later":{"a":1}}`
	user, err := c.Users.ExtendUser(t.Context(), 7, ExtendInputBody{Days: new(int64(3))})
	if err != nil || user.State != "frozen" || user.ExpiresAt != nil || user.Name != nil || user.Tags == nil || user.OnlineIPs != nil {
		t.Errorf("extend-user: %+v, %v", user, err)
	}
	if got := sent(); got != `POST /api/v1/users/7/extend {"days":3}` {
		t.Errorf("extend-user sent %s", got)
	}
	if key := p.last.Header.Get("Idempotency-Key"); !strings.HasPrefix(key, "run:") {
		t.Errorf("extend-user has the key %q", key)
	}
	raw, err := pointerTo[Raw](t.Context(), c, "get-addon-kv", Request{Path: []string{"a/b%2e/.."}})
	if err != nil || string(raw.Body) != p.body {
		t.Errorf("a raw answer: %v", err)
	}
	if got := sent(); got != "GET /api/v1/addon/kv/a%2Fb%252e%2F.. " {
		t.Errorf("the key of a path went as %s", got)
	}
	p.last = nil
	if _, err := c.Users.GetUser(t.Context(), 7); !errors.Is(err, ErrScope) || p.last != nil {
		t.Errorf("without the scope: %v, sent %v", err, p.last)
	}
	later := &Operation{ID: "later", Method: http.MethodGet, Path: "/later", Since: "3.1"}
	if err := c.Do(t.Context(), later, Request{}, nil); !errors.Is(err, ErrUnsupported) || p.last != nil {
		t.Errorf("of a later minor: %v, sent %v", err, p.last)
	}
	query := ListUsersQuery{State: "active", Offset: new(int64(0))}.values().Encode()
	if query != "offset=0&state=active" {
		t.Errorf("the query is %s", query)
	}
}

// A call takes the scopes of the fields it sets, as the panel decides it (Mark.BodyScopes).
func TestScopesOf(t *testing.T) {
	op := &Operation{Scope: "users:write", BodyScopes: map[string]string{"disabled": "users:moderate", "group_id": "org:write"}}
	for body, want := range map[string][]string{
		`{"name":"a"}`:      {"users:write"},
		`{"disabled":true}`: {"users:moderate"},
		`{"disabled":true,"group_id":1,"name":""}`: {"org:write", "users:moderate", "users:write"},
		`{}`: {"users:write"},
		``:   {"users:write"},
	} {
		if got := scopesOf(op, []byte(body)); !slices.Equal(got, want) {
			t.Errorf("%s takes %v, want %v", body, got, want)
		}
	}
	if got := scopesOf(&Operation{}, []byte(`{"a":1}`)); got != nil {
		t.Errorf("an operation of no scope takes %v", got)
	}
}
