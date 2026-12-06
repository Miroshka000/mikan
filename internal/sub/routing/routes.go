package routing

import (
	"errors"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"mikan/internal/sub/apps"
)

// Routes is the admin's routing beyond the mode (Mode): where each service goes, the
// apps that go past the tunnel, and the DNS servers. Kept as JSON (settings.KeyRoutes);
// the zero value is the profile as it always was.
type Routes struct {
	// Services: a service id (Services) to where it goes, a Target. A service left out
	// follows the mode.
	Services map[string]string `json:"services,omitempty"`
	// Direct: ids of DirectSets whose apps and sites go past the tunnel.
	Direct []string `json:"direct,omitempty"`
	// Lists are rule lists of the admin's own, by link, each sent one way like a service.
	Lists   []RouteList `json:"lists,omitempty"`
	DNS     DNS         `json:"dns,omitzero"`
	Servers Servers     `json:"servers,omitzero"`
	Tune    Tune        `json:"tune,omitzero"`
}

// RouteList is a rule list the apps download (a mihomo rule-provider): a site of the admin's
// choice (privWL-clash, a list of their own), sent to Target.
type RouteList struct {
	Name     string `json:"name"`     // a-z, 0-9 and "-": the provider's name in the profile
	URL      string `json:"url"`      // https
	Behavior string `json:"behavior"` // domain, ipcidr or classical
	Format   string `json:"format"`   // yaml, text or mrs
	Target   string `json:"target"`   // as a service's
}

// MaxLists bounds the admin's own lists: each is a download for every app.
const MaxLists = 30

// Tune holds the finer settings of the profile.
type Tune struct {
	// BlockQUIC sends UDP to port 443 nowhere: browsers and YouTube fall back to TCP, which
	// gets through the tunnel better where QUIC is throttled.
	BlockQUIC bool `json:"block_quic,omitempty"`
	// Sniffer reads the site's name from the connection: rules by domain work for apps
	// that connect by IP.
	Sniffer bool `json:"sniffer,omitempty"`
	// RealIP resolves names for real instead of fake-ip: for apps that break on fake
	// addresses, at the cost of a DNS round trip before each connection.
	RealIP bool `json:"real_ip,omitempty"`
}

// DNS overrides the profile's resolvers (GitHub issue #70); an empty list keeps the
// panel's own for that key. Servers are as mihomo writes them: an IP, or a URL such as
// https://dns.alidns.com/dns-query, with "#<group>" to go through a group.
type DNS struct {
	Nameserver  []string    `json:"nameserver,omitempty"`
	Default     []string    `json:"default_nameserver,omitempty"`
	ProxyServer []string    `json:"proxy_server_nameserver,omitempty"`
	Policy      []DNSPolicy `json:"policy,omitempty"`
}

// DNSPolicy resolves the names Match covers (mihomo's nameserver-policy keys: "+.cn",
// "geosite:category-ru") with Servers.
type DNSPolicy struct {
	Match   string   `json:"match"`
	Servers []string `json:"servers"`
}

// Empty: the admin keeps the panel's own resolvers for every key.
func (d DNS) Empty() bool {
	return len(d.Nameserver) == 0 && len(d.Default) == 0 && len(d.ProxyServer) == 0 && len(d.Policy) == 0
}

// Match is one rule without its target: "GEOSITE,youtube" goes to wherever the service goes.
// A logic one (Logic: Type AND, OR or NOT, as mihomo's logic rules) has no Value and is of
// its conditions Of: all of them, any of them, or not its one.
type Match struct {
	Type, Value string
	NoResolve   bool // an IP rule that must not make the app resolve the name first
	Of          []Match
}

// The types of a logic Match.
const (
	LogicAnd = "AND"
	LogicOr  = "OR"
	LogicNot = "NOT"
)

// Logic says whether m is AND, OR or NOT of other conditions (Of).
func (m Match) Logic() bool { return isLogic(m.Type) }

func isLogic(typ string) bool { return typ == LogicAnd || typ == LogicOr || typ == LogicNot }

// Rule is the Clash rule of m that sends to target: no-resolve after the target, as a rule
// of its own takes it.
func (m Match) Rule(target string) string {
	if m.Logic() {
		return m.Cond() + "," + target
	}
	r := m.Type + "," + m.Value + "," + target
	if m.NoResolve {
		r += ",no-resolve"
	}
	return r
}

