package domain

import (
	"net/netip"

	"mikan/internal/nodeapi"
)

// The server's routing (migration 0096): external proxies and groups of ways out, profiles of
// ordered rules, and the profiles each node runs. These types are the API's bodies as well:
// their tags are what the panel's OpenAPI shows.

// The kinds of a rule's target: a way out of the node itself, or a node, an external proxy
// or a group by TargetID.
const (
	TargetDirect = "direct"
	TargetWarp   = "warp"
	TargetNode   = "node"
	TargetExt    = "ext"
	TargetGroup  = "group"
	TargetReject = "reject"
)

// The members of a group besides "node:<id>" and "ext:<id>".
const (
	MemberWarp   = "warp"
	MemberDirect = "direct"
)

// What the routing holds at most. A node's rules are one list of the core's, and a rule one
// expression of it: the caps keep both well below what the core parses in time.
const (
	MaxEgressOutbounds = 64
	MaxEgressGroups    = 64
	MaxRoutingProfiles = 64
	MaxProfileRules    = 256
	MaxGroupMembers    = 32
	MaxNodeProfiles    = 16
	MaxRuleEntries     = 1000 // the entries of all of a rule's lists together
	MaxRoutingName     = 64
	MaxRoutingNote     = 500
)

// EgressOutbound is an external proxy the nodes may send traffic out through (EXT-<id>), as
// a page sees it: its secret never, HasSecret whether there is one.
type EgressOutbound struct {
	ID        int64               `json:"id"`
	Name      string              `json:"name"`
	Type      string              `json:"type" enum:"socks5,http,vless,shadowsocks"`
	Server    string              `json:"server"`
	Port      int                 `json:"port"`
	IPVersion string              `json:"ip_version" doc:"Как нода ходит к прокси: пусто — как решит система (dual), ipv4, ipv6, ipv4-prefer, ipv6-prefer"`
	Config    nodeapi.ExtSettings `json:"config"`
	HasSecret bool                `json:"has_secret" doc:"Пароль (socks5, http, shadowsocks) или UUID (vless) сохранён; сам секрет API не отдаёт"`
	Enabled   bool                `json:"enabled"`
	Note      string              `json:"note"`
	CreatedAt int64               `json:"created_at"`
	UpdatedAt int64               `json:"updated_at"`
}

// EgressOutboundInput creates or replaces an external proxy whole, but for its secret: an
// empty Secret keeps the saved one (of the same type), ClearSecret drops it.
type EgressOutboundInput struct {
	Name        string              `json:"name" minLength:"1" maxLength:"64"`
	Type        string              `json:"type" enum:"socks5,http,vless,shadowsocks"`
	Server      string              `json:"server" minLength:"1" maxLength:"253" doc:"Публичный IP или домен прокси; локальные и приватные адреса не принимаются"`
	Port        int                 `json:"port" minimum:"1" maximum:"65535"`
	IPVersion   string              `json:"ip_version,omitempty" maxLength:"16" doc:"Пусто, dual, ipv4, ipv6, ipv4-prefer или ipv6-prefer"`
	Config      nodeapi.ExtSettings `json:"config"`
	Secret      string              `json:"secret,omitempty" maxLength:"256" doc:"Пароль (socks5, http, shadowsocks) или UUID (vless). Пусто при изменении — оставить сохранённый (если тип тот же)"`
	ClearSecret bool                `json:"clear_secret,omitempty" doc:"Удалить сохранённый пароль (socks5 и http без входа)"`
	Enabled     bool                `json:"enabled"`
	Note        string              `json:"note,omitempty" maxLength:"500"`
}

// EgressOutboundSecret is an external proxy with its secret: for the nodes alone.
type EgressOutboundSecret struct {
	EgressOutbound
	Secret string
}

