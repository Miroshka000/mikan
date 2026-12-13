package serve

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"mikan/internal/sub/apps"
	"mikan/internal/sub/model"
	"mikan/internal/sub/routing"
	"mikan/internal/sub/xray"
	"mikan/internal/textutil"
)

// Every header the answer to a subscription carries is set here: the traffic and term the
// apps show, the profile's name and file, the operator's page, announcement and branding,
// what Happ and INCY take beside the profile, the device binding's notices, the Mikan
// app's server groups and the apps it offers to keep out of the VPN.

// userInfoHeaders: the traffic and term apps show. With traffic packages left the total
// is what the user can reach: what is used plus what is left.
func userInfoHeaders(hd http.Header, u User, cfg Config, vars map[string]string) {
	var expire int64
	if !u.Expires.IsZero() {
		expire = u.Expires.Unix()
	}
	hd.Set("Subscription-Userinfo", "upload="+strconv.FormatInt(u.UsedUp, 10)+"; download="+strconv.FormatInt(u.UsedDown, 10)+
		"; total="+strconv.FormatInt(total(u), 10)+"; expire="+strconv.FormatInt(expire, 10))
	// Hourly unless set otherwise: a port or target the panel changed on its own reaches
	// clients soon.
	hours := 1
	if cfg.UpdateHours > 0 {
		hours = cfg.UpdateHours
	}
	hd.Set("Profile-Update-Interval", strconv.Itoa(hours))
	hd.Set("Profile-Title", "base64:"+base64.StdEncoding.EncodeToString([]byte(profileTitle(cfg, vars))))
	if cfg.SupportURL != "" {
		hd.Set("Support-Url", cfg.SupportURL)
	}
}

// total is the traffic the user can reach: the limit, and with packages left what is used
// plus what is left; 0 without a limit.
func total(u User) int64 {
	if u.Limit == nil {
		return 0
	}
	t := *u.Limit
	if u.Grants > 0 {
		t = max(t, u.UsedUp+u.UsedDown) + u.Grants
	}
	return t
}

// The profile's content, and for a whole profile its file: Clash apps name the profile
// after the file, so the file takes the name of Profile-Title.
const (
	contentYAML  = "text/yaml; charset=utf-8"
	contentJSON  = "application/json; charset=utf-8"
	contentLinks = "text/plain; charset=utf-8"
)

// contentType is the type of a body in format.
func contentType(hd http.Header, format string) {
	switch format {
	case FormatClash:
		hd.Set("Content-Type", contentYAML)
	case FormatSingBox, FormatXray:
		hd.Set("Content-Type", contentJSON)
	default:
		hd.Set("Content-Type", contentLinks)
	}
}

// profileHeaders: the type of a profile in format and, for the formats of a file, its
// name made of the profile's title.
func profileHeaders(hd http.Header, format, title string) {
	contentType(hd, format)
	switch format {
	case FormatClash:
		hd.Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(fileName(title))+".yaml")
	case FormatSingBox:
		hd.Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(fileName(title))+".json")
	}
}

// noStore keeps an answer out of caches: it is the subscriber's own, with their keys and
// traffic, and changes with them. A CDN header that a rule saved before apps.CheckRules
// refused one left goes: no-store does not overrule it.
func noStore(hd http.Header) {
	for _, name := range apps.CacheHeaders {
		hd.Del(name)
	}
	hd.Set("Cache-Control", "no-store")
}

// stubHeaders are what the apps that read the device binding's headers show for reason.
func stubHeaders(hd http.Header, reason error) {
	switch {
	case errors.Is(reason, ErrNoHWID):
		hd.Set("X-Hwid-Not-Supported", "true")
	case errors.Is(reason, ErrDeviceLimit):
		hd.Set("X-Hwid-Max-Devices-Reached", "true")
		hd.Set("X-Hwid-Limit", "true") // v2RayTun shows the notice only with it
	}
}

// AppBrand is the brand the apps that read operator headers show in place of their own, in
// the set of headers each reads (apps.Docs, Brand: X-Brand-* or X-Brand-Desktop-*). They ignore
// every field unless the subscription turns branding on, so nothing changes for anyone with it
// off.
type AppBrand struct {
	Enabled bool
	Accent  string // #RRGGBB, empty: the app's own
	LogoURL string // https, empty: the app's own
}

