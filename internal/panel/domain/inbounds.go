package domain

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"mikan/internal/netaddr"
	"mikan/internal/nodeapi"
	"mikan/internal/panel/presets"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/tlscert"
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

// errStale: the inbound differs from the row the checks of this attempt ran on.
var errStale = errors.New("inbound changed under the checks")

// updateTries is how often Update checks again on a row that changed under it.
const updateTries = 3

// EditError is a form field the inbound's template does not take. Field is the field
// ("dest", "fingerprint", "obfs", "client"); Err is the template's reason, its Field
// naming the part ("mikan.client.sni").
type EditError struct {
	Field string
	Err   *proto.Error
}

func (e *EditError) Error() string { return e.Field + ": " + e.Err.Error() }
func (e *EditError) Unwrap() error { return e.Err }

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
}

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

// InboundPatch changes an inbound; a nil field stays as it is.
type InboundPatch struct {
	// What clients get: a change here bumps updated_at, so their profiles refresh.
	Port          *string
	Enabled       *bool
	Config        *string        // the whole template
	SchemaFields  map[string]any // structured fields from proto.Schema, applied to Config
	ClientFormats *proto.ClientFormats
	ClearFormats  bool
	Dest          *string // the REALITY target, host:port
	ServerName    *string // the name clients send with Dest; "" takes the host of Dest
	Fingerprint   *string
	Obfs          *string
	XHTTP         *proto.XHTTPTuning // the whole XHTTP tuning, as the form shows it
	Client        *ClientEndpoint    // replaces all of it, the CDN included
	SNI443        *bool              // behind the node's SNI router on 443
	DisplayName   *string
	CertPEM       *string // own TLS certificate PEM (expert mode)
	KeyPEM        *string // own TLS private key PEM (expert mode)
	ClearCert     bool
	// What only the node uses.
	Listen     *string
	AutoPort   *bool
	AutoSNI    *bool
	Outbound   *string // direct, warp or node
	ExitNodeID *int64  // for Outbound node
	PoolID     *int64  // 0: the main traffic
	// InAuto: the inbound is in the subscriptions' automatic choice (as a node's switch).
	InAuto *bool
	// Tags are the admin's labels (EncodeTags): the panel's own, clients see none of them.
	Tags *[]string

	// FromPort, when set, applies the patch only while the inbound is on this port: an
	// automatic move decided on what a node reported never lands on a row moved since
	// (ErrInboundChanged).
	FromPort *string

	// KeepClient: the caller may not change where clients connect (an API key, a support
	// operator outside the extended mode), through the whole template either: a patch
	// whose template sends them elsewhere is ErrClientEndpoint.
	KeepClient bool

	// defaultHost: the default host's own fields, written with the template (UpdateHost).
	defaultHost *defaultHost
}

// EditsTemplate: the patch changes the listener's template.
func (p InboundPatch) EditsTemplate() bool {
	return p.Config != nil || p.SchemaFields != nil || p.ClientFormats != nil || p.ClearFormats || p.Dest != nil || p.Fingerprint != nil || p.Obfs != nil || p.XHTTP != nil || p.Client != nil || p.SNI443 != nil
}

// ForClients: the patch changes what clients get.
func (p InboundPatch) ForClients() bool {
	return p.EditsTemplate() || p.Port != nil || p.Enabled != nil || p.DisplayName != nil || p.InAuto != nil || p.CertPEM != nil || p.KeyPEM != nil || p.ClearCert
}

// ClientEndpoint is where clients connect when a TCP proxy or a CDN stands in front of
// the node; empty values keep the node's address, the inbound's port and SNI.
type ClientEndpoint struct {
	Server string
	Port   int
	SNI    string
	Host   string     // HTTP Host of WebSocket and XHTTP
	CDN    *proto.CDN // the apps reach the node through a CDN; nil: not
}

