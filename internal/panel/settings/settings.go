package settings

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mikan/internal/panel/store/db"
	"mikan/internal/release"
)

const (
	KeyAdminPath  = "admin_path"
	KeySubPath    = "sub_path"
	KeyPublicHost = "public_host"
	KeyPanelPort  = "panel_port"
	// KeySubPort is a port of its own for subscriptions; 0 or unset: the panel's port.
	// The panel's port keeps serving subscriptions either way, for links handed out.
	KeySubPort = "sub_port"
	KeyDomain  = "domain"
	// KeySubDomain is a domain of its own for subscription links, apart from the panel's:
	// its own certificate (acme.SubDomain), the panel's address keeps serving the links handed
	// out before. Empty: the links are on the panel's address.
	KeySubDomain   = "sub_domain"
	KeySubExternal = "sub_external" // domain is served by mikan-sub, with its own ACME
	// KeyAddonsDomain is the name the addons' admin pages are served from (addons v3, spec
	// §8.6, §8.7): apart from the panel's and the subscriptions' names, so an addon's code
	// never runs on the admin panel's origin, with a certificate of its own
	// (acme.AddonsDomain). Empty: none, the pages are served on the panel's own address.
	KeyAddonsDomain = "addons_domain"
	KeyACMEEmail    = "acme_email"
	// KeyACMECA is the certificate authority of the panel and its nodes (acme.ValidCA);
	// unset: Let's Encrypt. KeyACMEEABKID and KeyACMEEABHMAC are Google Trust Services'
	// external account key; the HMAC is a secret and never shown back.
	KeyACMECA      = "acme_ca"
	KeyACMEEABKID  = "acme_eab_kid"
	KeyACMEEABHMAC = "acme_eab_hmac"
	KeyGroupMain   = "sub_group_main" // subscription group names, see model.GroupNames (internal/sub)
	KeyGroupAuto   = "sub_group_auto"
	KeyRouting     = "sub_routing" // routing.Mode (internal/sub)
	KeyRules       = "sub_rules"   // the admin's own Clash rules, as typed (routing.ParseRules)
	KeyRoutes      = "sub_routes"  // services, direct apps and DNS of the profiles (routing.Routes)
	// KeyFingerprint is the uTLS profile clients get where an inbound sets none
	// (proto.Fingerprints); unset means proto.DefaultFingerprint.
	KeyFingerprint = "client_fingerprint"
	// KeyTLSFragment is how clients split the TLS ClientHello where an address for clients
	// says nothing of its own (domain.TLSFragments): record, tcp; unset or "": they do not.
	KeyTLSFragment = "tls_fragment"
	// Automatic moves (internal/panel/autotune), on unless switched off.
	KeyAutoPort = "auto_port" // move an inbound whose port is blocked on the way to clients
	KeyAutoSNI  = "auto_sni"  // replace a REALITY target that stopped working
	// KeyAnyPort lets the panel's own port picks go past domain.PortPool when every port
	// of it is taken: a new inbound with no port named, an automatic move.
	KeyAnyPort = "any_port"
	// KeyWideScan lets the search for REALITY sites go past the node's /24 to the rest of
	// its /16 (scan.Options.Wide): more candidates, and many more connections.
	KeyWideScan = "wide_sni_scan"
	// KeyDeviceReports takes what the mikan apps report of their servers (devreport): the
	// admin sees it by node, and the automatic moves follow it beside the devices' activity.
	// On unless switched off; off, the apps' reports are refused as an unknown path.
	KeyDeviceReports = "device_reports"
	// KeySupportAccess lets the admin open support access (internal/panel/support); off, no
	// grant can be made and the live one ends.
	KeySupportAccess = "support_access"
	// KeyAutoAddress lets the panel save the address its server has now in place of a
	// saved one that leads elsewhere (internal/panel/selfaddr); on unless switched off.
	KeyAutoAddress = "auto_public_host"
	// KeyAutoNodeAddress lets the panel move a remote node it cannot reach to the address
	// the node's hello came from, once the node answers there (internal/panel/hello); on
	// unless switched off.
	KeyAutoNodeAddress = "auto_node_address"
	// Devices (domain.Devices): bind subscriptions to devices, on unless switched off;
	// refuse apps that send no device id instead of seating them together, off by default.
	KeyDeviceBinding = "device_binding"
	KeyRequireHWID   = "device_require_hwid"
	// KeyUnbindRules is how the subscriber may unbind devices (domain.UnbindRules); unset:
	// domain.DefaultUnbindRules.
	KeyUnbindRules = "device_unbind"
	// KeyReissueRules is how often the subscriber may reissue their own link
	// (domain.ReissueRules); unset: domain.DefaultReissueRules.
	KeyReissueRules = "link_reissue"
	// KeyDefaultLang is the language chosen at install: the admin panel and the subscription
	// page open in it until a visitor picks one, and new names (tariffs, the auto group, the
	// bot's menu) are written in it. "auto" or unset: the visitor's browser decides.
	KeyDefaultLang = "default_lang"
	// KeyAutoUpdate lets the host updater install new releases on its own, once a day;
	// off by default (internal/panel/updates).
	KeyAutoUpdate = "auto_update"
	// KeyUpdateChannel is which releases the panel and the host updater take: "stable"
	// (unset) or "beta", the pre-releases too (release.Stable, release.Beta).
	KeyUpdateChannel = "update_channel"
	// KeyNodesFollow lets the panel update its remote nodes to its own version, one at a
	// time, after it updated itself; on unless switched off (internal/panel/nodeupdate).
	KeyNodesFollow = "nodes_follow_panel"
	// KeyShowGoals shows the goals the project collects money for (release.Goals) on the
	// updates card; on unless switched off.
	KeyShowGoals = "show_goals"
	// Branding and support: the bot's and the subscription page's name and the support link.
	KeyBrand      = "brand"
	KeySupportURL = "support_url"
	// KeyPanelAppName is the admin panel's name as an installed app (server.AppName): ""
	// for the brand, "mikan" without one.
	KeyPanelAppName = "panel_app_name"
	// The announcement apps show over the profile (the announce and announce-url headers),
	// for maintenance or news; empty: none.
	KeyAnnounce    = "sub_announce"
	KeyAnnounceURL = "sub_announce_url"
	// KeySubTitle is the profile's name in the apps (serve.Config.Title); empty: the brand.
	KeySubTitle = "sub_title"
	// KeySubMoveHost is the address the subscriptions moved to, KeySubFallbackHost their spare
	// one for when the main address stops answering: a domain or a public IP, ":port" after it
	// when the links' own is not the one (serve.MoveAddress). The apps that read the move
	// headers take the user's link there (serve.Config.MoveBase); empty: none.
	KeySubMoveHost     = "sub_move_host"
	KeySubFallbackHost = "sub_fallback_host"
	// A subscription that cannot connect gets a notice in place of its servers
	// (serve.Config.InactiveServer), with the admin's words or the built-in ones.
	KeyInactiveServer = "sub_inactive_server"
	// KeyXrayJSON: the apps that run whole xray configs (Happ, INCY) get the xray JSON profile
	// in place of share links (serve.Config.XrayJSON).
	KeyXrayJSON = "sub_xray_json"
	// The response rules of the subscription (internal/sub/apps): KeySubBuiltin switches the
	// built-in ones, KeySubBlockedText is the words of the entry an app on the list of
	// blocked ones gets in place of the servers. The rules and the list are in tables
	// (sub_rules, sub_blocked_apps).
	KeySubBuiltin     = "sub_builtin_rules"
	KeySubBlockedText = "sub_blocked_text"
	// KeySubLogDays is how many days the request log of the subscriptions is kept
	// (subsrc.LogDays); 0 turns the log off.
	KeySubLogDays = "sub_log_days"
	// KeyAppReportDays is how many days the problem reports of mikan's own apps are kept
	// (subsrc.ReportDays); 0: the apps send none. KeyAppReportNotify tells the admin of each
	// in the alerts' chat (AppReportNotify).
	KeyAppReportDays   = "app_report_days"
	KeyAppReportNotify = "app_report_notify"
	// KeySiteTemplate is the built-in front page a stranger sees at the panel's address
	// (frontpage.Templates); "" for none.
	KeySiteTemplate = "site_template"
	// KeySiteHTML is the front page the admin made in the builder (frontpage.Custom), and
	// KeySiteDoc what the builder made it of, to open it again.
	KeySiteHTML = "site_html"
	KeySiteDoc  = "site_doc"
	// KeySiteFiles are the files of the site when it has several pages ([]frontpage.SiteFile
	// as JSON); KeySiteHTML is then its first page in one file.
	KeySiteFiles = "site_files"
	// KeyFrontSeed is the installation's seed of the built-in front pages and of the plain
	// 404 (frontpage.SetSeed): made once and kept, so the pages stay what they are.
	KeyFrontSeed = "front_seed"
	// KeyTrafficDetail: the nodes sum each subscription's bytes by site (user_sites), kept
	// KeyTrafficDetailDays days.
	KeyTrafficDetail     = "traffic_detail"
	KeyTrafficDetailDays = "traffic_detail_days"
	KeyInactiveText      = "sub_inactive_text"
	// App branding: the brand, logo and accent colour go to the apps that read operator
	// headers (serve.OperatorHeaders); off by default.
	KeyAppBranding = "app_branding"
	KeyBrandAccent = "brand_accent"   // #RRGGBB, empty: the app's own
	KeyBrandLogo   = "brand_logo_url" // https, empty: the app's own
	// Happ (serve.Happ): a routing profile link, the happ-proxy.com provider id and what
	// needs it, and how the page's Happ button hides the address ("", "api", "local").
	KeyHappRouting  = "happ_routing"
	KeyHappProvider = "happ_provider_id"
	KeyHappHide     = "happ_hide_settings"
	KeyHappCrypt    = "happ_crypt"
	// KeyLegacySubPath is the path of the subscription links of the panel users were
	// imported from: "sub" for Marzban, PasarGuard and 3x-ui, "api/sub" for Remnawave. The old
	// tokens lead to the users (legacy_sub_tokens); empty: off.
	KeyLegacySubPath = "legacy_sub_path"
	// KeyLegacySubKind and KeyLegacySubSecret check the links Marzban or PasarGuard signed
	// (panelimport.Verifier): the panel's kind and the secret from its jwt table. The
	// secret is never shown back.
	KeyLegacySubKind   = "legacy_sub_kind"
	KeyLegacySubSecret = "legacy_sub_secret"
	// KeyQuietHour is the UTC hour the slot pool is refilled, which reconnects QUIC clients.
	KeyQuietHour = "quiet_hour_utc"
	// KeySubPage is the subscription page as the admin built it (subpage.Page): its look,
	// blocks, apps and own CSS; unset: the page as it always was.
	KeySubPage = "sub_page"
	// KeySubApps is what the admin changed of the page's apps (subpage.AppsConfig): their
	// downloads and instructions, shared by the panel's page and every group's; unset: the
	// built-in apps as they come. The order and the hidden ones are each page's (KeySubPage).
	KeySubApps = "sub_apps"
	// KeyDefaultNodeMode is the default operating mode ("auto", "manual", "expert") for
	// newly created nodes; unset means "auto".
	KeyDefaultNodeMode = "default_node_mode"
	// KeyModeWizardDone records whether the post-install mode selection was completed or
	// skipped (by the TUI installer --node-mode or the web panel's first-run prompt).
	KeyModeWizardDone = "node_mode_wizard_done"
	// KeyInitialSeedDone records that initial node-1 mode initialization from
	// KeyDefaultNodeMode has completed so later Seed calls never overwrite an operator's
	// explicit node mode choice.
	KeyInitialSeedDone = "initial_seed_done"
	// KeyLocalNodeAbsent records that the panel ran without node 1, installed without a node
	// of its own: the node 1 it gets later is seeded as a new node in the default mode.
	KeyLocalNodeAbsent = "local_node_absent"
)

