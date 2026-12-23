package domain

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/events"
	"mikan/internal/panel/presets"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/proto"
)

var (
	ErrUnknownPreset  = errors.New("unknown_preset")
	ErrUnknownInbound = errors.New("unknown_inbound")
	ErrBadPort        = errors.New("bad_port")
	ErrPortRangeWide  = errors.New("port_range_wide") // a hopping range of more than MaxHopPorts
	ErrBadListen      = errors.New("bad_listen")
	ErrAutoPortListen = errors.New("auto_port_listen") // a proxy in front would not learn the new port
	ErrAutoSNIListen  = errors.New("auto_sni_listen")  // nor the new site, if it routes by SNI
	ErrUnknownPool    = errors.New("pool_not_found")
	// ErrInboundChanged: someone else kept changing the inbound while the change was
	// checked; nothing was written, the caller may try again.
	ErrInboundChanged = errors.New("inbound_changed")
	// ErrClientEndpoint: the template would send clients elsewhere, which its caller may
	// not (NewInbound.KeepClient, InboundPatch.KeepClient).
	ErrClientEndpoint = errors.New("client_endpoint")
)

// NameInUseError: another inbound of the node already shows under the name in
// subscriptions.
type NameInUseError struct{ Owner string }

func (e *NameInUseError) Error() string { return "name_in_use: " + e.Owner }

// DryRun runs a listener through the mihomo of the node that is going to run it.
type DryRun interface {
	Validate(ctx context.Context, nodeID int64, req nodeapi.ValidateRequest) error
}

// Inbounds adds and changes inbounds for the admin API, the server CLI and the automatic
// moves: one set of rules, and one transaction per change, so a change refused on any
// field leaves the inbound as it was. Audit entries and change notices stay with the
// callers.
type Inbounds struct {
	st      *store.Store
	dry     DryRun
	now     func() time.Time
	resolve func(ctx context.Context, host string) ([]netip.Addr, error) // nil: names are not looked up
	host    HostLookup                                                   // nil: what listens on the servers is not known
	byKey   ByKeyLookup                                                  // nil: every node's router has its setting's way
	// localOff: the panel is installed without a node of its own (SetLocalNodeOff).
	localOff bool
	hub      *events.Hub // woken after an inbound is changed; nil: no one waits
}

// SetEvents connects the hub that wakes the addons reading the feed (events.InboundChanged is
// written in the transaction of the change).
func (s *Inbounds) SetEvents(h *events.Hub) { s.hub = h }

// NewInbounds: dry nil skips the nodes' own check, for callers that do not talk to the
// nodes (the CLI, the automatic moves).
func NewInbounds(st *store.Store, dry DryRun, now func() time.Time) *Inbounds {
	return &Inbounds{st: st, dry: dry, now: now}
}

// NewInbound is an inbound to add: from a preset, a custom YAML template, or a protocol
// type + schema fields.
type NewInbound struct {
	NodeID        int64                // 0: the panel's own node
	Preset        string               // presets.Custom takes Config; "" with Type builds from Fields
	Type          string               // protocol type from proto.Schema when building from schema form
	Fields        map[string]any       // schema fields for Type
	DisplayName   string               // optional subscription name
	Port          string               // "": the preset's or schema type's default
	Dest          string               // a REALITY preset's target; "": siteFor's pick
	ServerName    string               // the name clients send with Dest; "" takes the host of Dest
	Config        string               // the template of presets.Custom
	ClientFormats *proto.ClientFormats // expert per-format client overrides
	CertPEM       string               // optional custom TLS cert PEM (expert mode)
	KeyPEM        string               // optional custom TLS private key PEM (expert mode)
	Tags          []string             // the admin's labels, as a user's (EncodeTags)
	// SNI443 puts the inbound behind the node's SNI router on 443 or keeps it on a port of
	// its own; nil leaves it to behindRouter.
	SNI443 *bool
	// Outbound is how its traffic leaves for the internet: direct ("" too), warp, or node
	// through ExitNodeID.
	Outbound   string
	ExitNodeID int64
	// KeepClient: the caller may not say where clients connect (an API key, a support
	// operator outside the extended mode): a template that does is ErrClientEndpoint.
	KeepClient bool
}

