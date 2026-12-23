package v3auth

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/spec"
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

// GrantSlot is the build of an installation a grant is for (§11.5): the one it runs, or the
// next one, which an update approved and the host has not started yet. The handshake of the
// next build makes its grant current; until then the build that runs keeps its own.
type GrantSlot string

const (
	SlotCurrent GrantSlot = "current"
	SlotNext    GrantSlot = "next"
)

// SuspendReason is why a grant is suspended (§4.9), the value of grant_suspended. It says
// what brings the grant back: the admin resumes admin and emergency_stop; revoked and outdated
// pass with an update to a version neither revoked nor below min_safe_version; key_revoked
// passes with removal alone, an official addon's with an update another key of getmikan signed
// (Install.ApprovalLifts); dev_mode with a new approval in developer mode.
type SuspendReason string

const (
	SuspendAdmin         SuspendReason = "admin"
	SuspendEmergencyStop SuspendReason = "emergency_stop"
	SuspendRevoked       SuspendReason = "revoked"     // the catalog or the registry revoked the version or the addon
	SuspendKeyRevoked    SuspendReason = "key_revoked" // the publisher's key is revoked
	SuspendOutdated      SuspendReason = "outdated"    // the version is below min_safe_version
	SuspendDevMode       SuspendReason = "dev_mode"    // the developer mode it was approved in is over (§2.8)
)

// InstallState is the state of an installation (§11.4), for the admin and the host: what an
// installation may do is its grant's alone.
type InstallState string

const (
	InstallPendingConsent InstallState = "pending_consent" // an update waits for consent, the build before runs
	InstallInstalling     InstallState = "installing"
	InstallRunning        InstallState = "running"
	// InstallDegraded is worked out from the health of a running installation for the admin's
	// view and never stored: a stored one would outlive the trouble.
	InstallDegraded  InstallState = "degraded"
	InstallSuspended InstallState = "suspended"
	InstallStopped   InstallState = "stopped"
	InstallCrashloop InstallState = "crashloop"
	InstallRevoked   InstallState = "revoked"
	InstallOutdated  InstallState = "outdated"
	InstallRemoved   InstallState = "removed" // its data wait 30 days (§9.4)
)

// SourceKind is where an installation came from (§2.4): its tier follows from it.
type SourceKind string

const (
	SourceCatalog    SourceKind = "catalog"
	SourceRegistry   SourceKind = "registry"
	SourceThirdParty SourceKind = "source" // a source the admin added (addon_sources)
	SourceLocal      SourceKind = "local"
)

// Install is an installation as the host runs it now with its grant from the database.
type Install struct {
	IID     string
	Ref     string
	Version string
	Tier    addonauth.Tier
	// State and StateReason are §11.4's.
	State       InstallState
	StateReason string
	// SourceKind is where it came from and SourceID the source an admin added, 0 for any other.
	SourceKind SourceKind
	SourceID   int64
	// ManifestSHA256 is the hex sha256 of the manifest of the installed version.
	ManifestSHA256 string
	// Epoch, RunningDigest, RunningManifestSHA256 and Addr are the host's: the container's epoch,
	// the digest it runs, the hex sha256 of the manifest it runs that by ("" when the host names
	// none) and its address on the bridge (127.0.0.1 for an external process, §11.3).
	Epoch                 int64
	RunningDigest         string
	RunningManifestSHA256 string
	Addr                  netip.Addr
	// StoppedByHost: the host holds the installation stopped by a mark of its own (§4.9), from the
	// panel's request, mikan addon stop on the server or five restarts. No credential of it holds
	// until the host takes the mark off, whatever State says yet.
	StoppedByHost bool
	// CredentialEpoch is the epoch of the bootstrap or bot token it was found by, which the
	// host keeps for the epoch before the current one as well: a credential of a past epoch
	// answers epoch_stale rather than an unknown one (§12.2). 0 when found by iid.
	CredentialEpoch int64
	// Grant is the grant of the build the host runs: the slot approved for RunningDigest,
	// current first. With neither it is current, or next without a current, and its digest
	// refuses the build (grant_digest). nil when the installation has no grant. The requests
	// with a mat_ go by it; the handshake and the bot token go by HandshakeGrant, next for an
	// update of the very image once the host runs it (RunsNext).
	Grant *GrantRecord
	// Next is the slot next: the grant of an update's build the host has not started yet, nil
	// without one. Once the host runs that build, Grant is Next.
	Next *GrantRecord
	// PublicChats: among the chats the admin granted it is one with a public name (§8.9), which counts
	// in the level of its grant (K7).
	PublicChats bool
}