// Switch is an on/off setting with its default: read it with On, so the default lives
// here and nowhere else.
type Switch struct {
	Key string
	Def bool
}

// The panel's switches.
var (
	AutoPort        = Switch{KeyAutoPort, true}
	AutoSNI         = Switch{KeyAutoSNI, true}
	AnyPort         = Switch{KeyAnyPort, false}
	WideScan        = Switch{KeyWideScan, false}
	DeviceReports   = Switch{KeyDeviceReports, true}
	DeviceBinding   = Switch{KeyDeviceBinding, true}
	RequireHWID     = Switch{KeyRequireHWID, false}
	AutoUpdate      = Switch{KeyAutoUpdate, false}
	NodesFollow     = Switch{KeyNodesFollow, true}
	ShowGoals       = Switch{KeyShowGoals, true}
	AppBranding     = Switch{KeyAppBranding, false}
	HappHide        = Switch{KeyHappHide, false}
	InactiveServer  = Switch{KeyInactiveServer, false}
	XrayJSON        = Switch{KeyXrayJSON, true}
	SubBuiltin      = Switch{KeySubBuiltin, true}
	TrafficDetail   = Switch{KeyTrafficDetail, false}
	SupportAccess   = Switch{KeySupportAccess, true}
	AutoAddress     = Switch{KeyAutoAddress, true}
	AutoNodeAddress = Switch{KeyAutoNodeAddress, true}
	AppReportNotify = Switch{KeyAppReportNotify, true}
)

