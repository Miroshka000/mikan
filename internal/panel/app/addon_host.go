package app

import (
	"context"
	"maps"
	"path/filepath"
	"slices"
	"time"

	"mikan/internal/pace"
	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/bot/holder"
	"mikan/internal/panel/addons/bot/notice"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3host"
	"mikan/internal/panel/addons/v3install"
	"mikan/internal/panel/addons/v3migrate"
	"mikan/internal/panel/api"
	"mikan/internal/panel/billing"
	"mikan/internal/panel/store/db"
	"mikan/internal/release"
	"mikan/internal/tgapi"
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
		w.deps.AddonsV3Off = func() string { return string(p.addonReader.Off()) }
		return
	}
	p.AddonHost.OnMiss(p.addonReader.Refresh)
	p.addonReader.Refresh()
	p.addonV3Host = v3host.NewHost(v3host.HostOptions{Dir: dir, Grants: installs, Chains: p.addonIndex, Reader: p.addonReader,
		Wake: w.deps.Host.WakeAddons, Held: true, Log: w.o.Log, Now: w.o.Now}) // addonMigration lets it write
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
	hooks := v3auth.Hooks{Inbox: p.AddonInbox, Fetches: p.addonFetches}
	if p.addonV3Host != nil {
		hooks.Host = p.watchedHost()
	}
	if p.addonEgress != nil {
		hooks.Egress = p.addonEgress
	}
	if p.BotHolder != nil {
		hooks.Bot = p.BotHolder
		hooks.Asked = func(ctx context.Context, iid string) error {
			_, err := p.st.Q.DeleteAddonInteractions(ctx, iid)
			return err
		}
	}
	return hooks
}

// botHolder keeps the bot's updates for the installation that holds the bot, when addons v3 are on.
// The gateway, which knows the panel's codes, is wired later and before any update comes.
func (w *wiring) botHolder() {
	if !w.o.AddonsV3 {
		return
	}
	w.p.BotHolder = holder.New(holder.Deps{Store: w.st, Settings: w.set, Reads: w.p.addonActivity, Log: w.o.Log, Now: w.o.Now,
		LinkCode: func(word string) bool { return w.p.Gateway.SignedLinkCode(word) },
		Client:   func() *tgapi.Client { return w.p.Gateway.Client() }})
	w.p.addonV3Workers = append(w.p.addonV3Workers, w.p.followBot, w.p.BotHolder.Run)
}

// botNotices has the holder of the bot told of what a subscriber should hear, from the events of feed
// (§7.5). The till is wired later and before the first poll.
func (w *wiring) botNotices(feed *v3store.Feed) {
	if w.p.BotHolder == nil {
		return
	}
	feed.SetNotices(notice.New(notice.Deps{Settings: w.set, Interactions: w.p.BotHolder, Log: w.o.Log, Now: w.o.Now,
		Available: func(ctx context.Context) billing.Available { return w.p.Billing.Available(ctx) }}))
}

// addonInstalls is what the admin's API of the installations asks outside the database, of the parts of
// addons v3 that run here (api.AddonInstalls).
func (w *wiring) addonInstalls() api.AddonInstalls {
	p, installs := w.p, api.AddonInstalls{}
	if w.o.AddonsV3 {
		installs.Health, installs.Control = p.AddonHealths, p.AddonControl
	}
	if p.addonV3Host != nil {
		installs.Host, installs.Last, installs.Builds = p.watchedHost(), p.addonReader.Last, p.addonReader
	}
	return installs
}

// addonInstaller wires what installs, updates and rolls back the addons of v3 where they are on.
func (w *wiring) addonInstaller() {
	p := w.p
	if !w.o.AddonsV3 {
		return
	}
	identities := v3migrate.NewIdentities(v3migrate.IdentitiesDeps{Q: w.st.Q, Fetch: p.Addons.SourceGet, URL: addons.CommunityURL,
		Key: release.MustKey(release.CommunityKey), Log: w.o.Log, Now: w.o.Now})
	w.deps.AddonSuccessors = v3migrate.NewSuccessors(w.st.Q, p.addonIndex, identities)
	w.deps.AddonInstaller = v3install.New(v3install.Deps{Store: w.st, Grants: p.AddonGrants, Host: w.deps.AddonInstalls.Host,
		HostFeatures: p.addonReader.HostFeatures, Build: p.addonReader.Build, HostIDs: p.oldAddonIDs, Settings: w.savedSettings, Seed: w.adapterSettings,
		Moving: p.addonsMoving, Identify: identities.Fill, Explain: v3migrate.PreviousRights, Resolve: w.deps.Resolve, Bot: p.BotHolder, Log: w.o.Log, Now: w.o.Now})
}

// adapterSettings moves what the admin had set for the payment adapter of v1 into the installation iid
// that takes its place.
func (w *wiring) adapterSettings(ctx context.Context, q *db.Queries, iid string) (v3install.Unseed, error) {
	moved, err := v3migrate.NewAdapterSettings(w.p.AddonSecrets, w.o.Now).Move(ctx, q, iid)
	if err != nil {
		return nil, err
	}
	if len(moved.Warnings) > 0 {
		w.o.Log.Warn("not all the settings of a payment adapter went over to its version of v3", "addon", iid, "warnings", moved.Warnings)
	}
	return moved.PutBack, nil
}

// savedSettings are the values the admin saved in the form of the installation iid, nil for none.
func (w *wiring) savedSettings(ctx context.Context, q *db.Queries, iid string) (map[string]any, error) {
	st, err := v3store.NewSettings(q, w.o.Now).State(ctx, iid)
	return st.Saved.Values, err
}

// oldAddonIDs are the ids of v1 and v2 the host has or is asked to run.
func (p *Panel) oldAddonIDs() ([]string, error) {
	st, err := p.Addons.State()
	if err != nil {
		return nil, err
	}
	ids := slices.Collect(maps.Keys(st.Adapters))
	for _, r := range p.Addons.Pending() {
		ids = append(ids, r.ID)
	}
	return ids, nil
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
