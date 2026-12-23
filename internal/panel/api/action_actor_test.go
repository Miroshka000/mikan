package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"mikan/internal/panel/action"
	"mikan/internal/panel/support"
)

// Whoever the main listener lets in acts for the admin: his session, an API key, a support
// operator he let in. An addon acts for itself, and the events name it.
func TestCallersActForTheAdmin(t *testing.T) {
	var by action.Actor
	var ref string
	f := newHostFixture(t, false, func(d *Deps) {
		d.Support = support.New(d.Store, d.Now, d.Log)
		d.ServerNames = func(ctx context.Context) (map[int64]string, error) { by = action.By(ctx); return nil, nil }
	})
	operator, err := f.deps.Support.Create(context.Background(), support.CreateInput{AdminID: 1, Hours: 2, Level: support.LevelView})
	if err != nil {
		t.Fatal(err)
	}
	const path = "/api/v1/inbounds/order" // asks for the servers' names
	callers := map[string]func() (int, string){
		"the session":        func() (int, string) { return f.do(http.MethodGet, path, "") },
		"a full key":         func() (int, string) { return f.do(http.MethodGet, path, "full") },
		"a read key":         func() (int, string) { return f.do(http.MethodGet, path, "read") },
		"a support operator": func() (int, string) { return bearer(f.handler, path, operator.Token) },
	}
	for who, ask := range callers {
		by = ""
		if status, body := ask(); status != http.StatusOK || by != action.Admin {
			t.Errorf("%s: %d %s, acts as %q", who, status, body, by)
		}
	}

	w := newAddonWorld(t)
	w.updateUser = func(ctx context.Context) error { by, ref = action.By(ctx), action.AddonRef(ctx); return nil }
	got := call(w.addon, http.MethodPatch, "/api/v1/users/7", `{"name": "a"}`, "Authorization", bearerAccess+testAccess, idempotencyHeader, "k")
	if got.status != http.StatusOK || by != action.Addon || ref != testPrincipal().Ref {
		t.Errorf("an addon: %d %s, acts as %q of %q", got.status, got.body, by, ref)
	}
}

func bearer(h http.Handler, path, token string) (int, string) {
	req := httptest.NewRequest(http.MethodGet, path, http.NoBody)
	req.Header.Set("Authorization", bearerAccess+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}
