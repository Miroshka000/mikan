package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3authtest"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
)

// The addresses of the peers of these tests: a container of its own address, one the host holds
// stopped, one of the bridge the host knows nobody at, and a process of the admin's.
const (
	peerRuns    = "172.30.0.5:40000"
	peerStopped = "172.30.0.6:40000"
	peerNobody  = "172.30.0.9:40000"
	peerLocal   = "127.0.0.1:40000"
)

// countedStores are the stores of the token service, counting the reads of the database they stand
// for. What the host's state in memory answers (BootstrapOwner) is none of them.
type countedStores struct {
	*v3authtest.Installs
	*v3authtest.Tokens
	reads int
}

func (s *countedStores) InstallByIID(ctx context.Context, iid string) (v3auth.Install, error) {
	s.reads++
	return s.Installs.InstallByIID(ctx, iid)
}

func (s *countedStores) InstallByBootstrap(ctx context.Context, hash string) (v3auth.Install, error) {
	s.reads++
	return s.Installs.InstallByBootstrap(ctx, hash)
}

func (s *countedStores) InstallByBotToken(ctx context.Context, hash string) (v3auth.Install, error) {
	s.reads++
	return s.Installs.InstallByBotToken(ctx, hash)
}

func (s *countedStores) AccessByHash(ctx context.Context, hash string) (v3auth.AccessRecord, error) {
	s.reads++
	return s.Tokens.AccessByHash(ctx, hash)
}

func (s *countedStores) IssueAccess(ctx context.Context, rec v3auth.AccessRecord, keep int, within func(*db.Queries) error) error {
	s.reads++
	return s.Tokens.IssueAccess(ctx, rec, keep, within)
}

// peerWorld is the addon listener's branch over a clock that stands still, with the panel's own limiter
// and three installations: runs, stopped and local, each with its bootstrap.
type peerWorld struct {
	*addonWorld
	stores *countedStores
}

func newPeerWorld(t *testing.T) *peerWorld {
	t.Helper()
	w := &peerWorld{stores: &countedStores{Installs: v3authtest.NewInstalls(), Tokens: v3authtest.NewTokens()}}
	now := func() time.Time { return v3Start }
	limiter, host := v3auth.NewLimiter(), v3store.NewHostTable()
	for iid, peer := range map[string]string{"runs": peerRuns, "stopped": peerStopped, "local": peerLocal} {
		addr := netip.MustParseAddrPort(peer).Addr()
		host.Run(iid, v3store.HostRuntime{Epoch: 1, Addr: addr, Stopped: iid == "stopped"}, secure.SHA256Hex(peerBootstrap(iid)), "")
		w.stores.Put(v3auth.Install{IID: iid, Tier: addonauth.TierCommunity, Epoch: 1, RunningDigest: v3Digest, Addr: addr, StoppedByHost: iid == "stopped",
			Grant: &v3auth.GrantRecord{Rev: 1, State: v3auth.GrantActive, Digest: v3Digest,
				Permissions: addonauth.Grant{"users:read": {Objects: []addonauth.Selector{addonauth.SelectorOwn}}}}})
		w.stores.SetBootstrap(peerBootstrap(iid), iid, 1)
	}
	w.addonWorld = newAddonWorld(t)
	w.gate.Peers, w.gate.Limits = host, limiter
	w.gate.Tokens = v3auth.NewTokens(w.stores, w.stores, w.stores, v3authtest.NewInteractions(), limiter, now)
	return w
}

// peerBootstrap is the bootstrap of iid, unlike the others' by its first letter.
func peerBootstrap(iid string) string {
	return v3auth.BootstrapPrefix + strings.Repeat(iid[:1], v3auth.TokenChars-1) + "A"
}

// from is the listener as peer reaches it.
func (w *peerWorld) from(peer string) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		r.RemoteAddr = peer
		w.addon.ServeHTTP(rw, r)
	})
}

func (w *peerWorld) get(peer, token string) addonAnswer {
	return call(w.from(peer), http.MethodGet, "/api/v1/users/7", "", "Authorization", bearerAccess+token)
}

// unread runs do and fails t when it read the database.
func (w *peerWorld) unread(t *testing.T, name string, do func()) {
	t.Helper()
	before := w.stores.reads
	do()
	if n := w.stores.reads - before; n != 0 {
		t.Errorf("%s: %d reads of the database, want none", name, n)
	}
}

// session is the token of iid's handshake, made with the service itself.
func (w *peerWorld) session(t *testing.T, iid, peer string) string {
	t.Helper()
	s, err := w.gate.Tokens.Exchange(context.Background(), peerBootstrap(iid), netip.MustParseAddrPort(peer).Addr())
	if err != nil {
		t.Fatal(err)
	}
	return s.Token
}

