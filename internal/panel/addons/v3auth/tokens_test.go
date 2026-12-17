package v3auth_test

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3authtest"
)

const (
	testIID    = "referrals"
	testDigest = "sha256:aaaa"
	testEpoch  = 7
)

var (
	addonAddr    = netip.MustParseAddr("172.30.0.5")
	strangerAddr = netip.MustParseAddr("172.30.0.9")
	bootstrap    = secret(v3auth.BootstrapPrefix, 'B')
	botToken     = "123456" + secret(v3auth.BotTokenMarker, 'T')
)

// secret is prefix and TokenChars characters of c: a well-formed credential nobody issued.
// The last one is A, as the two bits past the 256 of a token are zero.
func secret(prefix string, c byte) string {
	return prefix + strings.Repeat(string(c), v3auth.TokenChars-1) + "A"
}

type fixture struct {
	installs     *v3authtest.Installs
	tokens       *v3authtest.Tokens
	interactions *v3authtest.Interactions
	limiter      *v3authtest.Limiter
	now          time.Time
	svc          *v3auth.Tokens
}

// newFixture is one installation running at addonAddr with an active grant for its build,
// its bootstrap and bot token of the current epoch.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{installs: v3authtest.NewInstalls(), tokens: v3authtest.NewTokens(), interactions: v3authtest.NewInteractions(),
		limiter: &v3authtest.Limiter{}, now: time.Unix(1_800_000_000, 0)}
	f.svc = v3auth.NewTokens(f.installs, f.tokens, f.interactions, f.limiter, func() time.Time { return f.now })
	f.installs.Put(v3auth.Install{IID: testIID, Ref: "acme/referrals", Version: "1.4.0", Tier: "community",
		Epoch: testEpoch, RunningDigest: testDigest, Addr: addonAddr, Grant: &v3auth.GrantRecord{Rev: 3, State: v3auth.GrantActive,
			Digest: testDigest, Permissions: addonauth.Grant{"users:read": {}}, ContactsWindowDays: 30, ApprovedBy: 1}})
	f.installs.SetBootstrap(bootstrap, testIID, testEpoch)
	f.installs.SetBotToken(botToken, testIID, testEpoch)
	return f
}

func (f *fixture) session(t *testing.T) v3auth.Session {
	t.Helper()
	s, err := f.svc.Exchange(context.Background(), bootstrap, addonAddr)
	if err != nil {
		t.Fatalf("exchange: %v", err)
	}
	return s
}

func (f *fixture) authenticate(token string) error {
	_, err := f.svc.Authenticate(context.Background(), token, addonAddr)
	return err
}

func (f *fixture) grant(change func(*v3auth.GrantRecord)) {
	f.installs.Update(testIID, func(inst *v3auth.Install) {
		g := *inst.Grant
		change(&g)
		inst.Grant = &g
	})
}

// wantProblem fails unless err is the refusal code with its status.
func wantProblem(t *testing.T, err error, status int, code addonauth.Code) {
	t.Helper()
	var p *v3auth.Problem
	if !errors.As(err, &p) {
		t.Fatalf("got %v, want the refusal %s", err, code)
	}
	if p.Status != status || p.Detail != string(code) {
		t.Fatalf("got %d %s, want %d %s", p.Status, p.Detail, status, code)
	}
}

func TestExchangeIssuesATokenOfTheInstallation(t *testing.T) {
	f := newFixture(t)
	s := f.session(t)
	if !strings.HasPrefix(s.Token, v3auth.AccessPrefix) || len(s.Token) != len(v3auth.AccessPrefix)+v3auth.TokenChars {
		t.Errorf("token %q is not mat_ and %d characters", s.Token, v3auth.TokenChars)
	}
	if want := f.now.Add(v3auth.AccessTTL); !s.ExpiresAt.Equal(want) {
		t.Errorf("expires at %v, want %v", s.ExpiresAt, want)
	}
	p, err := f.svc.Authenticate(context.Background(), s.Token, addonAddr)
	if err != nil {
		t.Fatal(err)
	}
	if p.IID != testIID || p.Epoch != testEpoch || p.Digest != testDigest || p.GrantRev != 3 || p.Via != v3auth.CredentialAccess ||
		p.ContactsWindow != 30*24*time.Hour || p.OwnerAdminID != 1 {
		t.Errorf("principal %+v", p)
	}
	if again := f.session(t); again.Token == s.Token {
		t.Error("two sessions got the same token")
	}
}

