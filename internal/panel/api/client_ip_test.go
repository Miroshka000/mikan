package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/danielgtaylor/huma/v2"
)

// The client of a request is the one the proxy in front of the panel names, though it writes a line
// of its own after the client's, as HAProxy does: by this address sign-ins are counted and locked,
// and the journal and the sessions keep it.
func TestMiddlewareReadsEveryLineOfForwardedFor(t *testing.T) {
	mux := http.NewServeMux()
	api := newMarkedAPI(mux, Config("test"))
	h := &handlers{d: Deps{TrustProxy: true}, api: api}
	api.UseMiddleware(h.middleware)
	var seen client
	huma.Register(api, huma.Operation{OperationID: "login", Method: http.MethodPost, Path: "/api/v1/auth/login", Metadata: map[string]any{"public": true}},
		func(ctx context.Context, _ *struct{}) (*struct{}, error) {
			seen = clientOf(ctx)
			return nil, nil
		})
	r := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
	r.RemoteAddr = "127.0.0.1:40000"
	r.Header["X-Forwarded-For"] = []string{"203.0.113.66", "198.51.100.7"}
	r.Header.Set("User-Agent", "test")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, r)
	if want := (client{IP: "198.51.100.7", UserAgent: "test"}); seen != want {
		t.Errorf("%d: the client is %+v, want %+v", rec.Code, seen, want)
	}
}
