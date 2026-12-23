package v3auth

import (
	"context"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/audit"
)

// Credential is what a request of an addon came with.
type Credential string

const (
	// CredentialAccess is a session token mat_ from create-addon-session.
	CredentialAccess Credential = "access"
	// CredentialBot is the bot holder's token <n>:mbt_ on the Bot API proxy (§8.2).
	CredentialBot Credential = "bot"
)

// Principal is the installation a request acts for: who it is, which build of it runs and
// what the admin approved for that build. It is read anew on every request (§4.9), so a
// narrowed grant or a suspension holds from the next one.
type Principal struct {
	IID     string
	Ref     string // publisher/name, for the audit and the handshake
	Version string
	Epoch   int64 // the host's epoch of the container: a token of an older one is stale
	Tier    addonauth.Tier
	// DevMode: the grant was approved in the owner's developer mode for a local installation,
	// and the mode is not over (GrantRecord.DevUntil, §2.8).
	DevMode bool
	// Digest is the running build's; a token is bound to it and the grant must name it.
	Digest string
	// ManifestSHA256 is the hex sha256 of the manifest that build was approved by: the secrets of its
	// requests are the ones it declares (§9.3).
	ManifestSHA256 string
	GrantRev       int64
	Grant          addonauth.Grant
	// Allowlists are the ids an allowlist budget of a scope lets through, by scope and budget
	// (users:create: tariffs). A list the admin left empty, or none, lets nothing through.
	Allowlists map[string]map[string][]int64
	// Ranges are the bounds of the range budgets by scope and budget (catalog:write:
	// price_per_30d_bounds). A currency without bounds takes no price.
	Ranges map[string]map[string]PriceRanges
	// Segments are the predicates of the permissions with objects segment, by scope.
	Segments map[string]Segment
	// ContactsWindow is how far back a contact opens the account (§4.1, contacts.window_days).
	ContactsWindow time.Duration
	// Events are the types of the events the build subscribes to (GrantRecord.Events): it gets
	// those whose group's scope Grant holds (SubscribedEvents).
	Events []string
	// UIBundle is the sha256:… of the bundle of pages the manifest approved for this build
	// names, the one it uploads (§8.6); "" without pages.
	UIBundle string
	// PaymentProvider: the build that runs is a payment adapter (§8.14), so what the panel has for
	// one is its installation's: the payments lane of the inbox.
	PaymentProvider bool
	// OwnerAdminID is the admin who approved the grant: the one told of exhausted budgets and
	// whose developer mode DevMode is. It is never the request's session (sessionOf stays zero).
	OwnerAdminID int64
	Via          Credential
	// Scope is the scope the call was decided under, its operation's, or the first of its body's when
	// the body sets fields of other scopes alone: what the answer shows goes by the fields of that
	// permission. "" for an operation of the addon's own (addon_api.yaml).
	Scope string
	// BodyFields are the fields of the body that scopes besides the operation's have opened to the
	// call (Mark.BodyScopes).
	BodyFields []string
	// Selector is the one of that permission that opened what the call reads (activity.SelectorOf).
	Selector addonauth.Selector
	// Interaction is the live Mikan-Interaction of the request; nil without one. The
	// subscriber of an account operation is its, never the body's (§4.7).
	Interaction *Interaction
}

// Segment is the admin's predicate of a permission with objects segment (§4.1). An empty
// list does not narrow; every list given must hold for the subscription.
type Segment struct {
	Tariffs []int64  `json:"tariffs,omitempty"`
	Groups  []int64  `json:"groups,omitempty"`
	Folders []int64  `json:"folders,omitempty"`
	Tags    []string `json:"tags,omitempty"`
	States  []string `json:"states,omitempty"`
	// Annotations are x.<ns>.<key> values the subscription must carry.
	Annotations map[string]string `json:"annotations,omitempty"`
}

// Empty: the predicate has no list with anything in it and no annotation, {} and
// {"tariffs": []} alike. A list left empty does not narrow, so an empty predicate would open
// every subscription: a grant refuses one (Approval.Check, Narrowed), migration 0105 refuses
// to store one, and the resolver opens nothing by one (§4.1).
func (s Segment) Empty() bool {
	return len(s.Tariffs) == 0 && len(s.Groups) == 0 && len(s.Folders) == 0 && len(s.Tags) == 0 &&
		len(s.States) == 0 && len(s.Annotations) == 0
}

// Actor is how the audit names the installation: "addon:<iid>", with AdminID 0 (§6.9).
func (p Principal) Actor() string { return audit.AddonActor(p.IID) }

type ctxKey int

const (
	keyPrincipal ctxKey = iota
	keyAddonListener
	keyListFilter
)

// WithPrincipal is ctx of a request the addon middleware let in.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, keyPrincipal, p)
}

// PrincipalOf is the installation a request acts for; false: not an addon's request.
func PrincipalOf(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(keyPrincipal).(Principal)
	return p, ok
}

// WithAddonListener marks a request that came in on the addon listener. Only that listener's
// handler sets it, before the API's middleware chooses its branch.
func WithAddonListener(ctx context.Context) context.Context {
	return context.WithValue(ctx, keyAddonListener, true)
}

// OnAddonListener: the request came in on the addon listener.
func OnAddonListener(ctx context.Context) bool {
	on, _ := ctx.Value(keyAddonListener).(bool)
	return on
}
