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
	"mikan/internal/panel/store/db"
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
	f.svc = v3auth.NewTokens(f.installs, f.installs, f.tokens, f.interactions, f.limiter, func() time.Time { return f.now })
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

// handshakes are what the observer of a test was told: the installation of each handshake.
type handshakes struct{ told []v3auth.Install }

func (h *handshakes) Handshaken(inst v3auth.Install) { h.told = append(h.told, inst) }

// refusingTokens is a store whose transaction does not commit: the handshake in it was made for
// nothing.
type refusingTokens struct{ *v3authtest.Tokens }

func (r refusingTokens) IssueAccess(_ context.Context, _ v3auth.AccessRecord, _ int, within func(*db.Queries) error) error {
	return errors.Join(within(nil), errors.New("the database went away at the commit"))
}

// The observer, which tells the host that the build it started is up (§11.5), hears of a handshake
// once it has committed, with the installation as the session's principal sees it; a refusal, before
// the transaction or in it, and a commit that failed are no handshakes.
func TestObserverHearsOfCommittedHandshakes(t *testing.T) {
	f := newFixture(t)
	f.installs.Update(testIID, func(inst *v3auth.Install) {
		inst.RunningManifestSHA256 = "bbbb"
		inst.Next = &v3auth.GrantRecord{Slot: v3auth.SlotNext, Rev: 5, State: v3auth.GrantActive, Digest: testDigest, ManifestSHA256: "bbbb"}
	})
	observer := &handshakes{}
	f.svc.ObserveHandshakes(observer)
	f.session(t)
	if len(observer.told) != 1 {
		t.Fatalf("told of %d handshakes, want 1", len(observer.told))
	}
	if inst := observer.told[0]; inst.IID != testIID || inst.Epoch != testEpoch || inst.Grant == nil || inst.Grant.Rev != 6 || inst.Next != nil {
		t.Errorf("told of %+v", inst)
	}

	if _, err := f.svc.Exchange(context.Background(), bootstrap, strangerAddr); err == nil {
		t.Fatal("a stranger got a session")
	}
	f.grant(func(g *v3auth.GrantRecord) { g.State, g.Reason = v3auth.GrantSuspended, v3auth.SuspendRevoked })
	if _, err := f.svc.Exchange(context.Background(), bootstrap, addonAddr); err == nil {
		t.Fatal("a suspended installation got a session")
	}
	f.grant(func(g *v3auth.GrantRecord) { g.State, g.Reason = v3auth.GrantActive, "" })
	failing := v3auth.NewTokens(f.installs, f.installs, refusingTokens{f.tokens}, f.interactions, f.limiter, func() time.Time { return f.now })
	failing.ObserveHandshakes(observer)
	if _, err := failing.Exchange(context.Background(), bootstrap, addonAddr); err == nil {
		t.Fatal("a session of a transaction that did not commit")
	}
	if len(observer.told) != 1 {
		t.Errorf("told of %d handshakes, want the committed one alone", len(observer.told))
	}
}