// EgressGroup is a group of ways out a node's core picks from (GRP-<id>).
type EgressGroup struct {
	ID          int64    `json:"id"`
	Name        string   `json:"name"`
	Strategy    string   `json:"strategy" enum:"fallback,url-test,load-balance"`
	Members     []string `json:"members" doc:"По порядку предпочтения: node:<id>, ext:<id>, warp, direct"`
	TestURL     string   `json:"test_url" doc:"Адрес проверки участников; пусто — https://www.gstatic.com/generate_204"`
	IntervalSec int      `json:"interval_sec"`
	ToleranceMs int      `json:"tolerance_ms" doc:"url-test: насколько быстрее должен быть другой участник, чтобы переключиться"`
	LBStrategy  string   `json:"lb_strategy" enum:"round-robin,consistent-hashing,sticky-sessions"`
	Enabled     bool     `json:"enabled"`
	CreatedAt   int64    `json:"created_at"`
	UpdatedAt   int64    `json:"updated_at"`
}

// EgressGroupInput creates or replaces a group whole.
type EgressGroupInput struct {
	Name        string   `json:"name" minLength:"1" maxLength:"64"`
	Strategy    string   `json:"strategy" enum:"fallback,url-test,load-balance"`
	Members     []string `json:"members" maxItems:"32" doc:"По порядку предпочтения: node:<id>, ext:<id>, warp, direct"`
	TestURL     string   `json:"test_url,omitempty" maxLength:"512" doc:"http(s) на публичный адрес; пусто — по умолчанию"`
	IntervalSec int      `json:"interval_sec,omitempty" minimum:"0" maximum:"86400" doc:"Как часто проверять, секунд (30–86400); 0 — 300"`
	ToleranceMs int      `json:"tolerance_ms,omitempty" minimum:"0" maximum:"10000" doc:"0 — 50"`
	LBStrategy  string   `json:"lb_strategy,omitempty" enum:"round-robin,consistent-hashing,sticky-sessions" doc:"load-balance; пусто — consistent-hashing"`
	Enabled     bool     `json:"enabled"`
}

// RuleMatch is what a rule matches (routing_rules.match_json). Within a list any entry
// matches; the destination lists (Domains to GeoIPs) are one condition together, any of them
// matching; every condition that is set must hold: the destination, a port, the network, an
// inbound and a client (by user, server group or tariff). Invert turns the connection's own
// conditions around (the destination, the ports, the network): the inbounds and the clients
// narrow the rule either way. Entries are stored in the form the nodeapi.Canon* checks return.
type RuleMatch struct {
	Domains        []string `json:"domains,omitempty" maxItems:"1000" doc:"Точные имена: example.com (без поддоменов)"`
	DomainSuffixes []string `json:"domain_suffixes,omitempty" maxItems:"1000" doc:"Домены с поддоменами: example.com"`
	DomainKeywords []string `json:"domain_keywords,omitempty" maxItems:"1000" doc:"Части имени: google"`
	Geosites       []string `json:"geosites,omitempty" maxItems:"1000" doc:"Категории geosite: youtube, category-ads-all, google@cn"`
	IPCIDRs        []string `json:"ip_cidrs,omitempty" maxItems:"1000" doc:"Сети и адреса: 203.0.113.0/24, 2001:db8::1"`
	GeoIPs         []string `json:"geoips,omitempty" maxItems:"1000" doc:"Коды geoip: ru, private, telegram"`
	DstPorts       []string `json:"dst_ports,omitempty" maxItems:"1000" doc:"Порты и диапазоны: 443, 1000-2000"`
	Network        string   `json:"network,omitempty" enum:"tcp,udp" doc:"Только TCP или только UDP; пусто — оба"`
	InboundIDs     []int64  `json:"inbound_ids,omitempty" maxItems:"1000" doc:"Подключения (протоколы) нод; на ноде правило видит только её подключения"`
	UserIDs        []int64  `json:"user_ids,omitempty" maxItems:"1000"`
	GroupIDs       []int64  `json:"group_ids,omitempty" maxItems:"1000" doc:"Группы серверов, в которых клиент"`
	TariffIDs      []int64  `json:"tariff_ids,omitempty" maxItems:"1000"`
	Invert         bool     `json:"invert,omitempty" doc:"Перевернуть условия по адресу, порту и сети: правило сработает на весь остальной трафик. Подключения и клиенты правило по-прежнему сужают; нужно хотя бы одно условие по адресу, порту или сети"`
}