// WithHostPart is inst with what the host said of it when read was found: how it runs, and the
// epoch of the credential it was found by. The transaction of a handshake reads the database anew
// and goes on by the runtime its token is issued for (Handshake).
func (inst Install) WithHostPart(read Install) Install {
	inst.Epoch, inst.Addr, inst.StoppedByHost = read.Epoch, read.Addr, read.StoppedByHost
	inst.RunningDigest, inst.RunningManifestSHA256 = read.RunningDigest, read.RunningManifestSHA256
	inst.CredentialEpoch = read.CredentialEpoch
	return inst
}

// GrantRecord is a row of addon_grants_v3: one slot of an installation's grant.
type GrantRecord struct {
	Slot GrantSlot
	Rev  int64
	// AskedRev is the rev the host is asked to run the build under (want_install.rev of host.yaml): that
	// of the approval, which an edit of the scopes since has left behind.
	AskedRev int64
	State    GrantState
	// Reason and SuspendedAt are the suspension's: "" and zero for an active grant.
	Reason      SuspendReason
	SuspendedAt time.Time
	Digest      string
	// ManifestSHA256 is the hex sha256 of the manifest approved, ConsentSHA256 the hash of
	// the window of consent the admin approved it in (§4.8).
	ManifestSHA256 string
	ConsentSHA256  string
	Permissions    addonauth.Grant
	// Allowlists are the allowlist budgets of a scope by name: users:create's tariffs.
	Allowlists map[string]map[string][]int64
	// Ranges are the range budgets of a scope by name: catalog:write's price_per_30d_bounds.
	Ranges   map[string]map[string]PriceRanges
	Segments map[string]Segment
	// ContactsWindowDays is contacts.window_days: 30 by default, 365 at most.
	ContactsWindowDays int
	// DeniedOptional are the optional scopes the admin did not give, Inactive what the
	// installation holds without it working and Events the types of the events it gets: what
	// the handshake tells of the grant (§12.2).
	DeniedOptional []string
	Inactive       []Inactive
	Events         []string
	// UIBundle is the sha256:… of the bundle of the manifest's pages, "" without one (§8.6).
	UIBundle string
	// PaymentProvider: the build is a payment adapter (ProvidesPayments). The store reads it from
	// the manifest it approves, whatever the approval says.
	PaymentProvider bool
	ApprovedBy      int64
	// ApprovedEpoch is the epoch the host ran the installation in when the slot was approved, by
	// the panel's memory of the host; 0 when it held none, as from a restart of the panel until
	// the host reports again. By a host that does not say which manifest it runs, an update of the
	// very image takes over in a later epoch alone (Install.RunsNext), so it is never approved
	// without one (ErrHostUnknown).
	ApprovedEpoch int64
	// DevUntil is the end of the owner's developer mode the grant was approved in (§2.8):
	// the installation acts in developer mode until then. Zero when approved outside of it.
	DevUntil time.Time
}

// PriceRanges are the bounds of a range budget by currency (budgets.yaml: kind range): the
// addon sets no price of a currency the admin gave no bounds for.
type PriceRanges map[string]PriceBounds

// PriceBounds bound a price in minor units of one currency.
type PriceBounds struct {
	Min int64 `json:"min"`
	Max int64 `json:"max"`
}

// Inactive is a contribution (Point) or a scope (Scope) of the manifest an installation holds
// without it working, and why (§3.4, §12.2): this panel does not support it, or its phase is
// not open yet.
type Inactive struct {
	Point  string `json:"point,omitempty"`
	Scope  string `json:"scope,omitempty"`
	Reason string `json:"reason"`
}