// ValidLang says whether s is a language of the panel.
func ValidLang(s string) bool { return s == "ru" || s == "en" }

type Settings struct {
	q     *db.Queries
	cache *cache // nil: every read goes to the database
}

func New(q *db.Queries) *Settings { return &Settings{q: q} }

// Cached is a Settings for a loop that reads the same settings every few seconds: a value
// is kept for ttl and dropped as soon as this process writes any setting. What another
// process writes (the CLI) is seen within ttl. Not for a transaction's queries, and not
// where a value must be read right after it is written.
func Cached(q *db.Queries, ttl time.Duration) *Settings {
	return &Settings{q: q, cache: &cache{ttl: ttl, items: map[string]cachedValue{}}}
}

type cache struct {
	ttl   time.Duration
	mu    sync.Mutex
	items map[string]cachedValue
}

type cachedValue struct {
	raw   string
	found bool
	gen   uint64
	at    time.Time
}

// writeGrace: a value read this soon after a write in this process is not kept. Set moves
// the generation before its transaction commits, so such a read may still see the old value
// under the new generation.
const writeGrace = 2 * time.Second

// raw is the stored JSON under key; found is false when the key is absent.
func (s *Settings) raw(ctx context.Context, key string) (string, bool, error) {
	if s.cache == nil {
		return s.read(ctx, key)
	}
	gen, now := generation.Load(), time.Now()
	s.cache.mu.Lock()
	v, ok := s.cache.items[key]
	s.cache.mu.Unlock()
	if ok && v.gen == gen && now.Sub(v.at) < s.cache.ttl {
		return v.raw, v.found, nil
	}
	raw, found, err := s.read(ctx, key)
	if err != nil {
		return "", false, err
	}
	if now.Sub(time.Unix(0, writtenAt.Load())) >= writeGrace {
		s.cache.mu.Lock()
		s.cache.items[key] = cachedValue{raw: raw, found: found, gen: gen, at: now}
		s.cache.mu.Unlock()
	}
	return raw, found, nil
}