// clientTarget is what a template says about where clients connect, as one comparable
// value: its client endpoint (ClientEndpoint, the CDN included) and an expert's client
// configs of every format, which may name any server. The fingerprint and the XHTTP
// tuning of mikan.client send nobody elsewhere and are left out.
func clientTarget(t proto.Template) string {
	ext := t.Ext()
	c := ext.Client
	b, _ := json.Marshal(struct {
		Server, SNI, Host string
		Port              int
		CDN               *proto.CDN
		Formats           *proto.ClientFormats
	}{c.Server, c.SNI, c.Host, c.Port, ext.CDN, ext.ClientFormats})
	return string(b)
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

// Update changes an inbound and returns it before and after. Every field is checked
// before anything is written, and everything is written in one transaction. The checks
// reach the node over the network, so the patch is applied to the row they ran on and the
// transaction writes only if the row is still that one: a change made meanwhile (the
// automatic moves, the CLI, another admin) is checked again, never overwritten with a
// copy of the old row.
func (s *Inbounds) Update(ctx context.Context, id int64, p InboundPatch) (prev, next db.Inbound, err error) {
	for range updateTries {
		prev, next, err = s.update(ctx, id, p)
		if !errors.Is(err, errStale) {
			return prev, next, err
		}
	}
	return db.Inbound{}, db.Inbound{}, ErrInboundChanged
}

func (s *Inbounds) update(ctx context.Context, id int64, p InboundPatch) (prev, next db.Inbound, err error) {
	fail := func(err error) (db.Inbound, db.Inbound, error) { return db.Inbound{}, db.Inbound{}, err }
	prev, err = s.st.Q.GetInbound(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return fail(ErrUnknownInbound)
	}
	if err != nil {
		return fail(err)
	}
	if p.FromPort != nil && prev.Port != *p.FromPort {
		return fail(ErrInboundChanged)
	}
	if next, err = patchRow(prev, p); err != nil {
		return fail(err)
	}
	if next.Config, err = s.patchTemplate(ctx, prev, next.Config, &p); err != nil {
		return fail(err)
	}
	// Behind the router an inbound is not on 443, which the router holds.
	if next.Port, err = s.sni443Port(ctx, prev, next, p); err != nil {
		return fail(err)
	}
	if p.DisplayName != nil {
		next.DisplayName = strings.TrimSpace(*p.DisplayName)
	}
	node, err := s.node(ctx, prev.NodeID)
	if err != nil {
		return fail(err)
	}
	if err := s.patchCert(node, prev, &next, p); err != nil {
		return fail(err)
	}
	listens, network, err := s.checkPatched(ctx, node, prev, &next, p)
	if err != nil {
		return fail(err)
	}
	client := p.ForClients()
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		if err := lockUnchanged(ctx, q, prev, p.defaultHost); err != nil {
			return err
		}
		// What other rows hold is checked on the transaction that writes.
		if listens {
			if err := CheckPort(ctx, q, node, next.Port, network, InboundHolder(prev)); err != nil {
				return err
			}
		}
		if err := s.checkPatchRefs(ctx, q, prev, next, p); err != nil {
			return err
		}
		if err := s.writePatch(ctx, q, prev, next, p, client); err != nil {
			return err
		}
		var rerr error
		next, rerr = q.GetInbound(ctx, id)
		return rerr
	})
	if err != nil {
		return fail(err)
	}
	return prev, next, nil
}

// patchRow applies the patch's fields that are columns of their own, the template aside.
func patchRow(prev db.Inbound, p InboundPatch) (db.Inbound, error) {
	next := prev
	if err := patchListen(&next, p); err != nil {
		return next, err
	}
	if p.PoolID != nil {
		next.PoolID = sql.NullInt64{Int64: *p.PoolID, Valid: *p.PoolID != 0}
	}
	if p.Outbound != nil {
		next.Outbound, next.ExitNodeID = *p.Outbound, sql.NullInt64{}
		if *p.Outbound == "node" {
			if p.ExitNodeID == nil {
				return next, ErrNotFound
			}
			next.Outbound, next.ExitNodeID = "direct", sql.NullInt64{Int64: *p.ExitNodeID, Valid: true}
		}
	}
	if p.Port != nil {
		// A port sent back as it is passes: a range wider than MaxHopPorts saved before
		// keeps working, and only a new port has to fit.
		if *p.Port != prev.Port {
			if err := checkNewPort(*p.Port); err != nil {
				return next, err
			}
		}
		next.Port = *p.Port
	}
	if p.Enabled != nil {
		next.Enabled = Flag(*p.Enabled)
	}
	return next, nil
}

