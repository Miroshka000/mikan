package app

import (
	"context"
	"path/filepath"
	"time"

	"mikan/internal/pace"
	"mikan/internal/panel/addons/bot/holder"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3host"
	"mikan/internal/panel/api"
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

// addonHooks are what follows a change of a grant outside the database, of the parts of addons v3 that
// run here.
func (p *Panel) addonHooks() v3auth.Hooks {
	hooks := v3auth.Hooks{Inbox: p.AddonInbox}
	if p.addonV3Host != nil {
		hooks.Host = p.addonV3Host
	}
	if p.BotHolder != nil {
		hooks.Bot = p.BotHolder
	}
	return hooks
}

// botHolder keeps the bot's updates for the installation that holds the bot, when addons v3 are on.
// The gateway, which knows the panel's codes, is wired later and before any update comes.
func (w *wiring) botHolder() {
	if !w.o.AddonsV3 {
		return
	}
	w.p.BotHolder = holder.New(holder.Deps{Store: w.st, Settings: w.set, Log: w.o.Log, Now: w.o.Now,
		LinkCode: func(word string) bool { return w.p.Gateway.SignedLinkCode(word) }})
}

// addonInstalls is what the admin's API of the installations asks outside the database, of the parts of
// addons v3 that run here (api.AddonInstalls).
func (w *wiring) addonInstalls() api.AddonInstalls {
	p, installs := w.p, api.AddonInstalls{}
	if w.o.AddonsV3 {
		installs.Health, installs.Control = p.AddonHealths, p.AddonControl
	}
	if p.addonV3Host != nil {
		installs.Host, installs.Last = p.addonV3Host, p.addonReader.Last
	}
	return installs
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