// Raw is the stored JSON under key as it is, for a reader that falls back on its own
// when the value does not parse; found is false when the key is absent.
func (s *Settings) Raw(ctx context.Context, key string) (string, bool, error) { return s.raw(ctx, key) }

func (s *Settings) read(ctx context.Context, key string) (string, bool, error) {
	raw, err := s.q.GetSetting(ctx, key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return raw, true, nil
}

// Get decodes the JSON value stored under key. ok is false when the key is absent.
func Get[T any](ctx context.Context, s *Settings, key string) (v T, ok bool, err error) {
	raw, found, err := s.raw(ctx, key)
	if err != nil || !found {
		return v, false, err
	}
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return v, false, fmt.Errorf("setting %s: %w", key, err)
	}
	return v, true, nil
}

// GetOver decodes the value stored under key over def: what the stored JSON lacks, such
// as a field added after it was saved, keeps def's value.
func GetOver[T any](ctx context.Context, s *Settings, key string, def T) (T, bool, error) {
	raw, found, err := s.raw(ctx, key)
	if err != nil || !found {
		return def, false, err
	}
	v := def
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return def, false, fmt.Errorf("setting %s: %w", key, err)
	}
	return v, true, nil
}

func Set[T any](ctx context.Context, s *Settings, key string, v T) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := s.q.SetSetting(ctx, db.SetSettingParams{Key: key, Value: string(raw)}); err != nil {
		return err
	}
	moved()
	return nil
}

