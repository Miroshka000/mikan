package app

import (
	"context"
	"net"
	"net/netip"
	"path/filepath"

	"mikan/internal/panel/addons/v3migrate"
	"mikan/internal/panel/settings"
)

// addonMigration has the addons of v1 and v2 go over to v3 by the plan of the host, in the background: the
// panel is ready without it. Until each has gone over or stopped, want.json is not written and nothing is
// installed (addonsMoving).
func (w *wiring) addonMigration() {
	p, now, log := w.p, w.o.Now, w.o.Log
	if !w.o.AddonsV3 {
		return
	}
	mover := v3migrate.NewMover(v3migrate.MoverDeps{Store: w.st, Installer: w.deps.AddonInstaller, Scanner: v3migrate.NewScanner(w.st, now),
		Settings: v3migrate.NewAdapterSettings(p.AddonSecrets, now), Newer: p.addonIndex.Newer, Log: log, Now: now})
	if p.addonV3Host == nil {
		w.deps.AddonMove = v3migrate.NewDesk(mover, nil)
		return
	}
	p.AddonMove = v3migrate.NewRunner(v3migrate.RunnerDeps{Mover: mover, Dir: filepath.Join(w.o.DataDir, addonHostDir),
		Catalog: w.o.addonsCatalogV3().Origin, Take: p.addonIndex.Take, Host: p.addonV3Host, Wake: w.deps.Host.WakeAddons,
		Webhooks: p.Webhooks.DisableTargets, Own: p.ownAddresses, Tell: p.tellAdminOfAddonMove, TellWaiting: p.tellAdminOfAddonsWaiting})
	p.addonV3Workers = append(p.addonV3Workers, p.AddonMove.Run)
	w.deps.AddonMove = v3migrate.NewDesk(mover, p.AddonMove)
}

// addonsMoving: the addons of v1 and v2 are still being moved to v3.
func (p *Panel) addonsMoving() bool { return p.AddonMove != nil && p.AddonMove.Pending() }

// ownAddresses are those of this server: the panel shares its network, and behind a NAT the address the
// clients know is not among its interfaces. One that is not to be had is left out.
func (p *Panel) ownAddresses(ctx context.Context) []netip.Addr {
	var out []netip.Addr
	interfaces, err := net.InterfaceAddrs()
	if err != nil {
		p.log.Warn("addons v3: the addresses of the server are not known", "err", err)
	}
	for _, a := range interfaces {
		if prefix, err := netip.ParsePrefix(a.String()); err == nil {
			out = append(out, prefix.Addr())
		}
	}
	host, err := p.Settings.String(ctx, settings.KeyPublicHost)
	if err != nil {
		p.log.Warn("addons v3: the address of the panel is not known", "err", err)
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		out = append(out, addr)
	}
	return out
}