// The principal is in developer mode while the mode its grant was approved in lasts (§2.8):
// up to dev_until and not from it on, by the session, the token and the bot's token alike, and
// never for a grant approved outside the mode. Developer mode opens the scopes ov of a local
// installation (addonauth.Decide).
func TestPrincipalIsInDevModeUntilDevUntil(t *testing.T) {
	for _, c := range []struct {
		name  string
		until func(now time.Time) time.Time
		want  bool
	}{
		{"an hour left", func(now time.Time) time.Time { return now.Add(time.Hour) }, true},
		{"a second left", func(now time.Time) time.Time { return now.Add(time.Second) }, true},
		{"it ends now", func(now time.Time) time.Time { return now }, false},
		{"it ended a second ago", func(now time.Time) time.Time { return now.Add(-time.Second) }, false},
		{"approved outside the mode", func(time.Time) time.Time { return time.Time{} }, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			f.grant(func(g *v3auth.GrantRecord) {
				g.DevUntil = c.until(f.now)
				g.Permissions = addonauth.Grant{"bot:holder": {}}
			})
			s := f.session(t)
			p, err := f.svc.Authenticate(context.Background(), s.Token, addonAddr)
			if err != nil {
				t.Fatal(err)
			}
			bot, err := f.svc.AuthenticateBot(context.Background(), botToken, addonAddr)
			if err != nil {
				t.Fatal(err)
			}
			if s.Principal.DevMode != c.want || p.DevMode != c.want || bot.DevMode != c.want {
				t.Errorf("developer mode of the session %t, the token %t, the bot %t; want %t", s.Principal.DevMode, p.DevMode, bot.DevMode, c.want)
			}
		})
	}
}

// A token issued in developer mode does not carry it past dev_until: each request reads the
// grant anew.
func TestDevModeEndsUnderALiveToken(t *testing.T) {
	f := newFixture(t)
	f.grant(func(g *v3auth.GrantRecord) { g.DevUntil = f.now.Add(time.Minute) })
	s := f.session(t)
	if !s.Principal.DevMode {
		t.Fatal("no developer mode a minute before its end")
	}
	f.now = f.now.Add(time.Minute)
	p, err := f.svc.Authenticate(context.Background(), s.Token, addonAddr)
	if err != nil {
		t.Fatal(err)
	}
	if p.DevMode {
		t.Error("developer mode past dev_until by a token issued before it")
	}
}

// An IPv4 peer of a dual-stack socket comes as ::ffff:a.b.c.d: it is the same address.
func TestTokensTakeAMappedPeer(t *testing.T) {
	f := newFixture(t)
	mapped := netip.AddrFrom16(addonAddr.As16())
	s, err := f.svc.Exchange(context.Background(), bootstrap, mapped)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Authenticate(context.Background(), s.Token, mapped); err != nil {
		t.Fatal(err)
	}
}

func TestExchangeRefusals(t *testing.T) {
	tests := []struct {
		name      string
		bootstrap string
		peer      netip.Addr
		setup     func(*fixture)
		status    int
		code      addonauth.Code
	}{
		{"malformed", "mab_short", addonAddr, nil, 401, addonauth.CodeBootstrapInvalid},
		{"an access token instead", secret(v3auth.AccessPrefix, 'B'), addonAddr, nil, 401, addonauth.CodeBootstrapInvalid},
		{"unknown", secret(v3auth.BootstrapPrefix, 'X'), addonAddr, nil, 401, addonauth.CodeBootstrapInvalid},
		{"another address", bootstrap, strangerAddr, nil, 401, addonauth.CodeBootstrapInvalid},
		{"no address", bootstrap, netip.Addr{}, nil, 401, addonauth.CodeBootstrapInvalid},
		{"a past epoch", bootstrap, addonAddr, func(f *fixture) {
			f.installs.Update(testIID, func(i *v3auth.Install) { i.Epoch++ })
		}, 409, addonauth.CodeEpochStale},
		{"no grant", bootstrap, addonAddr, func(f *fixture) {
			f.installs.Update(testIID, func(i *v3auth.Install) { i.Grant = nil })
		}, 403, addonauth.CodeNotApproved},
		{"suspended", bootstrap, addonAddr, func(f *fixture) {
			f.grant(func(g *v3auth.GrantRecord) { g.State = v3auth.GrantSuspended })
		}, 403, addonauth.CodeGrantSuspended},
		{"a grant for another build", bootstrap, addonAddr, func(f *fixture) {
			f.grant(func(g *v3auth.GrantRecord) { g.Digest = "sha256:bbbb" })
		}, 403, addonauth.CodeGrantDigest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			if tt.setup != nil {
				tt.setup(f)
			}
			_, err := f.svc.Exchange(context.Background(), tt.bootstrap, tt.peer)
			wantProblem(t, err, tt.status, tt.code)
		})
	}
}

func TestExchangeIsRateLimited(t *testing.T) {
	f := newFixture(t)
	f.limiter.Deny(1500 * time.Millisecond)
	_, err := f.svc.Exchange(context.Background(), bootstrap, addonAddr)
	wantProblem(t, err, http.StatusTooManyRequests, addonauth.CodeRateLimited)
	var he huma.HeadersError
	if !errors.As(err, &he) || he.GetHeaders().Get("Retry-After") != "2" {
		t.Errorf("Retry-After of %v, want 2", err)
	}
}

