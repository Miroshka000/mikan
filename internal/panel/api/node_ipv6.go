package api

import (
	"context"
	"strings"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/db"
)

// checkEgress refuses to send all of node id's traffic out over IPv6 alone while the node
// does not reach the internet over IPv6: none of its users would get anywhere. A way kept as
// it was is not asked about again.
func (h *handlers) checkEgress(ctx context.Context, id int64, egress *string) error {
	if egress == nil || strings.ToLower(strings.TrimSpace(*egress)) != nodeapi.IPVersion6 {
		return nil
	}
	n, err := h.getNode(ctx, id)
	if err != nil || n.EgressIpVersion == nodeapi.IPVersion6 || h.nodeIPv6(n).OK {
		return err
	}
	return fieldErr("body.egress_ip_version", "ipv6_no_internet")
}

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
