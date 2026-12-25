package nodeapi

import (
	"encoding/base64"
	"errors"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"mikan/internal/netaddr"
)

// The server's routing (WF-4): the panel's external proxies, groups of ways out and ordered
// rules, which a node runs after its REJECT rules (private networks, port 25, the egress
// filters) and before the inbounds' own cascades and WARP. The panel sends them as fields,
// never as lines of the core's syntax: the node writes every rule itself, from values that
// pass the Canon* checks here, which both sides apply the same way. A value that does not
// pass is left out on the node, as the egress filters leave one out: a broken or newer panel
// must not take the node's config, and its users, down.

// The ways out a rule or a group names besides the outbounds with an id (NODE-, EXT-, GRP-).
// RouteDirect is straight out: the node writes its own way for it (EGRESS with an IP
// version of the egress). RouteWarp on a node without WARP fails closed, as REJECT.
const (
	RouteDirect = "DIRECT"
	RouteWarp   = "WARP"
	RouteReject = "REJECT"
)

// The prefixes of the routing's outbounds in the core's config.
const (
	PrefixNode  = "NODE-"
	PrefixExt   = "EXT-"
	PrefixGroup = "GRP-"
)

// ExtName is the proxy name of external proxy id; GroupName the group's of group id.
func ExtName(id int64) string   { return PrefixExt + strconv.FormatInt(id, 10) }
func GroupName(id int64) string { return PrefixGroup + strconv.FormatInt(id, 10) }

// RouteName reads a name of the routing's outbounds: NODE-<id>, EXT-<id> or GRP-<id>, the id
// positive and written as strconv writes it. ok is false for anything else, the ways out
// without an id included.
func RouteName(s string) (prefix string, id int64, ok bool) {
	for _, p := range []string{PrefixNode, PrefixExt, PrefixGroup} {
		rest, found := strings.CutPrefix(s, p)
		if !found {
			continue
		}
		n, err := strconv.ParseInt(rest, 10, 64)
		if err != nil || n <= 0 || strconv.FormatInt(n, 10) != rest {
			return "", 0, false
		}
		return p, n, true
	}
	return "", 0, false
}

// ValidTarget says whether s may be a rule's target or a group's member as the panel sends
// it: one of the Route* ways out, or a name RouteName reads.
func ValidTarget(s string) bool {
	switch s {
	case RouteDirect, RouteWarp, RouteReject:
		return true
	}
	_, _, ok := RouteName(s)
	return ok
}

// RoutingRule is one rule of the routing, as the node renders it. Within a list any entry
// matches; the destination lists (Domains to GeoIPs) are one condition together, any of them
// matching; the conditions that are set must all hold: the destination, a port of DstPorts,
// the Network, an inbound of Inbounds and a slot of Slots. Invert turns the connection's own
// conditions around (the destination, the ports, the network); the inbounds and the slots
// narrow the rule either way, so an inverted rule for some clients stays theirs, and one with
// none of the connection's conditions is no rule. A rule with no condition at all matches
// every connection.
//
// The node runs a rule for its own users, and with Transit for the traffic other nodes relay
// through it as well; what no rule takes of that goes the relay's way. The panel sets Transit
// on a rule that names no inbound and no client and decides by the connection, of a node whose
// relay takes its rules; a node does not take the relay into a rule that names inbounds or
// clients, or into one of no connection's condition, whatever Transit says. Slots are the slot
// names the panel resolved the rule's clients, server groups and tariffs to on this node; with
// Audience set and no slot here the rule matches no one on this node and is left out.
type RoutingRule struct {
	ID             int64    `json:"id"` // the panel's rule, for the node's report
	Domains        []string `json:"domains,omitempty"`
	DomainSuffixes []string `json:"domain_suffixes,omitempty"`
	DomainKeywords []string `json:"domain_keywords,omitempty"`
	Geosites       []string `json:"geosites,omitempty"`
	IPCIDRs        []string `json:"ip_cidrs,omitempty"`
	GeoIPs         []string `json:"geoips,omitempty"`
	DstPorts       []string `json:"dst_ports,omitempty"`
	Network        string   `json:"network,omitempty"` // "" (any), "tcp" or "udp"
	Inbounds       []string `json:"inbounds,omitempty"`
	Audience       bool     `json:"audience,omitempty"`
	Slots          []string `json:"slots,omitempty"`
	Invert         bool     `json:"invert,omitempty"`
	Transit        bool     `json:"transit,omitempty"` // nodes older than TransitRulesSince ignore it
	Target         string   `json:"target"`            // ValidTarget
}

