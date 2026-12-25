package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/nodesync"
)

// The server's routing on one node: its profiles, how it applied them, the check of a way
// out from it and the route test.

// What the panel sees wrong with a node's routing (RoutingWarning.Code).
const (
	warnNodeOffline   = "node_offline"
	warnNodeOutdated  = "node_outdated"
	warnGeoPending    = "geo_pending"
	warnXHTTPOutdated = "xhttp_outdated"
)

// The domain answers a node that is not there with ErrNotFound (404) on its own, and refuses
// a list that names a profile twice or one that is not there, in the transaction that saves it.

func (h *handlers) getNodeRouting(ctx context.Context, in *routingIDInput) (*nodeRoutingOutput, error) {
	ps, err := h.d.Routing.NodeProfiles(ctx, in.ID)
	if err != nil {
		return nil, routingError(err)
	}
	return h.nodeRoutingView(ctx, in.ID, ps)
}

func (h *handlers) putNodeRouting(ctx context.Context, in *nodeRoutingPutInput) (*nodeRoutingOutput, error) {
	ps, err := h.d.Routing.SetNodeProfiles(ctx, in.ID, in.Body.Profiles)
	if err != nil {
		return nil, routingError(err)
	}
	h.routingChanged(ctx, "node.routing.update", "node", in.ID, map[string]any{"profiles": ps})
	return h.nodeRoutingView(ctx, in.ID, ps)
}

// nodeRoutingView is node id's profiles ps, how the node applied them by its last answer,
// and what the panel sees wrong besides.
func (h *handlers) nodeRoutingView(ctx context.Context, id int64, ps []domain.NodeProfile) (*nodeRoutingOutput, error) {
	v := NodeRoutingView{Profiles: ps, Warnings: []RoutingWarning{}}
	var hv nodesync.HealthView
	if h.d.Nodes != nil {
		hv, _ = h.d.Nodes.Health(id)
	}
	switch {
	case !hv.OK:
		v.Warnings = append(v.Warnings, RoutingWarning{Code: warnNodeOffline})
	case hv.Health.Routing == nil:
		// A node older than the routing answers without it, and runs none of its rules.
		if slices.ContainsFunc(ps, func(p domain.NodeProfile) bool { return p.Enabled }) {
			v.Warnings = append(v.Warnings, RoutingWarning{Code: warnNodeOutdated})
		}
	default:
		v.Status = hv.Health.Routing
		pending, err := h.geoPending(ctx, ps, hv.Health.Routing.Geo)
		if err != nil {
			return nil, err
		}
		v.Warnings = append(v.Warnings, pending...)
		xhttp, err := h.xhttpOutdated(ctx, hv.Health)
		if err != nil {
			return nil, err
		}
		if xhttp {
			v.Warnings = append(v.Warnings, RoutingWarning{Code: warnXHTTPOutdated})
		}
	}
	return &nodeRoutingOutput{Body: v}, nil
}

// xhttpOutdated says whether a node older than the external proxies over XHTTP
// (nodeapi.ExtXHTTPSince) left one out by its health report: it takes XHTTP for a value it
// does not know, and the report says no more than that.
func (h *handlers) xhttpOutdated(ctx context.Context, health nodeapi.Health) (bool, error) {
	if !nodeapi.VersionLacks(health.Version, nodeapi.ExtXHTTPSince) {
		return false, nil
	}
	var invalid []int64
	for _, s := range health.Routing.Skipped {
		if prefix, id, ok := nodeapi.RouteName(s.Name); ok && prefix == nodeapi.PrefixExt && s.Reason == nodeapi.SkipInvalid {
			invalid = append(invalid, id)
		}
	}
	if len(invalid) == 0 {
		return false, nil
	}
	outbounds, err := h.d.Routing.ListOutbounds(ctx)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(outbounds, func(o domain.EgressOutbound) bool {
		return o.Config.Network == "xhttp" && slices.Contains(invalid, o.ID)
	}), nil
}

// geoPending are the geo bases a node's rules need that it does not hold as the panel does
// (held: kind → SHA-256, as the node reported it). Until the nodes' sync sends one, the node
// leaves out the rules that name it.
func (h *handlers) geoPending(ctx context.Context, ps []domain.NodeProfile, held map[string]string) ([]RoutingWarning, error) {
	bases := h.d.Routing.Geo
	if bases == nil {
		return nil, nil
	}
	var stale []string
	for _, kind := range geoBaseKinds {
		if a, ok := bases.Asset(kind); ok && held[kind] != a.SHA256 {
			stale = append(stale, kind)
		}
	}
	if len(stale) == 0 {
		return nil, nil
	}
	all, err := h.d.Routing.ListProfiles(ctx)
	if err != nil {
		return nil, err
	}
	need := geoKinds(all, ps)
	var out []RoutingWarning
	for _, kind := range stale {
		if need[kind] {
			out = append(out, RoutingWarning{Code: warnGeoPending, Kind: kind})
		}
	}
	return out, nil
}

