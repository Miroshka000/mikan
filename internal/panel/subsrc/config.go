package subsrc

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/panelimport"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/subpage"
	"mikan/internal/sub/apps"
	submodel "mikan/internal/sub/model"
	"mikan/internal/sub/routing"
	"mikan/internal/sub/serve"
)

// ConfigDeps is what LoadConfig reads the subscriptions' config from.
type ConfigDeps struct {
	Settings *settings.Settings
	Q        *db.Queries
	Pages    *subpage.Service
	Log      *slog.Logger
	Now      func() time.Time
	// SubBase is the subscriptions' address with the secret path; "" when it has none.
	SubBase func(ctx context.Context) string
	// Nodes is what the panel knows of its remote nodes; nil when it runs without them.
	Nodes NodeState
	// TLS picks the pin of a node's certificate; nil leaves links unpinned.
	TLS TLSPicker
	// LocalNodeOff is a panel installed without a node of its own (MIKAN_LOCAL_NODE=off): the
	// servers of an own node the database has all the same (a backup's) run nowhere.
	LocalNodeOff bool
}

// NodeState is the panel's last word on its remote nodes.
type NodeState interface {
	// Health is the node's last health check; ok is false while there is none.
	Health(id int64) (h NodeHealth, ok bool)
	// ServedPin is the pin of the certificate the node serves as of the last state it took;
	// ok is false while that is not known.
	ServedPin(id int64) (pin string, ok bool)
}

// NodeHealth is what the subscriptions read of a node's last health check.
type NodeHealth struct {
	OK bool
	// Since is when the current failure began.
	Since time.Time
	// Version is the node's release.
	Version       string
	PaymentAccess bool
}

// TLSPicker gives the pin links carry for a node's certificate.
type TLSPicker interface {
	Pick(n db.Node) (pin string, err error)
}

// nodeDownForAuto is how long a node may not answer the panel before its servers leave the
// subscriptions' automatic choice: a restart or a short outage does not move them.
const nodeDownForAuto = 5 * time.Minute

// outOfAuto says whether a node's servers stay out of the subscriptions' automatic choice:
// the admin's word (noAuto), or the panel's last check (hv, when known) has found the node
// silent for nodeDownForAuto. The apps fetch the subscription only now and then, so a node
// that is back returns with the next fetch.
func outOfAuto(noAuto int64, hv NodeHealth, known bool, now time.Time) bool {
	return noAuto != 0 || known && !hv.OK && !hv.Since.IsZero() && now.Sub(hv.Since) >= nodeDownForAuto
}

