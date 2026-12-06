package api

import (
	"context"
	"errors"
	"slices"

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
	kinds, err := geoRefreshKinds(in.Body.Kinds)
	if err != nil {
		return nil, err
	}
	if h.d.RoutingGeo == nil {
		return nil, huma.Error409Conflict("geo_unavailable")
	}
	// The download goes on when the page is closed: the base is what it was asked for, and the
	// manager bounds it by its own timeout.
	st, err := h.d.RoutingGeo.Refresh(context.WithoutCancel(ctx), kinds)
	if errors.Is(err, geo.ErrBusy) {
		return nil, huma.Error409Conflict("routing_geo_busy")
	}
	if err != nil {
		return nil, err
	}
	// A new base reaches the nodes whose rules name it with their next state.
	h.d.Changes.SlotsChanged()
	h.audit(ctx, sessionOf(ctx).AdminID, "routing.geo.refresh", "routing_geo", "", map[string]any{"kinds": kinds})
	return &routingGeoOutput{Body: st}, nil
}

// geoRefreshKinds are the bases a refresh names, each once; none names both.
func geoRefreshKinds(kinds []string) ([]string, error) {
	out := []string{}
	for _, k := range kinds {
		if !slices.Contains(geoBaseKinds, k) {
			return nil, fieldErrValue("body.kinds", "routing_geo_kind", k)
		}
		if !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	return out, nil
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
