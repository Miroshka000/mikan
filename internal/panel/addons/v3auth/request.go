package v3auth

import (
	"errors"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// GrantRequestEvery is how often an installation may ask for one scope (§4.8).
const GrantRequestEvery = 7 * 24 * time.Hour

// RequestState is how the request of an installation for a scope stands (§4.8).
type RequestState string

const (
	RequestPending RequestState = "pending" // the admin has not answered
	RequestGranted RequestState = "granted" // the grant holds the scope
	RequestDenied  RequestState = "denied"  // refused; the addon may ask again in its time
	RequestNever   RequestState = "never"   // the admin asked not to be asked for the scope again
)

// GrantRequest is the last request of an installation for a scope.
type GrantRequest struct {
	Scope string
	// Why is what the addon said of it, clean enough to be shown (spec.CleanText).
	Why         manifest.Text
	State       RequestState
	RequestedAt time.Time
	// AnsweredAt is zero while the request waits.
	AnsweredAt time.Time
}

var (
	// ErrNotOffered: a scope the admin has nothing to say of. The manifest does not ask it, or he
	// gave it, or it waits for a later phase of the panel (§3.4).
	ErrNotOffered = errors.New("v3auth: the scope is none the admin did not give")
	// ErrSegmentWanted: the scope is over a segment, whose predicate the admin picks: he gives it by
	// a change of the grant, as a segment without one is never granted (Р7).
	ErrSegmentWanted = errors.New("v3auth: the scope wants a segment")
	// ErrExclusive: the scope has one holder on the panel (bot:holder), which changes hands apart
	// (Р37): given by a mere yes, it would have two.
	ErrExclusive = errors.New("v3auth: the scope has one holder on the panel")
	// ErrNeedsScope: the scope does nothing without another one, which the grant does not hold
	// (spec.MissingScope), as bot:notices without bot:holder.
	ErrNeedsScope = errors.New("v3auth: the scope needs another one the grant does not hold")
)

// AskedTooSoonError refuses a request for a scope the installation asked for less than
// GrantRequestEvery ago, whatever the admin answered: Wait is how long it is to wait.
type AskedTooSoonError struct {
	Wait time.Duration
}

func (e *AskedTooSoonError) Error() string {
	return "v3auth: the scope was asked for less than " + GrantRequestEvery.String() + " ago"
}
