package v3auth

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/store/db"
)

// ErrNotFound is what a store answers for a row that is not there: the services turn it
// into their refusal, never into a 500.
var ErrNotFound = errors.New("v3auth: not found")

// GrantState is the state of a v3 grant (§4.9). No grant at all is 403 not_approved.
type GrantState string

const (
	GrantActive    GrantState = "active"
	GrantSuspended GrantState = "suspended"
)

// Install is an installation as the host runs it now with its grant from the database.
type Install struct {
	IID     string
	Ref     string
	Version string
	Tier    addonauth.Tier
	// Epoch, RunningDigest and Addr are the host's: the container's epoch, the digest it
	// runs and its address on the bridge (127.0.0.1 for an external process, §11.3).
	Epoch         int64
	RunningDigest string
	Addr          netip.Addr
	// CredentialEpoch is the epoch of the bootstrap or bot token it was found by, which the
	// host keeps for the epoch before the current one as well: a credential of a past epoch
	// answers epoch_stale rather than an unknown one (§12.2). 0 when found by iid.
	CredentialEpoch int64
	// Grant is nil when the installation has none.
	Grant *GrantRecord
}

// GrantRecord is a row of addon_grants_v3.
type GrantRecord struct {
	Rev         int64
	State       GrantState
	Digest      string
	Permissions addonauth.Grant
	// Allowlists are the allowlist budgets of a scope by name: users:create's tariffs.
	Allowlists map[string]map[string][]int64
	Segments   map[string]Segment
	// ContactsWindowDays is contacts.window_days: 30 by default, 365 at most.
	ContactsWindowDays int
	ApprovedBy         int64
	DevMode            bool
}

// InstallStore loads an installation with its grant: one read of the database joined with
// the host's state, which the panel holds in memory.
type InstallStore interface {
	InstallByIID(ctx context.Context, iid string) (Install, error)
	// InstallByBootstrap and InstallByBotToken find it by the hex sha256 of the credential.
	InstallByBootstrap(ctx context.Context, sha256Hex string) (Install, error)
	InstallByBotToken(ctx context.Context, sha256Hex string) (Install, error)
}

// AccessRecord is a row of addon_tokens: a mat_ by its hash, with what it is bound to.
type AccessRecord struct {
	Hash      string
	IID       string
	Epoch     int64
	Digest    string
	Addr      netip.Addr
	CreatedAt time.Time
	ExpiresAt time.Time
}

// TokenStore keeps the session tokens.
type TokenStore interface {
	// IssueAccess stores rec and deletes the oldest tokens of (rec.IID, rec.Epoch) beyond
	// keep, in one short transaction.
	IssueAccess(ctx context.Context, rec AccessRecord, keep int) error
	AccessByHash(ctx context.Context, hash string) (AccessRecord, error)
	// DeleteInstallTokens drops the installation's tokens and interactions; the number of
	// tokens dropped goes to the audit line of the suspension.
	DeleteInstallTokens(ctx context.Context, iid string) (int64, error)
}

// InteractionSource is what opened an interaction (§4.7, §7.5).
type InteractionSource string

const (
	InteractionBot      InteractionSource = "bot"      // an update the router gave the addon
	InteractionMiniApp  InteractionSource = "mini_app" // a call of the Mini App
	InteractionIdentity InteractionSource = "identity" // a linked external identity
	InteractionNotice   InteractionSource = "notice"   // a bot:notices notice of the subscriber's own act
)

// Interaction is a row of addon_interactions: an itx_ by its hash and the subscriber it
// stands for. Account is the installation's handle acc_…; TgID never leaves the panel
// without pii.
type Interaction struct {
	Hash      string
	IID       string
	Account   string
	TgID      int64
	Source    InteractionSource
	ExpiresAt time.Time
}

// InteractionStore finds interactions; step 7 writes them.
type InteractionStore interface {
	// InteractionByHash looks only among iid's: another installation's itx_ is unknown.
	InteractionByHash(ctx context.Context, iid, hash string) (Interaction, error)
}

