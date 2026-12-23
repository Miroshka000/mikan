package v3auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/store/db"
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
	handshake    Handshake
	tokens       TokenStore
	interactions InteractionStore
	limiter      RateLimiter
	now          func() time.Time
	// observer is nil until somebody asks to hear of the handshakes.
	observer HandshakeObserver
}

var _ TokenService = (*Tokens)(nil)

// NewTokens is the TokenService over the stores; handshake is the grant's side of a
// handshake, in the transaction that issues its token, and now is the panel's clock.
func NewTokens(installs InstallStore, handshake Handshake, tokens TokenStore, interactions InteractionStore, limiter RateLimiter,
	now func() time.Time) *Tokens {
	return &Tokens{installs: installs, handshake: handshake, tokens: tokens, interactions: interactions, limiter: limiter, now: now}
}

// ObserveHandshakes has o hear of every handshake from now on. It is called before the first request.
func (s *Tokens) ObserveHandshakes(o HandshakeObserver) { s.observer = o }

// Exchange implements TokenService. The checks before the transaction refuse without opening
// one; the handshake checks the installation again in it, under the lock of its row, and makes
// the build that runs current (§11.5).
func (s *Tokens) Exchange(ctx context.Context, bootstrap string, peer netip.Addr) (Session, error) {
	now := s.now()
	inst, err := s.knock(ctx, bootstrap, peer, now)
	if err != nil {
		return Session{}, err
	}
	if err := CheckHandshake(inst, now); err != nil {
		return Session{}, refusedHandshake(inst.IID, err)
	}
	token := AccessPrefix + newSecret()
	rec := AccessRecord{Hash: secure.SHA256Hex(token), IID: inst.IID, Epoch: inst.Epoch, Digest: inst.RunningDigest,
		Addr: peer.Unmap(), CreatedAt: now, ExpiresAt: now.Add(AccessTTL)}
	// The transaction may run again on a conflict: each run starts from the installation read
	// before it.
	var exchanged Install
	err = s.tokens.IssueAccess(ctx, rec, LiveAccessPerEpoch, func(q *db.Queries) error {
		var err error
		exchanged, err = s.handshake.Exchange(ctx, q, inst, now)
		return err
	})
	if err != nil {
		return Session{}, refusedHandshake(inst.IID, handshakeFailure(err, inst.IID))
	}
	if s.observer != nil {
		s.observer.Handshaken(exchanged)
	}
	return Session{Token: token, ExpiresAt: rec.ExpiresAt, Principal: principalOf(exchanged, CredentialAccess, now), Grant: *exchanged.Grant}, nil
}

// Refuse implements TokenService.
func (s *Tokens) Refuse(ctx context.Context, bootstrap string, peer netip.Addr, code addonauth.Code) error {
	inst, err := s.knock(ctx, bootstrap, peer, s.now())
	if err != nil {
		return err
	}
	return refusedHandshake(inst.IID, refuse(code))
}

// knock is the installation that asks for a session at now: the bootstrap is its own, and it asks
// from its address. Both the host's state in memory tells, and the rate of sessions is counted by it
// before the first read of the database: a stranger cannot spend the installation's allowance, and
// neither he nor an installation past its rate costs a read. They get the refusal alone.
func (s *Tokens) knock(ctx context.Context, bootstrap string, peer netip.Addr, now time.Time) (Install, error) {
	hash, ok := credentialHash(bootstrap, BootstrapPrefix)
	if !ok {
		return Install{}, refuse(addonauth.CodeBootstrapInvalid)
	}
	iid, addr, ok := s.installs.BootstrapOwner(hash)
	if !ok || !sameAddr(peer, addr) {
		return Install{}, refuse(addonauth.CodeBootstrapInvalid)
	}
	if limit, wait := s.limiter.AllowSession(iid, now); limit != "" {
		return Install{}, RateLimited(limit, wait)
	}
	inst, err := s.installs.InstallByBootstrap(ctx, hash)
	if err != nil {
		return Install{}, refuseMissing(err, addonauth.CodeBootstrapInvalid, "installation by bootstrap")
	}
	// The host may have moved the installation since.
	if !sameAddr(peer, inst.Addr) {
		return Install{}, refuse(addonauth.CodeBootstrapInvalid)
	}
	return inst, nil
}

// refusedHandshake is err with the installation whose handshake it refuses, when it is a refusal
// that tells the admin something of it. The panel's own error stays as it is, and so does
// bootstrap_invalid: a stopped or removed installation gets what a stranger does, and the admin
// knows why it does not start.
func refusedHandshake(iid string, err error) error {
	var p *Problem
	if !errors.As(err, &p) || p.Detail == string(addonauth.CodeBootstrapInvalid) {
		return err
	}
	return &HandshakeError{IID: iid, Refusal: p}
}

