package nodesync

import (
	"context"
	"errors"
	"io"

	"mikan/internal/nodeapi"
)

// The server's routing on the nodes (WF-4). Contract: GeoFiles, SetGeo and ProbeExt are
// fixed for the panel's wiring and the API; the rest of the work fills them in.

// GeoFiles are the panel's geo bases as the nodes get them (internal/panel/geo).
type GeoFiles interface {
	// Asset is the loaded base of kind (nodeapi.GeoSite, nodeapi.GeoIP); false without one.
	Asset(kind string) (nodeapi.GeoAsset, bool)
	// Open reads it, with its hash and size.
	Open(kind string) (io.ReadCloser, nodeapi.GeoAsset, error)
}

// SetGeo gives the nodes' sync the panel's geo bases; call it before Run. Without them a
// node's GEOSITE and GEOIP rules have no base and the node leaves them out.
func (m *Manager) SetGeo(g GeoFiles) { m.geo = g }

var errProbeExtTODO = errors.New("nodesync: ProbeExt is not implemented yet")

// ProbeExt checks the internet from node id through an external proxy given whole, which the
// node builds for the check alone and drops after it: an external proxy can be tried from
// any node, whether its rules use it or not.
func (m *Manager) ProbeExt(ctx context.Context, id int64, e nodeapi.ExtOutbound) (nodeapi.ProbeResult, error) {
	return nodeapi.ProbeResult{}, errProbeExtTODO
}