// Whoever calls from an address the host knows nobody at is refused with no read of the database,
// whatever he brings, and so is a session token from the address of an installation the host holds
// stopped; the admin's credentials keep the answer of their own (§5.3, §10.1).
func TestAddonPeerIsKnownBeforeTheDatabase(t *testing.T) {
	w := newPeerWorld(t)
	token := w.session(t, "runs", peerRuns)
	for _, tc := range []struct {
		name, peer, authorization string
		status                    int
		code                      string
	}{
		{"an address of the bridge nobody has", peerNobody, bearerAccess + token, http.StatusUnauthorized, "unauthorized"},
		{"an address off the bridge", "198.51.100.7:40000", bearerAccess + token, http.StatusUnauthorized, "unauthorized"},
		{"another loopback address", "127.0.0.2:40000", bearerAccess + token, http.StatusUnauthorized, "unauthorized"},
		{"no address at all", "@", bearerAccess + token, http.StatusUnauthorized, "unauthorized"},
		{"a stopped installation", peerStopped, bearerAccess + token, http.StatusUnauthorized, "unauthorized"},
		{"an admin's key from nobody", peerNobody, bearerAccess + apiKeyPrefix + "x", http.StatusForbidden, "admin_credential_refused"},
		{"an admin's key from an addon", peerRuns, bearerAccess + apiKeyPrefix + "x", http.StatusForbidden, "admin_credential_refused"},
	} {
		w.unread(t, tc.name, func() {
			expect(t, tc.name, call(w.from(tc.peer), http.MethodGet, "/api/v1/users/7", "", "Authorization", tc.authorization), tc.status, tc.code)
		})
	}
	if w.runs != 0 {
		t.Fatalf("a refused request ran the handler %d times", w.runs)
	}
	expect(t, "the installation itself", w.get(peerRuns, token), http.StatusOK, "")
	expect(t, "with another's token", w.get(peerLocal, token), http.StatusUnauthorized, "unauthorized")
}

// The 21st call of a second is refused with no read of the database (§4.6), and a call with a made-up
// token is one of the installation whose address it came from.
func TestAddonRateHoldsBeforeTheDatabase(t *testing.T) {
	made := v3auth.AccessPrefix + strings.Repeat("Q", v3auth.TokenChars-1) + "A"
	rps := v3auth.CallRates().RPS
	for _, iid := range []string{"runs", "local"} {
		w := newPeerWorld(t)
		peer := map[string]string{"runs": peerRuns, "local": peerLocal}[iid]
		token := w.session(t, iid, peer)
		for range rps - 1 {
			expect(t, iid+": a made-up token", w.get(peer, made), http.StatusUnauthorized, "unauthorized")
		}
		expect(t, iid+": the last call of the second", w.get(peer, token), http.StatusOK, "")
		w.unread(t, iid, func() {
			got := w.get(peer, token)
			expect(t, iid+": past the rate", got, http.StatusTooManyRequests, "rate_limited")
			if got.value != "rps" || got.retryAfter == "" {
				t.Errorf("%s: value %q, Retry-After %q", iid, got.value, got.retryAfter)
			}
		})
	}
}

// Each process at 127.0.0.1 keeps a rate of its own within the common one: a second of them does not
// open the first twice as many calls.
func TestAddonLocalRateIsEachInstallations(t *testing.T) {
	w := newPeerWorld(t)
	local := netip.MustParseAddrPort(peerLocal).Addr()
	w.gate.Peers.(*v3store.HostTable).Run("other", v3store.HostRuntime{Epoch: 1, Addr: local}, "", "")
	token := w.session(t, "local", peerLocal)
	for range v3auth.CallRates().RPS {
		expect(t, "within the rate", w.get(peerLocal, token), http.StatusOK, "")
	}
	expect(t, "past its own rate", w.get(peerLocal, token), http.StatusTooManyRequests, "rate_limited")
}

// handshakes is the addon listener of the whole API over w's gate, as a peer reaches it: the handler of
// the handshake is the real one.
func (w *peerWorld) handshakes(t *testing.T) func(peer string) http.Handler {
	t.Helper()
	st, err := storetest.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	w.gate.Runtimes = v3store.NewRuntimes(st.Q)
	api, _, err := New(Deps{Store: st, Now: func() time.Time { return v3Start }, Log: slog.New(slog.DiscardHandler), AddonGate: w.gate})
	if err != nil {
		t.Fatal(err)
	}
	return func(peer string) http.Handler {
		return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			r.RemoteAddr = peer
			api.ServeHTTP(rw, r.WithContext(v3auth.WithAddonListener(r.Context())))
		})
	}
}

