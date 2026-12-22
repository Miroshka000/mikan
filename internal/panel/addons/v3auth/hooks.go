package v3auth

import (
	"context"
	"fmt"
	"time"
)

// InboxRevoker is the inbox as a change of a grant needs it (§4.9): Revoke wakes the
// installation's polls that wait with nothing and refuses the callers that wait for its
// answer, so nothing it was handed outlives a suspension, a stop or a removal.
type InboxRevoker interface {
	Revoke(iid string)
}

// hostStopTimeout bounds how long a stop waits for the host to take it.
const hostStopTimeout = 10 * time.Second

// Hooks are what follows a change of a grant once its transaction commits, never inside it:
// the inbox and the host are outside the database.
type Hooks struct {
	// Inbox is nil until the inbox of addons v3 runs.
	Inbox InboxRevoker
	// Host is nil until the host of addons v3 comes (step 6 of §19).
	Host Host
}

// Revoked follows a transaction that ended what a build of an installation may do (a suspension,
// a stop, a removal): the inbox lets go of what waits, then the host stops the container. What
// the panel holds of the host's state (v3store.HostTable) is the host's to change: by the mark of
// the stop it reports no credential opens anything. The grant changed and the session tokens
// of the build it ended are gone whatever the host answers: a container it did not stop has no
// mat_ of that build to act by, and its handshake and its bot token, which the host keeps until
// the stop, are refused, as both go by the grant of the build of their epoch
// (Install.HandshakeGrant) and the installation's state. The stop outlives ctx, the admin's
// request gone with its connection included: the change committed, so the host is asked all the
// same, for hostStopTimeout.
func (h Hooks) Revoked(ctx context.Context, iid string) error {
	if h.Inbox != nil {
		h.Inbox.Revoke(iid)
	}
	if h.Host == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), hostStopTimeout)
	defer cancel()
	if err := h.Host.Stop(ctx, iid); err != nil {
		return fmt.Errorf("v3auth: the host did not stop %s: %w", iid, err)
	}
	return nil
}
