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

// ErrNotOffered: a scope the admin has nothing to say of. The manifest does not ask it, or he
// gave it, or it waits for a later phase of the panel (§3.4).
var ErrNotOffered = errors.New("v3auth: the scope is none the admin did not give")

// AskedTooSoonError refuses a request for a scope the installation asked for less than
// GrantRequestEvery ago, whatever the admin answered: Wait is how long it is to wait.
type AskedTooSoonError struct {
	Wait time.Duration
}

func (e *AskedTooSoonError) Error() string {
	return "v3auth: the scope was asked for less than " + GrantRequestEvery.String() + " ago"
}
