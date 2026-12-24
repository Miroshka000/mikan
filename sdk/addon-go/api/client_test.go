package api

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/item"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/session"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/transport"
)

// panel answers a handshake, and anything else with status, kind and body.
type panel struct {
	status     int
	kind, body string
	last       *http.Request
}

func (p *panel) RoundTrip(r *http.Request) (*http.Response, error) {
	// The handshake runs beside the test, which sets the fields of p meanwhile.
	status, kind := http.StatusOK, "application/json"
	body := `{"token":"mat_test","expires_in":900,"addon_api":"3.0","grant":{"scopes":[{"scope":"users:grant"}]}}`
	if r.URL.Path != "/api/v1/addon/session" {
		status, kind, body = p.status, p.kind, p.body
		p.last = r
	}
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {kind}, "Deprecation": {"true"}, "Sunset": {"soon"}},
		Body: io.NopCloser(strings.NewReader(body))}, nil
}

func clientOf(t *testing.T, p *panel, log io.Writer) *Client {
	t.Helper()
	bootstrap := filepath.Join(t.TempDir(), "bootstrap")
	if err := os.WriteFile(bootstrap, []byte("mab_test"), 0o600); err != nil {
		t.Fatal(err)
	}
	h, err := transport.NewHTTP("panel:1", p)
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(log, nil))
	s := session.New(h, session.Config{SDK: session.GoSDK(), BootstrapFile: bootstrap, Log: logger})
	go func() { _ = s.Run(t.Context()) }()
	return New(transport.New(h, s), s, logger)
}

func TestAnswers(t *testing.T) {
	var journal strings.Builder
	p := &panel{status: http.StatusOK}
	c := clientOf(t, p, &journal)
	op := &Operation{ID: "get-user", Method: http.MethodGet, Path: "/api/v1/users/{id}"}
	for _, a := range []struct {
		name, kind, body string
		fails            bool
	}{
		{"new fields", "application/json; charset=utf-8", `{"name":"a","later":[1]}`, false},
		{"cut", "application/json", `{"name":"sekret`, true},
		{"another kind", "text/html", `{"name":"a"}`, true},
		{"another type", "application/json", `{"name":770042}`, true},
		{"nothing", "application/json", ``, true},
	} {
		p.kind, p.body = a.kind, a.body
		var out struct{ Name string }
		err := c.Do(t.Context(), op, Request{Path: []string{"1042"}}, &out)
		if (err != nil) != a.fails {
			t.Errorf("%s: %v", a.name, err)
		}
		if err != nil && (strings.Contains(err.Error(), "sekret") || strings.Contains(err.Error(), "770042")) {
			t.Errorf("%s: the error quotes the answer: %v", a.name, err)
		}
	}
	p.status, p.kind, p.body = http.StatusNoContent, "", ""
	for _, silent := range []bool{false, true} {
		answered, err := c.do(t.Context(), &Operation{ID: "get-user", Method: http.MethodGet, Path: "/x", Silent: silent}, Request{}, &struct{}{})
		if answered || (err == nil) != silent {
			t.Errorf("no answer, silent %v: %v, %v", silent, answered, err)
		}
	}
	p.status, p.body = http.StatusOK, "bytes"
	var raw Raw
	if err := c.Do(t.Context(), op, Request{Path: []string{"1042"}}, &raw); err != nil || string(raw.Body) != "bytes" || raw.Header.Get("Sunset") == "" {
		t.Errorf("raw: %v %q", err, raw.Body)
	}
	if n := strings.Count(journal.String(), "sunset=soon"); n != 1 {
		t.Errorf("a deprecated operation is told of %d times", n)
	}
	p.status, p.kind, p.body = http.StatusForbidden, "application/problem+json", `{"detail":"scope_denied","hint":"ask","errors":[{"value":"users:read"}]}`
	var refused *Error
	if err := c.Do(t.Context(), op, Request{Path: []string{"1042"}}, nil); !errors.As(err, &refused) || refused.Code != "scope_denied" || refused.Errors[0].Value != "users:read" || refused.Temporary() {
		t.Errorf("a refusal: %v", err)
	}
}