// The principal is in developer mode while the mode its grant was approved in lasts (§2.8):
// up to dev_until, by the session, the token and the bot's token alike, and never for a grant
// approved outside the mode. Developer mode opens the scopes ov of a local installation
// (addonauth.Decide); from dev_until on the grant refuses (TestDevModeOverRefuses).
func TestPrincipalIsInDevModeUntilDevUntil(t *testing.T) {
	for _, c := range []struct {
		name  string
		until func(now time.Time) time.Time
		want  bool
	}{
		{"an hour left", func(now time.Time) time.Time { return now.Add(time.Hour) }, true},
		{"a second left", func(now time.Time) time.Time { return now.Add(time.Second) }, true},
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

// A grant approved in developer mode holds scopes of the mode, so it ends with the mode
// (§2.8): from dev_until on the session, the token and the bot's token are refused as
// suspended for dev_mode, before the panel writes the suspension, and not a second earlier.
func TestDevModeOverRefuses(t *testing.T) {
	for _, c := range []struct {
		name  string
		until func(now time.Time) time.Time
	}{
		{"it ends now", func(now time.Time) time.Time { return now }},
		{"it ended a second ago", func(now time.Time) time.Time { return now.Add(-time.Second) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			f.grant(func(g *v3auth.GrantRecord) {
				g.DevUntil = c.until(f.now)
				g.Permissions = addonauth.Grant{"bot:holder": {}}
			})
			_, err := f.svc.Exchange(context.Background(), bootstrap, addonAddr)
			v3authtest.WantSuspended(t, err, v3auth.SuspendDevMode)
			_, err = f.svc.AuthenticateBot(context.Background(), botToken, addonAddr)
			v3authtest.WantSuspended(t, err, v3auth.SuspendDevMode)
		})
	}
}

// A token issued in developer mode does not outlive it: each request reads the grant anew.
func TestDevModeEndsUnderALiveToken(t *testing.T) {
	f := newFixture(t)
	f.grant(func(g *v3auth.GrantRecord) { g.DevUntil = f.now.Add(time.Minute) })
	s := f.session(t)
	if !s.Principal.DevMode {
		t.Fatal("no developer mode a minute before its end")
	}
	f.now = f.now.Add(time.Minute - time.Second)
	if p, err := f.svc.Authenticate(context.Background(), s.Token, addonAddr); err != nil || !p.DevMode {
		t.Fatalf("a second before dev_until: %+v, %v", p, err)
	}
	f.now = f.now.Add(time.Second)
	v3authtest.WantSuspended(t, f.authenticate(s.Token), v3auth.SuspendDevMode)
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
			f.grant(func(g *v3auth.GrantRecord) { g.State, g.Reason = v3auth.GrantSuspended, v3auth.SuspendAdmin })
		}, 403, addonauth.CodeGrantSuspended},
		{"a grant for another build", bootstrap, addonAddr, func(f *fixture) {
			f.grant(func(g *v3auth.GrantRecord) { g.Digest = "sha256:bbbb" })
		}, 403, addonauth.CodeGrantDigest},
		{"an update for another build", bootstrap, addonAddr, func(f *fixture) {
			f.installs.Update(testIID, func(i *v3auth.Install) {
				i.Next = &v3auth.GrantRecord{State: v3auth.GrantActive, Digest: "sha256:bbbb"}
			})
			f.grant(func(g *v3auth.GrantRecord) { g.Digest = "sha256:cccc" })
		}, 403, addonauth.CodeGrantDigest},
		{"the admin stopped it", bootstrap, addonAddr, func(f *fixture) {
			f.installs.Update(testIID, func(i *v3auth.Install) { i.State = v3auth.InstallStopped })
		}, 401, addonauth.CodeBootstrapInvalid},
		{"the host stopped it", bootstrap, addonAddr, func(f *fixture) {
			f.installs.Update(testIID, func(i *v3auth.Install) { i.State = v3auth.InstallCrashloop })
		}, 401, addonauth.CodeBootstrapInvalid},
		{"removed", bootstrap, addonAddr, func(f *fixture) {
			f.installs.Update(testIID, func(i *v3auth.Install) { i.State = v3auth.InstallRemoved })
		}, 401, addonauth.CodeBootstrapInvalid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			if tt.setup != nil {
				tt.setup(f)
			}
			_, err := f.svc.Exchange(context.Background(), tt.bootstrap, tt.peer)
			v3authtest.WantRefusal(t, err, tt.status, tt.code)
		})
	}
}

// A suspended grant names why in errors[0].value, the handshake and every request alike
// (§4.9, §12.2), the slot of an update as well.
func TestSuspensionNamesItsReason(t *testing.T) {
	for _, reason := range []v3auth.SuspendReason{v3auth.SuspendAdmin, v3auth.SuspendEmergencyStop, v3auth.SuspendRevoked,
		v3auth.SuspendKeyRevoked, v3auth.SuspendOutdated, v3auth.SuspendDevMode} {
		t.Run(string(reason), func(t *testing.T) {
			f := newFixture(t)
			s := f.session(t)
			f.grant(func(g *v3auth.GrantRecord) { g.State, g.Reason = v3auth.GrantSuspended, reason })
			_, err := f.svc.Exchange(context.Background(), bootstrap, addonAddr)
			v3authtest.WantSuspended(t, err, reason)
			v3authtest.WantSuspended(t, f.authenticate(s.Token), reason)
		})
	}
	f := newFixture(t)
	f.installs.Update(testIID, func(i *v3auth.Install) {
		i.Next = &v3auth.GrantRecord{Slot: v3auth.SlotNext, State: v3auth.GrantSuspended, Reason: v3auth.SuspendRevoked, Digest: testDigest}
	})
	_, err := f.svc.Exchange(context.Background(), bootstrap, addonAddr)
	v3authtest.WantSuspended(t, err, v3auth.SuspendRevoked)
}

// The handshake of an update's build makes its grant current (§11.5) with a rev past both
// slots': the session's principal acts by it, and the installation that installed runs.
func TestExchangeMakesTheUpdateCurrent(t *testing.T) {
	f := newFixture(t)
	f.installs.Update(testIID, func(i *v3auth.Install) {
		i.State = v3auth.InstallInstalling
		i.Next = &v3auth.GrantRecord{Slot: v3auth.SlotNext, Rev: 4, State: v3auth.GrantActive, Digest: testDigest,
			Permissions: addonauth.Grant{"users:write": {}}, ApprovedEpoch: testEpoch - 1}
	})
	s := f.session(t)
	if s.Principal.GrantRev != 5 || len(s.Principal.Grant) != 1 {
		t.Fatalf("the session acts by %+v", s.Principal)
	}
	inst, err := f.installs.InstallByIID(context.Background(), testIID)
	if err != nil || inst.Next != nil || inst.Grant.Slot != v3auth.SlotCurrent || inst.Grant.Rev != 5 || inst.State != v3auth.InstallRunning {
		t.Fatalf("after the handshake %+v, %v", inst, err)
	}
}

