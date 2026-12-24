package app

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"time"

	"mikan/internal/hostchan"
	"mikan/internal/panel/addons"
	botask "mikan/internal/panel/addons/bot/ask"
	"mikan/internal/panel/addons/bot/holder"
	addonpages "mikan/internal/panel/addons/pages"
	"mikan/internal/panel/addons/panelapi"
	"mikan/internal/panel/api"
	"mikan/internal/panel/auth"
	"mikan/internal/panel/autotune"
	"mikan/internal/panel/billing"
	"mikan/internal/panel/botpanel"
	"mikan/internal/panel/devreport"
	"mikan/internal/panel/dnscheck"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/events"
	"mikan/internal/panel/filters"
	"mikan/internal/panel/infraalerts"
	"mikan/internal/panel/model"
	"mikan/internal/panel/nodesync"
	"mikan/internal/panel/nodeupdate"
	"mikan/internal/panel/notices"
	"mikan/internal/panel/panelimport"
	"mikan/internal/panel/promo"
	"mikan/internal/panel/server"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/subpage"
	"mikan/internal/panel/subsrc"
	"mikan/internal/panel/support"
	"mikan/internal/panel/tgate"
	"mikan/internal/panel/tgbackup"
	"mikan/internal/panel/tglink"
	"mikan/internal/panel/updates"
	"mikan/internal/panel/warp"
	"mikan/internal/panel/webhooks"
	submodel "mikan/internal/sub/model"
)

// How NewPanel wires the panel: one subsystem after another, each a method of wiring, which
// holds what they share.

// wiring is what NewPanel's steps share: the panel made so far and the API's dependencies.
type wiring struct {
	p       *Panel
	st      *store.Store
	o       Options
	set     *settings.Settings
	pool    *domain.Pool
	hub     *events.Hub
	changes domain.Changes
	deps    api.Deps
	// subBase is the subscriptions' address, panelSubBase the one on the panel's own port.
	subBase, panelSubBase func(ctx context.Context) string
	promos                *promo.Service
	addonPages            *addonpages.Pages
	// subHandler is made last: the previews reach it once it is there.
	subHandler *subsrc.Handler
}

func newWiring(st *store.Store, o Options) *wiring {
	set := settings.New(st.Q)
	p := &Panel{
		Settings:  set,
		reload:    settings.Cached(st.Q, loopSettingsTTL),
		sessions:  auth.NewSessions(st.Q, o.Now, o.Log),
		ipLimit:   auth.NewLimiter(10, 10*time.Minute, 15*time.Minute, 24*time.Hour),
		userLimit: auth.NewLimiter(30, 10*time.Minute, 15*time.Minute, 24*time.Hour),
		now:       o.Now,
		log:       o.Log,
	}
	pool := domain.NewPool(st, o.Now)
	return &wiring{
		p: p, st: st, o: o, set: set, pool: pool,
		// The feed of events for addons: what changes users, devices, nodes and payments is
		// written in its own transaction, and the hub wakes the addons reading it.
		hub:     events.NewHub(),
		changes: noChanges{},
		deps: api.Deps{
			Version: o.Version, Store: st, Settings: set, Sessions: p.sessions,
			IPLimit: p.ipLimit, UserLimit: p.userLimit, TOTP: auth.NewTOTPGuard(),
			TrustProxy: o.TrustProxy, Log: o.Log, Now: o.Now, Pool: pool, LocalNodeOff: o.LocalNodeOff, AddonsV3: o.AddonsV3,
		},
		subBase:      subBaseOf(set, set.SubEndpoint),
		panelSubBase: subBaseOf(set, set.PanelSubEndpoint),
	}
}

// subBaseOf is the subscriptions' address at the endpoint end gives, with their secret path;
// "" while there is none.
func subBaseOf(set *settings.Settings, end func(context.Context) (settings.Endpoint, error)) func(ctx context.Context) string {
	return func(ctx context.Context) string {
		ep, err := end(ctx)
		if err != nil || ep.URL() == "" {
			return ""
		}
		paths, err := set.Paths(ctx)
		if err != nil {
			return ""
		}
		return ep.URL() + "/" + paths.Sub
	}
}

