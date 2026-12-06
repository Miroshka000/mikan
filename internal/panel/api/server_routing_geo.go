package api

import (
	"context"
	"errors"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/geo"
)

// The geo bases of the server's routing, which the panel downloads and the nodes get from it
// (internal/panel/geo). A panel without them (no data directory) shows none loaded and
// refuses to download.

// geoBaseKinds are the bases, in the order the pages show them.
var geoBaseKinds = []string{nodeapi.GeoSite, nodeapi.GeoIP}

func (h *handlers) getRoutingGeo(ctx context.Context, _ *struct{}) (*routingGeoOutput, error) {
	if h.d.RoutingGeo == nil {
		return &routingGeoOutput{Body: geo.GeoStatus{
			Geosite: geo.GeoBase{Kind: nodeapi.GeoSite, URL: geo.DefaultGeositeURL},
			GeoIP:   geo.GeoBase{Kind: nodeapi.GeoIP, URL: geo.DefaultGeoIPURL},
		}}, nil
	}
	st, err := h.d.RoutingGeo.Status(ctx)
	if err != nil {
		return nil, err
	}
	return &routingGeoOutput{Body: st}, nil
}

func (h *handlers) updateRoutingGeo(ctx context.Context, in *routingGeoUpdateInput) (*routingGeoOutput, error) {
	if h.d.RoutingGeo == nil {
		return nil, huma.Error409Conflict("geo_unavailable")
	}
	c := in.Body
	st, err := h.d.RoutingGeo.Configure(ctx, c)
	if err != nil {
		return nil, routingError(err)
	}
	// The addresses stay out of the journal: one may carry a token of a private mirror.
	details := map[string]any{"custom_geosite_url": c.GeositeURL != "", "custom_geoip_url": c.GeoIPURL != ""}
	if c.AutoUpdate != nil {
		details["auto_update"] = *c.AutoUpdate
	}
	h.audit(ctx, sessionOf(ctx).AdminID, "routing.geo.update", "routing_geo", "", details)
	return &routingGeoOutput{Body: st}, nil
}

func (h *handlers) refreshRoutingGeo(ctx context.Context, in *routingGeoRefreshInput) (*routingGeoOutput, error) {
	if h.d.RoutingGeo == nil {
		return nil, huma.Error409Conflict("geo_unavailable")
	}
	// The download goes on when the page is closed: the base is what it was asked for, and the
	// manager bounds it by its own timeout. The manager refuses a kind it does not know
	// (routing_geo_kind) and wakes the nodes' sync itself when a base in force changed
	// (geo.Options.Changed).
	st, err := h.d.RoutingGeo.Refresh(context.WithoutCancel(ctx), in.Body.Kinds)
	if errors.Is(err, geo.ErrBusy) {
		return nil, huma.Error409Conflict("routing_geo_busy")
	}
	if err != nil {
		return nil, routingError(err)
	}
	h.audit(ctx, sessionOf(ctx).AdminID, "routing.geo.refresh", "routing_geo", "", map[string]any{"kinds": in.Body.Kinds})
	return &routingGeoOutput{Body: st}, nil
}

func (h *handlers) listRoutingGeoNames(_ context.Context, in *routingGeoNamesInput) (*routingGeoNamesOutput, error) {
	out := &routingGeoNamesOutput{}
	out.Body.Names = []string{}
	if h.d.RoutingGeo != nil {
		if names := h.d.RoutingGeo.Names(in.Kind); names != nil {
			out.Body.Names = names
		}
	}
	return out, nil
}