// An update of the very image that runs is that build only in an epoch past the one it was
// approved in (§11.5): the process before renews its token by the grant it had, until the host
// starts the image anew.
func TestExchangeOfTheSameImageWaitsForANewEpoch(t *testing.T) {
	f := newFixture(t)
	f.installs.Update(testIID, func(i *v3auth.Install) {
		i.Grant.Slot = v3auth.SlotCurrent
		i.Next = &v3auth.GrantRecord{Slot: v3auth.SlotNext, Rev: 4, State: v3auth.GrantActive, Digest: testDigest,
			Permissions: addonauth.Grant{"users:write": {}}, ApprovedEpoch: testEpoch}
	})
	if s := f.session(t); s.Principal.GrantRev != 3 {
		t.Fatalf("the process before took the update: %+v", s.Principal)
	}
	f.installs.Update(testIID, func(i *v3auth.Install) { i.Epoch++ })
	f.installs.SetBootstrap(bootstrap, testIID, testEpoch+1)
	if s := f.session(t); s.Principal.GrantRev != 5 {
		t.Fatalf("the image started anew acts by %+v", s.Principal)
	}
}

// The host may hold an installation stopped before the panel's database says so: mikan addon stop
// on the server, or five restarts (§4.9, §12.4). No credential of it opens anything then: an
// external process goes on running, as the host has no container of it to stop. The handshake goes
// by the grant first, so a suspension is told with its reason.
func TestStoppedByTheHostOpensNothing(t *testing.T) {
	f := newFixture(t)
	f.grant(func(g *v3auth.GrantRecord) { g.Permissions = addonauth.Grant{"bot:holder": {}} })
	s := f.session(t)
	f.installs.Update(testIID, func(i *v3auth.Install) { i.StoppedByHost = true })
	v3authtest.WantRefusal(t, f.authenticate(s.Token), http.StatusUnauthorized, addonauth.CodeUnauthorized)
	_, err := f.svc.AuthenticateBot(context.Background(), botToken, addonAddr)
	v3authtest.WantRefusal(t, err, http.StatusUnauthorized, addonauth.CodeUnauthorized)
	_, err = f.svc.Exchange(context.Background(), bootstrap, addonAddr)
	v3authtest.WantRefusal(t, err, http.StatusUnauthorized, addonauth.CodeBootstrapInvalid)

	f.grant(func(g *v3auth.GrantRecord) { g.State, g.Reason = v3auth.GrantSuspended, v3auth.SuspendEmergencyStop })
	_, err = f.svc.Exchange(context.Background(), bootstrap, addonAddr)
	v3authtest.WantSuspended(t, err, v3auth.SuspendEmergencyStop)
}

// The handshake goes on by what the host said when the installation was found, the manifest it runs
// and the mark of a stop included: the transaction reads the database anew, not the host.
func TestExchangeKeepsTheHostsPart(t *testing.T) {
	read := v3auth.Install{IID: testIID, Epoch: 7, RunningDigest: testDigest, RunningManifestSHA256: "m", Addr: addonAddr, StoppedByHost: true, CredentialEpoch: 6}
	fresh := v3auth.Install{IID: testIID, Version: "1.5.0", State: v3auth.InstallStopped, Epoch: 1, RunningDigest: "sha256:zz", ManifestSHA256: "own"}
	want := v3auth.Install{IID: testIID, Version: "1.5.0", State: v3auth.InstallStopped, ManifestSHA256: "own",
		Epoch: 7, RunningDigest: testDigest, RunningManifestSHA256: "m", Addr: addonAddr, StoppedByHost: true, CredentialEpoch: 6}
	if got := fresh.WithHostPart(read); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestExchangeIsRateLimited(t *testing.T) {
	f := newFixture(t)
	f.limiter.Deny(1500 * time.Millisecond)
	_, err := f.svc.Exchange(context.Background(), bootstrap, addonAddr)
	v3authtest.WantRefusal(t, err, http.StatusTooManyRequests, addonauth.CodeRateLimited)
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
		// A token that outlived the stop, issued as the stop committed, opens nothing.
		{"the admin stopped it", addonAddr, func(f *fixture) {
			f.installs.Update(testIID, func(i *v3auth.Install) { i.State = v3auth.InstallStopped })
		}, 401, addonauth.CodeUnauthorized},
		{"removed", addonAddr, func(f *fixture) {
			f.installs.Update(testIID, func(i *v3auth.Install) { i.State = v3auth.InstallRemoved })
		}, 401, addonauth.CodeUnauthorized},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			s := f.session(t)
			if tt.change != nil {
				tt.change(f)
			}
			_, err := f.svc.Authenticate(context.Background(), s.Token, tt.peer)
			v3authtest.WantRefusal(t, err, tt.status, tt.code)
		})
	}
}

