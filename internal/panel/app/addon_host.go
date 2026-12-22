package app

import (
	"context"
	"path/filepath"
	"time"

	"mikan/internal/pace"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3host"
)

const (
	// addonHostDir is where the panel and the host of addons v3 meet, in the data directory.
	addonHostDir = "addons"
	// addonHostEvery is how often the panel looks at the host's files: what the host did by itself,
	// as a stop from the server's console, is seen within it (§4.9).
	addonHostEvery = 2 * time.Second
	// addonEpochsAgain is how long the reported epochs wait after the database did not take them.
	addonEpochsAgain = 10 * time.Second
)

// addonHost has the host of addons v3 fill Panel.AddonHost through its files (v3host.Reader), and the
// panel ask it by files of its own to run what the grants of installs approve (v3host.Host), when
// addons v3 are on and there is a data directory to meet the host in. The first look comes now, before
// the listener opens: the table is empty after a restart of the panel, and an addon let to knock at it
// would be refused as one nobody knows (§12.2). The later ones are a worker's, and the table's own when
// it does not find what it is asked for.
func (w *wiring) addonHost(installs *v3store.Installs) {
	p, dir := w.p, filepath.Join(w.o.DataDir, addonHostDir)
	p.addonReader = v3host.NewReader(dir, p.AddonHost, w.o.Log)
	if !w.o.AddonsV3 || w.o.DataDir == "" {
		return
	}
	p.AddonHost.OnMiss(p.addonReader.Refresh)
	p.addonReader.Refresh()
	p.addonV3Host = v3host.NewHost(v3host.HostOptions{Dir: dir, Grants: installs, Reader: p.addonReader, Wake: w.deps.Host.WakeAddons,
		Log: w.o.Log, Now: w.o.Now})
	p.addonV3Workers = append(p.addonV3Workers, p.readAddonHost, p.followAddonEpochs, p.addonV3Host.Run)
}

// addonOutcomes has what the host of addons v3 did by itself taken into the grants and the states
// (v3host.Reconciler). The first look comes now, before the listener opens, so an addon somebody stopped
// on the server while the panel was down gets the reason at its first knock. A worker takes in the rest.
func (w *wiring) addonOutcomes() {
	p := w.p
	if p.addonV3Host == nil {
		return
	}
	outcomes := v3host.NewReconciler(v3host.ReconcilerOptions{Host: p.addonV3Host, Grants: p.AddonGrants, Tx: w.st.Tx,
		Notify: p.tellAdminOfAddonHost, Log: w.o.Log})
	if err := outcomes.First(context.Background()); err != nil {
		w.o.Log.Error("addons v3: what the host did before the panel started is not taken in yet", "err", err)
	}
	p.addonV3Workers = append(p.addonV3Workers, outcomes.Run)
}

// addonHooks are what follows a change of a grant outside the database, of the parts of addons v3 that
// run here.
func (p *Panel) addonHooks() v3auth.Hooks {
	var hooks v3auth.Hooks
	if p.addonV3Host != nil {
		hooks.Host = p.addonV3Host
	}
	return hooks
}

// readAddonHost looks at the host's files every addonHostEvery until ctx ends.
func (p *Panel) readAddonHost(ctx context.Context) {
	pace.Tick(ctx, addonHostEvery, func(context.Context) { p.addonReader.Refresh() })
}

// followAddonEpochs brings the approved updates in line with the epochs the host reports, now and after
// every change of what it runs, until ctx ends (v3store.Grants.FollowHostEpochs).
func (p *Panel) followAddonEpochs(ctx context.Context) {
	for {
		changed := p.AddonHost.Changed()
		err := p.AddonGrants.FollowHostEpochs(ctx, p.st.Q, p.AddonHost.Snapshot())
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			p.log.Error("addons v3: the epochs the host reports are not taken", "err", err)
			pace.Sleep(ctx, addonEpochsAgain)
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
		}
	}
}