// HasDomains says whether the rule matches by the names of sites: a node that does not sniff
// them (ExitDNS.Sniff) sniffs them for such rules alone, without changing the destination.
func (r RoutingRule) HasDomains() bool {
	return len(r.Domains) > 0 || len(r.DomainSuffixes) > 0 || len(r.DomainKeywords) > 0 || len(r.Geosites) > 0
}

// HasDestination says whether the rule decides by where a connection goes: its users then
// get a UDP session per destination, as the scoped egress rules give theirs, but for a rule
// of TCP alone, which decides no UDP packet by its destination.
func (r RoutingRule) HasDestination() bool {
	return r.HasDomains() || len(r.IPCIDRs) > 0 || len(r.GeoIPs) > 0 || len(r.DstPorts) > 0
}

// The strategies of a group and the ways a load-balance group spreads connections.
const (
	GroupFallback    = "fallback"
	GroupURLTest     = "url-test"
	GroupLoadBalance = "load-balance"

	BalanceRoundRobin = "round-robin"
	BalanceHashing    = "consistent-hashing"
	BalanceSticky     = "sticky-sessions"
)

// DefaultTestURL is what a group checks its members with when the panel names nothing.
const DefaultTestURL = "https://www.gstatic.com/generate_204"

// ProxyGroup is a group of the node's ways out (GRP-<id>) its core picks from: the first
// member that answers (fallback), the quickest (url-test) or all of them in turn
// (load-balance). Members are ValidTarget names in the order of preference; the node leaves
// out a member it has no outbound for, and a group left with none fails closed.
type ProxyGroup struct {
	Name        string   `json:"name"`
	Strategy    string   `json:"strategy"`
	Members     []string `json:"members"`
	TestURL     string   `json:"test_url,omitempty"` // "": DefaultTestURL; CanonTestURL
	IntervalSec int      `json:"interval_sec,omitempty"`
	ToleranceMs int      `json:"tolerance_ms,omitempty"`
	LBStrategy  string   `json:"lb_strategy,omitempty"`
}

// The types of an external proxy.
const (
	ExtSOCKS5      = "socks5"
	ExtHTTP        = "http"
	ExtVLESS       = "vless"
	ExtShadowsocks = "shadowsocks"
)

// ExtSettings are an external proxy's settings but for its secret, by its type: socks5 and
// http take Username (and TLS, SNI for http), shadowsocks Cipher, vless the rest. NormalizeExt
// clears what the type does not take, so a form may send every field. The panel's API shows
// this struct as is: the allowed values are in the docs, not in enums, as "" is one of them.
type ExtSettings struct {
	Username         string   `json:"username,omitempty" maxLength:"128" doc:"socks5, http: имя для входа; пароль — в secret"`
	Cipher           string   `json:"cipher,omitempty" maxLength:"64" doc:"shadowsocks: aes-128-gcm, aes-256-gcm, chacha20-ietf-poly1305, 2022-blake3-aes-128-gcm, 2022-blake3-aes-256-gcm, 2022-blake3-chacha20-poly1305"`
	Flow             string   `json:"flow,omitempty" maxLength:"32" doc:"vless: xtls-rprx-vision (с TLS или REALITY и tcp) или пусто"`
	TLS              bool     `json:"tls,omitempty" doc:"http, vless: TLS до прокси (с reality_public_key — REALITY)"`
	SNI              string   `json:"sni,omitempty" maxLength:"253" doc:"http, vless: имя сервера в TLS"`
	ALPN             []string `json:"alpn,omitempty" maxItems:"4" doc:"vless: ALPN, например h2, http/1.1; у xhttp только h3 — HTTP/3 (с TLS, не с REALITY), только http/1.1 — HTTP/1.1"`
	Fingerprint      string   `json:"fingerprint,omitempty" maxLength:"16" doc:"vless: отпечаток TLS-клиента: chrome, firefox, safari, ios, android, edge, 360, qq, random, randomized или пусто"`
	RealityPublicKey string   `json:"reality_public_key,omitempty" maxLength:"64" doc:"vless: публичный ключ REALITY (base64url, 32 байта)"`
	RealityShortID   string   `json:"reality_short_id,omitempty" maxLength:"16" doc:"vless: short id REALITY, hex"`
	Network          string   `json:"network,omitempty" maxLength:"8" doc:"vless: транспорт tcp, ws, grpc или xhttp; пусто — tcp"`
	Path             string   `json:"path,omitempty" maxLength:"256" doc:"vless ws, xhttp: путь"`
	Host             string   `json:"host,omitempty" maxLength:"253" doc:"vless ws, xhttp: заголовок Host"`
	Mode             string   `json:"mode,omitempty" maxLength:"16" doc:"vless xhttp: режим stream-one, stream-up или packet-up; пусто — как решит ядро: stream-one с REALITY, иначе packet-up. С alpn только http/1.1 работает один packet-up"`
	ServiceName      string   `json:"service_name,omitempty" maxLength:"128" doc:"vless grpc: имя сервиса"`
	UDP              bool     `json:"udp,omitempty" doc:"Пускать через прокси UDP (socks5, shadowsocks, vless)"`
}