var accentColor = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)

// ValidAccent says whether s is a colour the apps take: #RRGGBB.
func ValidAccent(s string) bool { return accentColor.MatchString(s) }

// Lengths the apps cut to; longer values are cut here so a name never breaks mid-letter.
const (
	brandNameMax = 32
	userNameMax  = 64
)

// OperatorHeaders are the headers apps read besides the traffic ones: the subscription
// page, the announcement, whether device ids count, and the app branding.
//
//	page     where the subscription page is, for Happ's and v2RayTun's "open in browser"
//	devices  devices bound to the user, -1 when not counted
func OperatorHeaders(h http.Header, u User, cfg Config, page, botURL string, devices int64) {
	if page != "" {
		h.Set("Profile-Web-Page-Url", page)
	}
	if cfg.Announce != "" {
		h.Set("Announce", "base64:"+base64.StdEncoding.EncodeToString([]byte(cfg.Announce)))
		if cfg.AnnounceURL != "" {
			h.Set("Announce-Url", cfg.AnnounceURL)
		}
	}
	if cfg.Binding {
		h.Set("X-Hwid-Active", "true")
	}
	if !cfg.App.Enabled {
		return
	}
	name := cut(cfg.Brand, brandNameMax)
	user := cut(u.Name, userNameMax)
	limit := int64(0)
	// Branding shows the limit as places taken; the online mode has no places.
	if cfg.Binding && u.Devices != nil && u.Places {
		limit = *u.Devices
	}
	// The apps of X-Brand-* decode "base64:" values; those of X-Brand-Desktop-* take UTF-8 as sent.
	for _, ns := range []struct {
		prefix, on, limit, used string
		text                    func(string) string
	}{
		{"X-Brand-", "X-Branding-Enabled", "X-Brand-Max-Devices", "X-Brand-Current-Devices", asciiOrBase64},
		{"X-Brand-Desktop-", "X-Brand-Desktop-Enabled", "X-Brand-Desktop-Devices-Limit", "X-Brand-Desktop-Devices-Used", func(s string) string { return s }},
	} {
		h.Set(ns.on, "true")
		set := func(key, v string) {
			if v != "" {
				h.Set(ns.prefix+key, v)
			}
		}
		set("Name", ns.text(name))
		set("User-Display-Name", ns.text(user))
		set("Accent-Color", cfg.App.Accent)
		set("Logo-URL", cfg.App.LogoURL)
		set("Support-URL", cfg.SupportURL)
		set("Bot-URL", botURL)
		set("Renew-URL", page)
		if limit > 0 {
			h.Set(ns.limit, strconv.FormatInt(limit, 10))
			if devices >= 0 {
				h.Set(ns.used, strconv.FormatInt(devices, 10))
			}
		}
	}
}

// The links the apps open from a subscription's headers: https with a host, or tg:// for a
// support or announcement link; a logo is a picture, https alone.
var (
	AppLinks  = textutil.LinkRules{TG: true, Opaque: true}
	LogoLinks = textutil.LinkRules{}
)

// BotURL is the bot's address without a start code: the apps keep headers for days, and
// a code ties a subscription to whoever opens it first.
func BotURL(link string) string {
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return ""
	}
	return "https://" + u.Host + u.Path
}

// PageURL is the address the request came to, which is also the subscription page: for a
// panel without an address of its own (Config.SubBase). The path is the one the app asked
// for: the handler sits behind a prefix that is cut off.
func PageURL(r *http.Request) string {
	if r.Host == "" {
		return ""
	}
	path := r.URL.EscapedPath()
	if u, err := url.ParseRequestURI(r.RequestURI); err == nil && u.EscapedPath() != "" {
		path = u.EscapedPath()
	}
	return "https://" + r.Host + path
}

func asciiOrBase64(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return "base64:" + base64.StdEncoding.EncodeToString([]byte(s))
		}
	}
	return s
}