type preparedInbound struct {
	node        db.Node
	preset      string
	base        string
	port        string
	network     string
	config      string
	certPEM     string
	keyPEM      string
	displayName string
	tags        []string
	outbound    string // direct, warp or node
	exitNodeID  int64  // for outbound node
}

// Create adds an inbound: a preset's with fresh keys, a schema type with fields, or a custom template.
func (s *Inbounds) Create(ctx context.Context, in NewInbound) (db.Inbound, error) {
	prep, err := s.prepareInbound(ctx, in, nil, nil)
	if err != nil {
		return db.Inbound{}, err
	}
	var row db.Inbound
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		var werr error
		row, werr = s.writeInbound(ctx, q, prep)
		return werr
	})
	return row, err
}

// prepareInbound makes a new inbound ready to write. batch are the inbounds being made along
// with it, prepared before it and not written yet (a node profile's): their ports and names
// are taken. ignoreInboundIDs are the node's inbounds about to go.
func (s *Inbounds) prepareInbound(ctx context.Context, in NewInbound, batch []preparedInbound, ignoreInboundIDs map[int64]bool) (preparedInbound, error) {
	fromSchema := in.Type != "" && in.Config == ""
	preset := in.Preset
	if fromSchema {
		preset = presets.Custom
	}
	info, ok := presets.Get(preset)
	if !ok {
		return preparedInbound{}, ErrUnknownPreset
	}
	node, err := s.node(ctx, in.NodeID)
	if err != nil {
		return preparedInbound{}, err
	}
	defPort, defNet := info.Port, info.Network
	if fromSchema {
		sch, ok := proto.SchemaOf(in.Type)
		if !ok {
			return preparedInbound{}, &proto.Error{Code: "config_type", Field: "type", Detail: in.Type}
		}
		defPort, defNet = sch.DefaultPort, sch.Network
	}
	config, routed, err := s.newInboundTemplate(ctx, node, in, info, fromSchema, batch, ignoreInboundIDs)
	if err != nil {
		return preparedInbound{}, err
	}
	port, err := s.newInboundPort(ctx, node, in, routed, defPort, defNet, batch, ignoreInboundIDs)
	if err != nil {
		return preparedInbound{}, err
	}
	certPEM, keyPEM, config, err := s.newInboundExpertParts(node, in, config)
	if err != nil {
		return preparedInbound{}, err
	}
	t, config, err := s.checkTemplateWithCert(ctx, node, config, port, certPEM, keyPEM)
	if err != nil {
		return preparedInbound{}, err
	}
	base := info.Name
	if info.ID == presets.Custom {
		base = t.Type()
	}
	return preparedInbound{
		node:        node,
		preset:      info.ID,
		base:        base,
		port:        port,
		network:     t.Network(),
		config:      config,
		certPEM:     certPEM,
		keyPEM:      keyPEM,
		displayName: strings.TrimSpace(in.DisplayName),
		tags:        slices.Clone(in.Tags),
		outbound:    in.Outbound,
		exitNodeID:  in.ExitNodeID,
	}, nil
}

// newInboundTemplate is the template of a new inbound in its place: behind the router or on
// a port of its own, then the site, as a name behind the router is shared with the other
// inbounds there. routed: it goes behind the router.
func (s *Inbounds) newInboundTemplate(ctx context.Context, node db.Node, in NewInbound, info presets.Info, fromSchema bool, batch []preparedInbound, ignoreInboundIDs map[int64]bool) (config string, routed bool, err error) {
	config, err = baseConfig(in, info, fromSchema)
	if err != nil {
		return "", false, err
	}
	config, routed, auto, err := placeBehindRouter(node, in, config)
	if err != nil {
		return "", false, err
	}
	site := info.ID != presets.Custom || fromSchema
	if site {
		if config, err = s.withSite(ctx, node, config, in, routed); err != nil {
			return "", false, err
		}
	}
	if auto {
		if config, routed, err = s.keepNamesApart(ctx, node, in, config, site, batch, ignoreInboundIDs); err != nil {
			return "", false, err
		}
	}
	return config, routed, nil
}

