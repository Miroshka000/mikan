package v3migrate

import (
	"slices"

	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3install"
	"mikan/internal/panel/addons/v3trust"
)

// AutoInstall is the official bot of version v as the panel installs it by itself where the server does not have
// it (v3install.Service.AutoInstall): with what a plan of the host that brings it gives, the permissions of its
// manifest within the ceiling (§16.3). indexes judge the version, and hostFeatures are the capabilities of the
// host. Refused: v is no version of the official bot, or its manifest asks what this panel or the host does
// not have.
func AutoInstall(v v3trust.Verified, indexes []*v3trust.Index, hostFeatures []string) (v3install.Adoption, error) {
	i := slices.IndexFunc(officials, func(o Official) bool { return o.ID == addons.OfficialBotID })
	if v.Kind != v3auth.SourceCatalog || v.Ref != addons.OfficialBotRef || v.Manifest.Runtime.Image != officials[i].Image {
		return v3install.Adoption{}, errNotOfficial
	}
	checked, refused := spec.CheckManifest(v.Manifest, spec.CheckEnv{Tier: spec.Tier(v.Tier), PanelFeatures: spec.PanelFeatures(), HostFeatures: hostFeatures})
	if refused != nil {
		return v3install.Adoption{}, refused
	}
	item := Item{PlanItem: PlanItem{Ref: v.Ref}, Fresh: true, Official: officials[i], Version: v, Asks: checked}
	was := v2Rights{kind: v3auth.ApprovedAutoInstall}
	carried := was.carry(item)
	return v3install.Adoption{Request: v3install.Request{Version: v, Indexes: indexes}, Kind: was.kind, Details: was.told(item, carried),
		HostFeatures: hostFeatures, Given: carried.Granted, Waits: len(carried.Missing) > 0}, nil
}