// support wires the support access: off whatever the setting says with SupportOff.
func (w *wiring) support() {
	o, set := w.o, w.set
	w.p.Support = support.New(w.st, o.Now, o.Log)
	w.p.Support.SetSwitch(func(ctx context.Context) (string, error) {
		if o.SupportOff {
			return support.OffEnv, nil
		}
		on, err := set.On(ctx, settings.SupportAccess)
		if err != nil || on {
			return "", err
		}
		return support.OffSetting, nil
	})
	w.p.Support.SetBot(o.SupportBot)
	w.deps.Support = w.p.Support
}

// nodes wires the nodes' syncer, their updates and the automatic moves, when the panel runs
// nodes (Connect): the syncer is then what the changes are told to.
func (w *wiring) nodes() {
	o, p := w.o, w.p
	if o.Connect == nil {
		return
	}
	connect := o.Connect
	if o.LocalNodeOff {
		// No syncer for an own node the database has all the same (a backup's): nothing runs it.
		connect = func(n db.Node) (nodesync.Target, error) {
			if n.Address == "" {
				return nodesync.Target{}, nodesync.ErrNoNode
			}
			return o.Connect(n)
		}
	}
	p.Nodes = nodesync.NewManager(w.st, w.set, w.pool, connect, o.Log, o.Now)
	p.Nodes.SetEvents(w.hub)
	w.changes = p.Nodes
	w.deps.Online = p.Nodes.Online
	w.deps.NodeOnline = p.Nodes.OnlineByNode
	w.deps.ResetSlots = p.Nodes.ResetSlots
	w.deps.Speed = p.Nodes.SpeedTracker()
	w.deps.Nodes = p.Nodes
	p.NodeUpdates = nodeupdate.New(w.st, w.set, p.Nodes, o.Version, o.Log, o.Now)
	w.deps.NodeUpdates = p.NodeUpdates
	tune := o.Autotune
	if tune == (autotune.Options{}) {
		tune = autotune.DefaultOptions()
	}
	p.Tuner = autotune.New(w.st, w.set, p.Nodes, p.Nodes, o.Log, o.Now, tune)
	w.deps.Tuner = p.Tuner
}

// users wires the users and what the subscriptions' port and domain hang on.
func (w *wiring) users() {
	o, deps := w.o, &w.deps
	deps.PanelCert = o.PanelCert
	deps.SubPort, deps.SubPortError = o.SubPort, o.SubPortError
	deps.SubDomain = o.SubDomain
	if o.SubCerts != nil {
		deps.SubCerts = o.SubCerts
	}
	deps.Changes = w.changes
	deps.Users = domain.NewUsers(w.st, w.pool, w.changes, o.Now)
	deps.Users.SetEvents(w.hub)
}

// inbounds wires the inbounds' rules: the nodes try a new listener before it is saved, when
// the panel runs them.
func (w *wiring) inbounds() {
	o, p, deps := w.o, w.p, &w.deps
	var dryRun domain.DryRun
	if p.Nodes != nil {
		dryRun = p.Nodes
	}
	deps.Inbounds = domain.NewInbounds(w.st, dryRun, o.Now)
	deps.Inbounds.SetEvents(w.hub)
	deps.Inbounds.SetLocalNodeOff(o.LocalNodeOff)
	if p.Nodes != nil {
		// A relay made for a new exit keeps off the ports other programs hold on its server.
		deps.Inbounds.SetHostLookup(p.Nodes.HostPorts)
		// A new inbound shares a name behind the router only on a node new enough to tell them apart.
		deps.Inbounds.SetByKeyLookup(p.Nodes.MayRouteByKey)
	}
	// A REALITY target given by name is looked up when it is saved: the node dials it past the
	// rules that fence its users in.
	deps.Resolve = o.Resolve
	if deps.Resolve == nil {
		deps.Resolve = domain.SystemResolve
	}
	deps.Inbounds.SetResolver(deps.Resolve)
}

// domain wires the ingress lists, the routing, the devices and the rest of the business rules.
func (w *wiring) domain() {
	o, p, deps := w.o, w.p, &w.deps
	// The panel alone downloads the ingress lists; the nodes get their networks with their
	// state, so a new download is a change of it.
	p.lists = filters.NewLists(filters.ListsDeps{Store: w.st, Changed: w.changes.SlotsChanged, Resolve: deps.Resolve, Log: o.Log, Now: o.Now, Version: o.Version})
	deps.IngressLists = p.lists
	deps.Routing = p.newRouting(w.st, w.set, o, deps.Resolve, w.changes.SlotsChanged)
	deps.RoutingGeo = p.geoBases
	deps.Devices = domain.NewDevices(w.st, w.pool, w.changes, o.Now)
	deps.Devices.SetEvents(w.hub)
	p.st, p.devices, p.users = w.st, deps.Devices, deps.Users
	deps.Packages = domain.NewPackages(w.st, o.Now)
	deps.Campaigns = domain.NewCampaigns(w.st, o.Now)
	deps.Balancer = domain.NewBalancer(w.st, o.Now, o.Log)
}

