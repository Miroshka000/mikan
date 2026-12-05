package nodesync

import (
	"context"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/db"
)

// relayIPv6Since is the first node version whose relay listens over IPv6 as well.
const relayIPv6Since = "0.5.2.1-rc.16"

// RelaysOverIPv6 says whether a node that reported version v has its relay listen over IPv6
// as well (since).
func RelaysOverIPv6(v string) bool { return since(v, relayIPv6Since) }

// nodeIPv6 is what the panel knows of node n's IPv6 for a cascade: the admin's address, and
// what the node said of its own at its last health check. Until it answers after a restart
// of the panel, it is what the database kept from before, and a change the node reports is
// written there: the links to it go the same way right after a restart as before it.
func (m *Manager) nodeIPv6(ctx context.Context, n db.Node) domain.NodeIPv6 {
	v := domain.NodeIPv6{Host: n.Ipv6Host, Detected: n.Ipv6Detected, OK: n.Ipv6Ok != 0}
	hv, ok := m.Health(n.ID)
	if !ok || !hv.OK {
		return v
	}
	addr, up, known := domain.ReportedIPv6(hv.Health.IPv6)
	if !known || addr == v.Detected && up == v.OK {
		return v
	}
	v.Detected, v.OK = addr, up
	if err := m.st.Q.SetNodeIPv6Seen(ctx, db.SetNodeIPv6SeenParams{Ipv6Detected: addr, Ipv6Ok: domain.Flag(up), ID: n.ID}); err != nil {
		m.log.Warn("keep the node's IPv6", "node", n.ID, "err", err)
	}
	return v
}