// ExtOutbound is an external proxy as the node gets it (EXT-<id>): its secret is the password
// (socks5, http, shadowsocks) or the UUID (vless).
type ExtOutbound struct {
	Name      string `json:"name"`
	Type      string `json:"type"`
	Server    string `json:"server"`
	Port      int    `json:"port"`
	IPVersion string `json:"ip_version,omitempty"`
	Secret    string `json:"secret,omitempty"`
	ExtSettings
}

// The Shadowsocks ciphers an external proxy may use; the 2022 ones take a base64 key of
// their own length as the password.
var extCiphers = map[string]int{
	"aes-128-gcm": 0, "aes-256-gcm": 0, "chacha20-ietf-poly1305": 0,
	"2022-blake3-aes-128-gcm": 16, "2022-blake3-aes-256-gcm": 32, "2022-blake3-chacha20-poly1305": 32,
}

var extFingerprints = []string{"chrome", "firefox", "safari", "ios", "android", "edge", "360", "qq", "random", "randomized"}

// The transports of a VLESS proxy besides tcp (""), and the modes of XHTTP besides the core's
// choice ("").
var (
	extNetworks = []string{"ws", "grpc", "xhttp"}
	xhttpModes  = []string{"stream-one", "stream-up", "packet-up"}
)

var (
	uuidRe        = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	shortIDRe     = regexp.MustCompile(`^(?:[0-9a-f]{2}){0,8}$`)
	alpnRe        = regexp.MustCompile(`^[a-z0-9][a-z0-9/.-]{0,15}$`)
	serviceNameRe = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,128}$`)
)

// NormalizeExt clears what e's type does not take and puts what it keeps in its canonical
// form (a UUID, a short id and a key in lower case where they are case-free, the server in
// lower case): the panel stores and the node renders the result.
func NormalizeExt(e ExtOutbound) ExtOutbound {
	s := e.ExtSettings
	e.Server = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(e.Server), "."))
	if e.IPVersion == IPVersionDual {
		e.IPVersion = ""
	}
	keep := ExtSettings{UDP: s.UDP}
	switch e.Type {
	case ExtSOCKS5:
		keep.Username = s.Username
	case ExtHTTP:
		keep.Username, keep.TLS, keep.UDP = s.Username, s.TLS, false
		if s.TLS {
			keep.SNI = strings.ToLower(s.SNI)
		}
	case ExtShadowsocks:
		keep.Cipher = s.Cipher
	case ExtVLESS:
		e.Secret = strings.ToLower(strings.TrimSpace(e.Secret))
		keep.Flow, keep.TLS, keep.Fingerprint, keep.Network = s.Flow, s.TLS || s.RealityPublicKey != "", s.Fingerprint, s.Network
		if keep.Network == "tcp" {
			keep.Network = ""
		}
		if keep.TLS {
			keep.SNI, keep.ALPN = strings.ToLower(s.SNI), s.ALPN
			keep.RealityPublicKey, keep.RealityShortID = s.RealityPublicKey, strings.ToLower(s.RealityShortID)
		}
		switch keep.Network {
		case "ws":
			keep.Path, keep.Host = s.Path, strings.ToLower(s.Host)
		case "grpc":
			keep.ServiceName = s.ServiceName
		case "xhttp":
			keep.Path, keep.Host, keep.Mode = s.Path, strings.ToLower(s.Host), s.Mode
		}
	}
	e.ExtSettings = keep
	return e
}

// CheckExt says what is wrong with an external proxy as NormalizeExt left it: the field at
// fault as the panel's API names it ("server", "port", "ip_version", "secret", "type" or
// "config.<json name>"), "" when nothing is. The server must be a public address or a name
// that is no local one (netaddr.PublicHost); where a name leads is the dialer's to check.
// allowPrivate lets a private address through: a node of a test bench (MIKAN_ALLOW_PRIVATE).
func CheckExt(e ExtOutbound, allowPrivate bool) string {
	if !validExtHost(e.Server, allowPrivate) {
		return "server"
	}
	if e.Port < 1 || e.Port > 65535 {
		return "port"
	}
	if e.IPVersion != "" && !ValidIPVersion(e.IPVersion) {
		return "ip_version"
	}
	s := e.ExtSettings
	switch e.Type {
	case ExtSOCKS5, ExtHTTP:
		if !plainText(s.Username, 128) {
			return "config.username"
		}
		if !plainText(e.Secret, 256) || (s.Username == "") != (e.Secret == "") {
			return "secret"
		}
		if s.SNI != "" && !validExtHost(s.SNI, true) {
			return "config.sni"
		}
	case ExtShadowsocks:
		size, ok := extCiphers[s.Cipher]
		if !ok {
			return "config.cipher"
		}
		if e.Secret == "" || !plainText(e.Secret, 256) || size > 0 && !ssKey(e.Secret, size) {
			return "secret"
		}
	case ExtVLESS:
		return checkVLESS(e, s)
	default:
		return "type"
	}
	return ""
}

func checkVLESS(e ExtOutbound, s ExtSettings) string {
	if !uuidRe.MatchString(e.Secret) {
		return "secret"
	}
	if s.Flow != "" && (s.Flow != "xtls-rprx-vision" || s.Network != "" || !s.TLS) {
		return "config.flow"
	}
	if s.Network != "" && !slices.Contains(extNetworks, s.Network) {
		return "config.network"
	}
	if s.Fingerprint != "" && !slices.Contains(extFingerprints, s.Fingerprint) {
		return "config.fingerprint"
	}
	if s.SNI != "" && !validExtHost(s.SNI, true) {
		return "config.sni"
	}
	if len(s.ALPN) > 4 || slices.ContainsFunc(s.ALPN, func(a string) bool { return !alpnRe.MatchString(a) }) {
		return "config.alpn"
	}
	if s.RealityPublicKey != "" {
		if k, err := base64.RawURLEncoding.DecodeString(s.RealityPublicKey); err != nil || len(k) != 32 {
			return "config.reality_public_key"
		}
		if s.Network == "ws" {
			return "config.network"
		}
	}
	if !shortIDRe.MatchString(s.RealityShortID) || s.RealityShortID != "" && s.RealityPublicKey == "" {
		return "config.reality_short_id"
	}
	if s.Path != "" && (!strings.HasPrefix(s.Path, "/") || !plainText(s.Path, 256) || strings.ContainsAny(s.Path, " \t")) {
		return "config.path"
	}
	if s.Host != "" && !validExtHost(s.Host, true) {
		return "config.host"
	}
	if s.Network == "grpc" && !serviceNameRe.MatchString(s.ServiceName) {
		return "config.service_name"
	}
	if s.Network == "xhttp" {
		return checkXHTTP(s)
	}
	return ""
}

// checkXHTTP holds an XHTTP proxy to what the core runs: a mode of its own ("" lets it choose,
// stream-one with REALITY, else packet-up), HTTP/1.1 (alpn only http/1.1) with packet-up alone,
// as a stream takes HTTP/2 or HTTP/3, and HTTP/3 (alpn only h3) over TLS, not REALITY.
func checkXHTTP(s ExtSettings) string {
	if s.Mode != "" && !slices.Contains(xhttpModes, s.Mode) {
		return "config.mode"
	}
	reality := s.RealityPublicKey != ""
	switch {
	case slices.Equal(s.ALPN, []string{"http/1.1"}) && s.Mode != "packet-up" && (s.Mode != "" || reality):
		return "config.mode"
	case slices.Equal(s.ALPN, []string{"h3"}) && reality:
		return "config.alpn"
	}
	return ""
}

// validExtHost: an IP address (public unless allowPrivate) or a DNS name that is no local
// one, written as DNS has it.
func validExtHost(h string, allowPrivate bool) bool {
	if a, err := netip.ParseAddr(h); err == nil {
		return a.Zone() == "" && (allowPrivate || netaddr.IsPublic(a))
	}
	d, ok := CanonDomain(h)
	return ok && d == h && (allowPrivate || netaddr.PublicHost(h))
}

// plainText is at most max bytes of printable text: no control characters, so a value can
// break neither a log line nor the core's config.
func plainText(s string, max int) bool {
	if len(s) > max {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// ssKey: a Shadowsocks 2022 password, one base64 key of size bytes or several joined by ':'
// (the server's identity keys, then the user's).
func ssKey(s string, size int) bool {
	for part := range strings.SplitSeq(s, ":") {
		k, err := base64.StdEncoding.DecodeString(part)
		if err != nil || len(k) != size {
			return false
		}
	}
	return true
}

var (
	keywordRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	// A geosite category: a list's name (in which '!' may stand, but not first: '!' first
	// turns the match around in the core) and up to four @attributes.
	geositeRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._!-]{0,63}(?:@[a-z0-9][a-z0-9._!-]{0,31}){0,4}$`)
	geoipRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
)