// certs wires the certificates: the panel's, the addons' domain's, the nodes' and their checks.
func (w *wiring) certs() {
	o, p, deps := w.o, w.p, &w.deps
	if o.Certs != nil {
		deps.Cert, deps.RenewCert, deps.RenewCertNow = o.Certs.Status, o.Certs.Renew, o.Certs.RenewNow
		deps.SetCert, deps.ClearCert = o.Certs.SetCustom, o.Certs.ClearCustom
	}
	if o.AddonsCerts != nil {
		deps.AddonsCert = o.AddonsCerts.Status
	}
	deps.AddonsDomainReady = func() bool { return p.frames != nil && p.frames.OnDomain() }
	if o.NodesACME != nil {
		deps.RenewNodeCert, deps.WakeNodeCerts = o.NodesACME.Renew, o.NodesACME.Wake
	}
	if o.TLS != nil {
		deps.NodeTLS = nodeTLSView(o.TLS, p.Nodes, o.NodesACME, o.Now)
		if o.Certs != nil {
			dns := o.DNS
			if dns == nil {
				dns = dnscheck.New()
			}
			deps.CheckCerts = checkCerts(w.st, w.set, o.Certs, o.SubCerts, o.TLS, p.Nodes, o.NodesACME, dns)
		}
	}
	deps.NodeCerts = o.NodeCerts
	deps.ForgetNode = forgetNodeFiles(o)
}

// addons wires the addons with their pages, the webhooks and the host's channel.
func (w *wiring) addons() {
	o, p, deps := w.o, w.p, &w.deps
	p.Addons = addons.New(o.DataDir, o.AddonsCatalog, o.Version, o.Log, o.Now)
	if o.AddonsCommunity != "" {
		p.Addons.SetCommunityURL(o.AddonsCommunity)
	}
	p.Addons.SetDev(o.Dev)
	deps.Addons = p.Addons
	w.addonPages = addonpages.New(addonpages.Deps{Addons: p.Addons, Store: w.st.Q, Log: o.Log, Now: o.Now})
	deps.Pages = w.addonPages
	p.Webhooks = webhooks.New(webhooks.Deps{Store: w.st, Hub: w.hub, Log: o.Log, Now: o.Now, Version: o.Version})
	deps.Webhooks = p.Webhooks
	deps.DNS = o.DNS
	deps.Reach, deps.Geo = o.Reach, o.Geo
	deps.DataDir = o.DataDir
	deps.Logs, deps.Host = o.Logs, hostchan.New(o.DataDir)
}

// billing wires the sales with the promo codes.
func (w *wiring) billing() {
	o, p, deps := w.o, w.p, &w.deps
	w.promos = promo.New(w.st, o.Now)
	w.promos.Changed, w.promos.Events = deps.Users.Changed, w.hub
	var methods billing.Methods
	if o.AddonsV3 {
		methods = p.AddonPayments
	}
	p.Billing = billing.New(billing.Deps{Store: w.st, Settings: w.set, Users: deps.Users, Log: o.Log, Now: o.Now, TrustProxy: o.TrustProxy,
		MaxLinks: model.MaxLinks,
		Addons:   deps.Addons, Methods: methods, Known: p.AddonPayments.Known, SubBase: w.panelSubBase, CheckoutBase: w.subBase, Promo: w.promos, Events: w.hub,
		TopupWaiting: func(ctx context.Context, t db.Topup) { p.tellAdminOfTopup(ctx, t) }})
	deps.Billing, deps.SubBase = p.Billing, w.subBase
}