// Cond is m as a Clash rule writes it without its target: "TYPE,VALUE" with no-resolve where
// m has it, "OR,((T1,V1),(T2,V2))" for a logic one; mihomo reads no-resolve inside the
// brackets too.
func (m Match) Cond() string {
	if m.Logic() {
		return m.Type + ",(" + conds(m.Of) + ")"
	}
	c := m.Type + "," + m.Value
	if m.NoResolve {
		c += ",no-resolve"
	}
	return c
}

// conds are the conditions as a logic rule lists them: "(T1,V1),(T2,V2)".
func conds(ms []Match) string {
	parts := make([]string, len(ms))
	for i, m := range ms {
		parts[i] = "(" + m.Cond() + ")"
	}
	return strings.Join(parts, ",")
}

// Leaves are the plain conditions of ms and of the logic ones among them, in order: what a
// core looks at to know whether it takes a rule at all (a type it has none of).
func Leaves(ms []Match) []Match {
	var out []Match
	for _, m := range ms {
		if m.Logic() {
			out = append(out, Leaves(m.Of)...)
		} else {
			out = append(out, m)
		}
	}
	return out
}

// Provider is a rule list the app downloads (a rule-provider), matched by RULE-SET.
type Provider struct {
	Name, Behavior, Format, URL string
	// Interval is the seconds between downloads the profile asks for (a rule-provider's
	// interval); zero: the renderer's own.
	Interval int
	// Since is the core the list needs (a rule type or format of its own); zero: any.
	Since apps.Version
}

// Narrow are the routes with what a core takes of them: a list it cannot read (list false)
// goes, and so do the RULE-SET conditions that read it; a route left with no condition goes
// too.
func Narrow(routes []Route, list func(Provider) bool) []Route {
	var out []Route
	for _, r := range routes {
		var lists []Provider
		have := map[string]bool{}
		for _, pr := range r.Lists {
			if list(pr) {
				lists = append(lists, pr)
				have[pr.Name] = true
			}
		}
		var rules []Match
		for _, m := range r.Rules {
			if m.Type != "RULE-SET" || have[m.Value] {
				rules = append(rules, m)
			}
		}
		if len(rules) > 0 {
			r.Rules, r.Lists = rules, lists
			out = append(out, r)
		}
	}
	return out
}

// Service is a kind of traffic the admin sends one way. The lists are mihomo's geodata
// (MetaCubeX meta-rules-dat) and, where it has none, lists the apps download: their
// sources are linked, not copied.
type Service struct {
	ID, Icon, Name, NameEN string
	Rules                  []Match
	Providers              []Provider
}

// The lists are pinned to a commit: whoever can push to a list's repository would
// otherwise reroute every client at once (a DIRECT entry takes any site past the tunnel).
// A release moves the pins after a look at what changed.
const (
	privWL = "https://raw.githubusercontent.com/Nemu-x/privWL-clash/5d0a5924b6c87e4abed0d3c87989ce2469679828/"
	legiz  = "https://raw.githubusercontent.com/legiz-ru/mihomo-rule-sets/a80b3c1d7a70ce83b1d1a45ff113a2fe5b312154/"
)