// CanonExactDomain is CanonDomain for a rule that matches the name alone: "*.example.com" and
// ".example.com" mean the subdomains too and are refused here, as they belong to the suffixes.
func CanonExactDomain(s string) (string, bool) {
	t := strings.TrimSpace(s)
	if strings.HasPrefix(t, "*") || strings.HasPrefix(t, ".") {
		return "", false
	}
	return CanonDomain(t)
}

// CanonKeyword takes a part of a site's name (DOMAIN-KEYWORD): letters, digits, '.', '_' and
// '-', in lower case.
func CanonKeyword(s string) (string, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	return s, keywordRe.MatchString(s)
}

// CanonGeosite takes a category of the geosite base ("google", "category-ads-all",
// "geolocation-!cn", "google@cn") in lower case.
func CanonGeosite(s string) (string, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	return s, geositeRe.MatchString(s)
}

// CanonGeoIP takes a code of the geoip base ("ru", "private", "telegram") in lower case.
func CanonGeoIP(s string) (string, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	return s, geoipRe.MatchString(s)
}

// CanonCIDR takes a network or one address (CanonNetwork) and writes it masked.
func CanonCIDR(s string) (string, bool) {
	p, ok := CanonNetwork(s)
	if !ok {
		return "", false
	}
	return p.String(), true
}