// telegram wires the gateway to Telegram, the API for addons with the bot's backend, and the
// admin's side of the bot.
func (w *wiring) telegram() {
	o, p, deps, st, hub := w.o, w.p, &w.deps, w.st, w.hub
	// The bot may reach Telegram through a node when the panel's server cannot.
	var tunnel func(ctx context.Context, nodeID int64, addr string) (net.Conn, error)
	if p.Nodes != nil {
		tunnel = p.Nodes.Tunnel
	}
	p.Gateway = tgate.New(tgate.Deps{Store: st, Settings: w.set, API: o.TelegramAPI, Limits: o.TelegramLimits, Log: o.Log, Now: o.Now, Billing: p.Billing, Tunnel: tunnel})
	// The bot's screens, which run as an addon, see the panel through the Panel API: Local
	// answers their calls (botpanel.RPCHandler).
	backend := &botpanel.Local{Store: st, Settings: w.set, Binder: deps.Devices, Users: deps.Users, Billing: p.Billing, Gateway: p.Gateway, SubBase: w.subBase, Now: o.Now,
		// Telegram apps refuse a Mini App on a self-signed certificate.
		MiniApp: func() bool { return o.Certs != nil && o.Certs.Trusted() }}
	// The panel's API for addons, with the Bot API proxy over the gateway for the addon that
	// holds the bot.
	p.AddonsAPI = panelapi.New(panelapi.Deps{Addons: p.Addons, Store: st, Hub: hub, Log: o.Log, Now: o.Now,
		Telegram: p.Gateway, Settings: w.set, SubBase: w.subBase, Bot: botpanel.RPCHandler(backend), Users: deps.Users,
		Inbounds: deps.Inbounds, Changes: deps.Changes, NodeState: nodeState(p.Nodes)})
	// What the bot says comes from the bot addon (the official one is installed by itself,
	// botaddon.go): the panel tells it through events, and keeps the broadcasts and the
	// previews of the admin's texts.
	p.Telegram = botpanel.New(botpanel.Deps{Backend: backend, Outbox: p.Gateway.Outbox, Log: o.Log, Now: o.Now})
	p.notices = notices.New(st, hub, o.Now)
	links := tglink.New(tglink.Deps{Store: st, Settings: w.set, Users: deps.Users, Now: o.Now})
	deps.AddonQuestions = botask.New(botask.Deps{Store: st, Links: links, Billing: p.Billing, Bot: p.Gateway, Told: deps.Users.Told, Log: o.Log, Now: o.Now})
	// The updates wait in the buffer for the addon that holds the bot.
	var buffer tgate.Handler = p.AddonsAPI.BotSlot()
	if p.BotHolder != nil {
		buffer = holder.NewRouter(p.BotHolder, buffer)
		p.BotHolder.SetLinker(holder.NewLinking(holder.LinkingDeps{Q: st.Q, Settings: w.set, UserOfCode: p.Gateway.UserOfCode, Now: o.Now,
			Links: links, Owners: botask.Owners{Questions: deps.AddonQuestions}}))
		p.BotHolder.SetPresses(deps.AddonQuestions)
	}
	p.Gateway.SetHandler(buffer)
	deps.Telegram, deps.Gateway = p.Telegram, p.Gateway
	p.Support.SetNotifier(p.tellAdminOfSupport)
	p.Billing.SetTelegram(p.Gateway)
}

// upkeep wires the panel's updates, the infrastructure alerts, the backups and WARP.
func (w *wiring) upkeep() {
	o, p, deps, set := w.o, w.p, &w.deps, w.set
	p.Updates = updates.New(o.DataDir, o.Version, o.Releases, o.Log, o.Now)
	deps.Updates = p.Updates
	var certStatus infraalerts.CertificateSource
	if o.Certs != nil {
		certStatus = o.Certs.Status
	}
	p.Alerts = infraalerts.New(w.st, settings.Cached(w.st.Q, loopSettingsTTL), p.Nodes, p.Tuner, certStatus, p.Updates, p.Gateway, o.Log, o.Now)
	if p.NodeUpdates != nil {
		p.Alerts.WatchNodeUpdates(p.NodeUpdates)
	}
	deps.LoginLocked = p.tellAdminOfLockout
	// The server's name in a backup's file name: its domain, else its address.
	serverName := func(ctx context.Context) string {
		if d, err := set.String(ctx, settings.KeyDomain); err == nil && d != "" {
			return d
		}
		h, _ := set.String(ctx, settings.KeyPublicHost)
		return h
	}
	p.Backups = tgbackup.New(selfDump, set, p.Gateway, o.DataDir, serverName, o.Now, o.Log)
	deps.Backups = p.Backups
	deps.Warp = warp.Client{API: o.WarpAPI}
}