// newInboundPort is the port of a new inbound, past the ports of batch, the inbounds made
// along with it.
func (s *Inbounds) newInboundPort(ctx context.Context, node db.Node, in NewInbound, routed bool, defPort, defNet string, batch []preparedInbound, ignoreInboundIDs map[int64]bool) (string, error) {
	reserved := make([]PortSpec, 0, len(batch))
	for _, p := range batch {
		reserved = append(reserved, PortSpec{Port: p.port, Network: p.network})
	}
	port, err := s.newPort(ctx, node, in, routed, defPort, defNet, reserved, ignoreInboundIDs)
	if err != nil {
		return "", err
	}
	if err := checkNewPort(port); err != nil {
		return "", err
	}
	return port, nil
}

// newInboundExpertParts checks what only expert mode takes, the own certificate and the
// per-format client configs, and puts the formats into config.
func (s *Inbounds) newInboundExpertParts(node db.Node, in NewInbound, config string) (certPEM, keyPEM, _ string, err error) {
	if (in.CertPEM != "" || in.KeyPEM != "") && node.Mode != NodeModeExpert {
		return "", "", "", &proto.Error{Code: "config_expert_only", Field: "cert_pem"}
	}
	certPEM, keyPEM, err = validateInboundCert(in.CertPEM, in.KeyPEM, s.now())
	if err != nil {
		return "", "", "", err
	}
	if in.ClientFormats != nil {
		if node.Mode != NodeModeExpert {
			return "", "", "", &proto.Error{Code: "config_expert_only", Field: "client_formats"}
		}
		if t0, perr := proto.Parse(config); perr == nil {
			if err := proto.SetClientFormats(t0, in.ClientFormats); err != nil {
				return "", "", "", err
			}
			config = proto.Marshal(t0)
		}
	}
	// Before the node is asked: a template that names where clients connect is refused
	// to a caller that may not, whatever else it holds.
	if in.KeepClient {
		if t0, perr := proto.Parse(config); perr == nil && clientTarget(t0) != clientTarget(nil) {
			return "", "", "", ErrClientEndpoint
		}
	}
	return certPEM, keyPEM, config, nil
}

func (s *Inbounds) writeInbound(ctx context.Context, q *db.Queries, p preparedInbound) (db.Inbound, error) {
	if err := CheckPort(ctx, q, p.node, p.port, p.network, PortHolder{}); err != nil {
		return db.Inbound{}, err
	}
	existing, err := q.ListNodeInbounds(ctx, p.node.ID)
	if err != nil {
		return db.Inbound{}, err
	}
	if p.displayName != "" {
		for _, e := range existing {
			if strings.EqualFold(ProxyName(e), p.displayName) {
				return db.Inbound{}, &NameInUseError{Owner: e.Name}
			}
		}
	}
	now := s.now().Unix()
	row, err := createInbound(ctx, q, db.CreateInboundParams{NodeID: p.node.ID, Name: FreeName(existing, p.base), Preset: p.preset, Port: p.port,
		Config: p.config, CreatedAt: now, UpdatedAt: now})
	if err != nil {
		return db.Inbound{}, err
	}
	if p.certPEM != "" {
		if row, err = q.SetInboundCert(ctx, db.SetInboundCertParams{CertPem: p.certPEM, KeyPem: p.keyPEM, UpdatedAt: now, ID: row.ID}); err != nil {
			return db.Inbound{}, err
		}
	}
	if p.displayName != "" {
		if row, err = q.UpdateInbound(ctx, db.UpdateInboundParams{Port: row.Port, Enabled: row.Enabled, Config: row.Config, DisplayName: p.displayName, UpdatedAt: now, ID: row.ID}); err != nil {
			return db.Inbound{}, err
		}
		if err := syncDefaultHost(ctx, q, row); err != nil {
			return db.Inbound{}, err
		}
	}
	if row, err = s.writeExit(ctx, q, row, p); err != nil {
		return db.Inbound{}, err
	}
	if len(p.tags) == 0 {
		return row, nil
	}
	if row.Tags, err = EncodeTags(p.tags); err != nil {
		return db.Inbound{}, err
	}
	if err := q.SetInboundTags(ctx, db.SetInboundTagsParams{Tags: row.Tags, ID: row.ID}); err != nil {
		return db.Inbound{}, err
	}
	return row, nil
}

