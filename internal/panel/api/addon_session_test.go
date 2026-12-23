package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3authtest"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
)

const (
	sessionIID    = "referrals"
	sessionDigest = "sha256:aaaa"
	sessionEpoch  = 4
	sessionPeer   = "172.30.0.5:41000"
	sessionPath   = "/api/v1/addon/session"
	sessionBody   = `{"sdk":"go/1.0.0","addon_api":["3.0","3.1"],"ref":"acme/referrals","version":"1.4.0"}`
)

var sessionBootstrap = v3auth.BootstrapPrefix + strings.Repeat("B", v3auth.TokenChars-1) + "A"

// sessionPanel is the API with one installation running at sessionPeer and the in-memory
// stores of its tokens.
type sessionPanel struct {
	api      http.Handler
	store    *store.Store
	installs *v3authtest.Installs
	limiter  *v3authtest.Limiter
	tokens   *v3auth.Tokens
}

func newSessionPanel(t *testing.T) *sessionPanel {
	t.Helper()
	st, err := storetest.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	p := &sessionPanel{store: st, installs: v3authtest.NewInstalls(), limiter: &v3authtest.Limiter{}}
	p.installs.Put(v3auth.Install{IID: sessionIID, Ref: "acme/referrals", Version: "1.4.0", Epoch: sessionEpoch,
		RunningDigest: sessionDigest, Addr: socketAddr(sessionPeer), Grant: &v3auth.GrantRecord{Rev: 2, State: v3auth.GrantActive, Digest: sessionDigest}})
	p.installs.SetBootstrap(sessionBootstrap, sessionIID, sessionEpoch)
	host := v3store.NewHostTable()
	host.Run(sessionIID, v3store.HostRuntime{Epoch: sessionEpoch, Addr: socketAddr(sessionPeer)}, "", "")
	p.tokens = v3auth.NewTokens(p.installs, p.installs, v3authtest.NewTokens(), v3authtest.NewInteractions(), p.limiter, time.Now)
	p.api, _, err = New(Deps{Store: st, Now: time.Now, Log: slog.New(slog.DiscardHandler),
		AddonGate: &AddonGate{Peers: host, Tokens: p.tokens, Limits: p.limiter, Runtimes: v3store.NewRuntimes(st.Q)}})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// handshake posts body to the session operation from peer with authorization, on the addon
// listener when addonListener.
func (p *sessionPanel) handshake(addonListener bool, peer, authorization, body string, header ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, sessionPath, strings.NewReader(body))
	r.RemoteAddr = peer
	r.Header.Set("Content-Type", "application/json")
	if authorization != "" {
		r.Header.Set("Authorization", authorization)
	}
	for i := 0; i+1 < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	if addonListener {
		r = r.WithContext(v3auth.WithAddonListener(r.Context()))
	}
	w := httptest.NewRecorder()
	p.api.ServeHTTP(w, r)
	return w
}