// Services in the order the admin panel lists them and the rules go.
var Services = []Service{
	{ID: "ads", Icon: "🚫", Name: "Реклама и трекеры", NameEN: "Ads and trackers", Rules: []Match{{Type: "GEOSITE", Value: "category-ads-all"}}},
	{ID: "youtube", Icon: "📺", Name: "YouTube", NameEN: "YouTube", Rules: []Match{{Type: "GEOSITE", Value: "youtube"}}},
	{ID: "telegram", Icon: "✈️", Name: "Telegram", NameEN: "Telegram",
		Rules:     []Match{{Type: "GEOSITE", Value: "telegram"}, {Type: "GEOIP", Value: "telegram", NoResolve: true}, {Type: "RULE-SET", Value: "mikan-telegram-ip", NoResolve: true}},
		Providers: []Provider{{Name: "mikan-telegram-ip", Behavior: "classical", Format: "yaml", URL: privWL + "tgprx.yaml"}}},
	{ID: "discord", Icon: "🎧", Name: "Discord", NameEN: "Discord",
		Rules: []Match{{Type: "GEOSITE", Value: "discord"}, {Type: "PROCESS-NAME-REGEX", Value: "(?i).*discord.*"}, {Type: "RULE-SET", Value: "mikan-discord-voice", NoResolve: true}},
		Providers: []Provider{{Name: "mikan-discord-voice", Behavior: "ipcidr", Format: "mrs", Since: MRSSince,
			URL: legiz + "other/discord-voice-ip-list.mrs"}}},
	{ID: "messengers", Icon: "💬", Name: "WhatsApp и Signal", NameEN: "WhatsApp and Signal", Rules: []Match{{Type: "GEOSITE", Value: "whatsapp"}, {Type: "GEOSITE", Value: "signal"}}},
	{ID: "meta", Icon: "📷", Name: "Instagram и Facebook", NameEN: "Instagram and Facebook",
		Rules: []Match{{Type: "GEOSITE", Value: "instagram"}, {Type: "GEOSITE", Value: "facebook"}, {Type: "GEOIP", Value: "facebook", NoResolve: true}}},
	{ID: "tiktok", Icon: "🎵", Name: "TikTok", NameEN: "TikTok", Rules: []Match{{Type: "GEOSITE", Value: "tiktok"}}},
	{ID: "twitter", Icon: "🐦", Name: "X (Twitter)", NameEN: "X (Twitter)", Rules: []Match{{Type: "GEOSITE", Value: "twitter"}, {Type: "GEOIP", Value: "twitter", NoResolve: true}}},
	{ID: "ai", Icon: "🤖", Name: "ChatGPT, Claude, Gemini", NameEN: "ChatGPT, Claude, Gemini",
		Rules: []Match{{Type: "GEOSITE", Value: "category-ai-!cn"}, {Type: "RULE-SET", Value: "mikan-ai"}, {Type: "RULE-SET", Value: "mikan-gemini"}},
		Providers: []Provider{{Name: "mikan-ai", Behavior: "classical", Format: "yaml", URL: privWL + "routing/ai.yaml"},
			{Name: "mikan-gemini", Behavior: "classical", Format: "yaml", URL: privWL + "routing/gemini.yaml"}}},
	{ID: "streaming", Icon: "🎬", Name: "Netflix и Spotify", NameEN: "Netflix and Spotify",
		Rules: []Match{{Type: "GEOSITE", Value: "netflix"}, {Type: "GEOSITE", Value: "spotify"}, {Type: "GEOIP", Value: "netflix", NoResolve: true}}},
	{ID: "twitch", Icon: "📡", Name: "Twitch", NameEN: "Twitch", Rules: []Match{{Type: "GEOSITE", Value: "twitch"}}},
	{ID: "games", Icon: "🕹️", Name: "Игры (Steam, Epic, Riot…)", NameEN: "Games (Steam, Epic, Riot…)",
		Rules:     []Match{{Type: "RULE-SET", Value: "mikan-games"}, {Type: "GEOSITE", Value: "category-games"}},
		Providers: []Provider{{Name: "mikan-games", Behavior: "classical", Format: "yaml", URL: privWL + "routing/games-core.yaml"}}},
	{ID: "github", Icon: "🐙", Name: "GitHub", NameEN: "GitHub", Rules: []Match{{Type: "GEOSITE", Value: "github"}}},
	{ID: "torrents", Icon: "🧲", Name: "Торренты", NameEN: "Torrents",
		Rules: []Match{{Type: "RULE-SET", Value: "mikan-torrent-apps"}, {Type: "GEOSITE", Value: "category-public-tracker"}},
		Providers: []Provider{{Name: "mikan-torrent-apps", Behavior: "classical", Format: "yaml",
			URL: legiz + "other/torrent-clients.yaml"}}},
}

// DirectSet is a list of apps and sites that go past the tunnel, for the apps that need a
// local address: banks, state services, marketplaces.
type DirectSet struct {
	ID, Name, NameEN string
	Providers        []Provider
}

var DirectSets = []DirectSet{
	{ID: "ru", Name: "Российские приложения и сайты: банки, госуслуги, маркетплейсы", NameEN: "Russian apps and sites: banks, state services, marketplaces",
		Providers: []Provider{
			{Name: "mikan-ru-apps", Behavior: "classical", Format: "yaml", URL: privWL + "ru/process-direct-apk.yaml"},
			{Name: "mikan-ru-apps-wildcard", Behavior: "classical", Format: "yaml", URL: privWL + "ru/process-direct-apk-wildcard.yaml", Since: apps.Version{1, 19, 12}},
			{Name: "mikan-ru-pc", Behavior: "classical", Format: "yaml", URL: privWL + "ru/process-direct-pc.yaml"},
			{Name: "mikan-ru-sites", Behavior: "classical", Format: "yaml", URL: privWL + "ru/domain-direct-suffix.yaml"},
			{Name: "mikan-ru-keywords", Behavior: "classical", Format: "yaml", URL: privWL + "ru/domain-direct-keyword.yaml"},
			{Name: "mikan-ru-core", Behavior: "classical", Format: "yaml", URL: privWL + "ru/ru-core.yaml"},
		}},
}