func TestAuthenticateRefusesWhatWasNeverIssued(t *testing.T) {
	f := newFixture(t)
	f.session(t)
	for _, token := range []string{"", "mat_", secret(v3auth.AccessPrefix, 'Q'), bootstrap, secret(v3auth.AccessPrefix, '*'),
		secret(v3auth.AccessPrefix, 'Q') + "Q", "mk_" + strings.Repeat("Q", v3auth.TokenChars)} {
		v3authtest.WantRefusal(t, f.authenticate(token), 401, addonauth.CodeUnauthorized)
	}
}

// A new mat_ pushes out the oldest past two per installation and epoch (§4.6).
func TestThirdTokenPushesOutTheFirst(t *testing.T) {
	f := newFixture(t)
	first := f.session(t)
	second := f.session(t)
	third := f.session(t)
	v3authtest.WantRefusal(t, f.authenticate(first.Token), 401, addonauth.CodeUnauthorized)
	for _, s := range []v3auth.Session{second, third} {
		if err := f.authenticate(s.Token); err != nil {
			t.Errorf("a live token is refused: %v", err)
		}
	}
}

// A failing store is the panel's error, never a refusal that would tell the addon to give up.
func TestStoreFailureIsNoRefusal(t *testing.T) {
	broken := errors.New("connection refused")
	svc := v3auth.NewTokens(failingInstalls{broken}, v3authtest.NewInstalls(), v3authtest.NewTokens(), v3authtest.NewInteractions(), &v3authtest.Limiter{}, time.Now)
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

func (s failingInstalls) BootstrapOwner(string) (string, netip.Addr, bool) {
	return testIID, addonAddr, true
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
		v3authtest.WantRefusal(t, err, 403, addonauth.CodeInteractionRequired)
	}
	_, err = f.svc.Interaction(context.Background(), p, expired)
	v3authtest.WantRefusal(t, err, 403, addonauth.CodeInteractionExpired)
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
		v3authtest.WantRefusal(t, err, 401, addonauth.CodeUnauthorized)
	}
	_, err = f.svc.AuthenticateBot(context.Background(), botToken, strangerAddr)
	v3authtest.WantRefusal(t, err, 401, addonauth.CodeUnauthorized)
}

// The bot token goes by the grant the handshake of its epoch takes (§11.5): an update of the very
// image that runs is that build in an epoch past the one it was approved in, so the token of such
// an epoch acts by the update's grant before any handshake, and the process before by its own.
func TestAuthenticateBotGoesByTheBuildOfItsEpoch(t *testing.T) {
	f := newFixture(t)
	f.grant(func(g *v3auth.GrantRecord) {
		g.Slot, g.Permissions = v3auth.SlotCurrent, addonauth.Grant{"bot:holder": {}}
	})
	update := func(approvedEpoch int64) {
		f.installs.Update(testIID, func(i *v3auth.Install) {
			i.Next = &v3auth.GrantRecord{Slot: v3auth.SlotNext, Rev: 4, State: v3auth.GrantActive, Digest: testDigest,
				Permissions: addonauth.Grant{"users:read": {}}, ApprovedEpoch: approvedEpoch}
		})
	}
	update(testEpoch - 1)
	_, err := f.svc.AuthenticateBot(context.Background(), botToken, addonAddr)
	v3authtest.WantRefusal(t, err, http.StatusForbidden, addonauth.CodeScopeDenied)
	update(testEpoch)
	if p, err := f.svc.AuthenticateBot(context.Background(), botToken, addonAddr); err != nil || p.GrantRev != 3 {
		t.Fatalf("the process before acts by %+v, %v", p, err)
	}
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
		{"stopped", func(f *fixture) {
			f.grant(func(g *v3auth.GrantRecord) { g.Permissions = addonauth.Grant{"bot:holder": {}} })
			f.installs.Update(testIID, func(i *v3auth.Install) { i.State = v3auth.InstallStopped })
		}, 401, addonauth.CodeUnauthorized},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			tt.change(f)
			_, err := f.svc.AuthenticateBot(context.Background(), botToken, addonAddr)
			v3authtest.WantRefusal(t, err, tt.status, tt.code)
		})
	}
}