// patchListen applies the address the inbound listens on and whether its port and site move
// on their own: an address of its own pins both.
func patchListen(next *db.Inbound, p InboundPatch) error {
	if p.Listen != nil {
		listen, err := ParseListen(*p.Listen)
		if err != nil {
			return err
		}
		next.Listen = listen
	}
	if p.AutoPort != nil {
		next.AutoPort = Flag(*p.AutoPort)
	}
	if p.AutoSNI != nil {
		next.AutoSni = Flag(*p.AutoSNI)
	}
	if ListenPinsPort(next.Listen) {
		if p.AutoPort != nil && *p.AutoPort {
			return ErrAutoPortListen
		}
		if p.AutoSNI != nil && *p.AutoSNI {
			return ErrAutoSNIListen
		}
		next.AutoPort, next.AutoSni = 0, 0
	}
	return nil
}

// patchTemplate applies the patch's template fields to config, the inbound's template so far.
// A whole template sent back with hidden values keeps the saved ones; p's hidden schema fields
// and a site of the node's own are filled in on the way.
func (s *Inbounds) patchTemplate(ctx context.Context, prev db.Inbound, config string, p *InboundPatch) (string, error) {
	if p.Config != nil {
		cfg := *p.Config
		if strings.Contains(cfg, proto.Hidden) {
			cfg = proto.Restore(cfg, prev.Config)
		}
		config = cfg
	}
	restoreHiddenFields(prev, p)
	if err := s.ownSiteDest(ctx, prev, p); err != nil {
		return "", err
	}
	config, err := editTemplate(config, *p)
	if err != nil {
		return "", err
	}
	// Checked on the row this attempt read, so a retry compares with what is saved then. A
	// template that does not parse is the checks' to refuse; a saved one that does not has
	// no clients to keep.
	if p.KeepClient {
		nt, perr := proto.Parse(config)
		pt, _ := proto.Parse(prev.Config)
		if perr == nil && clientTarget(nt) != clientTarget(pt) {
			return "", ErrClientEndpoint
		}
	}
	return config, nil
}

// restoreHiddenFields gives the schema fields sent back hidden their saved values.
func restoreHiddenFields(prev db.Inbound, p *InboundPatch) {
	if p.SchemaFields == nil || !hasHiddenValue(p.SchemaFields) {
		return
	}
	if tpl, err := proto.Parse(prev.Config); err == nil {
		if curFields := proto.SchemaFieldsOf(tpl); curFields != nil {
			cloned := cloneStringMap(p.SchemaFields)
			mergeHiddenFields(cloned, curFields)
			p.SchemaFields = cloned
		}
	}
}

// ownSiteDest turns a REALITY site that is one of the node's own names into the node's own
// site on loopback (ownSite), asked for by that name unless the patch names another.
func (s *Inbounds) ownSiteDest(ctx context.Context, prev db.Inbound, p *InboundPatch) error {
	if p.Dest == nil {
		return nil
	}
	node, err := s.node(ctx, prev.NodeID)
	if err != nil {
		return err
	}
	target, name, own, err := s.ownSite(ctx, node, *p.Dest)
	if err != nil {
		return err
	}
	if own {
		p.Dest = &target
		if p.ServerName == nil || strings.TrimSpace(*p.ServerName) == "" {
			p.ServerName = &name
		}
	}
	return nil
}

// patchCert applies the patch's own TLS certificate to next, which only expert mode takes.
func (s *Inbounds) patchCert(node db.Node, prev db.Inbound, next *db.Inbound, p InboundPatch) error {
	if p.ClearCert {
		next.CertPem, next.KeyPem = "", ""
		return nil
	}
	if p.CertPEM == nil && p.KeyPEM == nil {
		return nil
	}
	if node.Mode != NodeModeExpert {
		return &proto.Error{Code: "config_expert_only", Field: "cert_pem"}
	}
	cp, kp := prev.CertPem, prev.KeyPem
	if p.CertPEM != nil {
		cp = *p.CertPEM
	}
	if p.KeyPEM != nil {
		kp = *p.KeyPEM
	}
	cp, kp, err := validateInboundCert(cp, kp, s.now())
	if err != nil {
		return err
	}
	next.CertPem, next.KeyPem = cp, kp
	return nil
}