// importer wires the import from other panels.
func (w *wiring) importer() {
	o, set := w.o, w.set
	importer := panelimport.NewImporter(w.st, w.deps.Users, nil, o.Now, o.Log)
	// The old links are checked as the panel the users came from signs them.
	importer.Done = func(ctx context.Context, kind panelimport.Kind) {
		// Only the panels whose links need the secret; Remnawave's are looked up as they are.
		if kind != panelimport.Marzban && kind != panelimport.PasarGuard {
			return
		}
		if err := settings.Set(ctx, set, settings.KeyLegacySubKind, string(kind)); err != nil {
			o.Log.Warn("import: the old links' kind is not saved", "err", err)
		}
	}
	// A sales bot's balances go into the accounts' balance, in its currency.
	importer.Balance = func(ctx context.Context, q *db.Queries) (model.BalanceConfig, error) {
		c, err := billing.LoadConfig(ctx, settings.New(q))
		return model.BalanceConfig(c.Balance), err
	}
	w.deps.Importer = importer
	w.p.Importer = importer
}

// subPreviews wires the API's previews to the subscriptions' handler, which comes later: they
// reach it once it is there.
func (w *wiring) subPreviews() {
	deps := &w.deps
	deps.RoutesPreview = func(ctx context.Context, req subsrc.PreviewRequest) (subsrc.Preview, error) {
		return w.subHandler.Preview(ctx, req)
	}
	deps.CheckTemplate = func(ctx context.Context, core submodel.Core, src string) error {
		return w.subHandler.CheckTemplate(ctx, core, src)
	}
	deps.TemplatePreview = func(ctx context.Context, req subsrc.TemplatePreview) (subsrc.Preview, error) {
		return w.subHandler.PreviewTemplate(ctx, req)
	}
	deps.HappLink = func(ctx context.Context, u db.User) (string, error) { return w.subHandler.HappLink(ctx, u) }
	deps.HappGeoCheck = func(ctx context.Context, routing string) *subsrc.GeoWeight {
		return w.subHandler.CheckHappGeo(ctx, routing)
	}
	deps.ServerNames = func(ctx context.Context) (map[int64]string, error) { return w.subHandler.ServerNames(ctx) }
	deps.SubPreview = func(ctx context.Context, u db.User, in subsrc.PreviewInput) (subsrc.UserPreview, error) {
		return w.subHandler.PreviewUser(ctx, u, in)
	}
}

// address wires what hangs on the panel's address: it follows the address, whoever changed it.
func (w *wiring) address() {
	o, p, deps := w.o, w.p, &w.deps
	p.address = &addressFollower{set: w.set, formers: o.Formers, certs: o.Certs, subCerts: o.SubCerts, addonsCerts: o.AddonsCerts, names: o.Names,
		nodes: p.Nodes, inbounds: deps.Inbounds, gateway: p.Gateway, log: o.Log, now: o.Now}
	deps.AddressChanged = func(ctx context.Context) {
		if err := p.address.Check(ctx); err != nil {
			o.Log.Warn("address: not followed", "err", err)
		}
	}
	if o.Certs != nil {
		deps.StageCert = o.Certs.Stage
	}
	if o.SubCerts != nil {
		deps.StageSubCert = o.SubCerts.Stage
	}
	if o.AddonsCerts != nil {
		deps.StageAddonsCert = o.AddonsCerts.Stage
	}
	if o.Formers != nil {
		deps.Formers = o.Formers.Status
		o.Formers.OnDrop(p.address.formerDropped)
	}
	if o.SelfAddr != nil {
		p.selfAddr = o.SelfAddr
		o.SelfAddr.Moved = p.addressMoved
		deps.AddressCheck = o.SelfAddr.Status
	}
	deps.FormerRemoved = func(ctx context.Context, name string) {
		if o.Formers != nil {
			o.Formers.Reconcile(ctx, false)
		}
		p.address.formerDropped(ctx, name)
	}
}

