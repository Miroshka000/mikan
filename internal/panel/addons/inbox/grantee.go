package inbox

import (
	"context"
	"net/netip"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
)

// GranteeOf is the installation of p with the lanes its grant gives.
func GranteeOf(p v3auth.Principal) Grantee {
	return Grantee{Principal: p, Lanes: GrantedLanes(p)}
}

// GrantedLanes are the lanes of the installation of p (inbox.lanes of the handshake), in the order
// a poll fills its answer in: those something may come to it in, and no other. An installation that
// leaves a lane of its callers silent shows as degraded (Healths), so one that has no work in a
// lane is not given it.
func GrantedLanes(p v3auth.Principal) []string {
	var lanes []string
	for _, lane := range spec.LaneOrder {
		if gives(p, lane) {
			lanes = append(lanes, lane)
		}
	}
	return lanes
}

// gives: something comes to the installation of p in lane, in the phase the panel has open. The
// kinds of control are of the protocol itself or of the settings any addon may have; those of
// interactive come from the pages of the addon (ui.rpc) until the bot and the routes open.
func gives(p v3auth.Principal, lane string) bool {
	switch lane {
	case laneControl:
		return true
	case laneInteractive:
		return p.UIBundle != ""
	case lanePayments:
		return p.PaymentProvider
	case laneEvents:
		return GivesEvents(p)
	}
	return false
}

// TokenReader checks the token of a request and its address, and reads the grant (v3auth.Tokens).
type TokenReader interface {
	Authenticate(ctx context.Context, token string, peer netip.Addr) (v3auth.Principal, error)
}

// TokenGrantees read the credential of a poll as the middleware of the addon API read it: by the
// token service.
type TokenGrantees struct {
	Tokens TokenReader
}

var _ Grantees = TokenGrantees{}

// Grantee implements Grantees.
func (g TokenGrantees) Grantee(ctx context.Context, c Credential) (Grantee, error) {
	p, err := g.Tokens.Authenticate(ctx, c.Token, c.Peer)
	if err != nil {
		return Grantee{}, err
	}
	return GranteeOf(p), nil
}
