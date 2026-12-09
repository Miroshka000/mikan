package domain

import (
	"context"

	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

// EndpointName is the TLS name the subscriptions give the clients of node n, and so the name
// its TLS inbounds that set none of their own answer and its SNI router routes them by
// (proto.SNINames): the node's domain, or the panel's on the panel's own node, which has no
// domain of its own. "" when there is none: a node, or a panel, at its address.
func EndpointName(ctx context.Context, set *settings.Settings, n db.Node) (string, error) {
	if n.Address != "" {
		return n.Domain, nil
	}
	return set.String(ctx, settings.KeyDomain)
}