// checkPatched runs the changed inbound through the checks that reach the node: a new
// template in full, the saved one on a new port or with a new certificate. listens: the
// inbound is going to listen anew, so its port is checked on network against the others.
func (s *Inbounds) checkPatched(ctx context.Context, node db.Node, prev db.Inbound, next *db.Inbound, p InboundPatch) (listens bool, network string, err error) {
	template := p.EditsTemplate()
	// The port is checked where the inbound is going to listen: after a move, a new
	// template (its network may change) or when it comes back on.
	listens = next.Enabled != 0 && (template || next.Port != prev.Port || prev.Enabled == 0 || p.CertPEM != nil || p.KeyPEM != nil || p.ClearCert)
	network = InboundNetwork(*next)
	switch {
	case template:
		t, normalizedConfig, err := s.checkTemplateWithCert(ctx, node, next.Config, next.Port, next.CertPem, next.KeyPem)
		if err != nil {
			return false, "", err
		}
		next.Config = normalizedConfig
		network = t.Network()
	case listens && s.dry != nil:
		// The template stays; the node still tries it on the new port or with the new cert.
		if err := s.tryOnNodeCert(ctx, node, next.Config, next.Port, next.CertPem, next.KeyPem); err != nil {
			return false, "", err
		}
	}
	return listens, network, nil
}

// lockUnchanged takes the default host's lock, if the patch writes it, and refuses a row
// changed since prev was read (errStale).
func lockUnchanged(ctx context.Context, q *db.Queries, prev db.Inbound, host *defaultHost) error {
	if host != nil {
		if err := host.lock(ctx, q); err != nil {
			return err
		}
	}
	cur, err := q.GetInbound(ctx, prev.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrUnknownInbound
	}
	if err != nil {
		return err
	}
	if cur != prev {
		return errStale
	}
	return nil
}

// checkPatchRefs checks what the patch takes from other rows: a name no sibling shows under,
// the pool and the exit.
func (s *Inbounds) checkPatchRefs(ctx context.Context, q *db.Queries, prev, next db.Inbound, p InboundPatch) error {
	if p.DisplayName != nil {
		// Names are per node: other nodes' links get their own flag prefix.
		siblings, err := q.ListNodeInbounds(ctx, prev.NodeID)
		if err != nil {
			return err
		}
		for _, e := range siblings {
			if e.ID != prev.ID && strings.EqualFold(ProxyName(e), ProxyName(next)) {
				return &NameInUseError{Owner: e.Name}
			}
		}
	}
	if p.PoolID != nil && next.PoolID.Valid {
		if _, err := q.GetTrafficPool(ctx, next.PoolID.Int64); errors.Is(err, sql.ErrNoRows) {
			return ErrUnknownPool
		} else if err != nil {
			return err
		}
	}
	// The exit's chain is checked, and its relay made, before the inbound changes.
	if p.Outbound != nil && next.ExitNodeID.Valid {
		return UseExit(ctx, q, prev.NodeID, next.ExitNodeID.Int64, s.now(), s.host)
	}
	return nil
}

// writePatch writes the checked patch: the node's columns, then what clients get.
func (s *Inbounds) writePatch(ctx context.Context, q *db.Queries, prev, next db.Inbound, p InboundPatch, client bool) error {
	id := prev.ID
	if p.PoolID != nil {
		if err := q.SetInboundPool(ctx, db.SetInboundPoolParams{PoolID: next.PoolID, ID: id}); err != nil {
			return err
		}
	}
	if p.Tags != nil {
		tags, err := EncodeTags(*p.Tags)
		if err != nil {
			return err
		}
		if err := q.SetInboundTags(ctx, db.SetInboundTagsParams{Tags: tags, ID: id}); err != nil {
			return err
		}
	}
	if p.InAuto != nil {
		if err := q.SetInboundNoAuto(ctx, db.SetInboundNoAutoParams{NoAuto: Flag(!*p.InAuto), ID: id}); err != nil {
			return err
		}
	}
	if err := writePatchPlace(ctx, q, prev, next, p); err != nil {
		return err
	}
	return s.writePatchForClients(ctx, q, next, p, client)
}

// writePatchPlace writes the inbound's way out, its address and its automatic moves.
func writePatchPlace(ctx context.Context, q *db.Queries, prev, next db.Inbound, p InboundPatch) error {
	id := prev.ID
	if p.Outbound != nil {
		if err := q.SetInboundExit(ctx, db.SetInboundExitParams{ExitNodeID: next.ExitNodeID, Outbound: next.Outbound, ID: id}); err != nil {
			return err
		}
	}
	if next.Listen != prev.Listen {
		if err := q.SetInboundListen(ctx, db.SetInboundListenParams{Listen: next.Listen, ID: id}); err != nil {
			return err
		}
	}
	if next.AutoPort != prev.AutoPort || next.AutoSni != prev.AutoSni {
		if err := q.SetInboundAuto(ctx, db.SetInboundAutoParams{AutoPort: next.AutoPort, AutoSni: next.AutoSni, ID: id}); err != nil {
			return err
		}
	}
	return nil
}