// RoutingRule is a rule of a profile, at its place (Sort, from 1).
type RoutingRule struct {
	ID         int64     `json:"id"`
	ProfileID  int64     `json:"profile_id"`
	Sort       int64     `json:"sort"`
	Enabled    bool      `json:"enabled"`
	Name       string    `json:"name"`
	Match      RuleMatch `json:"match"`
	TargetKind string    `json:"target_kind" enum:"direct,warp,node,ext,group,reject"`
	TargetID   int64     `json:"target_id,omitempty" doc:"Нода, внешний прокси или группа для node, ext, group"`
	Note       string    `json:"note"`
	CreatedAt  int64     `json:"created_at"`
	UpdatedAt  int64     `json:"updated_at"`
}

// RoutingRuleInput creates or replaces a rule whole; a new rule goes last.
type RoutingRuleInput struct {
	Enabled    bool      `json:"enabled"`
	Name       string    `json:"name,omitempty" maxLength:"64"`
	Match      RuleMatch `json:"match"`
	TargetKind string    `json:"target_kind" enum:"direct,warp,node,ext,group,reject"`
	TargetID   int64     `json:"target_id,omitempty" minimum:"0"`
	Note       string    `json:"note,omitempty" maxLength:"500"`
}

// RoutingProfile is a profile with its rules in order and the nodes it is assigned to.
type RoutingProfile struct {
	ID          int64         `json:"id"`
	Name        string        `json:"name"`
	Description string        `json:"description"`
	Rules       []RoutingRule `json:"rules"`
	Nodes       []ProfileNode `json:"nodes" doc:"Ноды, которым назначен профиль"`
	CreatedAt   int64         `json:"created_at"`
	UpdatedAt   int64         `json:"updated_at"`
}

// ProfileNode is a node a profile is assigned to.
type ProfileNode struct {
	NodeID  int64 `json:"node_id"`
	Enabled bool  `json:"enabled"`
}

// RoutingProfileInput creates or renames a profile.
type RoutingProfileInput struct {
	Name        string `json:"name" minLength:"1" maxLength:"64"`
	Description string `json:"description,omitempty" maxLength:"500"`
}

// NodeProfile is a profile a node runs; a node's list is in the order its rules come.
type NodeProfile struct {
	ProfileID int64 `json:"profile_id" minimum:"1"`
	Enabled   bool  `json:"enabled"`
}

// NodeRouting is the server's routing of one node as the database has it: the enabled rules
// of its enabled profiles in order, and every group and external proxy they reach, as a
// target or a member of a group they reach, enabled or not (the caller fails a disabled one
// closed). Rules hold their match as stored; the caller resolves it for the node.
type NodeRouting struct {
	Rules     []NodeRule
	Groups    map[int64]EgressGroup
	Outbounds map[int64]EgressOutboundSecret
}

// NodeRule is one rule a node runs.
type NodeRule struct {
	ID         int64
	ProfileID  int64
	Match      RuleMatch
	TargetKind string
	TargetID   int64
}

// RoutingError is a refused input of the routing: Field is the refused field's path in the
// request's body ("match.domains", "members"), Code its routing_* code, Value what the text
// names (the bad entry), nil when nothing. The API answers it with fieldErrValue.
type RoutingError struct {
	Field string
	Code  string
	Value any
}

func (e *RoutingError) Error() string { return e.Code }