// HostApply is what the panel asks the host to run: an installation's approved build with the
// manifest it was approved with (§11.5).
type HostApply struct {
	IID            string
	Ref            string
	Version        string
	Digest         string
	ManifestSHA256 string
}

// Host is the host of addons v3 as the panel asks it to act (v3host.Host). A request goes after the
// transaction that changed the grant commits, never inside it: the host may be slow or away. What
// the host is to run it takes from the grants and the states as they are then, so an Apply it did
// not take is undone by a transaction of the caller's own, and Retract tells the host of that. How a
// build went, the host's refusal of it included, comes later, with the host's report.
type Host interface {
	// Apply asks the host to run the build of an installation, a new one or an update: to have the
	// host told, not to wait until the build runs. ErrHostOutdated: this host runs no addons v3.
	Apply(ctx context.Context, a HostApply) error
	// Retract asks the host to give up what the grant of an installation approves no more: an update
	// under a verdict, or an approval undone. What its grant still approves runs on. After the host
	// stopped an installation by itself it tells the host so what the states say since.
	Retract(ctx context.Context, iid string) error
	// GrantsChanged has the host told of a grant in force that changed under the build it runs: of the
	// new rev and of whether it holds the bot, which the host gives the bot token by. It does not wait
	// for that: the change holds for the addon already, whenever the host hears of it.
	GrantsChanged()
	// Stop asks the host to stop the installation's container at once (§4.9): not behind the
	// requests that wait for the host's lock. It returns once the host has cut the installation off.
	// When ctx ends first, that is an error and the request stands.
	Stop(ctx context.Context, iid string) error
}