// generation counts the settings this process has written. Whoever keeps something built
// from settings checks it, and builds again when it moved. Changes made by another
// process (the CLI) do not move it: they are seen when what is kept expires.
var generation atomic.Uint64

// writtenAt is when generation last moved (unix nanoseconds).
var writtenAt atomic.Int64

func moved() {
	writtenAt.Store(time.Now().UnixNano())
	generation.Add(1)
}

// Generation is how many settings have been written by this process so far.
func Generation() uint64 { return generation.Load() }

// Touch moves the generation for a change kept outside the settings table that what is
// built from settings reads too (the subscription page's uploaded logo).
func Touch() { moved() }

func (s *Settings) String(ctx context.Context, key string) (string, error) {
	v, _, err := Get[string](ctx, s, key)
	return v, err
}

// FrontSeed is the installation's seed of the front pages (KeyFrontSeed), made at the
// first call.
func (s *Settings) FrontSeed(ctx context.Context) (string, error) {
	seed, err := s.String(ctx, KeyFrontSeed)
	if err != nil || seed != "" {
		return seed, err
	}
	raw := make([]byte, 18)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	seed = base64.RawURLEncoding.EncodeToString(raw)
	if err := Set(ctx, s, KeyFrontSeed, seed); err != nil {
		return "", err
	}
	return seed, nil
}

// secretMin is the fewest characters an internal secret is taken with.
const secretMin = 32

// Secret is an internal secret of the panel's under key: the first call makes it, and every
// other one, in another process too, gets the same. It is read from the database each time.
func (s *Settings) Secret(ctx context.Context, key string) (string, error) {
	fresh, err := json.Marshal(rand.Text() + rand.Text())
	if err != nil {
		return "", err
	}
	raw, err := s.q.GetOrCreateSetting(ctx, db.GetOrCreateSettingParams{Key: key, Value: string(fresh)})
	if err != nil {
		return "", err
	}
	var secret string
	if err := json.Unmarshal([]byte(raw), &secret); err != nil {
		return "", fmt.Errorf("setting %s: %w", key, err)
	}
	if len(secret) < secretMin {
		return "", fmt.Errorf("setting %s: a secret of fewer than %d characters", key, secretMin)
	}
	return secret, nil
}

// On reads a switch; its default when it was never set.
func (s *Settings) On(ctx context.Context, sw Switch) (bool, error) {
	v, ok, err := Get[bool](ctx, s, sw.Key)
	if err != nil || !ok {
		return sw.Def, err
	}
	return v, nil
}