// A handshake is refused with no read of the database when its address is nobody's, its bootstrap is
// none of the host's or another address's, or the sessions of the minute are spent. One of a stopped
// installation goes on to its grant, which says why it does not run (§15).
func TestAddonHandshakeIsCountedBeforeTheDatabase(t *testing.T) {
	w := newPeerWorld(t)
	api := w.handshakes(t)
	knock := func(peer, iid string) addonAnswer {
		return call(api(peer), http.MethodPost, sessionPath, sessionBody, "Authorization", v3auth.BootstrapScheme+peerBootstrap(iid))
	}
	for _, tc := range []struct{ name, peer, iid string }{
		{"an address of nobody's", peerNobody, "runs"},
		{"an address off the bridge", "198.51.100.7:40000", "runs"},
		{"a bootstrap of nobody's from the bridge", peerRuns, "xyz"},
		{"a bootstrap of nobody's from 127.0.0.1", peerLocal, "xyz"},
		{"another installation's bootstrap", peerLocal, "runs"},
	} {
		w.unread(t, tc.name, func() {
			expect(t, tc.name, knock(tc.peer, tc.iid), http.StatusUnauthorized, "bootstrap_invalid")
		})
	}
	expect(t, "stopped by the host, the grant in force", knock(peerStopped, "stopped"), http.StatusUnauthorized, "bootstrap_invalid")
	w.stores.Update("stopped", func(inst *v3auth.Install) {
		inst.Grant.State, inst.Grant.Reason = v3auth.GrantSuspended, v3auth.SuspendEmergencyStop
	})
	got := knock(peerStopped, "stopped")
	expect(t, "stopped by the host, suspended", got, http.StatusForbidden, "grant_suspended")
	if got.value != string(v3auth.SuspendEmergencyStop) {
		t.Errorf("the reason is %q", got.value)
	}
	for _, c := range []struct{ iid, peer string }{{"runs", peerRuns}, {"local", peerLocal}} {
		for range v3auth.SessionsPerMinute {
			w.session(t, c.iid, c.peer)
		}
		w.unread(t, c.iid, func() {
			got := knock(c.peer, c.iid)
			expect(t, c.iid+": past the sessions of a minute", got, http.StatusTooManyRequests, "rate_limited")
			if got.value != v3auth.SessionsLimit || got.retryAfter == "" {
				t.Errorf("%s: value %q, Retry-After %q", c.iid, got.value, got.retryAfter)
			}
		})
	}
}

// The rate of the bot's holder is his alone: another installation has the usual one on the Bot API too.
func TestBotCallerRateIsTheHolders(t *testing.T) {
	for _, tt := range []struct {
		iid, peer, holder string
		most              int
	}{
		{"runs", peerRuns, "runs", v3auth.HolderRPS()},
		{"runs", peerRuns, "other", v3auth.CallRates().RPS},
		{"runs", peerRuns, "", v3auth.CallRates().RPS},
		{"local", peerLocal, "local", v3auth.HolderRPS()},
		{"local", peerLocal, "runs", v3auth.CallRates().RPS},
	} {
		w := newPeerWorld(t)
		w.gate.Holding = func(context.Context) (string, error) { return tt.holder, nil }
		token := "7" + v3auth.BotTokenMarker + strings.Repeat(tt.iid[:1], v3auth.TokenChars-1) + "A"
		w.stores.SetBotToken(token, tt.iid, 1)
		w.stores.Update(tt.iid, func(inst *v3auth.Install) { inst.Grant.Permissions["bot:holder"] = addonauth.Permission{} })
		for n := 0; ; n++ {
			p, wait, err := w.gate.BotCaller(context.Background(), tt.peer, token, v3Start)
			if tt.peer == peerRuns && p.IID != tt.iid { // refused too: the card of the addon counts it
				t.Fatalf("%s while %q holds the bot: the call is of %q", tt.iid, tt.holder, p.IID)
			}
			if err == nil {
				continue
			}
			var refused *v3auth.Problem
			if !errors.As(err, &refused) || refused.Detail != "rate_limited" || wait <= 0 || n != tt.most {
				t.Errorf("%s while %q holds the bot: %v after %d calls, want rate_limited after %d", tt.iid, tt.holder, err, n, tt.most)
			}
			break
		}
	}
}