// LoadConfig builds the subscriptions' config from the settings, the templates, the
// response rules, the tariffs and the nodes.
func LoadConfig(ctx context.Context, d ConfigDeps) (Config, error) {
	set := d.Settings
	// The version first: a change made while the rest is read moves it past this one, so an
	// app that holds this version asks again rather than miss the change.
	conn, err := d.Q.GetSubConnVersion(ctx)
	if err != nil {
		return Config{}, err
	}
	ep, err := set.Endpoint(ctx)
	if err != nil {
		return Config{}, err
	}
	cfg, domainName, err := profileConfig(ctx, d, conn)
	if err != nil {
		return Config{}, err
	}
	if cfg.Binding, err = set.On(ctx, settings.DeviceBinding); err != nil {
		return Config{}, err
	}
	if cfg.RequireHWID, err = set.On(ctx, settings.RequireHWID); err != nil {
		return Config{}, err
	}
	if err := loadLinks(ctx, d, &cfg); err != nil {
		return Config{}, err
	}
	if err := loadApps(ctx, d, &cfg); err != nil {
		return Config{}, err
	}
	if err := loadAppearance(ctx, d.Q, &cfg); err != nil {
		return Config{}, err
	}
	if err := loadTexts(ctx, d, &cfg); err != nil {
		return Config{}, err
	}
	if err := loadNodes(ctx, d, ep, domainName, &cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// profileConfig is the config the profiles are made by, conn its version: the brand with its
// support link, the language, the panel's hosts, the groups' names, the routing with the
// admin's rules and routes, the TLS fingerprint and fragment, the templates and the sections.
// domainName is the panel's domain, the SNI of its own node.
func profileConfig(ctx context.Context, d ConfigDeps, conn int64) (Config, string, error) {
	set := d.Settings
	brand, _, err := settings.Get[string](ctx, set, settings.KeyBrand)
	if err != nil {
		return Config{}, "", err
	}
	if brand == "" {
		brand = "VPN"
	}
	support, _, err := settings.Get[string](ctx, set, settings.KeySupportURL)
	if err != nil {
		return Config{}, "", err
	}
	lang, err := set.Lang(ctx)
	if err != nil {
		return Config{}, "", err
	}
	var domainName, subDomain, publicHost, mode, fingerprint, rules, fragment string
	var groups submodel.GroupNames
	for key, dst := range map[string]*string{settings.KeyDomain: &domainName, settings.KeySubDomain: &subDomain, settings.KeyPublicHost: &publicHost, settings.KeyGroupMain: &groups.Main, settings.KeyGroupAuto: &groups.Auto,
		settings.KeyRouting: &mode, settings.KeyFingerprint: &fingerprint, settings.KeyRules: &rules, settings.KeyTLSFragment: &fragment} {
		if *dst, err = set.String(ctx, key); err != nil {
			return Config{}, "", err
		}
	}
	cfg := Config{Config: serve.Config{Brand: brand, SupportURL: support, Groups: groups, Mode: routing.ParseMode(mode), Fingerprint: fingerprint, Fragment: domain.TLSFragment(fragment),
		Direct: []string{publicHost, domainName, subDomain}, Lang: lang, Rules: routing.ServedRules(rules, groups.WithDefaults(lang)), ConnVersion: conn}}
	if cfg.Routes, _, err = settings.Get[routing.Routes](ctx, set, settings.KeyRoutes); err != nil {
		return Config{}, "", err
	}
	if cfg.Templates, cfg.Routings, err = LoadTemplates(ctx, d.Q, groups.WithDefaults(lang)); err != nil {
		return Config{}, "", err
	}
	if cfg.Sections, err = loadSections(ctx, d.Q); err != nil {
		return Config{}, "", err
	}
	return cfg, domainName, nil
}

// loadLinks reads into cfg where the subscriptions' links lead (SubBase) and where they moved
// (MoveBase, FallbackBase), and how the signed links of the panel users were imported from are
// checked.
func loadLinks(ctx context.Context, d ConfigDeps, cfg *Config) (err error) {
	cfg.SubBase = d.SubBase(ctx)
	for _, at := range []struct {
		key string
		dst *string
	}{{settings.KeySubMoveHost, &cfg.MoveBase}, {settings.KeySubFallbackHost, &cfg.FallbackBase}} {
		var host string
		if host, err = d.Settings.String(ctx, at.key); err != nil {
			return err
		}
		*at.dst = serve.MoveBase(cfg.SubBase, host)
	}
	var legacyKind string
	if legacyKind, err = d.Settings.String(ctx, settings.KeyLegacySubKind); err != nil {
		return err
	}
	cfg.Legacy.Kind = panelimport.Kind(legacyKind)
	if cfg.Legacy.Secret, err = d.Settings.String(ctx, settings.KeyLegacySubSecret); err != nil {
		return err
	}
	return nil
}

// loadApps reads into cfg how the subscriptions meet the apps: whether the apps that read
// operator headers take the brand and Happ hides its settings, the notice in place of the
// servers, xray's JSON for the apps that run it and the response rules; with how long the
// requests and the apps' reports are kept.
func loadApps(ctx context.Context, d ConfigDeps, cfg *Config) (err error) {
	set := d.Settings
	if cfg.App.Enabled, err = set.On(ctx, settings.AppBranding); err != nil {
		return err
	}
	if cfg.Happ.HideSettings, err = set.On(ctx, settings.HappHide); err != nil {
		return err
	}
	if cfg.InactiveServer, err = set.On(ctx, settings.InactiveServer); err != nil {
		return err
	}
	if cfg.XrayJSON, err = set.On(ctx, settings.XrayJSON); err != nil {
		return err
	}
	if cfg.InactiveText, err = set.String(ctx, settings.KeyInactiveText); err != nil {
		return err
	}
	policy, err := LoadPolicy(ctx, d.Q, set, d.Log)
	if err != nil {
		return err
	}
	if cfg.Responses, err = apps.NewResponder(policy); err != nil {
		return err
	}
	cfg.LogDays = LogDays(ctx, set)
	cfg.ReportDays = ReportDays(ctx, set)
	return nil
}

// loadTexts reads into cfg the subscriptions' settings kept as text: the title and the
// announcement, the brand's colour and logo, Happ's routing, provider and crypt; with the
// tariffs' names for {tariff} in the title and the notices, and the logos uploaded for the
// pages.
func loadTexts(ctx context.Context, d ConfigDeps, cfg *Config) error {
	tariffs, err := d.Q.ListTariffs(ctx)
	if err != nil {
		return err
	}
	cfg.Tariffs = make(map[int64]string, len(tariffs))
	for _, t := range tariffs {
		cfg.Tariffs[t.ID] = t.Name
	}
	for key, dst := range map[string]*string{settings.KeySubTitle: &cfg.Title, settings.KeyAnnounce: &cfg.Announce, settings.KeyAnnounceURL: &cfg.AnnounceURL,
		settings.KeyBrandAccent: &cfg.App.Accent, settings.KeyBrandLogo: &cfg.App.LogoURL,
		settings.KeyHappRouting: &cfg.Happ.Routing, settings.KeyHappProvider: &cfg.Happ.ProviderID, settings.KeyHappCrypt: &cfg.HappCrypt} {
		if *dst, err = d.Settings.String(ctx, key); err != nil {
			return err
		}
	}
	// The apps take the logo uploaded for the page when no link of its own is given, and a
	// group's clients the group's own (forGroup).
	if cfg.App.Enabled && cfg.SubBase != "" {
		assets, err := d.Pages.Assets(ctx)
		if err != nil {
			return err
		}
		if a, ok := assets[subpage.AssetLogo]; ok && cfg.App.LogoURL == "" {
			cfg.App.LogoURL = cfg.SubBase + "/" + subpage.AssetPath(subpage.AssetLogo, a.Hash)
		}
		cfg.GroupLogos = groupLogos(cfg.SubBase, assets)
	}
	return nil
}

// loadNodes reads into cfg the nodes turned on as the subscriptions reach them, the panel's own
// at ep under domainName, and the payment access: its inbound is served while the node of the
// inbound lets a payment through.
func loadNodes(ctx context.Context, d ConfigDeps, ep settings.Endpoint, domainName string, cfg *Config) (err error) {
	if cfg.PaymentAccess, err = domain.LoadPaymentAccess(ctx, d.Settings); err != nil {
		return err
	}
	var payment db.Inbound
	if cfg.PaymentAccess.InboundID != 0 {
		payment, err = d.Q.GetInbound(ctx, cfg.PaymentAccess.InboundID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	nodes, err := d.Q.ListNodes(ctx)
	if err != nil {
		return err
	}
	for _, n := range nodes {
		if n.Enabled == 0 || n.Address == "" && d.LocalNodeOff {
			continue
		}
		sn, hv, known := subNode(d, n, ep, domainName)
		if payment.NodeID == n.ID && cfg.PaymentAccess.Matches(payment) && (n.Address == "" || hv.OK && hv.PaymentAccess) {
			cfg.PaymentInbound = payment
		}
		sn.NoAuto = outOfAuto(n.NoAuto, hv, known, d.Now())
		pinNode(d, n, &sn)
		cfg.Nodes = append(cfg.Nodes, sn)
	}
	return nil
}

// subNode is node n as a server of the subscriptions, the panel's own node reached at ep under
// domainName; hv is the last health check d.Nodes has of a remote one, known false while there
// is none.
func subNode(d ConfigDeps, n db.Node, ep settings.Endpoint, domainName string) (submodel.Node, NodeHealth, bool) {
	sn := submodel.Node{ID: n.ID, Name: n.Name, Endpoint: submodel.Endpoint{Host: ep.Host, SNI: domainName}}
	if n.Address != "" {
		sn.Endpoint = submodel.Endpoint{Host: domain.NodeHost(n), SNI: n.Domain}
		sn.Hosts = []string{n.PublicHost, n.Domain}
	}
	sn.Endpoint.SNIRouter = n.SniRouter != 0
	var hv NodeHealth
	known := false
	if d.Nodes != nil && n.Address != "" {
		hv, known = d.Nodes.Health(n.ID)
	}
	// A node older than the Shadowsocks-2022 key per user runs one key for everyone: its
	// links carry that one until it is updated. A version that is not a release (a
	// build of the source) is taken as new.
	if known && nodeapi.VersionLacks(hv.Version, nodeapi.SSUsersSince) {
		sn.SSOneKey = true
	}
	return sn, hv, known
}

// pinNode puts the pin of node n's certificate in its links, sn's endpoint; without d.TLS they
// go unpinned.
func pinNode(d ConfigDeps, n db.Node, sn *submodel.Node) {
	if d.TLS == nil {
		return
	}
	if pin, err := d.TLS.Pick(n); err == nil {
		sn.Endpoint.PinSHA256 = pin
	}
	// What the node serves, as of the last state it took: a certificate picked now
	// reaches it with the next state, and the links follow once it has.
	if d.Nodes != nil {
		if pin, ok := d.Nodes.ServedPin(n.ID); ok {
			sn.Endpoint.PinSHA256 = pin
		}
	}
}