// ValidRuleNetwork: "" (any), "tcp" or "udp".
func ValidRuleNetwork(s string) bool { return s == "" || s == "tcp" || s == "udp" }

// CanonTestURL takes the address a group checks its members with: http or https to a public
// host (netaddr.PublicHost: no local name, no private address), no credentials, at most 512
// bytes. The members dial it, the node's own way out among them, so it must not lead into the
// node's network; where a name leads is checked again when the node takes the state.
func CanonTestURL(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 512 || !plainText(s, 512) || strings.ContainsAny(s, " \t") {
		return "", false
	}
	scheme, rest, ok := strings.Cut(s, "://")
	scheme = strings.ToLower(scheme)
	if !ok || scheme != "http" && scheme != "https" {
		return "", false
	}
	authority, path, _ := strings.Cut(rest, "/")
	if authority == "" || strings.ContainsAny(authority, "@?#") {
		return "", false
	}
	host := authority
	if h, p, err := splitHostPort(authority); err == nil {
		n, perr := strconv.Atoi(p)
		if perr != nil || n < 1 || n > 65535 {
			return "", false
		}
		host = h
	}
	host = strings.ToLower(strings.Trim(host, "[]"))
	if !validExtHost(host, false) {
		return "", false
	}
	out := scheme + "://" + strings.ToLower(authority)
	if path != "" || strings.HasSuffix(rest, "/") {
		out += "/" + path
	}
	return out, true
}