// InstallStore loads an installation with its grant: one read of the database joined with
// the host's state, which the panel holds in memory.
type InstallStore interface {
	InstallByIID(ctx context.Context, iid string) (Install, error)
	// BootstrapOwner is the installation the host issued the bootstrap of a hex sha256 to and the
	// address it runs it at, from the host's state in memory: no read of the database.
	BootstrapOwner(sha256Hex string) (iid string, addr netip.Addr, ok bool)
	// InstallByBootstrap and InstallByBotToken find it by the hex sha256 of the credential. By the bot
	// token, which acts without a handshake, Version is that of the build of its epoch (HandshakeGrant).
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

// TokenStore keeps the session tokens. A change of a grant drops them in its own transaction
// (v3store.Grants), so a suspension and its tokens' end commit together.
type TokenStore interface {
	// IssueAccess stores rec and deletes the oldest tokens of (rec.IID, rec.Epoch) beyond
	// keep, in one short transaction after within ran in it: an error of within stores
	// nothing and comes back wrapped.
	IssueAccess(ctx context.Context, rec AccessRecord, keep int, within func(q *db.Queries) error) error
	AccessByHash(ctx context.Context, hash string) (AccessRecord, error)
}

// Handshake is the grant's side of a handshake (§11.5, §12.2), in the transaction that issues
// its session token.
type Handshake interface {
	// Exchange reads inst's installation anew in q, its row locked until q ends, so that a
	// suspension, a stop or a removal that committed meanwhile is seen; the host's part of
	// inst stays (Install.WithHostPart), the epoch of its credential included. It checks the
	// installation again by CheckHandshake at now, then the build that runs takes its grant:
	// next becomes current when it is that build's (Install.RunsNext), with a rev past both
	// slots', so the grant in force never goes back to a rev the addon has seen; and an
	// installation installing runs. The answer is the installation as the session's principal
	// sees it, its Grant the slot in force.
	Exchange(ctx context.Context, q *db.Queries, inst Install, now time.Time) (Install, error)
}

// HandshakeObserver hears of a handshake once its transaction has committed: inst is the installation
// as the session's principal sees it, its Grant the slot in force. The host waits for the handshake
// of a build it started and goes back to the one before without it (§11.5), so it is to know. An
// addon renews its session the same way every few minutes: the observer tells the first one of an
// epoch from the others.
type HandshakeObserver interface {
	Handshaken(inst Install)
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
	// RecordOwn notes, in the transaction that creates the objects, that iid created them. An
	// object told of again, as an invoice given to its buyer a second time, stays as it is.
	RecordOwn(ctx context.Context, q *db.Queries, iid string, objects []ObjectKey) error
	// IsContact: the account wrote to iid's addon at or after since.
	IsContact(ctx context.Context, iid string, tgID int64, since time.Time) (bool, error)
}

// Idempotency keys live a day, and those of events (evt:<event id>:<action>) the installation got
// eight days, longer than the seven the event feed keeps (§6.7). A key that names an event it did
// not get is as any other: a made-up one keeps nothing longer.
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

// AnswerLost is the status of a key whose action happened and whose answer the panel does not
// have: it is not there yet, was too large, or was lost with a stop of the panel in between. The
// action must not run again.
const AnswerLost = 0

// IdempotencyRecord is a row of addon_idempotency: the answer of the action a key ran, one
// KeptAnswer takes, or AnswerLost.
type IdempotencyRecord struct {
	IID           string
	Key           string
	RequestSHA256 string // of the method, the address and the body
	Status        int
	Body          []byte
	CreatedAt     time.Time
	ExpiresAt     time.Time
}

// IdempotencyStore keeps the keys of the actions that happened with their answers (§6.7): the
// key in the action's own transaction, so it is there if and only if the action is, the answer
// after it. A key in flight is the middleware's to hold (AddonGate in internal/panel/api), as the
// panel is one process.
type IdempotencyStore interface {
	// Stored is the live answer of the key: replayed when the hash matches, 422
	// idempotency_mismatch when it does not; AnswerLost is 409 idempotency_answer_lost.
	Stored(ctx context.Context, q *db.Queries, iid, key string, now time.Time) (IdempotencyRecord, bool, error)
	// Reserve takes the key of rec for the action whose transaction q is, as AnswerLost, for the
	// key's term from rec.CreatedAt. false: the key is taken and alive, and the caller rolls the
	// action back.
	Reserve(ctx context.Context, q *db.Queries, rec IdempotencyRecord) (bool, error)
	// Finish keeps the answer, one KeptAnswer takes, of the action that took the key.
	Finish(ctx context.Context, q *db.Queries, iid, key string, status int, body []byte) error
	// Release frees the key of an action that was taken back.
	Release(ctx context.Context, q *db.Queries, iid, key string) error
	// KeptBytes is how much the answers kept for iid take.
	KeptBytes(ctx context.Context, iid string) (int64, error)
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

// SpendOf is amount of a windowed budget of scope in its window at now, by the grant of p: a budget the
// grant leaves at zero is closed.
func SpendOf(p Principal, scope, budget string, amount int64, now time.Time) BudgetSpend {
	window := BudgetWindows[spec.Budgets[budget].Window]
	return BudgetSpend{IID: p.IID, Scope: scope, Budget: budget, WindowStart: now.UTC().Truncate(window),
		Amount: amount, Limit: p.Grant[scope].Limits[budget]}
}

// WindowEnd is when the window of s ends and the budget is whole again.
func (s BudgetSpend) WindowEnd() time.Time {
	return s.WindowStart.Add(BudgetWindows[spec.Budgets[s.Budget].Window])
}

// BudgetStore spends budgets by a conditional write in the caller's transaction, so a retry
// of Store.Tx does not spend twice and a race does not pass the limit: INSERT … ON CONFLICT
// (iid, scope, budget, window_start) DO UPDATE SET used = used + $amount WHERE used + $amount
// <= $limit.
type BudgetStore interface {
	// Spend is false when the limit would be passed: the caller rolls the action back and
	// answers 429 budget_exhausted with Retry-After to the window's end, 403 for a Limit of 0.
	Spend(ctx context.Context, q *db.Queries, s BudgetSpend) (bool, error)
	// Refund gives back a spending of a call the handler refused (4xx): nothing happened, so
	// it costs the addon nothing of what the admin allowed for actions.
	Refund(ctx context.Context, q *db.Queries, s BudgetSpend) error
}
