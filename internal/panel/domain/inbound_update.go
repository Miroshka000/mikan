package domain

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"mikan/internal/panel/presets"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/store/db"
	"mikan/internal/proto"
)

// How an inbound changes (Inbounds.Update): the patch is applied to the row it was read as,
// checked, and written in one transaction while the row is still that one.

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
	saved, err := s.savePatched(ctx, node, prev, next, p, listens, network)
	if err != nil {
		return fail(err)
	}
	return prev, saved, nil
}

// savePatched writes next, the checked row, on one transaction while the inbound is still
// prev (lockUnchanged), tells the addons what changed, and returns the row as
// saved. listens and network are checkPatched's.
func (s *Inbounds) savePatched(ctx context.Context, node db.Node, prev, next db.Inbound, p InboundPatch, listens bool, network string) (db.Inbound, error) {
	client := p.ForClients()
	// The transaction may run again (Store.Tx): it reads next, the checked row, and keeps
	// what it wrote in saved, so a failed last read leaves the next run nothing to lose.
	var saved db.Inbound
	err := s.st.Tx(ctx, func(q *db.Queries) error {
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
		row, err := q.GetInbound(ctx, prev.ID)
		if err != nil {
			return err
		}
		saved = row
		return toldInbound(ctx, q, s.now(), prev, row)
	})
	if err == nil {
		s.hub.Kick()
	}
	return saved, err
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
		edits = append(edits, templateEdit{"client", func(t proto.Template) error { return applyClient(t, c) }})
	}
	return edits
}

// applyClient writes where clients connect (c) into t, and the CDN they reach the node
// through with it.
func applyClient(t proto.Template, c *ClientEndpoint) error {
	if err := proto.SetClientEndpoint(t, strings.TrimSpace(c.Server), c.Port, strings.TrimSpace(c.SNI), strings.TrimSpace(c.Host)); err != nil {
		return err
	}
	if c.CDN != nil && strings.TrimSpace(c.Server) == "" {
		// The apps connect to the CDN's domain: without it they would go to the node.
		return &proto.Error{Code: "cdn_server_needed", Field: "mikan.client.server"}
	}
	return proto.SetCDN(t, c.CDN)
}
