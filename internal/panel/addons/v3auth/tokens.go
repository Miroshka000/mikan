package v3auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/secure"
)

// botHolderScope is the scope the holder's bot token works with (§5.1, §8.2).
const botHolderScope = "bot:holder"

// tokenBytes is the randomness of a credential: 32 bytes are the 43 base64url characters of
// TokenChars.
const tokenBytes = 32

// Tokens is the panel's TokenService over the stores. It holds no state of its own: every
// check reads the stores anew, so a suspension, a rotation or a revocation holds from the
// next request (§4.9, §5.2).
type Tokens struct {
	installs     InstallStore
	tokens       TokenStore
	interactions InteractionStore
	limiter      RateLimiter
	now          func() time.Time
}

var _ TokenService = (*Tokens)(nil)

// NewTokens is the TokenService over the stores; now is the panel's clock.
func NewTokens(installs InstallStore, tokens TokenStore, interactions InteractionStore, limiter RateLimiter, now func() time.Time) *Tokens {
	return &Tokens{installs: installs, tokens: tokens, interactions: interactions, limiter: limiter, now: now}
}

// Exchange implements TokenService. The rate of sessions is counted only once the bootstrap
// and the address are the installation's: a stranger cannot spend its allowance.
func (s *Tokens) Exchange(ctx context.Context, bootstrap string, peer netip.Addr) (Session, error) {
	hash, ok := credentialHash(bootstrap, BootstrapPrefix)
	if !ok {
		return Session{}, refuse(addonauth.CodeBootstrapInvalid)
	}
	inst, err := s.installs.InstallByBootstrap(ctx, hash)
	if err != nil {
		return Session{}, refuseMissing(err, addonauth.CodeBootstrapInvalid, "installation by bootstrap")
	}
	if !sameAddr(peer, inst.Addr) {
		return Session{}, refuse(addonauth.CodeBootstrapInvalid)
	}
	now := s.now()
	if limit, wait := s.limiter.AllowSession(inst.IID, now); limit != "" {
		return Session{}, rateLimited(limit, wait)
	}
	if err := checkLive(inst, inst.CredentialEpoch, inst.RunningDigest); err != nil {
		return Session{}, err
	}
	token := AccessPrefix + newSecret()
	rec := AccessRecord{Hash: secure.SHA256Hex(token), IID: inst.IID, Epoch: inst.Epoch, Digest: inst.RunningDigest,
		Addr: peer.Unmap(), CreatedAt: now, ExpiresAt: now.Add(AccessTTL)}
	if err := s.tokens.IssueAccess(ctx, rec, LiveAccessPerEpoch); err != nil {
		return Session{}, fmt.Errorf("v3auth: issue an access token of %s: %w", inst.IID, err)
	}
	return Session{Token: token, ExpiresAt: rec.ExpiresAt, Principal: principalOf(inst, CredentialAccess, now)}, nil
}

// Authenticate implements TokenService.
func (s *Tokens) Authenticate(ctx context.Context, token string, peer netip.Addr) (Principal, error) {
	rec, err := s.liveAccess(ctx, token)
	if err != nil {
		return Principal{}, err
	}
	inst, err := s.installs.InstallByIID(ctx, rec.IID)
	if err != nil {
		return Principal{}, refuseMissing(err, addonauth.CodeUnauthorized, "installation of an access token")
	}
	// The token is bound to the address it was issued to and the installation's address now:
	// a token carried off the bridge is no good anywhere else.
	if !sameAddr(peer, inst.Addr) || !sameAddr(peer, rec.Addr) {
		return Principal{}, refuse(addonauth.CodeUnauthorized)
	}
	if err := checkLive(inst, rec.Epoch, rec.Digest); err != nil {
		return Principal{}, err
	}
	return principalOf(inst, CredentialAccess, s.now()), nil
}

// liveAccess is the stored mat_ of token, refused when unknown or past its time.
func (s *Tokens) liveAccess(ctx context.Context, token string) (AccessRecord, error) {
	hash, ok := credentialHash(token, AccessPrefix)
	if !ok {
		return AccessRecord{}, refuse(addonauth.CodeUnauthorized)
	}
	rec, err := s.tokens.AccessByHash(ctx, hash)
	if err != nil {
		return AccessRecord{}, refuseMissing(err, addonauth.CodeUnauthorized, "access token")
	}
	// The store finds the row by its hash; the comparison here does not lean on how it does.
	if !secure.Equal(rec.Hash, hash) {
		return AccessRecord{}, refuse(addonauth.CodeUnauthorized)
	}
	if !s.now().Before(rec.ExpiresAt) {
		return AccessRecord{}, refuse(addonauth.CodeTokenExpired)
	}
	return rec, nil
}

// AuthenticateBot implements TokenService.
func (s *Tokens) AuthenticateBot(ctx context.Context, token string, peer netip.Addr) (Principal, error) {
	hash, ok := botTokenHash(token)
	if !ok {
		return Principal{}, refuse(addonauth.CodeUnauthorized)
	}
	inst, err := s.installs.InstallByBotToken(ctx, hash)
	if err != nil {
		return Principal{}, refuseMissing(err, addonauth.CodeUnauthorized, "installation by bot token")
	}
	if !sameAddr(peer, inst.Addr) {
		return Principal{}, refuse(addonauth.CodeUnauthorized)
	}
	if err := checkLive(inst, inst.CredentialEpoch, inst.RunningDigest); err != nil {
		return Principal{}, err
	}
	if _, holder := inst.Grant.Permissions[botHolderScope]; !holder {
		return Principal{}, refuse(addonauth.CodeScopeDenied)
	}
	return principalOf(inst, CredentialBot, s.now()), nil
}

