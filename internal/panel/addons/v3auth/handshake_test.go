package v3auth_test

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3authtest"
	"mikan/internal/panel/store/db"
)

// A session comes with the grant its token goes by, which the handshake tells the addon (§12.2):
// that of the update once its build runs, not the one read before the exchange.
func TestSessionCarriesTheGrantInForce(t *testing.T) {
	f := newFixture(t)
	f.grant(func(g *v3auth.GrantRecord) { g.DeniedOptional = []string{"billing.payments:read"} })
	if g := f.session(t).Grant; g.Rev != 3 || !slices.Equal(g.DeniedOptional, []string{"billing.payments:read"}) {
		t.Fatalf("the session's grant is %+v", g)
	}
	const update = "sha256:bbbb"
	f.installs.Update(testIID, func(i *v3auth.Install) {
		i.RunningDigest = update
		i.Next = &v3auth.GrantRecord{Slot: v3auth.SlotNext, Rev: 4, State: v3auth.GrantActive, Digest: update,
			Inactive: []v3auth.Inactive{{Point: "ui.slots", Reason: "phase"}}}
	})
	s := f.session(t)
	if g := s.Grant; g.Digest != update || g.Slot != v3auth.SlotCurrent || g.Rev != s.Principal.GrantRev || len(g.Inactive) != 1 {
		t.Fatalf("after the update the session's grant is %+v, its principal of rev %d", g, s.Principal.GrantRev)
	}
}

// refusedOf is whose handshake err refuses: "" for the refusal that names no installation.
func refusedOf(err error) string {
	var refused *v3auth.HandshakeError
	if errors.As(err, &refused) {
		return refused.IID
	}
	return ""
}

// The refusal of a handshake names the installation once it is known to be its own (§12.2), so that
// the admin's card can say why it does not start. What a stranger gets names nobody, the refusal of
// a stopped installation, which is the same, included; and neither does a refusal past the rate,
// which would hide the reason of those before it.
func TestHandshakeRefusalNamesItsInstallation(t *testing.T) {
	for _, c := range []struct {
		name      string
		bootstrap string
		peer      netip.Addr
		setup     func(f *fixture)
		status    int
		code      addonauth.Code
		names     string
	}{
		{"suspended", bootstrap, addonAddr, func(f *fixture) {
			f.grant(func(g *v3auth.GrantRecord) { g.State, g.Reason = v3auth.GrantSuspended, v3auth.SuspendRevoked })
		}, http.StatusForbidden, addonauth.CodeGrantSuspended, testIID},
		{"another build", bootstrap, addonAddr, func(f *fixture) {
			f.grant(func(g *v3auth.GrantRecord) { g.Digest = "sha256:cccc" })
		}, http.StatusForbidden, addonauth.CodeGrantDigest, testIID},
		{"a past epoch", bootstrap, addonAddr, func(f *fixture) {
			f.installs.Update(testIID, func(i *v3auth.Install) { i.Epoch++ })
		}, http.StatusConflict, addonauth.CodeEpochStale, testIID},
		{"no grant", bootstrap, addonAddr, func(f *fixture) {
			f.installs.Update(testIID, func(i *v3auth.Install) { i.Grant = nil })
		}, http.StatusForbidden, addonauth.CodeNotApproved, testIID},
		{"stopped", bootstrap, addonAddr, func(f *fixture) {
			f.installs.Update(testIID, func(i *v3auth.Install) { i.State = v3auth.InstallStopped })
		}, http.StatusUnauthorized, addonauth.CodeBootstrapInvalid, ""},
		{"a stranger's address", bootstrap, strangerAddr, nil, http.StatusUnauthorized, addonauth.CodeBootstrapInvalid, ""},
		{"no bootstrap of anybody", secret(v3auth.BootstrapPrefix, 'C'), addonAddr, nil, http.StatusUnauthorized, addonauth.CodeBootstrapInvalid, ""},
		{"no bootstrap at all", "", addonAddr, nil, http.StatusUnauthorized, addonauth.CodeBootstrapInvalid, ""},
		{"past the rate", bootstrap, addonAddr, func(f *fixture) { f.limiter.Deny(time.Minute) },
			http.StatusTooManyRequests, addonauth.CodeRateLimited, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			if c.setup != nil {
				c.setup(f)
			}
			_, err := f.svc.Exchange(context.Background(), c.bootstrap, c.peer)
			v3authtest.WantRefusal(t, err, c.status, c.code)
			if got := refusedOf(err); got != c.names {
				t.Errorf("the refusal names %q, want %q", got, c.names)
			}
		})
	}
}

// A suspension that commits between the checks and the transaction of the handshake refuses it
// there, and that refusal names the installation as well.
func TestHandshakeRefusedInItsTransactionNamesTheInstallation(t *testing.T) {
	f := newFixture(t)
	svc := v3auth.NewTokens(f.installs, suspendsFirst{f}, f.tokens, f.interactions, f.limiter, func() time.Time { return f.now })
	_, err := svc.Exchange(context.Background(), bootstrap, addonAddr)
	v3authtest.WantSuspended(t, err, v3auth.SuspendAdmin)
	if got := refusedOf(err); got != testIID {
		t.Errorf("the refusal names %q", got)
	}
}

// suspendsFirst is the grant's side of a handshake with a suspension committed just before it.
type suspendsFirst struct{ f *fixture }

func (s suspendsFirst) Exchange(ctx context.Context, q *db.Queries, inst v3auth.Install, now time.Time) (v3auth.Install, error) {
	s.f.grant(func(g *v3auth.GrantRecord) { g.State, g.Reason = v3auth.GrantSuspended, v3auth.SuspendAdmin })
	return s.f.installs.Exchange(ctx, q, inst, now)
}

// A handshake its own words rule out is refused with their code to the installation alone, and it
// counts among its sessions: a stranger learns nothing, and one that asks in a loop is held back.
func TestRefuseAnswersTheInstallationAlone(t *testing.T) {
	f := newFixture(t)
	refuse := func(bootstrap string, peer netip.Addr) error {
		return f.svc.Refuse(context.Background(), bootstrap, peer, addonauth.CodeAPIUnsupported)
	}
	err := refuse(bootstrap, addonAddr)
	v3authtest.WantRefusal(t, err, http.StatusUpgradeRequired, addonauth.CodeAPIUnsupported)
	if got := refusedOf(err); got != testIID {
		t.Errorf("the refusal names %q", got)
	}
	err = refuse(bootstrap, strangerAddr)
	v3authtest.WantRefusal(t, err, http.StatusUnauthorized, addonauth.CodeBootstrapInvalid)
	if got := refusedOf(err); got != "" {
		t.Errorf("the refusal of a stranger names %q", got)
	}
	f.limiter.Deny(time.Minute)
	v3authtest.WantRefusal(t, refuse(bootstrap, addonAddr), http.StatusTooManyRequests, addonauth.CodeRateLimited)
}