// writePatchForClients writes what clients get, if the patch changes it (client), with the
// default host that follows the template, and the own certificate.
func (s *Inbounds) writePatchForClients(ctx context.Context, q *db.Queries, next db.Inbound, p InboundPatch, client bool) error {
	id := next.ID
	if client {
		row, err := q.UpdateInbound(ctx, db.UpdateInboundParams{Port: next.Port, Enabled: next.Enabled, Config: next.Config, DisplayName: next.DisplayName,
			UpdatedAt: s.now().Unix(), ID: id})
		if err != nil {
			return err
		}
		// The default host is the template's: it changes with it (hosts.go).
		if err := syncDefaultHost(ctx, q, row); err != nil {
			return err
		}
		if p.defaultHost != nil {
			if err := p.defaultHost.write(ctx, q, id); err != nil {
				return err
			}
		}
	}
	if p.ClearCert || p.CertPEM != nil || p.KeyPEM != nil {
		if _, err := q.SetInboundCert(ctx, db.SetInboundCertParams{CertPem: next.CertPem, KeyPem: next.KeyPem, UpdatedAt: s.now().Unix(), ID: id}); err != nil {
			return err
		}
	}
	return nil
}

// templateEdit is a form field applied to a template.
type templateEdit struct {
	field string
	apply func(proto.Template) error
}

func hasHiddenValue(v any) bool {
	switch x := v.(type) {
	case string:
		return x == proto.Hidden
	case map[string]any:
		for _, val := range x {
			if hasHiddenValue(val) {
				return true
			}
		}
	case []any:
		for _, val := range x {
			if hasHiddenValue(val) {
				return true
			}
		}
	}
	return false
}

func cloneStringMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = cloneAny(v)
	}
	return out
}

func cloneAny(v any) any {
	switch x := v.(type) {
	case map[string]any:
		return cloneStringMap(x)
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = cloneAny(val)
		}
		return out
	default:
		return v
	}
}

func mergeHiddenFields(dst, src map[string]any) {
	for k, v := range dst {
		switch x := v.(type) {
		case string:
			if x == proto.Hidden {
				if sv, ok := src[k]; ok {
					dst[k] = sv
				}
			}
		case map[string]any:
			if sm, ok := src[k].(map[string]any); ok {
				mergeHiddenFields(x, sm)
			}
		}
	}
}

// editTemplate applies the patch's form fields to a template; a field the template does
// not take is an *EditError.
func editTemplate(config string, p InboundPatch) (string, error) {
	for _, e := range templateEdits(p) {
		t, err := proto.Parse(config)
		if err == nil {
			err = e.apply(t)
		}
		var pe *proto.Error
		if errors.As(err, &pe) {
			return "", &EditError{Field: e.field, Err: pe}
		}
		if err != nil {
			return "", err
		}
		config = proto.Marshal(t)
	}
	return config, nil
}