// RoutingRef is what still names a node, an external proxy, a group or a profile: a rule
// (Name "profile / rule"), a group, or a node a profile is assigned to.
type RoutingRef struct {
	Kind string `json:"kind" enum:"rule,group,node"`
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// RoutingInUseError refuses to delete what Refs still name; the API answers 409
// routing_in_use with a detail per ref (routing_ref_<kind>, the name as its value).
type RoutingInUseError struct{ Refs []RoutingRef }

func (e *RoutingInUseError) Error() string { return "routing_in_use" }

// GeoBases are the geo bases the panel holds (internal/panel/geo): what a rule's GEOSITE and
// GEOIP may name, how the route test matches them, and what the nodes are sent.
type GeoBases interface {
	// Loaded says whether the base of kind (nodeapi.GeoSite, nodeapi.GeoIP) is there.
	Loaded(kind string) bool
	// Known says whether the loaded base of kind has name: a geosite category (its list,
	// the @attributes aside), a geoip code.
	Known(kind, name string) bool
	// MatchSite says whether host is in the geosite category name; MatchIP whether ip has
	// the geoip code. False when the base is not loaded.
	MatchSite(name, host string) bool
	MatchIP(code string, ip netip.Addr) bool
	// Asset is the loaded file as the nodes get it.
	Asset(kind string) (nodeapi.GeoAsset, bool)
}

// RouteTestInput is a connection the route test follows through a node's rules: a client's of
// the node, or with Transit one another node passes through the node's relay.
type RouteTestInput struct {
	Host      string `json:"host" minLength:"1" maxLength:"253" doc:"Домен или IP-адрес, куда идёт клиент"`
	Port      int    `json:"port" minimum:"1" maximum:"65535"`
	Network   string `json:"network" enum:"tcp,udp"`
	InboundID int64  `json:"inbound_id,omitempty" minimum:"0" doc:"Подключение ноды, через которое пришёл клиент; 0 — любое"`
	UserID    int64  `json:"user_id,omitempty" minimum:"0" doc:"Клиент; 0 — без клиента"`
	Transit   bool   `json:"transit,omitempty" doc:"Транзит: соединение другой ноды, которое она выпускает через служебный вход этой ноды (каскад). Без inbound_id и user_id; у ноды должен быть служебный вход"`
}

// The stages of a node's rules, in their order: the route test says which one decided.
const (
	StagePrivate = "private" // the node's own networks: REJECT
	StageSMTP    = "smtp"    // port 25: REJECT
	StageEgress  = "egress"  // the egress filters: REJECT
	StageRouting = "routing" // a rule of the server's routing
	StageExit    = "exit"    // the inbound's cascade to another node
	StageRelay   = "relay"   // the relay's route: on through another node, or WARP
	StageWarp    = "warp"    // WARP, by the inbound or WARP's own routes
	StageDefault = "default" // straight out
)

// What the route test made of one rule.
const (
	StepMatch      = "match"
	StepMiss       = "miss"
	StepSkip       = "skip"        // off on this node: the inbound or the clients are not here
	StepUnknownGeo = "unknown_geo" // its geo base is not on the panel: it cannot be checked
	StepNotTransit = "not_transit" // the node's own clients' alone: the transit passes it
)

// RouteTestResult is where a connection leaves the node, and by which rule.
type RouteTestResult struct {
	Stage     string      `json:"stage" enum:"private,smtp,egress,routing,exit,relay,warp,default"`
	ProfileID int64       `json:"profile_id,omitempty"`
	RuleID    int64       `json:"rule_id,omitempty"`
	Target    RouteTarget `json:"target"`
	Outbound  string      `json:"outbound" doc:"Выход в конфиге ноды: DIRECT, WARP, REJECT, NODE-<id>, EXT-<id>, GRP-<id>"`
	Resolved  []string    `json:"resolved,omitempty" doc:"Адреса домена, как их видит панель, для правил по IP"`
	Trace     []RouteStep `json:"trace" doc:"Правила роутинга ноды по порядку, до сработавшего; у транзита пусто, пока её правила его не берут (relay_rules, rules_outdated)"`
	// RelayRules and RulesOutdated let the page tell why a test of transit met no rule: the
	// relay's switch, the node's release.
	RelayRules    bool `json:"relay_rules,omitempty" doc:"Транзит: служебный вход ноды пускает трафик других нод сначала по её правилам роутинга («Сначала по правилам роутинга этой ноды» в «Выход и каскад»)"`
	RulesOutdated bool `json:"rules_outdated,omitempty" doc:"Транзит: нода старше 0.5.3.2-rc.2, её правила трафик других нод не берут, пока её не обновят"`
}

// RouteTarget is a way out by kind, with the id and the name the page shows.
type RouteTarget struct {
	Kind string `json:"kind" enum:"direct,warp,node,ext,group,reject"`
	ID   int64  `json:"id,omitempty"`
	Name string `json:"name"`
}

// RouteStep is one rule the route test looked at.
type RouteStep struct {
	ProfileID int64  `json:"profile_id"`
	RuleID    int64  `json:"rule_id"`
	Result    string `json:"result" enum:"match,miss,skip,unknown_geo,not_transit"`
}