// subscriptions makes the web bundle's pages and the subscriptions' handler.
func (w *wiring) subscriptions() error {
	o, p, deps := w.o, w.p, &w.deps
	var err error
	p.spa, err = server.NewSPA(o.Web, "index.html")
	if err != nil {
		return fmt.Errorf("web bundle: %w", err)
	}
	var subPageHandler http.Handler
	if sp, err := server.NewSPA(o.Web, "sub.html"); err == nil {
		p.subPage, subPageHandler = sp, sp
	}
	pages := subpage.NewService(w.st.Q)
	subHandler := subsrc.NewHandler(w.st, w.subConfig(pages), subPageHandler, o.Now, deps.Devices, o.TrustProxy)
	w.subHandler = subHandler
	subHandler.SetBalancer(deps.Balancer)
	subHandler.SetLogger(o.Log)
	subHandler.SetTelegram(p.Gateway)
	subHandler.SetReissuer(deps.Users)
	subHandler.SetShop(p.Billing)
	subHandler.SetPromo(w.promos)
	subHandler.SetPages(pages)
	subHandler.SetReportNotice(p.tellAdminOfReport)
	p.subs = subHandler
	// What the mikan apps report of their servers: the nodes' view and the automatic moves
	// read it from the database (device_reports).
	subHandler.SetReports(devreport.New(w.st, o.Now))
	return nil
}

// subConfig is the subscriptions' config. A subscription is fetched by every app of every
// user every hour or so, and building its config reads some twenty settings and every node
// and takes a node's certificate from disk. It is kept for a few seconds, and dropped at once
// when this process changes a setting, a node or a node's certificate, or anyone changes what
// the clients connect to (the connections' version moved).
func (w *wiring) subConfig(pages *subpage.Service) func(ctx context.Context) (subsrc.Config, error) {
	o, p := w.o, w.p
	cfgDeps := subsrc.ConfigDeps{Settings: w.set, Q: w.st.Q, Pages: pages, Log: o.Log, Now: o.Now, SubBase: w.subBase, LocalNodeOff: o.LocalNodeOff}
	if p.Nodes != nil {
		cfgDeps.Nodes = subNodes{p.Nodes}
	}
	if o.TLS != nil {
		cfgDeps.TLS = tlsPins{o.TLS}
	}
	buildSubCfg := func(ctx context.Context) (subsrc.Config, error) { return subsrc.LoadConfig(ctx, cfgDeps) }
	cache := &configCache{now: o.Now, gen: func() uint64 {
		g := settings.Generation()
		if p.Nodes != nil {
			g += p.Nodes.Generation()
		}
		if o.NodeCerts != nil {
			g += o.NodeCerts.Generation()
		}
		return g
	}, version: w.st.Q.GetSubConnVersion}
	return func(ctx context.Context) (subsrc.Config, error) { return cache.get(ctx, buildSubCfg) }
}

// server makes the server: the admin's API and pages, the subscriptions, the site strangers
// see, the nodes' hello and the address probe.
func (w *wiring) server(apiHandler http.Handler) {
	o, p, set, st := w.o, w.p, w.set, w.st
	adminMux := http.NewServeMux()
	adminMux.Handle("/api/", apiHandler)
	adminMux.Handle(addonpages.Prefix, w.addonPages)
	// What a browser installs the panel as (Settings → General → App on this device).
	adminMux.Handle("/manifest.webmanifest", server.Manifest(func(ctx context.Context) (server.ManifestInfo, error) {
		name, err := set.String(ctx, settings.KeyPanelAppName)
		if err != nil {
			return server.ManifestInfo{}, err
		}
		brand, err := set.String(ctx, settings.KeyBrand)
		if err != nil {
			return server.ManifestInfo{}, err
		}
		lang, err := set.Lang(ctx)
		return server.ManifestInfo{Name: server.AppName(name, brand), Lang: lang}, err
	}))
	adminMux.Handle("/", p.spa)
	p.server = server.New(adminMux, w.subHandler)
	p.server.SetSubscriptionRelay(api.SubscriptionRelay(w.deps, w.subHandler))
	p.server.SetLegacy(w.subHandler.Legacy())
	if p.frames != nil {
		p.server.SetAddonPages(p.frames)
	}
	if o.DataDir != "" {
		set := settings.New(st.Q)
		p.server.SetSite(server.OwnSite(filepath.Join(o.DataDir, "www"), settingsCached(func(ctx context.Context) (string, error) {
			return set.String(ctx, settings.KeySiteTemplate)
		})))
	}
	p.server.SetHSTS(o.HSTS)
	if p.Nodes != nil && o.PanelCert != nil {
		p.server.SetHello(nodeHello(st, p.Nodes, o, p.nodeMoved).Serve)
	}
	if p.selfAddr != nil {
		p.server.SetSelf(p.selfAddr.Prober.Serve)
	}
	p.Handler, p.SubHandler = p.byDomain(o.Names, p.server), p.byDomain(o.Names, p.server.SubOnly())
}