// Interaction implements TokenService. Another installation's itx_ is as unknown as a
// made-up one: the store looks only among p's.
func (s *Tokens) Interaction(ctx context.Context, p Principal, token string) (Interaction, error) {
	hash, ok := credentialHash(token, InteractionPrefix)
	if !ok {
		return Interaction{}, refuse(addonauth.CodeInteractionRequired)
	}
	it, err := s.interactions.InteractionByHash(ctx, p.IID, hash)
	if err != nil {
		return Interaction{}, refuseMissing(err, addonauth.CodeInteractionRequired, "interaction")
	}
	if !secure.Equal(it.Hash, hash) || it.IID != p.IID {
		return Interaction{}, refuse(addonauth.CodeInteractionRequired)
	}
	if !s.now().Before(it.ExpiresAt) {
		return Interaction{}, refuse(addonauth.CodeInteractionExpired)
	}
	return it, nil
}

// RevokeInstall implements TokenService.
func (s *Tokens) RevokeInstall(ctx context.Context, iid string) (int64, error) {
	n, err := s.tokens.DeleteInstallTokens(ctx, iid)
	if err != nil {
		return 0, fmt.Errorf("v3auth: revoke the tokens of %s: %w", iid, err)
	}
	return n, nil
}

// checkLive holds a credential of epoch issued for digest to the installation as it runs
// now and to its grant: the epoch and the build first (409, the addon starts over), then the
// grant (403, the admin has to act).
func checkLive(inst Install, epoch int64, digest string) error {
	if epoch != inst.Epoch || digest != inst.RunningDigest {
		return refuse(addonauth.CodeEpochStale)
	}
	g := inst.Grant
	switch {
	case g == nil:
		return refuse(addonauth.CodeNotApproved)
	case g.State != GrantActive:
		return refuse(addonauth.CodeGrantSuspended)
	case g.Digest != inst.RunningDigest:
		return refuse(addonauth.CodeGrantDigest)
	}
	return nil
}

// principalOf is the installation acting through via at now; inst has passed checkLive, so
// it has a grant.
func principalOf(inst Install, via Credential, now time.Time) Principal {
	g := inst.Grant
	return Principal{
		IID: inst.IID, Ref: inst.Ref, Version: inst.Version, Epoch: inst.Epoch, Tier: inst.Tier,
		DevMode: now.Before(g.DevUntil), Digest: inst.RunningDigest, GrantRev: g.Rev, Grant: g.Permissions, Allowlists: g.Allowlists,
		Segments: g.Segments, ContactsWindow: time.Duration(g.ContactsWindowDays) * 24 * time.Hour,
		OwnerAdminID: g.ApprovedBy, Via: via,
		UIBundle: g.UIBundle,
	}
}

// credentialHash is the hex sha256 of token, which the stores key by, when token is prefix
// and TokenChars base64url characters; anything else is refused before any lookup.
func credentialHash(token, prefix string) (string, bool) {
	secret, ok := strings.CutPrefix(token, prefix)
	if !ok || !isSecret(secret) {
		return "", false
	}
	return secure.SHA256Hex(token), true
}

// botTokenHash is the hash of <n>:mbt_<secret>, the form Bot API clients take a token in.
func botTokenHash(token string) (string, bool) {
	n, secret, ok := strings.Cut(token, BotTokenMarker)
	if !ok || n == "" || strings.Trim(n, "0123456789") != "" || !isSecret(secret) {
		return "", false
	}
	return secure.SHA256Hex(token), true
}

// isSecret: s is TokenChars characters of base64url without padding.
func isSecret(s string) bool {
	if len(s) != TokenChars {
		return false
	}
	_, err := base64.RawURLEncoding.Strict().DecodeString(s)
	return err == nil
}

// newSecret is TokenChars random base64url characters.
func newSecret() string {
	b := make([]byte, tokenBytes)
	// crypto/rand.Read does not return an error since Go 1.24: it crashes the program instead.
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// sameAddr: peer is the installation's address. An IPv4 address mapped into IPv6 is the
// IPv4 one, as a dual-stack socket reports it.
func sameAddr(peer, want netip.Addr) bool {
	return peer.IsValid() && peer.Unmap() == want.Unmap()
}

// refuse is the refusal of code. The services do not know the request's language; the
// handler puts the hint into it with Problem.SetLang.
func refuse(code addonauth.Code) *Problem {
	return NewProblem(code, spec.LangEn)
}

// refuseMissing is code for a row the store does not have and the panel's own error for
// anything else.
func refuseMissing(err error, code addonauth.Code, what string) error {
	if errors.Is(err, ErrNotFound) {
		return refuse(code)
	}
	return fmt.Errorf("v3auth: %s: %w", what, err)
}

// rateLimited is 429 rate_limited with Retry-After in whole seconds, at least one.
func rateLimited(limit string, wait time.Duration) error {
	secs := max(1, int64(math.Ceil(wait.Seconds())))
	p := refuse(addonauth.CodeRateLimited)
	p.Errors = []*huma.ErrorDetail{{Message: string(addonauth.CodeRateLimited), Value: limit}}
	return huma.ErrorWithHeaders(p, http.Header{"Retry-After": {strconv.FormatInt(secs, 10)}})
}
