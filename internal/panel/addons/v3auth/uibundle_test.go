package v3auth_test

import (
	"context"
	"strings"
	"testing"

	"mikan/internal/panel/addons/v3auth"
)

// The principal names the bundle of pages of the grant its build runs with, the one the addon
// uploads (§8.6), and reads it anew on every request as the rest of the grant: a grant whose
// manifest has no pages names none.
func TestPrincipalNamesTheBundleOfItsGrant(t *testing.T) {
	f := newFixture(t)
	bundle := "sha256:" + strings.Repeat("9a", 32)
	f.grant(func(g *v3auth.GrantRecord) { g.UIBundle = bundle })
	s := f.session(t)
	if s.Principal.UIBundle != bundle {
		t.Errorf("handshake: bundle %q, want %q", s.Principal.UIBundle, bundle)
	}
	f.grant(func(g *v3auth.GrantRecord) { g.UIBundle = "" })
	p, err := f.svc.Authenticate(context.Background(), s.Token, addonAddr)
	if err != nil {
		t.Fatal(err)
	}
	if p.UIBundle != "" {
		t.Errorf("a grant without pages: bundle %q", p.UIBundle)
	}
}
