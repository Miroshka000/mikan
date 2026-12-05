package api

import (
	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/db"
)

// nodeIPv6 is what the panel knows of node n's IPv6: the admin's address, and what the node
// said of its own at its last health check, or as the database kept it while the node has
// not answered since the panel started.
func (h *handlers) nodeIPv6(n db.Node) domain.NodeIPv6 {
	v := domain.NodeIPv6{Host: n.Ipv6Host, Detected: n.Ipv6Detected, OK: n.Ipv6Ok != 0}
	if h.d.Nodes == nil {
		return v
	}
	hv, ok := h.d.Nodes.Health(n.ID)
	if !ok || !hv.OK {
		return v
	}
	if addr, up, known := domain.ReportedIPv6(hv.Health.IPv6); known {
		v.Detected, v.OK = addr, up
	}
	return v
}