// The bot's token goes the same way (§8.2): an address nobody has and a call past the rate cost no read
// of the database, and one of an installation the host holds stopped is told why its grant does not hold.
func TestBotCallerIsCountedBeforeTheDatabase(t *testing.T) {
	w := newPeerWorld(t)
	botToken := func(iid string) string {
		return "7" + v3auth.BotTokenMarker + strings.Repeat(iid[:1], v3auth.TokenChars-1) + "A"
	}
	for _, iid := range []string{"runs", "stopped", "local"} {
		w.stores.SetBotToken(botToken(iid), iid, 1)
		w.stores.Update(iid, func(inst *v3auth.Install) { inst.Grant.Permissions["bot:holder"] = addonauth.Permission{} })
	}
	call := func(peer, iid string) (v3auth.Principal, time.Duration, *v3auth.Problem) {
		p, wait, err := w.gate.BotCaller(context.Background(), peer, botToken(iid), v3Start)
		var refused *v3auth.Problem
		if err != nil && !errors.As(err, &refused) {
			t.Fatal(err)
		}
		return p, wait, refused
	}
	refused := func(name, peer, iid, code string) *v3auth.Problem {
		t.Helper()
		_, _, p := call(peer, iid)
		if p == nil || p.Detail != code {
			t.Fatalf("%s: %+v, want %s", name, p, code)
		}
		return p
	}
	w.unread(t, "an address of nobody's", func() { _ = refused("an address of nobody's", peerNobody, "runs", "unauthorized") })
	_ = refused("another installation's token", peerRuns, "local", "unauthorized")
	_ = refused("stopped by the host, the grant in force", peerStopped, "stopped", "unauthorized")
	w.stores.Update("stopped", func(inst *v3auth.Install) {
		inst.Grant.State, inst.Grant.Reason = v3auth.GrantSuspended, v3auth.SuspendEmergencyStop
	})
	if p := refused("stopped by the host, suspended", peerStopped, "stopped", "grant_suspended"); !strings.Contains(p.FilledHint(), string(v3auth.SuspendEmergencyStop)) {
		t.Errorf("the reason is not told: %s", p.FilledHint())
	}
	for iid, peer := range map[string]string{"runs": peerRuns, "local": peerLocal} {
		w.gate.Holding, w.gate.held.read = func(context.Context) (string, error) { return iid, nil }, time.Time{}
		for {
			p, _, limited := call(peer, iid)
			if limited == nil && p.IID == iid && p.Via == v3auth.CredentialBot {
				continue
			}
			if limited == nil || limited.Detail != "rate_limited" {
				t.Fatalf("%s: %+v %+v", iid, p, limited)
			}
			break
		}
		w.unread(t, iid, func() {
			if _, wait, p := call(peer, iid); p == nil || p.Detail != "rate_limited" || wait <= 0 {
				t.Errorf("%s past the rate: %+v, wait %v", iid, p, wait)
			}
		})
	}
}

// givenCalls are the calls of one interaction of iid.
type givenCalls struct {
	iid, itx string
	left     int
}

func (g *givenCalls) TakeByInteraction(iid, itx string) string {
	if itx != g.itx || iid != "" && iid != g.iid || g.left == 0 {
		return ""
	}
	g.left--
	return g.iid
}

// A call an update gave the bot's holder goes past the rate, by the interaction it names, and no other
// call does: not one past what was given, nor another installation's (§8.2).
func TestGivenCallsGoPastTheRate(t *testing.T) {
	for iid, peer := range map[string]string{"runs": peerRuns, "local": peerLocal} {
		w := newPeerWorld(t)
		w.gate.Given = &givenCalls{iid: iid, itx: "itx_given", left: 2}
		token := w.session(t, iid, peer)
		get := func(itx string) addonAnswer {
			return call(w.from(peer), http.MethodGet, "/api/v1/users/7", "", "Authorization", bearerAccess+token, v3auth.InteractionHeader, itx)
		}
		for range v3auth.CallRates().RPS {
			expect(t, iid+": within the rate", get(""), http.StatusOK, "")
		}
		expect(t, iid+": another interaction", get("itx_other"), http.StatusTooManyRequests, "rate_limited")
		for range 2 {
			expect(t, iid+": a given call", get("itx_given"), http.StatusOK, "")
		}
		expect(t, iid+": past what was given", get("itx_given"), http.StatusTooManyRequests, "rate_limited")
		w.gate.Given = &givenCalls{iid: "stopped", itx: "itx_given", left: 2}
		expect(t, iid+": another installation's", get("itx_given"), http.StatusTooManyRequests, "rate_limited")
	}
}