// cut keeps at most n letters of s, without control characters.
func cut(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, strings.TrimSpace(s))
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// Happ is what the panel tells Happ beyond the profile (Settings → Subscription → Happ),
// per its provider docs (happ.su/main/dev-docs).
type Happ struct {
	// Routing is a happ://routing/... link: Happ adds the routing profile with the
	// subscription ("onadd" also turns it on). Sent to Happ and INCY only.
	// xray.HappRoutingAuto: the panel makes it of the Clash profile's rules.
	Routing string
	// ProviderID ties the subscription to the admin's account at happ-proxy.com. Happ takes
	// the provider headers (HideSettings) only with it.
	ProviderID   string
	HideSettings bool
}

var happProvider = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// ValidHappProviderID: the ids happ-proxy.com gives out are short words of letters, digits,
// "-" and "_"; anything else would not survive a header.
func ValidHappProviderID(s string) bool { return happProvider.MatchString(s) }

// appHeaders are the headers Happ alone reads, which every answer to Happ carries, a HEAD's
// and a stub's too. Other apps never get them; INCY reads none of them, and a User-Agent
// that names both apps is INCY's.
func appHeaders(hd http.Header, ua string, cfg Config) {
	if !apps.Named("incy", ua) && apps.Named("happ", ua) {
		happHeaders(hd, cfg.Happ)
	}
}

// happInboundAuth is the mode of Happ's local proxies the panel asks for: Happ makes a login
// and a password itself and puts them in the configs and in its own tunnel.
const happInboundAuth = "auto"

// happHeaders are the headers Happ reads: the password on its local proxies, and with a
// provider ID the provider's own.
func happHeaders(h http.Header, c Happ) {
	// Happ's local SOCKS and HTTP proxies, the inbounds of the Xray configs among them
	// (xray's socksPort and httpPort), take no password unless the subscription asks for one:
	// any other app on the device then goes out through them and sees the node's address.
	// A header of the admin's own or of a response rule goes over these (answerHeaders), with
	// "disable", "from-json" or "manual". A Happ older than the headers does not read them.
	h.Set("socks-auth-mode", happInboundAuth)
	h.Set("http-auth-mode", happInboundAuth)
	if c.ProviderID == "" {
		return
	}
	h.Set("providerid", c.ProviderID)
	if c.HideSettings {
		h.Set("hide-settings", "1")
	}
}

// routingHeader is the routing profile Happ and INCY take beside the servers ("routing"), of
// the own Clash profile clash when there is one: only an answer the servers are made for
// carries it, and a HEAD or a stub that goes out before them does not make it. INCY reads
// Happ's profile from the same header in a scheme of its own (docs.incy.cc/en/routing), and
// the panel's own keeps the geodata whole for it. False when hd gets none.
func routingHeader(hd http.Header, ua string, cfg Config, clash string) bool {
	r, incy := cfg.Happ.Routing, apps.Named("incy", ua)
	if r == "" || !incy && !apps.Named("happ", ua) {
		return false
	}
	switch {
	case r == xray.HappRoutingAuto && incy:
		r = incyAutoRouting(cfg, clash)
	case r == xray.HappRoutingAuto:
		r = happAutoRouting(cfg, clash)
	case incy:
		r = xray.IncyLink(r)
	}
	hd.Set("routing", r)
	return true
}

// The server groups as the Mikan app (getmikan/MikanApp) shows them: the app asks with
// "groups" in X-Mikan-Features (apps.FeaturesHeader), and the answer carries X-Mikan-Groups
// beside the profile. An app that does not ask gets the same subscription as before, header
// for header: the groups never become fake servers or proxy groups that other apps would show.
const (
	// GroupsHeader is "base64:" and the JSON of AppGroups.
	GroupsHeader = "X-Mikan-Groups"

	// appGroupsMax is the most X-Mikan-Groups takes. A reverse proxy in front of the panel
	// fails an answer whose headers outgrow its buffer (nginx: 4 or 8 KB for all of them by
	// default), so past this the server names go and the groups' traffic stays.
	appGroupsMax = 1536
)