// templateEdits are the patch's form fields, in the order they are applied.
func templateEdits(p InboundPatch) []templateEdit {
	var edits []templateEdit
	if p.SchemaFields != nil {
		edits = append(edits, templateEdit{"fields", func(t proto.Template) error { return proto.ApplySchemaFields(t, p.SchemaFields, false) }})
	}
	if p.ClearFormats {
		// The expert marker follows in checkTemplateWithCert, once nothing expert is left.
		edits = append(edits, templateEdit{"client_formats", func(t proto.Template) error { return proto.SetClientFormats(t, nil) }})
	} else if p.ClientFormats != nil {
		edits = append(edits, templateEdit{"client_formats", func(t proto.Template) error { return proto.SetClientFormats(t, p.ClientFormats) }})
	}
	if p.Dest != nil {
		sni := ""
		if p.ServerName != nil {
			sni = strings.TrimSpace(*p.ServerName)
		}
		edits = append(edits, templateEdit{"dest", func(t proto.Template) error { return presets.SetDest(t, strings.TrimSpace(*p.Dest), sni) }})
	}
	if p.Fingerprint != nil {
		edits = append(edits, templateEdit{"fingerprint", func(t proto.Template) error {
			if !proto.UsesFingerprint(t) {
				return &proto.Error{Code: "fingerprint_no_tls", Field: "mikan.client.fingerprint"}
			}
			return proto.SetFingerprint(t, strings.TrimSpace(*p.Fingerprint))
		}})
	}
	if p.Obfs != nil {
		edits = append(edits, templateEdit{"obfs", func(t proto.Template) error { return proto.SetObfs(t, *p.Obfs, secure.Token(24)) }})
	}
	if p.SNI443 != nil {
		edits = append(edits, templateEdit{"sni443", func(t proto.Template) error { return proto.SetSNI443(t, *p.SNI443) }})
	}
	if p.XHTTP != nil {
		edits = append(edits, templateEdit{"xhttp", func(t proto.Template) error { return proto.SetXHTTP(t, *p.XHTTP) }})
	}
	if c := p.Client; c != nil {
		edits = append(edits, templateEdit{"client", func(t proto.Template) error {
			if err := proto.SetClientEndpoint(t, strings.TrimSpace(c.Server), c.Port, strings.TrimSpace(c.SNI), strings.TrimSpace(c.Host)); err != nil {
				return err
			}
			if c.CDN != nil && strings.TrimSpace(c.Server) == "" {
				// The apps connect to the CDN's domain: without it they would go to the node.
				return &proto.Error{Code: "cdn_server_needed", Field: "mikan.client.server"}
			}
			return proto.SetCDN(t, c.CDN)
		}})
	}
	return edits
}

// CheckTemplate parses and checks a template for an inbound of node on port: mikan's
// rules first, then mihomo's own parser on the node, so a broken template never replaces
// a working listener. A node that cannot be reached does not stop it: the node checks
// again when it applies the template.
func (s *Inbounds) CheckTemplate(ctx context.Context, node db.Node, config, port string) (proto.Template, error) {
	t, _, err := s.checkTemplateWithCert(ctx, node, config, port, "", "")
	return t, err
}