// Lang is the default language, "ru" or "en"; "" when the browser decides.
func (s *Settings) Lang(ctx context.Context) (string, error) {
	v, err := s.String(ctx, KeyDefaultLang)
	if err != nil || !ValidLang(v) {
		return "", err
	}
	return v, nil
}

// UpdateChannel is the channel of updates: release.Beta when chosen, release.Stable otherwise.
func (s *Settings) UpdateChannel(ctx context.Context) (string, error) {
	v, err := s.String(ctx, KeyUpdateChannel)
	if err != nil || !release.ValidChannel(v) {
		return release.Stable, err
	}
	return v, nil
}

type Paths struct {
	Admin string
	Sub   string
	// Legacy is the old panel's subscription path, one to three segments; "" when unset.
	Legacy string
}

func (s *Settings) Paths(ctx context.Context) (Paths, error) {
	a, err := s.String(ctx, KeyAdminPath)
	if err != nil {
		return Paths{}, err
	}
	sub, err := s.String(ctx, KeySubPath)
	if err != nil {
		return Paths{}, err
	}
	legacy, err := s.String(ctx, KeyLegacySubPath)
	if err != nil {
		return Paths{}, err
	}
	return Paths{Admin: a, Sub: sub, Legacy: legacy}, nil
}

// Endpoint is how clients reach the panel: host is an IP or a domain.
type Endpoint struct {
	Host string
	Port int
}

// URL is the HTTPS base address, omitting port 443; "" without a host or port.
func (e Endpoint) URL() string {
	if e.Host == "" || e.Port <= 0 {
		return ""
	}
	host := net.JoinHostPort(e.Host, strconv.Itoa(e.Port))
	if e.Port == 443 {
		host = strings.TrimSuffix(host, ":443")
	}
	return "https://" + host
}

// PanelSubEndpoint keeps local subscription domains, and uses the panel address
// for callbacks only when subscriptions are served by an external edge.
func (s *Settings) PanelSubEndpoint(ctx context.Context) (Endpoint, error) {
	external, _, err := Get[bool](ctx, s, KeySubExternal)
	if err != nil {
		return Endpoint{}, err
	}
	if !external {
		return s.SubEndpoint(ctx)
	}
	ep, err := s.Endpoint(ctx)
	if err != nil {
		return ep, err
	}
	port, _, err := Get[int](ctx, s, KeySubPort)
	if err != nil {
		return ep, err
	}
	if port > 0 {
		ep.Port = port
	}
	return ep, nil
}

// SubEndpoint is where subscription links point: the subscription domain and port when
// they are set.
func (s *Settings) SubEndpoint(ctx context.Context) (Endpoint, error) {
	ep, err := s.Endpoint(ctx)
	if err != nil {
		return ep, err
	}
	hasSubDomain := false
	if d, err := s.String(ctx, KeySubDomain); err != nil {
		return ep, err
	} else if d != "" {
		ep.Host = d
		hasSubDomain = true
	}
	if external, _, err := Get[bool](ctx, s, KeySubExternal); err != nil {
		return ep, err
	} else if external && hasSubDomain {
		ep.Port = 443
		return ep, nil
	}
	if p, _, err := Get[int](ctx, s, KeySubPort); err != nil {
		return ep, err
	} else if p > 0 {
		ep.Port = p
	}
	return ep, nil
}

func (s *Settings) Endpoint(ctx context.Context) (Endpoint, error) {
	host, err := s.String(ctx, KeyDomain)
	if err != nil {
		return Endpoint{}, err
	}
	if host == "" {
		if host, err = s.String(ctx, KeyPublicHost); err != nil {
			return Endpoint{}, err
		}
	}
	port, _, err := Get[int](ctx, s, KeyPanelPort)
	if err != nil {
		return Endpoint{}, err
	}
	return Endpoint{Host: host, Port: port}, nil
}