func TestAuthenticateRefusals(t *testing.T) {
	tests := []struct {
		name   string
		peer   netip.Addr
		change func(*fixture)
		status int
		code   addonauth.Code
	}{
		{"another address", strangerAddr, nil, 401, addonauth.CodeUnauthorized},
		{"expired", addonAddr, func(f *fixture) { f.now = f.now.Add(v3auth.AccessTTL) }, 401, addonauth.CodeTokenExpired},
		{"the installation moved", addonAddr, func(f *fixture) {
			f.installs.Update(testIID, func(i *v3auth.Install) { i.Addr = strangerAddr })
		}, 401, addonauth.CodeUnauthorized},
		{"the installation is gone", addonAddr, func(f *fixture) { f.installs.Delete(testIID) }, 401, addonauth.CodeUnauthorized},
		{"rotated: a new epoch", addonAddr, func(f *fixture) {
			f.installs.Update(testIID, func(i *v3auth.Install) { i.Epoch++ })
		}, 409, addonauth.CodeEpochStale},
		{"another build runs", addonAddr, func(f *fixture) {
			f.installs.Update(testIID, func(i *v3auth.Install) { i.RunningDigest = "sha256:bbbb" })
		}, 409, addonauth.CodeEpochStale},
		{"suspended", addonAddr, func(f *fixture) {
			f.grant(func(g *v3auth.GrantRecord) { g.State = v3auth.GrantSuspended })
		}, 403, addonauth.CodeGrantSuspended},
		{"withdrawn", addonAddr, func(f *fixture) {
			f.installs.Update(testIID, func(i *v3auth.Install) { i.Grant = nil })
		}, 403, addonauth.CodeNotApproved},
		{"a grant for another build", addonAddr, func(f *fixture) {
			f.grant(func(g *v3auth.GrantRecord) { g.Digest = "sha256:bbbb" })
		}, 403, addonauth.CodeGrantDigest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			s := f.session(t)
			if tt.change != nil {
				tt.change(f)
			}
			_, err := f.svc.Authenticate(context.Background(), s.Token, tt.peer)
			wantProblem(t, err, tt.status, tt.code)
		})
	}
}

func TestAuthenticateRefusesWhatWasNeverIssued(t *testing.T) {
	f := newFixture(t)
	f.session(t)
	for _, token := range []string{"", "mat_", secret(v3auth.AccessPrefix, 'Q'), bootstrap, secret(v3auth.AccessPrefix, '*'),
		secret(v3auth.AccessPrefix, 'Q') + "Q", "mk_" + strings.Repeat("Q", v3auth.TokenChars)} {
		wantProblem(t, f.authenticate(token), 401, addonauth.CodeUnauthorized)
	}
}

// A new mat_ pushes out the oldest past two per installation and epoch (§4.6).
func TestThirdTokenPushesOutTheFirst(t *testing.T) {
	f := newFixture(t)
	first := f.session(t)
	second := f.session(t)
	third := f.session(t)
	wantProblem(t, f.authenticate(first.Token), 401, addonauth.CodeUnauthorized)
	for _, s := range []v3auth.Session{second, third} {
		if err := f.authenticate(s.Token); err != nil {
			t.Errorf("a live token is refused: %v", err)
		}
	}
}

// A suspension drops the rows of the tokens: the next request is refused even once the
// grant is active again, and another installation's tokens stay.
func TestSuspensionRevokesTheTokens(t *testing.T) {
	f := newFixture(t)
	a, b := f.session(t), f.session(t)
	other := otherInstallation(t, f)
	f.grant(func(g *v3auth.GrantRecord) { g.State = v3auth.GrantSuspended })
	n, err := f.svc.RevokeInstall(context.Background(), testIID)
	if err != nil || n != 2 {
		t.Fatalf("revoked %d, %v; want 2", n, err)
	}
	f.grant(func(g *v3auth.GrantRecord) { g.State = v3auth.GrantActive })
	for _, s := range []v3auth.Session{a, b} {
		wantProblem(t, f.authenticate(s.Token), 401, addonauth.CodeUnauthorized)
	}
	if _, err := f.svc.Authenticate(context.Background(), other.Token, otherAddr); err != nil {
		t.Errorf("another installation's token is refused: %v", err)
	}
}

var otherAddr = netip.MustParseAddr("172.30.0.6")

