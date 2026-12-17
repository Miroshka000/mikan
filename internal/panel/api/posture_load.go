package api

import (
	"context"
	"slices"

	"mikan/internal/frontpage"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/targets"
)

// Loading the installation a security preset is worked out for.

// postureSpare is how many loopback ports a plan looks for on a node: more than a node has
// inbounds on 443.
const postureSpare = 8

// posture loads the installation. With probe the panel's own names are checked as REALITY
// sites (a connection to the panel's own HTTPS for each); without, it only reads the
// database.
func (h *handlers) posture(ctx context.Context, probe bool) (posture, error) {
	var p posture
	nodes, err := h.d.Store.Q.ListNodes(ctx)
	if err != nil {
		return p, err
	}
	for _, n := range nodes {
		ins, err := h.d.Store.Q.ListNodeInbounds(ctx, n.ID)
		if err != nil {
			return p, err
		}
		pn := postureNode{node: n, inbounds: ins, byKey: h.routesByKey(n)}
		if pn.endpoint, err = domain.EndpointName(ctx, h.d.Settings, n); err != nil {
			return p, err
		}
		// A remote node's own site: with probe, only one the node says listens.
		if name := domain.OwnName(n); name != "" && (!probe || h.ownSiteUp(n.ID)) {
			pn.own, pn.selfSteal = []string{name}, int(n.SelfStealPort)
		}
		m, err := domain.NodePorts(ctx, h.d.Store.Q, n)
		if err != nil {
			return p, err
		}
		pn.spare = m.SparePorts("tcp", postureSpare)
		p.nodes = append(p.nodes, pn)
	}
	if p.page, err = h.d.Settings.String(ctx, settings.KeySiteTemplate); err != nil {
		return p, err
	}
	seed, err := h.d.Settings.String(ctx, settings.KeyFrontSeed)
	if err != nil {
		return p, err
	}
	p.pagePick = frontpage.Pick(seed)
	fragment, err := h.d.Settings.String(ctx, settings.KeyTLSFragment)
	if err != nil {
		return p, err
	}
	p.fragment = domain.TLSFragment(fragment)
	p.panelPort = targets.PanelPort(ctx, h.d.Settings)
	deps := h.targetDeps(0)
	names, err := h.panelNames(ctx)
	if err != nil {
		return p, err
	}
	for _, name := range names.sites {
		if probe && !deps.Own(ctx, name).OK {
			continue
		}
		p.own = append(p.own, name)
	}
	p.addons = names.addons
	return p, nil
}

// panelNames are the panel's own domains as saved, each once, lower-case without the final
// dot.
type panelNames struct {
	// sites are its domain and the subscriptions': one the panel's HTTPS answers may be the
	// site of a REALITY protocol of the panel's own node (posture). Such a protocol keeps its
	// site when the name changes: the name left behind keeps its certificate (a former name),
	// and the self-steal sites follow the panel's domain.
	sites []string
	// addons is the addons' domain when it is neither, "" none. Nothing follows it when it
	// changes, so it is no site a preset gives a protocol.
	addons string
}

// all are every one of the names: each goes in the clear in the connections to the server
// (exposure).
func (n panelNames) all() []string {
	if n.addons == "" {
		return n.sites
	}
	return append(slices.Clone(n.sites), n.addons)
}

// panelNames reads the panel's own domains (panelNames).
func (h *handlers) panelNames(ctx context.Context) (panelNames, error) {
	var n panelNames
	for _, key := range []string{settings.KeyDomain, settings.KeySubDomain} {
		name, err := h.d.Settings.String(ctx, key)
		if err != nil {
			return n, err
		}
		if name = settings.FormerName(name); name != "" && !slices.Contains(n.sites, name) {
			n.sites = append(n.sites, name)
		}
	}
	addons, err := h.d.Settings.String(ctx, settings.KeyAddonsDomain)
	if err != nil {
		return n, err
	}
	if addons = settings.FormerName(addons); !slices.Contains(n.sites, addons) {
		n.addons = addons
	}
	return n, nil
}

// ownSiteUp says whether remote node id said at its last check that its own site listens on
// loopback (nodeapi.Health.SelfSteal).
func (h *handlers) ownSiteUp(id int64) bool {
	if h.d.Nodes == nil {
		return false
	}
	hv, ok := h.d.Nodes.Health(id)
	return ok && hv.OK && hv.Health.SelfSteal != nil && hv.Health.SelfSteal.OK
}