func TestTemporary(t *testing.T) {
	for _, c := range []struct {
		status int
		code   string
		want   bool
	}{
		{429, "budget_exhausted", true}, {403, "budget_exhausted", false}, {409, "idempotency_in_progress", true},
		{507, "kv_quota_exceeded", false}, {502, "", true}, {404, "", false}, {429, "of_a_later_minor", true},
	} {
		if got := (&Error{Status: c.status, Code: c.code}).Temporary(); got != c.want {
			t.Errorf("%d %s: %v", c.status, c.code, got)
		}
	}
}

func TestPathOf(t *testing.T) {
	for _, c := range []struct {
		template string
		values   []string
		want     string // "" for a refusal
	}{
		{"/kv/{key}", []string{"order:1/../a%b?c"}, "/kv/order:1%2F..%2Fa%25b%3Fc"},
		{"/a/{x}/b/{y}", []string{"{y}", "2"}, "/a/%7By%7D/b/2"},
		{"/kv/{key}", []string{".."}, ""},
		{"/kv/{key}", []string{""}, ""},
		{"/kv/{key}", nil, ""},
		{"/kv", []string{"1"}, ""},
	} {
		got, err := pathOf(c.template, c.values)
		if got != c.want || (err != nil) != (c.want == "") {
			t.Errorf("%s %q: %q, %v", c.template, c.values, got, err)
		}
	}
}

// Two updates of one interaction are two actions, and the same update again is one.
func TestKeys(t *testing.T) {
	op, byEvent := &Operation{}, &Operation{Event: true}
	key := func(c *item.Call, op *Operation, name string) string {
		ctx := t.Context()
		if c != nil {
			ctx = item.With(ctx, c)
		}
		if name != "" {
			ctx = WithKey(ctx, name)
		}
		got, err := keyOf(ctx, op)
		if err != nil {
			return "refused"
		}
		return got
	}
	event := item.Event(7, "")
	update := item.Update(77812, "itx_X")
	got := []string{
		key(event, op, ""), key(event, byEvent, ""), key(event, byEvent, ""), key(event, op, "bonus"), key(event, op, ""),
		key(update, byEvent, ""), key(update, op, ""), key(item.Update(77813, "itx_X"), op, ""), key(item.Update(77812, "itx_X"), op, ""),
		key(event, op, "0"), key(event, op, "a b"), key(item.Of("a b", ""), op, ""), key(item.Of(strings.Repeat("a", 255), ""), op, ""),
	}
	want := []string{"evt:7:1", "evt:7:0", "evt:7:2", "evt:7:bonus", "evt:7:3", "upd:77812:0", "upd:77812:1", "upd:77813:0", "upd:77812:0", "refused", "refused", "refused", "refused"}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("key %d: %s, want %s", i, got[i], want[i])
		}
	}
	if a, b := key(nil, op, ""), key(nil, op, ""); a == b || !strings.HasPrefix(a, "run:") || !strings.HasSuffix(a, ":0") {
		t.Errorf("outside of an item: %s %s", a, b)
	}
	if a, b := key(nil, op, "daily_2026_12_23"), key(nil, op, "daily_2026_12_23"); a != "run:daily_2026_12_23" || b != a {
		t.Errorf("one name outside of an item: %s %s", a, b)
	}
}

func TestInteractionGoesToScopedCalls(t *testing.T) {
	p := &panel{status: http.StatusNoContent}
	c := clientOf(t, p, io.Discard)
	ctx := item.With(t.Context(), item.Of("call_1", "itx_X"))
	for scope, want := range map[string]string{"": "", "users:grant": "itx_X"} {
		if err := c.Do(ctx, &Operation{Method: http.MethodGet, Path: "/x", Scope: scope}, Request{Body: []byte("a")}, nil); err != nil {
			t.Fatal(err)
		}
		if got := p.last.Header.Get("Mikan-Interaction"); got != want {
			t.Errorf("scope %q: interaction %q", scope, got)
		}
	}
}