// handshakeFailure is the refusal the handshake's transaction came back with, as it is, or
// the panel's own error.
func handshakeFailure(err error, iid string) error {
	var p *Problem
	switch {
	case errors.As(err, &p):
		return p
	case errors.Is(err, ErrNotFound):
		return refuse(addonauth.CodeBootstrapInvalid)
	}
	return fmt.Errorf("v3auth: issue an access token of %s: %w", iid, err)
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
	now := s.now()
	if err := checkLive(inst, rec.Epoch, rec.Digest, now, addonauth.CodeUnauthorized); err != nil {
		return Principal{}, err
	}
	return principalOf(inst, CredentialAccess, now), nil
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
	now := s.now()
	// The bot token needs no handshake, so nothing makes an update of the very image that runs
	// current before the token of its epoch acts: it goes by the slot that handshake would take.
	inst.Grant = inst.HandshakeGrant()
	if err := checkLive(inst, inst.CredentialEpoch, inst.RunningDigest, now, addonauth.CodeUnauthorized); err != nil {
		return Principal{}, err
	}
	if _, holder := inst.Grant.Permissions[botHolderScope]; !holder {
		return Principal{}, refuse(addonauth.CodeScopeDenied)
	}
	return principalOf(inst, CredentialBot, now), nil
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

// CheckHandshake holds a handshake with the installation's bootstrap at now, before the
// transaction that issues its token and in it: as checkLive does, with the slot the build that
// runs takes at its handshake (HandshakeGrant), and a halted installation's bootstrap answers
// 401 bootstrap_invalid.
func CheckHandshake(inst Install, now time.Time) error {
	inst.Grant = inst.HandshakeGrant()
	return checkLive(inst, inst.CredentialEpoch, inst.RunningDigest, now, addonauth.CodeBootstrapInvalid)
}

// checkLive holds a credential of epoch issued for digest to the installation as it runs
// now and to its grant at now: the epoch and the build first (409, the addon starts over),
// then the grant (403, the admin has to act): none, suspended with its reason in
// errors[0].value, past the developer mode it was approved in, or for another build. Last, a
// stopped or removed installation's credential answers halted (401): the host drops its
// credentials with the container (§11.4), and one issued as the stop committed opens nothing. So
// does one of an installation the host itself holds stopped (Install.StoppedByHost).
func checkLive(inst Install, epoch int64, digest string, now time.Time, halted addonauth.Code) error {
	if epoch != inst.Epoch || digest != inst.RunningDigest {
		return refuse(addonauth.CodeEpochStale)
	}
	g := inst.Grant
	switch {
	case g == nil:
		return refuse(addonauth.CodeNotApproved)
	case g.State != GrantActive:
		return refuse(addonauth.CodeGrantSuspended).WithValue(string(g.Reason))
	case g.DevOver(now):
		return refuse(addonauth.CodeGrantSuspended).WithValue(string(SuspendDevMode))
	case g.Digest != inst.RunningDigest:
		return refuse(addonauth.CodeGrantDigest)
	case inst.State.Halted() || inst.StoppedByHost:
		return refuse(halted)
	}
	return nil
}

// Live: the build the installation runs acts by its grant at now, as a token of that build does.
// What an installation shows without a credential of its own, the files of its admin pages
// (§8.6), goes by it, so a suspension ends them with the next request as it ends the tokens.
func (inst Install) Live(now time.Time) bool {
	return checkLive(inst, inst.Epoch, inst.RunningDigest, now, addonauth.CodeUnauthorized) == nil
}

// principalOf is the installation acting through via at now; inst has passed checkLive, so
// it has a grant.
func principalOf(inst Install, via Credential, now time.Time) Principal {
	g := inst.Grant
	return Principal{
		IID: inst.IID, Ref: inst.Ref, Version: inst.Version, Epoch: inst.Epoch, Tier: inst.Tier,
		DevMode: now.Before(g.DevUntil), Digest: inst.RunningDigest, ManifestSHA256: g.ManifestSHA256,
		GrantRev: g.Rev, Grant: g.Permissions, Allowlists: g.Allowlists, Ranges: g.Ranges,
		Segments: g.Segments, ContactsWindow: time.Duration(g.ContactsWindowDays) * 24 * time.Hour,
		Events: g.Events, OwnerAdminID: g.ApprovedBy, Via: via,
		UIBundle: g.UIBundle, PaymentProvider: g.PaymentProvider,
	}
}

// IsBootstrap: s has the form of a bootstrap, whoever's it is.
func IsBootstrap(s string) bool {
	secret, ok := strings.CutPrefix(s, BootstrapPrefix)
	return ok && isSecret(secret)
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
