package v3auth

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// EgressPolicy is what the installations may reach outside (§10.4) as a change of a grant needs it:
// Drop writes the policy the egress proxy goes by without iid before it returns, so the proxy cuts
// the tunnels of the installation and opens it none.
type EgressPolicy interface {
	Drop(iid string) error
}

// InboxRevoker is the inbox as a change of a grant needs it (§4.9): Revoke wakes the
// installation's polls that wait with nothing and refuses the callers that wait for its
// answer, so nothing it was handed outlives a suspension, a stop or a removal.
type InboxRevoker interface {
	Revoke(iid string)
}

// FetchCanceler is net/fetch as a change of a grant needs it (§9.3): Cancel ends the requests the
// panel makes for the installation at the moment.
type FetchCanceler interface {
	Cancel(iid string)
}

// BotRevoker is the bot's holder as a change of a grant needs it (§8.2): Revoke ends the
// installation's getUpdates that waits and its calls that wait for their turn to go to Telegram.
type BotRevoker interface {
	Revoke(iid string)
}

// hostStopTimeout bounds how long a stop waits for the host to take it.
const hostStopTimeout = 10 * time.Second

// Hooks are what follows a change of a grant once its transaction commits, never inside it:
// the policy of egress, the inbox, the requests in flight and the host are outside the database.
type Hooks struct {
	// Egress is nil until the panel writes the policy of the egress proxy (step 6 of §19).
	Egress EgressPolicy
	// Inbox is nil until the inbox of addons v3 runs.
	Inbox InboxRevoker
	// Fetches is nil until the panel makes requests for addons (step 6 of §19).
	Fetches FetchCanceler
	// Bot is nil where addons v3 are off.
	Bot BotRevoker
	// Host is nil where addons v3 are off.
	Host Host
}

// Revoked follows a transaction that ended what the build in force of an installation may do (a
// suspension, a stop, a removal). What the installation still has under way ends first, its tunnels,
// its polls, its requests and its calls as the bot, and then the host stops the container, which may take seconds. What
// the panel holds of the host's state (v3store.HostTable) is the host's to change: by the mark of
// the stop it reports no credential opens anything. The grant changed and the session tokens
// of the build it ended are gone whatever the host answers: a container it did not stop has no
// mat_ of that build to act by, and its handshake and its bot token, which the host keeps until
// the stop, are refused, as both go by the grant of the build of their epoch
// (Install.HandshakeGrant) and the installation's state. The stop outlives ctx, the admin's
// request gone with its connection included: the change committed, so the host is asked all the
// same, for hostStopTimeout. Each part is told whatever the others answered.
func (h Hooks) Revoked(ctx context.Context, iid string) error {
	var errs []error
	if h.Egress != nil {
		if err := h.Egress.Drop(iid); err != nil {
			errs = append(errs, fmt.Errorf("v3auth: the policy of egress still has %s: %w", iid, err))
		}
	}
	if h.Inbox != nil {
		h.Inbox.Revoke(iid)
	}
	if h.Fetches != nil {
		h.Fetches.Cancel(iid)
	}
	if h.Bot != nil {
		h.Bot.Revoke(iid)
	}
	if h.Host != nil {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), hostStopTimeout)
		defer cancel()
		if err := h.Host.Stop(ctx, iid); err != nil {
			errs = append(errs, fmt.Errorf("v3auth: the host did not stop %s: %w", iid, err))
		}
	}
	return errors.Join(errs...)
}

// Retracted follows a transaction that took back the approval of an update the host was asked for (a
// verdict of the trust scanner on that build alone): the host gives the update up and goes on with
// the build in force, or back to it. Nothing of the build in force ends, so nobody else is told.
func (h Hooks) Retracted(ctx context.Context, iid string) error {
	if h.Host == nil {
		return nil
	}
	if err := h.Host.Retract(ctx, iid); err != nil {
		return fmt.Errorf("v3auth: the host was not told to give up the update of %s: %w", iid, err)
	}
	return nil
}