// AccessSource is why addon_object_access opens an object to an installation (§4.7).
type AccessSource string

const (
	AccessInteraction AccessSource = "interaction" // 30 minutes after the last update
	AccessSlot        AccessSource = "slot"        // the admin's page with the addon's slot, 10 minutes
	AccessOwn         AccessSource = "own"         // the installation created it; no expiry
)

// ObjectAccessStore is addon_object_access and addon_contacts.
type ObjectAccessStore interface {
	// Sources are the live sources by which iid reaches the object of kind.
	Sources(ctx context.Context, iid, kind, objectID string, now time.Time) ([]AccessSource, error)
	// RecordOwn notes, in the transaction that creates the object, that iid created it.
	RecordOwn(ctx context.Context, q *db.Queries, iid, kind, objectID string) error
	// IsContact: the account wrote to iid's addon at or after since.
	IsContact(ctx context.Context, iid string, tgID int64, since time.Time) (bool, error)
}

// Idempotency keys live a day, and those of events (evt:<event id>:<n>) eight days, longer
// than the seven the event feed keeps (§6.7).
const (
	IdempotencyTTL      = 24 * time.Hour
	EventIdempotencyTTL = 8 * 24 * time.Hour
	EventKeyPrefix      = "evt:"
)

// KeptAnswer: an answer of status is kept under its key, the 2xx of an action that happened.
// A refusal changed nothing, so its key stays free and a retry runs anew; a 5xx may not have
// happened.
func KeptAnswer(status int) bool {
	return status >= http.StatusOK && status < http.StatusMultipleChoices
}

// IdempotencyRecord is a row of addon_idempotency: the answer of the action a key ran, one
// KeptAnswer takes.
type IdempotencyRecord struct {
	IID           string
	Key           string
	RequestSHA256 string
	Status        int
	Body          []byte
	CreatedAt     time.Time
	ExpiresAt     time.Time
}

// IdempotencyStore keeps the answers of Idempotency-Key (§6.7) through the transactions the
// addon middleware opens around the action: a key in flight is the middleware's to hold
// (AddonGate in internal/panel/api), as the panel is one process.
type IdempotencyStore interface {
	// Stored is the live answer of the key: replayed when the hash matches, 422
	// idempotency_mismatch when it does not.
	Stored(ctx context.Context, q *db.Queries, iid, key string, now time.Time) (IdempotencyRecord, bool, error)
	Save(ctx context.Context, q *db.Queries, rec IdempotencyRecord) error
}

// BudgetWindows are the windows of budgets.yaml the panel counts in addon_budget_use; 1s
// (rps, mutations) is the rate limiter's, in memory.
var BudgetWindows = map[string]time.Duration{"1m": time.Minute, "1h": time.Hour, "1d": 24 * time.Hour}

// BudgetSpend is one spending of a windowed budget (§4.6). The counter is the scope's own, as
// Limit is the grant's for that scope: one scope's calls never spend another's budget of the
// same name.
type BudgetSpend struct {
	IID         string
	Scope       string
	Budget      string
	WindowStart time.Time
	Amount      int64
	Limit       int64
}

// BudgetStore spends budgets by a conditional write in the caller's transaction, so a retry
// of Store.Tx does not spend twice and a race does not pass the limit: INSERT … ON CONFLICT
// (iid, scope, budget, window_start) DO UPDATE SET used = used + $amount WHERE used + $amount
// <= $limit.
type BudgetStore interface {
	// Spend is false when the limit would be passed: the caller rolls the action back and
	// answers 429 budget_exhausted with Retry-After to the window's end.
	Spend(ctx context.Context, q *db.Queries, s BudgetSpend) (bool, error)
	// Refund gives back a spending of a call the handler refused (4xx): nothing happened, so
	// it costs the addon nothing of what the admin allowed for actions.
	Refund(ctx context.Context, q *db.Queries, s BudgetSpend) error
}