// header is the X-Mikan-Groups value of g; "" without groups. Past appGroupsMax the server
// names go, and the groups that are names alone (on the main traffic) with them; then the
// last groups, should a great many still not fit.
func (g AppGroups) header() string {
	if len(g.Groups) == 0 {
		return ""
	}
	encode := func() string {
		b, _ := json.Marshal(g)
		return "base64:" + base64.StdEncoding.EncodeToString(b)
	}
	v := encode()
	if len(v) <= appGroupsMax {
		return v
	}
	var kept []AppGroup
	for _, x := range g.Groups {
		if x.Mode != GroupMain {
			x.Proxies = nil
			kept = append(kept, x)
		}
	}
	g.Groups = kept
	for v = encode(); len(v) > appGroupsMax && len(g.Groups) > 0; v = encode() {
		g.Groups = g.Groups[:len(g.Groups)-1]
	}
	if len(g.Groups) == 0 {
		return ""
	}
	return v
}

// groupsHeaders put X-Mikan-Groups, the groups g of the subscription, on the answer to a
// Mikan app; nothing without groups.
func groupsHeaders(hd http.Header, g AppGroups) {
	if v := g.header(); v != "" {
		hd.Set(GroupsHeader, v)
	}
}

// PresetHeader names a region's list of apps that ClashFest and the Mikan app built on it
// offer the user to keep out of the VPN (banks, state services, shops, carriers): the app
// asks once for a profile and a list and moves nothing by itself (apps.Doc.Bypass). An app
// kept out of the VPN does not go out through the node, so it never sees the node's address.
// "none" takes the recommendation back.
const PresetHeader = "X-Bypass-Preset"

// bypassRU is the list of the Russian apps, by the name routing.DirectSets has for them too.
const bypassRU = "ru"

// bypassPreset is the list of apps the built-in profile made by cfg recommends keeping out of
// the VPN: the Russian ones where the profile itself sends what is Russian past the tunnel, by
// its mode (every one but routing.All) or by the apps and sites the admin sends past it
// (routing.DirectSets); "" where everything goes through the VPN, and the panel recommends
// nothing the admin did not ask for.
func bypassPreset(cfg Config) string {
	if cfg.Mode != routing.All || slices.Contains(cfg.Routes.Direct, bypassRU) {
		return bypassRU
	}
	return ""
}

// bypassHeader puts PresetHeader on the answer that carries the Clash profile made of t by cfg
// (Config.Routed), for any app, as the branding goes: the apps that read it are mihomo's. Only
// the built-in profile says what to recommend (bypassPreset): an own template routes its own
// way, which the panel reads no recommendation off, and the built-in profile that goes out in
// place of an own one that does not render (render) recommends nothing either. False when hd
// gets none.
func bypassHeader(hd http.Header, cfg Config, t model.Template) bool {
	if t.Body != "" {
		return false
	}
	preset := bypassPreset(cfg)
	if preset == "" {
		return false
	}
	hd.Set(PresetHeader, preset)
	return true
}

// ruleHeaders are the headers a response rule adds, over the panel's own: the admin may
// tell a client something the panel does not (Check keeps out the ones that would break
// the answer).
func ruleHeaders(hd http.Header, headers []apps.Header) {
	for _, h := range headers {
		hd.Set(h.Name, h.Value)
	}
}

// answerHeaders go over the panel's own headers of an answer: the settings' own and those of
// the deciding response rule (ruleHeaders), then no-store, which none of them undoes.
func answerHeaders(hd http.Header, cfg Config, dec apps.Decision) {
	ruleHeaders(hd, cfg.Headers)
	ruleHeaders(hd, dec.Action.Headers)
	noStore(hd)
}

// htmlPolicy keeps the admin's page what it is, a page to read: no script runs, nothing is
// embedded or sent anywhere, so it cannot be turned against the subscriber who opens it on
// the panel's own address.
const htmlPolicy = "default-src 'none'; img-src https: data:; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

// htmlHeaders are what the admin's page of a response rule is served with. They are set
// after the rule's own headers, which must not weaken the policy.
func htmlHeaders(hd http.Header) {
	hd.Set("Content-Type", "text/html; charset=utf-8")
	hd.Set("Content-Security-Policy", htmlPolicy)
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Referrer-Policy", "no-referrer")
}
