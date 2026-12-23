package uirpc

import (
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
)

func body(t *testing.T, method string, params any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"method": method, "params": params})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestPathsAPageMayNotAskFor(t *testing.T) {
	denied := []string{
		"", "users", "/mikan/v3/event", "//mikan/v3/event", "/x/../mikan/v3/event", "/./mikan/v3/event", "/%6dikan/v3/event",
		"/MIKAN/v3/event", "/mikan", "/mikan?x=1", "/%20mikan/v3/event", "/..%2fmikan", "/%2e%2e/mikan", "/x%5c..", "/x%252e", `/x\..\mikan`, "/a\nb", "/a%0ab", "/a%00",
		"/mikan;v=1/v3/event", "/;/mikan/v3/event", "/x/..;/mikan/v3/event", "/.;/mikan/v3/event", "/x/%2e%2e;/mikan", "/x/..%3b/mikan", "/mikan%3bx/v3/event", "/%3B/mikan", "/a;v=1/b",
		"/a b", "/имя", "/a#b", "/%zz", "http://panel/x", "/" + strings.Repeat("a", 1024),
	}
	for _, path := range denied {
		if _, err := Request(t.Context(), nil, body(t, "http", map[string]any{"method": "GET", "path": path})); !errors.Is(err, ErrPath) {
			t.Errorf("%q: %v", path, err)
		}
	}
	for _, path := range []string{"/", "/api/orders?from=1;2&q=a%20b", "/a/%D0%B8", "/mikan-stats", "/x/mikan/", "/" + strings.Repeat("a", 1023)} {
		if _, err := Request(t.Context(), nil, body(t, "http", map[string]any{"method": "GET", "path": path})); err != nil {
			t.Errorf("%q: %v", path, err)
		}
	}
}

func TestRequestOfACall(t *testing.T) {
	itemCtx := json.RawMessage(`{"page":"stats","caller":{"admin_ref":"adm_X","role":"owner","lang":"ru"}}`)
	req, err := Request(t.Context(), itemCtx, body(t, "orders.list", map[string]any{"page": 2, "Mikan-Role": "support"}))
	if err != nil {
		t.Fatal(err)
	}
	sent, _ := io.ReadAll(req.Body)
	if req.Method != "POST" || req.URL.Path != "/orders.list" || string(sent) != `{"Mikan-Role":"support","page":2}` {
		t.Errorf("%s %s %s", req.Method, req.URL, sent)
	}
	for name, want := range map[string]string{HeaderPage: "stats", HeaderAdminRef: "adm_X", HeaderRole: "owner", "Accept-Language": "ru"} {
		if got := req.Header.Get(name); got != want {
			t.Errorf("%s: %q", name, got)
		}
	}
	for name, c := range map[string]struct {
		method string
		params any
		want   error
	}{
		"dots as a name":  {"..", nil, ErrPath},
		"a slash in one":  {"a/b", nil, ErrBody},
		"CONNECT":         {"http", map[string]any{"method": "CONNECT", "path": "/"}, ErrMethod},
		"lower-case get":  {"http", map[string]any{"method": "get", "path": "/"}, ErrMethod},
		"http, no params": {"http", nil, ErrMethod},
	} {
		if _, err := Request(t.Context(), itemCtx, body(t, c.method, c.params)); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