func TestAddonSessionIssuesAToken(t *testing.T) {
	p := newSessionPanel(t)
	w := p.handshake(true, sessionPeer, v3auth.BootstrapScheme+sessionBootstrap, sessionBody)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	var got struct {
		Token     string `json:"token"`
		ExpiresIn int    `json:"expires_in"`
		AddonAPI  string `json:"addon_api"`
		Addon     struct {
			IID   string `json:"iid"`
			Epoch int64  `json:"epoch"`
		} `json:"addon"`
		Inbox struct {
			MaxWaitMS int `json:"max_wait_ms"`
		} `json:"inbox"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.ExpiresIn != 900 || got.AddonAPI != "3.0" || got.Addon.IID != sessionIID || got.Addon.Epoch != sessionEpoch || got.Inbox.MaxWaitMS != 25000 {
		t.Errorf("answer %+v", got)
	}
	if _, err := p.tokens.Authenticate(context.Background(), got.Token, socketAddr(sessionPeer)); err != nil {
		t.Errorf("the token given is refused: %v", err)
	}
	line := lastAuditLine(t, p.store)
	if line.Action != "addon.session" || line.AdminID.Valid || line.TargetID.String != sessionIID ||
		!strings.Contains(line.Details.String, `"actor":"addon:referrals"`) {
		t.Errorf("audit line %+v", line)
	}
}

// The SDK of an installation that may hold the bot paces itself by the holder's rate (§8.2).
func TestAddonSessionTellsTheHoldersRate(t *testing.T) {
	for want, grant := range map[string]addonauth.Grant{
		`"limits":{"rps":20,"mutations":5}`:                       {"users:read": {}},
		`"limits":{"rps":200,"mutations":5,"per_interaction":30}`: {"bot:holder": {}},
	} {
		p := newSessionPanel(t)
		p.installs.Update(sessionIID, func(i *v3auth.Install) { i.Grant.Permissions = grant })
		if w := p.handshake(true, sessionPeer, v3auth.BootstrapScheme+sessionBootstrap, sessionBody); !strings.Contains(w.Body.String(), want) {
			t.Errorf("%v: %s, want %s", grant, w.Body, want)
		}
	}
}

// What the SDK claims of itself does not decide anything, but the journal keeps it.
func TestAddonSessionJournalsAClaimOfAnotherAddon(t *testing.T) {
	p := newSessionPanel(t)
	body := strings.Replace(sessionBody, "acme/referrals", "evil/other", 1)
	if w := p.handshake(true, sessionPeer, v3auth.BootstrapScheme+sessionBootstrap, body); w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	if line := lastAuditLine(t, p.store); !strings.Contains(line.Details.String, `"claimed_ref":"evil/other"`) {
		t.Errorf("audit details %s", line.Details.String)
	}
}

// The SDK renews its token by the same handshake every ten minutes: the journal has a line of the
// first one of an epoch and of one that tells a new grant, not of each. What the SDK says of
// itself makes no line, or an addon would fill the journal with it.
func TestAddonSessionJournalsAnEpochOnce(t *testing.T) {
	p := newSessionPanel(t)
	ctx := context.Background()
	if _, err := p.store.DB.ExecContext(ctx, `INSERT INTO addon_installs (iid, ref, tier, protocol, version, digest, source_kind, state, created_at, updated_at)
		VALUES ($1, 'acme/referrals', 'community', 2, '1.4.0', 'sha256:aaaa', 'registry', 'running', 1, 1)`, sessionIID); err != nil {
		t.Fatal(err)
	}
	renew := func(body string) {
		t.Helper()
		if w := p.handshake(true, sessionPeer, v3auth.BootstrapScheme+sessionBootstrap, body); w.Code != http.StatusOK {
			t.Fatalf("status %d: %s", w.Code, w.Body)
		}
	}
	otherSDK := strings.Replace(sessionBody, "go/1.0.0", "go/1.0.1", 1)
	for _, step := range []struct {
		what       string
		epoch, rev int64
		bodies     []string
		lines      int
	}{
		{"an epoch begins", sessionEpoch, 2, []string{sessionBody, sessionBody, sessionBody}, 1},
		{"the SDK calls itself another", sessionEpoch, 2, []string{otherSDK, sessionBody}, 1},
		{"the grant changed", sessionEpoch, 3, []string{sessionBody, sessionBody}, 2},
		{"the next epoch", sessionEpoch + 1, 3, []string{sessionBody, sessionBody}, 3},
	} {
		p.installs.Update(sessionIID, func(i *v3auth.Install) { i.Epoch, i.Grant.Rev = step.epoch, step.rev })
		p.installs.SetBootstrap(sessionBootstrap, sessionIID, step.epoch)
		for _, body := range step.bodies {
			renew(body)
		}
		var lines int
		if err := p.store.DB.QueryRowContext(ctx, `SELECT count(*) FROM audit_log WHERE action = 'addon.session'`).Scan(&lines); err != nil {
			t.Fatal(err)
		}
		if lines != step.lines {
			t.Errorf("%s: %d lines in the journal, want %d", step.what, lines, step.lines)
		}
	}
}

func TestAddonSessionRefusals(t *testing.T) {
	bootstrap := v3auth.BootstrapScheme + sessionBootstrap
	tests := []struct {
		name          string
		peer, auth    string
		body          string
		setup         func(*sessionPanel)
		status        int
		code          addonauth.Code
		addonListener bool
	}{
		// Every request says X-Forwarded-For: the installation's address; only the socket's counts.
		{"another address", "172.30.0.9:41000", bootstrap, sessionBody, nil, 401, addonauth.CodeBootstrapInvalid, true},
		{"unknown bootstrap", sessionPeer, v3auth.BootstrapScheme + v3auth.BootstrapPrefix + strings.Repeat("C", v3auth.TokenChars-1) + "A",
			sessionBody, nil, 401, addonauth.CodeBootstrapInvalid, true},
		{"no credential", sessionPeer, "", sessionBody, nil, 401, addonauth.CodeUnauthorized, true},
		{"an admin key", sessionPeer, "Bearer mk_" + strings.Repeat("k", 40), sessionBody, nil, 403, addonauth.CodeAdminCredentialRefused, true},
		{"a past epoch", sessionPeer, bootstrap, sessionBody, func(p *sessionPanel) {
			p.installs.Update(sessionIID, func(i *v3auth.Install) { i.Epoch++ })
		}, 409, addonauth.CodeEpochStale, true},
		{"suspended", sessionPeer, bootstrap, sessionBody, func(p *sessionPanel) {
			p.installs.Update(sessionIID, func(i *v3auth.Install) {
				i.Grant = &v3auth.GrantRecord{State: v3auth.GrantSuspended, Digest: sessionDigest}
			})
		}, 403, addonauth.CodeGrantSuspended, true},
		{"no common version", sessionPeer, bootstrap, `{"sdk":"go/9","addon_api":["4.0"]}`, nil, 426, addonauth.CodeAPIUnsupported, true},
		{"rate limited", sessionPeer, bootstrap, sessionBody, func(p *sessionPanel) { p.limiter.Deny(30 * time.Second) },
			429, addonauth.CodeRateLimited, true},
		{"the main listener", sessionPeer, bootstrap, sessionBody, nil, 401, addonauth.CodeWrongListener, false},
		{"the main listener, no credential", sessionPeer, "", sessionBody, nil, 401, addonauth.CodeWrongListener, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newSessionPanel(t)
			if tt.setup != nil {
				tt.setup(p)
			}
			w := p.handshake(tt.addonListener, tt.peer, tt.auth, tt.body, "X-Forwarded-For", "172.30.0.5")
			wantAddonProblem(t, w, tt.status, tt.code)
		})
	}
}

func TestAddonSessionRefusalHeaders(t *testing.T) {
	p := newSessionPanel(t)
	p.limiter.Deny(30 * time.Second)
	w := p.handshake(true, sessionPeer, v3auth.BootstrapScheme+sessionBootstrap, sessionBody, "Accept-Language", "ru-RU,ru;q=0.9")
	got := wantAddonProblem(t, w, 429, addonauth.CodeRateLimited)
	if w.Header().Get("Retry-After") != "30" {
		t.Errorf("Retry-After %q, want 30", w.Header().Get("Retry-After"))
	}
	if !strings.HasPrefix(w.Header().Get("Content-Type"), "application/problem+json") {
		t.Errorf("Content-Type %q", w.Header().Get("Content-Type"))
	}
	if got.Hint == "" || got.Hint == v3auth.NewProblem(addonauth.CodeRateLimited, "en").Hint {
		t.Errorf("hint %q is not the Russian one", got.Hint)
	}
}

// wantAddonProblem reads the RFC 9457 answer and fails unless it is code with status.
func wantAddonProblem(t *testing.T, w *httptest.ResponseRecorder, status int, code addonauth.Code) v3auth.Problem {
	t.Helper()
	var got v3auth.Problem
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("status %d, body %s: %v", w.Code, w.Body, err)
	}
	if w.Code != status || got.Detail != string(code) {
		t.Fatalf("got %d %s, want %d %s", w.Code, got.Detail, status, code)
	}
	return got
}

func lastAuditLine(t *testing.T, st *store.Store) db.AuditLog {
	t.Helper()
	lines, err := st.Q.ListAudit(context.Background(), db.ListAuditParams{BeforeID: 1 << 62, Lim: 1})
	if err != nil || len(lines) == 0 {
		t.Fatalf("audit: %v, %d lines", err, len(lines))
	}
	return lines[0]
}