func (s *Inbounds) checkTemplateWithCert(ctx context.Context, node db.Node, config, port, certPEM, keyPEM string) (proto.Template, string, error) {
	t, err := proto.Parse(config)
	if err != nil {
		return nil, "", err
	}
	selfSteal, err := SelfStealPort(ctx, s.st.Q, node)
	if err != nil {
		return nil, "", err
	}
	isExpert := node.Mode == NodeModeExpert
	extra, formats := proto.HasExtraKeys(t), t.Ext().ClientFormats != nil
	switch {
	case !isExpert && extra:
		return nil, "", &proto.Error{Code: "config_expert_only", Field: "config"}
	case !isExpert && formats:
		return nil, "", &proto.Error{Code: "config_expert_only", Field: "mikan.client_formats"}
	case extra || formats:
		proto.SetExpert(t, true)
		config = proto.Marshal(t)
	case t.Ext().Expert:
		// The marker goes with what only expert mode takes: a template that holds none of it
		// any more (cleared, or of a node that left expert mode) is saved without it.
		proto.SetExpert(t, false)
		config = proto.Marshal(t)
	}
	if err := proto.Validate(t, proto.Options{SelfStealPort: selfSteal, AllowExtraKeys: isExpert}); err != nil {
		return nil, "", err
	}
	// Checked here, not in proto.Validate: nodes keep applying templates saved before.
	if fp := t.Ext().Client.Fingerprint; fp != "" && !proto.ValidFingerprint(fp) {
		return nil, "", &proto.Error{Code: "config_fingerprint", Field: "mikan.client.fingerprint", Detail: fp}
	}
	// mihomo's ws client ignores reality-opts and Xray has no REALITY over WebSocket: the
	// client would do plain TLS to the masking site.
	if t["ws-path"] != nil && t["reality-config"] != nil {
		return nil, "", &proto.Error{Code: "config_ws_reality", Field: "ws-path"}
	}
	if err := s.checkDestResolves(ctx, t); err != nil {
		return nil, "", err
	}
	if err := s.dryRunCert(ctx, node, t, port, selfSteal, certPEM, keyPEM); err != nil {
		return nil, "", err
	}
	return t, config, nil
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

// checkDestResolves refuses a REALITY target, or ShadowQUIC's site of disguise, whose name
// leads to this host or its network: proto.Validate reads the text, and every DNS name
// looks public. The node dials the target for every probe of the port, past the rules that
// fence its users in, so such a name would publish an internal service to the internet.
// Both families are looked at, and a name the panel cannot look up is refused as well: one
// that resolves only where the node is (an internal zone, the cloud's metadata name) is
// exactly what must not pass. The node checks again when it dials (Citrus public-dest, from
// v1.0.0-beta.4).
func (s *Inbounds) checkDestResolves(ctx context.Context, t proto.Template) error {
	if s.resolve == nil {
		return nil
	}
	dest, _ := presets.Dest(t)
	if err := s.checkResolves(ctx, dest, "reality-config.dest", "reality_dest_private"); err != nil {
		return err
	}
	if up, ok := t["jls-upstream"].(map[string]any); ok {
		addr, _ := up["addr"].(string)
		return s.checkResolves(ctx, addr, "jls-upstream.addr", "jls_upstream_private")
	}
	return nil
}

// checkResolves is checkDestResolves for one host:port; private is the code of a refusal.
func (s *Inbounds) checkResolves(ctx context.Context, hostPort, field, private string) error {
	host, _, err := net.SplitHostPort(hostPort)
	if err != nil || host == "" {
		return nil
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return nil // a literal address: proto.Validate has judged it
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	addrs, err := s.resolve(ctx, host)
	if err != nil || len(addrs) == 0 {
		return &proto.Error{Code: "dest_unresolved", Field: field, Detail: host}
	}
	for _, a := range addrs {
		if !netaddr.IsPublic(a) {
			return &proto.Error{Code: private, Field: field, Detail: host}
		}
	}
	return nil
}

// tryOnNode runs a saved template through the node's mihomo on another port.
func (s *Inbounds) tryOnNode(ctx context.Context, node db.Node, config, port string) error {
	return s.tryOnNodeCert(ctx, node, config, port, "", "")
}

func (s *Inbounds) tryOnNodeCert(ctx context.Context, node db.Node, config, port, certPEM, keyPEM string) error {
	t, err := proto.Parse(config)
	if err != nil {
		return err
	}
	selfSteal, err := SelfStealPort(ctx, s.st.Q, node)
	if err != nil {
		return err
	}
	return s.dryRunCert(ctx, node, t, port, selfSteal, certPEM, keyPEM)
}

func (s *Inbounds) dryRun(ctx context.Context, node db.Node, t proto.Template, port string, selfSteal int) error {
	return s.dryRunCert(ctx, node, t, port, selfSteal, "", "")
}

func (s *Inbounds) dryRunCert(ctx context.Context, node db.Node, t proto.Template, port string, selfSteal int, certPEM, keyPEM string) error {
	if s.dry == nil {
		return nil
	}
	err := s.dry.Validate(ctx, node.ID, nodeapi.ValidateRequest{
		Inbound:       nodeapi.Inbound{Name: "validate", Port: port, Config: t.JSON(), TLSCertPEM: certPEM, TLSKeyPEM: keyPEM},
		SelfStealPort: selfSteal,
	})
	if errors.Is(err, nodeapi.ErrUnavailable) {
		return nil
	}
	return err
}

func validateInboundCert(certPEM, keyPEM string, now time.Time) (string, string, error) {
	certPEM = strings.TrimSpace(certPEM)
	keyPEM = strings.TrimSpace(keyPEM)
	if certPEM == "" && keyPEM == "" {
		return "", "", nil
	}
	if certPEM == "" {
		return "", "", &proto.Error{Code: tlscert.ErrCertPEM.Error(), Field: "cert_pem"}
	}
	if keyPEM == "" {
		return "", "", &proto.Error{Code: tlscert.ErrKeyPEM.Error(), Field: "key_pem"}
	}
	if _, err := tlscert.ParseCustom([]byte(certPEM), []byte(keyPEM), now); err != nil {
		field := "cert_pem"
		if errors.Is(err, tlscert.ErrKeyPEM) || errors.Is(err, tlscert.ErrKeyMismatch) || errors.Is(err, tlscert.ErrKeyWeak) {
			field = "key_pem"
		}
		return "", "", &proto.Error{Code: err.Error(), Field: field}
	}
	return certPEM, keyPEM, nil
}

// ownSite says whether dest, a REALITY site as the admin gave it, is one of the node's own
// names (on the panel's own node the panel's domain and the subscriptions' domain, on a
// remote one its domain, on any port), and gives what it stands for: the node's own site on
// loopback (SelfStealDest), asked for by that name. "My own domain" typed as a site means
// the site this server shows. Taken as written, the name leads to the server's own address:
// on 443 that is the node itself, whose certificate is for another name ("the certificate
// does not suit the name"), and behind the shared 443 it is the very inbound that asks,
// without end.
func (s *Inbounds) ownSite(ctx context.Context, node db.Node, dest string) (target, name string, own bool, err error) {
	host, _, splitErr := net.SplitHostPort(strings.TrimSpace(dest))
	if splitErr != nil || host == "" {
		return "", "", false, nil
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	names, err := s.ownNames(ctx, node)
	if err != nil || !slices.Contains(names, host) {
		return "", "", false, err
	}
	port, err := SelfStealPort(ctx, s.st.Q, node)
	if err != nil || port == 0 {
		return "", "", false, err
	}
	return SelfStealDest(port), host, true, nil
}

// ownNames are the names node shows its own site under, lowercase: the panel's domain and
// the subscriptions' domain on the panel's own node, the node's domain on a remote one that
// serves its own site (OwnName).
func (s *Inbounds) ownNames(ctx context.Context, node db.Node) ([]string, error) {
	if node.Address != "" {
		if name := OwnName(node); name != "" {
			return []string{name}, nil
		}
		return nil, nil
	}
	set := settings.New(s.st.Q)
	var out []string
	for _, key := range []string{settings.KeyDomain, settings.KeySubDomain} {
		n, err := set.String(ctx, key)
		if err != nil {
			return nil, err
		}
		if n = strings.ToLower(strings.TrimSuffix(n, ".")); n != "" {
			out = append(out, n)
		}
	}
	return out, nil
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

// node loads the node an inbound belongs to; 0 is the panel's own node.
func (s *Inbounds) node(ctx context.Context, id int64) (db.Node, error) {
	if id == 0 {
		id = 1
	}
	n, err := s.st.Q.GetNode(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return n, ErrUnknownNode
	}
	return n, err
}

// MaxHopPorts is the widest Hysteria2 hopping range a new port may be. Since Citrus
// v1.0.0-beta.4 one QUIC server takes the whole range, but every port of it is still a socket
// and a goroutine that reads it: 1000 ports are about 1000 of each and 5-8 MiB. A node not yet
// updated to that core runs a QUIC server of its own on every port, five goroutines and about
// 120 KB each, so 20000-30000 held over a gigabyte of its memory. A hundred ports is enough to
// hop; a wider range saved before keeps working (ParsePort).
const MaxHopPorts = 1000

// HopPorts is how many ports spec takes: 1 for a port, every port of a range, 0 when spec
// is neither.
func HopPorts(spec string) int {
	lo, hi, ok := ParsePort(spec)
	if !ok {
		return 0
	}
	return hi - lo + 1
}

// checkNewPort accepts a port, or a hopping range of at most MaxHopPorts, for an inbound
// made, copied or given another port.
func checkNewPort(spec string) error {
	switch n := HopPorts(spec); {
	case n == 0:
		return ErrBadPort
	case n > MaxHopPorts:
		return ErrPortRangeWide
	}
	return nil
}

// ParseListen reads the address an inbound listens on: "" (or 0.0.0.0, ::) for every
// address, else one IPv4 or IPv6 address, e.g. 127.0.0.1 behind nginx on the same server.
func ParseListen(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	a, err := netip.ParseAddr(s)
	if err != nil || a.Zone() != "" || a.IsMulticast() {
		return "", ErrBadListen
	}
	if a.IsUnspecified() {
		return "", nil
	}
	return a.Unmap().String(), nil
}

// ListenPinsPort: an inbound on an address of its own sits behind a TCP proxy (nginx
// stream, HAProxy) that forwards to its port, so the port must not move on its own. Two
// inbounds of a node still may not share a port number on different addresses: one rule
// for every check, and a bind on every address takes the port on all of them.
func ListenPinsPort(listen string) bool { return listen != "" }

// ListenPinsSNI: the same proxy may pick the backend by the site's name (nginx stream,
// HAProxy), and the panel cannot tell, so a new site would lose the inbound's clients.
func ListenPinsSNI(listen string) bool { return listen != "" }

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