// defaultPort is the port of an inbound the admin named none for: the preset's own, or,
// when something holds it already (another inbound of the preset, another program on the
// server), the first port an automatic move would pick (PickPorts: PortPool, and past it
// with settings.AnyPort on). With none free the preset's port stays and the usual check
// names what holds it.
func (s *Inbounds) defaultPort(ctx context.Context, node db.Node, port, network string) (string, error) {
	return s.defaultPortExcluding(ctx, node, port, network, nil, nil)
}

func (s *Inbounds) defaultPortExcluding(ctx context.Context, node db.Node, port, network string, reserved []PortSpec, ignoreInboundIDs map[int64]bool) (string, error) {
	lo, hi, ok := ParsePort(port)
	if !ok || lo != hi {
		return port, nil
	}
	m, err := NodePorts(ctx, s.st.Q, node)
	if err != nil {
		return "", err
	}
	m = m.WithoutInbounds(ignoreInboundIDs).WithHost(s.host.of(node.ID))
	for _, r := range reserved {
		m.Reserve(r.Port, r.Network)
	}
	if _, busy := m.Busy(port, network, PortHolder{}); !busy && !m.host.Listens(network, lo) {
		return port, nil
	}
	anyPort, err := settings.New(s.st.Q).On(ctx, settings.AnyPort)
	if err != nil {
		return "", err
	}
	if free := m.PickPorts(network, anyPort, nil); len(free) > 0 {
		return free[0], nil
	}
	return port, nil
}

// SystemResolve looks a name up with the system's resolver: its IPv4 and IPv6 addresses.
func SystemResolve(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

// SetResolver makes a REALITY target given by name be looked up when it is saved; without
// one (tests) names are taken as they are.
func (s *Inbounds) SetResolver(resolve func(ctx context.Context, host string) ([]netip.Addr, error)) {
	s.resolve = resolve
}

// SetHostLookup lets the relay an inbound's new exit gets keep off ports other programs
// hold on the exit's server; without one (tests, the CLI) the relay takes what the panel
// knows is free.
func (s *Inbounds) SetHostLookup(host HostLookup) {
	s.host = host
}

// SetByKeyLookup keeps a new inbound from sharing a name behind the router of a node too old to
// tell REALITY inbounds apart by key; without one (tests, the CLI) the node's setting decides.
func (s *Inbounds) SetByKeyLookup(byKey ByKeyLookup) {
	s.byKey = byKey
}

// SetLocalNodeOff says the panel is installed without a node of its own (MIKAN_LOCAL_NODE=off):
// an inbound has no default node then, and none is added to or changed on an own node the
// database has all the same (a backup's), which nothing runs.
func (s *Inbounds) SetLocalNodeOff(off bool) {
	s.localOff = off
}

// Find is a node's inbound by name, the way the CLI names inbounds.
func (s *Inbounds) Find(ctx context.Context, nodeID int64, name string) (db.Inbound, error) {
	if _, err := s.node(ctx, nodeID); err != nil {
		return db.Inbound{}, err
	}
	existing, err := s.st.Q.ListNodeInbounds(ctx, nodeID)
	if err != nil {
		return db.Inbound{}, err
	}
	i := slices.IndexFunc(existing, func(e db.Inbound) bool { return e.Name == name })
	if i < 0 {
		return db.Inbound{}, ErrUnknownInbound
	}
	return existing[i], nil
}

// node loads the node an inbound belongs to; 0 is the panel's own node, which a panel
// installed alone has not (ErrNoLocalNode).
func (s *Inbounds) node(ctx context.Context, id int64) (db.Node, error) {
	if id == 0 {
		id = store.LocalNode
	}
	if id == store.LocalNode && s.localOff {
		return db.Node{}, ErrNoLocalNode
	}
	n, err := s.st.Q.GetNode(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return n, ErrUnknownNode
	}
	return n, err
}

// InboundNetwork is the network the inbound's port is bound on: "tcp" or "udp".
func InboundNetwork(in db.Inbound) string {
	if t, err := proto.Parse(in.Config); err == nil {
		return t.Network()
	}
	info, _ := presets.Get(in.Preset)
	return info.Network
}

// ProxyName is the name an inbound gets in subscriptions.
func ProxyName(in db.Inbound) string {
	if in.DisplayName != "" {
		return in.DisplayName
	}
	info, _ := presets.Get(in.Preset)
	return info.SubName
}

// FreeName returns base, or base-2, base-3… when an inbound already has that name.
func FreeName(existing []db.Inbound, base string) string {
	taken := map[string]bool{}
	for _, e := range existing {
		taken[e.Name] = true
	}
	name := base
	for i := 2; taken[name]; i++ {
		name = base + "-" + strconv.Itoa(i)
	}
	return name
}

// ExitConflictError is an inbound a bulk exit change cannot take, and why (a cascade
// refusal, as with UseExit).
type ExitConflictError struct {
	Inbound string
	Err     error
}

func (e *ExitConflictError) Error() string { return e.Inbound + ": " + e.Err.Error() }
func (e *ExitConflictError) Unwrap() error { return e.Err }

// SetExits sends the inbounds ids out the same way: straight out, through their node's
// WARP or through node exit, all of them or none. An inbound on exit itself, or one whose
// chain would come back, refuses the whole change by its name.
func (s *Inbounds) SetExits(ctx context.Context, ids []int64, outbound string, exit int64) ([]db.Inbound, error) {
	var rows []db.Inbound
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		rows = rows[:0]
		for _, id := range ids {
			in, err := q.GetInbound(ctx, id)
			if errors.Is(err, sql.ErrNoRows) {
				return ErrUnknownInbound
			}
			if err != nil {
				return err
			}
			p := db.SetInboundExitParams{Outbound: outbound, ID: id}
			if outbound == "node" {
				if err := UseExit(ctx, q, in.NodeID, exit, s.now(), s.host); err != nil {
					return &ExitConflictError{Inbound: in.Name, Err: err}
				}
				p.Outbound, p.ExitNodeID = "direct", sql.NullInt64{Int64: exit, Valid: true}
			}
			if err := q.SetInboundExit(ctx, p); err != nil {
				return err
			}
			if in, err = q.GetInbound(ctx, id); err != nil {
				return err
			}
			rows = append(rows, in)
		}
		return nil
	})
	return rows, err
}

