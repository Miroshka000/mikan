package v3auth

import (
	"context"
	"net/netip"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
)

// The addon's credentials (§5.1). Each is the prefix and 43 base64url characters (256 bits).
const (
	BootstrapPrefix   = "mab_"
	AccessPrefix      = "mat_"
	BotTokenMarker    = ":mbt_" // the bot token is <n>:mbt_…, in the form Bot API clients expect
	InteractionPrefix = "itx_"  // made by InteractionToken
	TokenChars        = 43

	// BootstrapScheme and AccessScheme are the Authorization schemes of mab_ and mat_.
	BootstrapScheme = "Bootstrap "
	AccessScheme    = "Bearer "
	// InteractionHeader carries itx_ (§4.7).
	InteractionHeader = "Mikan-Interaction"
)

const (
	// AccessTTL is a mat_'s life; the SDK renews at two thirds of it.
	AccessTTL = 15 * time.Minute
	// LiveAccessPerEpoch: a new mat_ pushes out the oldest past two per installation and
	// epoch, so that ten sessions do not make ten allowances (§4.6).
	LiveAccessPerEpoch = 2
	// SessionsPerMinute bounds create-addon-session per installation. The journal has the first
	// session of an epoch and one of a changed grant, not each renewal.
	SessionsPerMinute = 6
)

// Session is what create-addon-session gives: the token, shown once, its principal and the grant
// the principal is of, which the handshake tells the addon.
type Session struct {
	Token     string
	ExpiresAt time.Time
	Principal Principal
	Grant     GrantRecord
}

// HandshakeError is the refusal of a handshake of the installation IID: the bootstrap is its own, it
// asks from its address and within its rate, so whoever answers the refusal notes it for the
// admin's card (§12.2). What a stranger gets, a stopped installation as well, and what one past
// its rate does, is the refusal alone.
type HandshakeError struct {
	IID     string
	Refusal *Problem
}

func (e *HandshakeError) Error() string {
	return "v3auth: the handshake of " + e.IID + " is refused: " + e.Refusal.Detail
}

// Unwrap is what the addon gets.
func (e *HandshakeError) Unwrap() error { return e.Refusal }

// TokenService checks the addon's credentials. Every refusal is a *Problem with the code
// and status of errors.yaml; any other error is the panel's own (500). peer is the socket's
// address: X-Forwarded-For is never read on the addon listener (§5.2).
type TokenService interface {
	// Exchange takes a bootstrap mab_ for a mat_ (§5.2, §12.2): the installation by the
	// bootstrap's sha256, then peer = its address, its epoch the host's, its grant active and
	// for the running digest, the installation neither stopped nor removed. Refusals: 401
	// bootstrap_invalid, 403 not_approved, grant_suspended with the reason in errors[0].value,
	// grant_digest, 409 epoch_stale, 429 rate_limited past SessionsPerMinute. The new token is
	// stored with the oldest past LiveAccessPerEpoch dropped, in the one transaction of the
	// handshake, which makes the grant of the build that runs current (Handshake). A refusal of
	// the installation itself is a *HandshakeError around the *Problem.
	Exchange(ctx context.Context, bootstrap string, peer netip.Addr) (Session, error)
	// Refuse is Exchange for a handshake its own words rule out, whatever the installation's grant:
	// 426 api_unsupported. The installation gets code, as a *HandshakeError; a stranger 401
	// bootstrap_invalid and one past SessionsPerMinute 429, as Exchange has it. It never gives nil.
	Refuse(ctx context.Context, bootstrap string, peer netip.Addr, code addonauth.Code) error
	// Authenticate checks a mat_ on every request, in this order: known by sha256 (401
	// unauthorized), not expired (401 token_expired), peer = the installation's address (401
	// unauthorized), epoch current (409 epoch_stale), a grant (403 not_approved) that is
	// active (403 grant_suspended with the reason), not past the developer mode it was
	// approved in (403 grant_suspended dev_mode) and for the running digest (403
	// grant_digest), the installation neither removed nor stopped, by the host itself either
	// (401 unauthorized). The token holds no rights: they come from the grant read now (T5).
	Authenticate(ctx context.Context, token string, peer netip.Addr) (Principal, error)
	// AuthenticateBot checks the holder's <n>:mbt_ the same way, against the host's state, by
	// the grant of the build of its epoch, the slot the handshake of that epoch takes
	// (Install.HandshakeGrant): an update of the very image that runs acts by its own grant from
	// the epoch the host starts it in, before any handshake. It wants bot:holder in that grant
	// (step 7 serves the proxy behind it).
	AuthenticateBot(ctx context.Context, token string, peer netip.Addr) (Principal, error)
	// Interaction checks an itx_ of p's installation: 403 interaction_required when
	// unknown, interaction_expired when past its time. Issuing them is step 7's.
	Interaction(ctx context.Context, p Principal, token string) (Interaction, error)
}

// RateLimiter counts the calls of an installation in the panel's memory, by installation and
// epoch rather than by token (§4.6, §6.5); a false answer is 429 rate_limited with
// Retry-After of wait.
type RateLimiter interface {
	Allow(iid string, epoch int64, mutating bool, now time.Time) (refused string, wait time.Duration)
	// AllowLocal counts a call from 127.0.0.1 before its token is looked up, when nobody knows yet
	// which of the externals processes of the admin's makes it: all of them share one allowance.
	// holder: it is of the bot's holder, as AllowHolder has it, and counts apart.
	AllowLocal(externals int, holder bool, now time.Time) (refused string, wait time.Duration)
	// AllowHolder counts a call of the bot's holder against HolderRPS alone: one an update or a notice
	// gave it (§8.2), or one of the Bot API, which is not known to be such before it is read.
	AllowHolder(iid string, epoch int64, now time.Time) (refused string, wait time.Duration)
	// AllowUngiven counts a call AllowHolder let in against rps as well: no update and no notice gave it.
	AllowUngiven(iid string, epoch int64, now time.Time) (refused string, wait time.Duration)
	AllowSession(iid string, now time.Time) (refused string, wait time.Duration)
}