// BlockedLists are what Blocked sends through the tunnel: sites and apps blocked
// or slowed down in Russia (privWL-clash, kept by hand).
var BlockedLists = []Provider{
	{Name: "mikan-blocked", Behavior: "classical", Format: "yaml", URL: privWL + "clV2_provider.yaml"},
	{Name: "mikan-blocked-apps", Behavior: "classical", Format: "yaml", URL: privWL + "process-core.yaml"},
}

// MRSSince is the first mihomo with binary rule lists (.mrs).
var MRSSince = apps.Version{1, 18, 7}

// ListProvider is the profile's name of an own list: apart from the panel's ("mikan-").
func ListProvider(name string) string { return "own-" + name }

var listName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// checkLists refuses a list that would break the profiles: a name taken or unfit for a
// provider, a link that is not https, a behavior or format mihomo does not know.
func checkLists(lists []RouteList, target func(string) bool) error {
	if len(lists) > MaxLists {
		return errors.New("routes_lists_many")
	}
	seen := map[string]bool{}
	for _, l := range lists {
		u, err := url.Parse(l.URL)
		switch {
		case !listName.MatchString(l.Name) || seen[l.Name]:
			return errors.New("routes_list_name")
		case err != nil || u.Scheme != "https" || u.Host == "" || len(l.URL) > 500:
			return errors.New("routes_list_url")
		case !slices.Contains([]string{"domain", "ipcidr", "classical"}, l.Behavior):
			return errors.New("routes_list_behavior")
		case !slices.Contains([]string{"yaml", "text", "mrs"}, l.Format) || l.Format == "mrs" && l.Behavior == "classical":
			return errors.New("routes_list_format")
		case !target(l.Target):
			return errors.New("routes_target")
		}
		seen[l.Name] = true
	}
	return nil
}

func serviceByID(id string) (Service, bool) {
	i := slices.IndexFunc(Services, func(s Service) bool { return s.ID == id })
	if i < 0 {
		return Service{}, false
	}
	return Services[i], true
}

// DirectSetByID is the set of DirectSets with the id.
func DirectSetByID(id string) (DirectSet, bool) {
	i := slices.IndexFunc(DirectSets, func(s DirectSet) bool { return s.ID == id })
	if i < 0 {
		return DirectSet{}, false
	}
	return DirectSets[i], true
}

// Check refuses what would break the profiles: an unknown service, list or target, a node or
// an inbound have does not take (one the panel has not; nil: any), a DNS server or a key of
// the DNS policy mihomo would not read. The error is a code for the admin panel.
func (r Routes) Check(have func(Target) bool) error {
	target := func(t string) bool {
		switch t {
		case TargetVPN, TargetDirect, TargetBlock:
			return true
		}
		st, ok := ServerTarget(t)
		return ok && refCode(st, have) == ""
	}
	for id, t := range r.Services {
		if _, ok := serviceByID(id); !ok {
			return errors.New("routes_service")
		}
		if !target(t) {
			return errors.New("routes_target")
		}
	}
	if err := checkLists(r.Lists, target); err != nil {
		return err
	}
	if err := r.Servers.check(); err != nil {
		return err
	}
	for _, id := range r.Direct {
		if _, ok := DirectSetByID(id); !ok {
			return errors.New("routes_direct")
		}
	}
	for _, list := range [][]string{r.DNS.Nameserver, r.DNS.Default, r.DNS.ProxyServer} {
		for _, s := range list {
			if !dnsServer(s) {
				return errors.New("routes_dns")
			}
		}
	}
	for _, p := range r.DNS.Policy {
		if !policyKey(p.Match) {
			return errors.New("routes_dns_policy")
		}
		if len(p.Servers) == 0 {
			return errors.New("routes_dns")
		}
		for _, s := range p.Servers {
			if !dnsServer(s) {
				return errors.New("routes_dns")
			}
		}
	}
	return nil
}

// dnsServer: an IP (with a port or not), or a URL of a scheme mihomo reads.
func dnsServer(s string) bool {
	if s == "system" {
		return true
	}
	if s == "" || strings.ContainsAny(s, " \t\n\"'") {
		return false
	}
	if _, err := netip.ParseAddr(s); err == nil {
		return true
	}
	if _, err := netip.ParseAddrPort(s); err == nil {
		return true
	}
	u, err := url.Parse(s)
	if err != nil {
		return false
	}
	switch u.Scheme {
	case "udp", "tcp", "tls", "https", "h3", "quic", "dhcp":
		return u.Host != ""
	case "system":
		return true
	}
	return false
}