// MissingDefaultPresets returns the IDs of default presets not yet present on a node.
func MissingDefaultPresets(existing []db.Inbound) []string {
	have := make(map[string]bool, len(existing))
	for _, in := range existing {
		have[in.Preset] = true
	}
	var missing []string
	for _, p := range presets.All {
		if p.Default && !have[p.ID] {
			missing = append(missing, p.ID)
		}
	}
	return missing
}

// SeedDefaults creates any missing default presets on nodeID, picking free ports when the
// preset's default port is already held on the node.
func (s *Inbounds) SeedDefaults(ctx context.Context, nodeID int64) ([]db.Inbound, error) {
	node, err := s.node(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	existing, err := s.st.Q.ListNodeInbounds(ctx, node.ID)
	if err != nil {
		return nil, err
	}
	missing := MissingDefaultPresets(existing)
	if len(missing) == 0 {
		return nil, nil
	}
	var created []db.Inbound
	for _, presetID := range missing {
		row, err := s.Create(ctx, NewInbound{NodeID: node.ID, Preset: presetID})
		if err != nil {
			return created, err
		}
		created = append(created, row)
	}
	return created, nil
}

// ClearDefaultInbounds removes default-preset inbounds from nodeID when switching a freshly
// installed node to manual/expert mode, skipping or refusing if any tariff locks them.
func (s *Inbounds) ClearDefaultInbounds(ctx context.Context, nodeID int64) (int, error) {
	node, err := s.node(ctx, nodeID)
	if err != nil {
		return 0, err
	}
	defaults := map[string]bool{}
	for _, p := range presets.All {
		if p.Default {
			defaults[p.ID] = true
		}
	}
	var removed []int64
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		rows, err := q.ListNodeInbounds(ctx, node.ID)
		if err != nil {
			return err
		}
		rows = slices.DeleteFunc(rows, func(r db.Inbound) bool { return !defaults[r.Preset] })
		// The transaction may run again (Store.Tx): only the committed one counts.
		if removed, err = removableInbounds(ctx, q, rows); err != nil {
			return err
		}
		for _, id := range removed {
			if err := q.DeleteInbound(ctx, id); err != nil {
				return err
			}
		}
		_, err = DropRoutingInbounds(ctx, q, removed, s.now().Unix())
		return err
	})
	if err != nil {
		return 0, err
	}
	return len(removed), nil
}