var errNoPort = errors.New("no port")

// splitHostPort is net.SplitHostPort for an authority that may have no port: errNoPort then.
func splitHostPort(a string) (host, port string, err error) {
	if strings.HasPrefix(a, "[") {
		end := strings.Index(a, "]")
		if end < 0 || !strings.HasPrefix(a[end+1:], ":") {
			return "", "", errNoPort
		}
		return a[1:end], a[end+2:], nil
	}
	i := strings.LastIndex(a, ":")
	if i < 0 || strings.Count(a, ":") > 1 {
		return "", "", errNoPort
	}
	return a[:i], a[i+1:], nil
}

// The geo bases a node keeps for the routing's GEOSITE and GEOIP rules. The panel downloads
// them, never the nodes: it sends a node the file its rules need (PUT /v1/geo/{kind}, the
// file's SHA-256 in GeoSHA256Header), and the state names the one it expects
// (DesiredState.Geo). The node never fetches a base itself; a rule whose base it does not
// hold as the state names it is left out and reported (RoutingStatus.Skipped).
const (
	GeoSite = "geosite" // geosite.dat, v2ray's format
	GeoIP   = "geoip"   // geoip.metadb, MaxMind DB's format as MetaCubeX builds it
)

// MaxGeoSize bounds a geo base, on the panel's download and the node's PUT alike.
const MaxGeoSize = 64 << 20

// GeoSHA256Header carries the hex SHA-256 of a base sent with PUT /v1/geo/{kind}.
const GeoSHA256Header = "X-Mikan-Geo-SHA256"

// GeoAsset is a geo base as the state expects it on the node.
type GeoAsset struct {
	SHA256 string `json:"sha256"` // hex, lower case
	Size   int64  `json:"size"`
}

// GeoAssets are the bases the node's rules need; a kind no rule needs is nil.
type GeoAssets struct {
	Geosite *GeoAsset `json:"geosite,omitempty"`
	GeoIP   *GeoAsset `json:"geoip,omitempty"`
}

// RoutingStatus is how the routing went on the node (Health.Routing).
type RoutingStatus struct {
	// Rules are the rules in force; Skipped what was left out and why.
	Rules   int           `json:"rules"`
	Skipped []RoutingSkip `json:"skipped,omitempty"`
	// Geo are the bases the node holds: kind → hex SHA-256.
	Geo map[string]string `json:"geo,omitempty"`
	// Sniffing: the node sniffs the names of sites for the routing's domain rules, its exit
	// DNS not doing it already (ExitDNS.Sniff).
	Sniffing bool `json:"sniffing,omitempty"`
}

// RoutingSkip is a rule (Rule), an external proxy or a group (Name) the node left out.
type RoutingSkip struct {
	Rule   int64  `json:"rule,omitempty"`
	Name   string `json:"name,omitempty"`
	Reason string `json:"reason" enum:"geo_missing,target_missing,invalid,ext_private,test_url_private"`
}

// The reasons of a RoutingSkip.
const (
	SkipGeoMissing     = "geo_missing"      // the rule's geo base is not on the node as the state names it
	SkipTargetMissing  = "target_missing"   // the rule's way out is not on the node: it fails closed, as REJECT
	SkipInvalid        = "invalid"          // a value did not pass the Canon* checks
	SkipExtPrivate     = "ext_private"      // the proxy's server leads to a private address: it fails closed
	SkipTestURLPrivate = "test_url_private" // the group's test URL leads to one: DefaultTestURL instead
)