// otherInstallation adds a second installation with an active grant and opens its session.
func otherInstallation(t *testing.T, f *fixture) v3auth.Session {
	t.Helper()
	const iid, digest = "shop", "sha256:cccc"
	f.installs.Put(v3auth.Install{IID: iid, Epoch: 1, RunningDigest: digest, Addr: otherAddr,
		Grant: &v3auth.GrantRecord{State: v3auth.GrantActive, Digest: digest}})
	token := secret(v3auth.BootstrapPrefix, 'O')
	f.installs.SetBootstrap(token, iid, 1)
	s, err := f.svc.Exchange(context.Background(), token, otherAddr)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// A failing store is the panel's error, never a refusal that would tell the addon to give up.
func TestStoreFailureIsNoRefusal(t *testing.T) {
	broken := errors.New("connection refused")
	svc := v3auth.NewTokens(failingInstalls{broken}, v3authtest.NewTokens(), v3authtest.NewInteractions(), &v3authtest.Limiter{}, time.Now)
	_, err := svc.Exchange(context.Background(), bootstrap, addonAddr)
	var p *v3auth.Problem
	if !errors.Is(err, broken) || errors.As(err, &p) {
		t.Errorf("got %v, want the store's error", err)
	}
}

type failingInstalls struct{ err error }

func (s failingInstalls) InstallByIID(context.Context, string) (v3auth.Install, error) {
	return v3auth.Install{}, s.err
}

func (s failingInstalls) InstallByBootstrap(context.Context, string) (v3auth.Install, error) {
	return v3auth.Install{}, s.err
}

func (s failingInstalls) InstallByBotToken(context.Context, string) (v3auth.Install, error) {
	return v3auth.Install{}, s.err
}

func TestInteraction(t *testing.T) {
	f := newFixture(t)
	p, err := f.svc.Authenticate(context.Background(), f.session(t).Token, addonAddr)
	if err != nil {
		t.Fatal(err)
	}
	mine, theirs, expired := secret(v3auth.InteractionPrefix, 'M'), secret(v3auth.InteractionPrefix, 'T'), secret(v3auth.InteractionPrefix, 'E')
	f.interactions.Put(mine, v3auth.Interaction{IID: testIID, Account: "acc_1", TgID: 42, ExpiresAt: f.now.Add(time.Minute)})
	f.interactions.Put(theirs, v3auth.Interaction{IID: "shop", Account: "acc_2", TgID: 43, ExpiresAt: f.now.Add(time.Minute)})
	f.interactions.Put(expired, v3auth.Interaction{IID: testIID, Account: "acc_3", TgID: 44, ExpiresAt: f.now})
	it, err := f.svc.Interaction(context.Background(), p, mine)
	if err != nil || it.TgID != 42 {
		t.Fatalf("got %+v, %v", it, err)
	}
	for _, token := range []string{"", "itx_short", theirs, secret(v3auth.InteractionPrefix, 'U')} {
		_, err := f.svc.Interaction(context.Background(), p, token)
		wantProblem(t, err, 403, addonauth.CodeInteractionRequired)
	}
	_, err = f.svc.Interaction(context.Background(), p, expired)
	wantProblem(t, err, 403, addonauth.CodeInteractionExpired)
}

func TestAuthenticateBot(t *testing.T) {
	f := newFixture(t)
	f.grant(func(g *v3auth.GrantRecord) { g.Permissions = addonauth.Grant{"bot:holder": {}} })
	p, err := f.svc.AuthenticateBot(context.Background(), botToken, addonAddr)
	if err != nil || p.Via != v3auth.CredentialBot {
		t.Fatalf("got %+v, %v", p, err)
	}
	for _, token := range []string{secret(v3auth.BotTokenMarker, 'T'), "12a" + secret(v3auth.BotTokenMarker, 'T'), "1" + secret(v3auth.BotTokenMarker, 'U'), bootstrap} {
		_, err := f.svc.AuthenticateBot(context.Background(), token, addonAddr)
		wantProblem(t, err, 401, addonauth.CodeUnauthorized)
	}
	_, err = f.svc.AuthenticateBot(context.Background(), botToken, strangerAddr)
	wantProblem(t, err, 401, addonauth.CodeUnauthorized)
}

func TestAuthenticateBotRefusals(t *testing.T) {
	tests := []struct {
		name   string
		change func(*fixture)
		status int
		code   addonauth.Code
	}{
		{"no bot:holder", func(*fixture) {}, 403, addonauth.CodeScopeDenied},
		{"a past epoch", func(f *fixture) { f.installs.Update(testIID, func(i *v3auth.Install) { i.Epoch++ }) }, 409, addonauth.CodeEpochStale},
		{"suspended", func(f *fixture) {
			f.grant(func(g *v3auth.GrantRecord) {
				g.State = v3auth.GrantSuspended
				g.Permissions = addonauth.Grant{"bot:holder": {}}
			})
		}, 403, addonauth.CodeGrantSuspended},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			tt.change(f)
			_, err := f.svc.AuthenticateBot(context.Background(), botToken, addonAddr)
			wantProblem(t, err, tt.status, tt.code)
		})
	}
}