// geoKinds are the kinds of geo base the enabled rules of the profiles a node runs (mine, the
// enabled ones) name.
func geoKinds(all []domain.RoutingProfile, mine []domain.NodeProfile) map[string]bool {
	on := map[int64]bool{}
	for _, p := range mine {
		on[p.ProfileID] = on[p.ProfileID] || p.Enabled
	}
	need := map[string]bool{}
	for _, p := range all {
		if !on[p.ID] {
			continue
		}
		for _, r := range p.Rules {
			if r.Enabled {
				need[nodeapi.GeoSite] = need[nodeapi.GeoSite] || len(r.Match.Geosites) > 0
				need[nodeapi.GeoIP] = need[nodeapi.GeoIP] || len(r.Match.GeoIPs) > 0
			}
		}
	}
	return need
}

func (h *handlers) probeNodeRouting(ctx context.Context, in *nodeRoutingProbeInput) (*nodeRoutingProbeOutput, error) {
	if _, err := h.getNode(ctx, in.ID); err != nil {
		return nil, err
	}
	if h.d.Nodes == nil {
		return nil, huma.Error409Conflict("nodes_disabled")
	}
	target := in.Body.Target
	prefix, id, ok := nodeapi.RouteName(target)
	if !ok {
		return nil, fieldErrValue("body.target", "routing_probe_target", target)
	}
	if prefix == nodeapi.PrefixExt {
		return h.probeExt(ctx, in.ID, id, target)
	}
	p, err := h.d.Nodes.Probe(ctx, in.ID, target)
	if err != nil {
		return nil, h.probeError(err, in.ID, target)
	}
	return &nodeRoutingProbeOutput{Body: *probeView(p)}, nil
}

// probeExt checks external proxy id from the node, which builds it from the panel's record,
// the secret with it, for the check alone: a proxy is tried before any rule leads to it. The
// node's words come back without the secret, should they carry it.
func (h *handlers) probeExt(ctx context.Context, node, id int64, target string) (*nodeRoutingProbeOutput, error) {
	o, err := h.d.Routing.OutboundSecret(ctx, id)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, fieldErrValue("body.target", "routing_target_missing", target)
	}
	if err != nil {
		return nil, err
	}
	ext := domain.ExtFor(o)
	// An older node takes XHTTP for a value it does not know: the proxy is right, the node is not.
	if hv, ok := h.d.Nodes.Health(node); ok && ext.Network == "xhttp" && nodeapi.VersionLacks(hv.Health.Version, nodeapi.ExtXHTTPSince) {
		return nil, huma.Error409Conflict("node_too_old")
	}
	p, err := h.d.Nodes.ProbeExt(ctx, node, ext)
	if err != nil {
		return nil, h.probeError(err, node, target)
	}
	v := probeView(p)
	if ext.Secret != "" {
		v.Error = strings.ReplaceAll(v.Error, ext.Secret, "***")
	}
	return &nodeRoutingProbeOutput{Body: *v}, nil
}

// probeError is the API's answer to a check the node did not run: the way out is not in the
// config it runs, the node would not build the external proxy, the node is older than the
// check, or it did not answer. A node's refusal is logged by its code alone: its words may
// carry the proxy's settings.
func (h *handlers) probeError(err error, node int64, target string) error {
	var ne *nodeapi.Error
	switch {
	case probeNotApplied(err):
		return fieldErrValue("body.target", "routing_probe_target", target)
	case nodePredates(err):
		return huma.Error409Conflict("node_too_old")
	case errors.As(err, &ne) && ne.Code == nodeapi.CodeInvalidExt:
		// The node checks a proxy as the panel did when it saved it (nodeapi.CheckExt): they
		// differ only between versions, and the proxy is to be saved anew.
		return fieldErrValue("body.target", "routing_ext_invalid", target)
	case errors.As(err, &ne):
		h.d.Log.Warn("routing probe", "node", node, "target", target, "code", ne.Code)
	default:
		h.d.Log.Warn("routing probe", "node", node, "target", target, "err", err)
	}
	return huma.Error502BadGateway("node_unavailable")
}

// probeNotApplied: the node's applied config has no such outbound (yet).
func probeNotApplied(err error) bool {
	var ne *nodeapi.Error
	return errors.As(err, &ne) && ne.Code == nodeapi.CodeNoSuchOutbound
}

// nodePredates: the node is older than the path it was asked at.
func nodePredates(err error) bool {
	var se *nodeapi.StatusError
	return errors.As(err, &se) && (se.Status == http.StatusNotFound || se.Status == http.StatusMethodNotAllowed)
}

// testNodeRouting is the route test; the domain refuses a host that is neither an address nor
// a name (routing_test_host), and a test of transit that names a client or an inbound
// (routing_test_transit) or comes to a node with no relay (routing_test_no_relay). Whether the
// node's release runs the transit rules is the version it reported (transitOutdated), which
// the domain does not see.
func (h *handlers) testNodeRouting(ctx context.Context, in *nodeRoutingTestInput) (*nodeRoutingTestOutput, error) {
	res, err := h.d.Routing.EvaluateRoute(ctx, in.ID, in.Body, h.transitOutdated)
	if err != nil {
		return nil, routingError(err)
	}
	return &nodeRoutingTestOutput{Body: res}, nil
}
