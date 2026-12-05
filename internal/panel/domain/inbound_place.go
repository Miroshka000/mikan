package domain

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"mikan/internal/panel/presets"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/proto"
)

// Where a new inbound goes on its node: behind the node's SNI router on 443 or on a port of
// its own, the REALITY site it shows when the admin names none, and how its traffic leaves.

// ErrSNI443Port: an inbound behind the SNI router was given port 443, which the router holds.
// Behind it an inbound listens on a port of its own on loopback and the router hands its
// clients over; on 443 both would want the port ("address already in use").
var ErrSNI443Port = errors.New("sni443_port_443")

// routerPort is the port the SNI router holds on the node's server.
const routerPort = "443"

// ByKeyLookup says whether a node's router may tell REALITY inbounds that share a name apart by
// key, by the version the node reported (nodesync.Manager.MayRouteByKey): false for a node
// known to be older than that, which ignores the setting.
type ByKeyLookup func(node int64) bool

// of is l's answer for node; a nil l leaves every node to its setting.
func (l ByKeyLookup) of(node int64) bool {
	return l == nil || l(node)
}

// routesByKey says whether node's router tells REALITY inbounds that share a name apart by key:
// the node's setting, on a node whose version has it (ByKeyLookup).
func (s *Inbounds) routesByKey(node db.Node) bool {
	return node.SniRouter != 0 && node.SniByKey != 0 && s.byKey.of(node.ID)
}

// baseConfig is the template of a new inbound before its place and site: a preset's with
// fresh keys on the stock site, a schema type's from its fields, or the admin's own.
func baseConfig(in NewInbound, info presets.Info, fromSchema bool) (string, error) {
	switch {
	case fromSchema:
		tpl, err := proto.BuildFromSchema(in.Type, in.Fields, true)
		if err != nil {
			return "", err
		}
		return proto.Marshal(tpl), nil
	case info.ID != presets.Custom:
		return presets.NewConfig(info.ID, "")
	}
	return in.Config, nil
}

// placeBehindRouter marks the template for the SNI router or takes the mark off, as the
// inbound goes behind it or not (behindRouter; an admin's own template that is marked already
// stays so unless the admin says no), and says which, and whether the panel put it there by
// itself (auto: the admin named neither the router nor a port, keepNamesApart may take it
// back). A template the router cannot take is the admin's refusal to read (an *EditError of
// sni443); one that does not parse is left for the checks to refuse.
func placeBehindRouter(node db.Node, in NewInbound, config string) (_ string, routed, auto bool, _ error) {
	t, err := proto.Parse(config)
	if err != nil {
		return config, false, false, nil
	}
	marked := proto.SNI443(t)
	want := behindRouter(node, in, t) || in.SNI443 == nil && marked
	auto = want && !marked && in.SNI443 == nil && strings.TrimSpace(in.Port) == ""
	if want == marked {
		return config, want, auto, nil
	}
	config, err = editTemplate(config, InboundPatch{SNI443: &want})
	return config, want && err == nil, auto && err == nil, err
}

// keepNamesApart takes a new inbound the panel put behind node's router by itself (config) back
// to a port of its own when an inbound there asks for one of its names already and the router
// cannot tell the two apart (SNIClashes): the router hands a name to one inbound alone, and the
// other's clients would land on it. So it was before the router took inbounds by itself. Its
// REALITY site, when the panel picks it (site), is picked again off the router, where the node's
// own site is in nobody's way. batch are the inbounds being made along with it, not written
// yet; ignore are the ones about to go.
func (s *Inbounds) keepNamesApart(ctx context.Context, node db.Node, in NewInbound, config string, site bool, batch []preparedInbound, ignore map[int64]bool) (string, bool, error) {
	rows, err := s.st.Q.ListNodeInbounds(ctx, node.ID)
	if err != nil {
		return "", false, err
	}
	const newID = -1 // below zero, apart from the rows' ids, as the batch's are
	others := make([]db.Inbound, 0, len(rows)+len(batch)+1)
	for _, r := range rows {
		if !ignore[r.ID] {
			others = append(others, r)
		}
	}
	for i, p := range batch {
		others = append(others, db.Inbound{ID: newID - 1 - int64(i), Name: p.base, Enabled: 1, Config: p.config})
	}
	others = append(others, db.Inbound{ID: newID, Enabled: 1, Config: config})
	name, err := EndpointName(ctx, settings.New(s.st.Q), node)
	if err != nil {
		return "", false, err
	}
	if _, clash := SNIClashes(others, name, s.routesByKey(node))[newID]; !clash {
		return config, true, nil
	}
	off := false
	if config, err = editTemplate(config, InboundPatch{SNI443: &off}); err != nil {
		return "", false, err
	}
	if site {
		config, err = s.withSite(ctx, node, config, in, false)
	}
	return config, false, err
}

// behindRouter says whether a new inbound goes behind the node's SNI router on 443: as the
// admin says (NewInbound.SNI443), else by itself on a node whose router is on, when its
// protocol can go there (proto.CanSNI443) and the admin names no port. Port 443 named there is
// the router's, so the inbound goes behind it, but on a node in manual or expert mode the panel
// does not decide that for the admin: the inbound stays off the router, and the router's hold
// on 443 (NodePorts) refuses the port. Any other port named is where the admin wants clients to
// reach the inbound, as before the router took inbounds by itself.
func behindRouter(node db.Node, in NewInbound, t proto.Template) bool {
	if in.SNI443 != nil {
		return *in.SNI443
	}
	if node.SniRouter == 0 || !proto.CanSNI443(t) {
		return false
	}
	switch strings.TrimSpace(in.Port) {
	case "":
		return true
	case routerPort:
		return node.Mode != NodeModeManual && node.Mode != NodeModeExpert
	}
	return false
}

// newPort is the port of a new inbound: the admin's, else the preset's or the type's own, or
// one free on the node (defaultPortExcluding). Behind the router it is never 443: an inbound
// the panel put there by itself moves to a free internal port (internalPort), one the admin
// put there on 443 is ErrSNI443Port.
func (s *Inbounds) newPort(ctx context.Context, node db.Node, in NewInbound, routed bool, defPort, defNet string, reserved []PortSpec, ignore map[int64]bool) (string, error) {
	port := strings.TrimSpace(in.Port)
	if routed && port == routerPort {
		if in.SNI443 != nil {
			return "", ErrSNI443Port
		}
		return s.internalPort(ctx, node, "", reserved, ignore)
	}
	switch {
	case port != "" || defPort == "":
		return port, nil
	case routed:
		return s.internalPort(ctx, node, defPort, reserved, ignore)
	}
	return s.defaultPortExcluding(ctx, node, defPort, defNet, reserved, ignore)
}

// internalPort is the port an inbound behind the router listens on, on loopback, for the
// router to hand its clients over: def while it is free and not 443, else the first free one
// of the spare range, which the firewall need not open. With none free def stays, and the
// usual check names what holds it.
func (s *Inbounds) internalPort(ctx context.Context, node db.Node, def string, reserved []PortSpec, ignore map[int64]bool) (string, error) {
	m, err := NodePorts(ctx, s.st.Q, node)
	if err != nil {
		return "", err
	}
	m = m.WithoutInbounds(ignore).WithHost(s.host.of(node.ID))
	for _, r := range reserved {
		m.Reserve(r.Port, r.Network)
	}
	if lo, hi, ok := ParsePort(def); ok && lo == hi && def != routerPort && m.Free(lo, "tcp") {
		return def, nil
	}
	if spare := m.SparePorts("tcp", 1); len(spare) > 0 {
		return spare[0], nil
	}
	return def, nil
}

// withSite points a new REALITY inbound at its site: the admin's (Dest, with ServerName for
// an address), the node's own site when Dest names the node's own domain, else, with none
// named and none in the schema's fields, siteFor's. Other protocols pass as they are.
func (s *Inbounds) withSite(ctx context.Context, node db.Node, config string, in NewInbound, routed bool) (string, error) {
	t, err := proto.Parse(config)
	if err != nil || !proto.Reality(t) {
		return config, nil
	}
	dest, sni := strings.TrimSpace(in.Dest), strings.TrimSpace(in.ServerName)
	if dest == "" {
		if cur, _ := presets.Dest(t); cur != "" && !strings.EqualFold(cur, presets.DefaultDest) {
			return config, nil
		}
		var ok bool
		if dest, sni, ok, err = s.siteFor(ctx, node, routed); err != nil || !ok {
			return config, err
		}
	} else if target, name, own, err := s.ownSite(ctx, node, dest); err != nil {
		return "", err
	} else if own {
		dest, sni = target, name
	}
	return editTemplate(config, InboundPatch{Dest: &dest, ServerName: &sni})
}

// siteFor is the site a new REALITY inbound of node shows when the admin names none, found at
// once and never by a scan the admin would wait for:
//
//  1. the node's own site under its own name (self-steal; the panel on the panel's node),
//     unless the inbound goes behind the router (routed) where another inbound asks for that
//     name and the router does not tell REALITY inbounds apart by key;
//  2. with the router telling them apart by key, the site the node's protocols show already
//     (RelayTarget): the node then shows one site;
//  3. none (ok false): the preset's stock site, which the tuner moves off.
func (s *Inbounds) siteFor(ctx context.Context, node db.Node, routed bool) (dest, sni string, ok bool, err error) {
	ins, err := s.st.Q.ListNodeInbounds(ctx, node.ID)
	if err != nil {
		return "", "", false, err
	}
	port, err := SelfStealPort(ctx, s.st.Q, node)
	if err != nil {
		return "", "", false, err
	}
	names, err := s.ownNames(ctx, node)
	if err != nil {
		return "", "", false, err
	}
	endpoint, err := EndpointName(ctx, settings.New(s.st.Q), node)
	if err != nil {
		return "", "", false, err
	}
	byKey := s.routesByKey(node)
	for _, name := range names {
		if port > 0 && (byKey || !routed || !routedName(ins, endpoint, name)) {
			return SelfStealDest(port), name, true, nil
		}
	}
	// A site on loopback the node no longer shows (the port moved) is no site to take.
	if dest, sni, ok := RelayTarget(ins); byKey && ok && (!onServer(dest) || onPort(dest, port)) {
		return dest, sni, true, nil
	}
	return "", "", false, nil
}

// leaveOwnSite points a REALITY template copied to node away from its original node's own
// site: that site is its node's alone, under its node's name, and the nodes' sites tend to
// share a port number, so the copy would show the other node's name on node's own site. It
// takes node's own site instead, or siteFor's other pick, else the stock site.
func (s *Inbounds) leaveOwnSite(ctx context.Context, node db.Node, t proto.Template) error {
	if dest, _ := presets.Dest(t); !onServer(dest) {
		return nil
	}
	site, name, ok, err := s.siteFor(ctx, node, proto.SNI443(t))
	if err != nil {
		return err
	}
	if !ok {
		site, name = presets.DefaultDest, ""
	}
	return presets.SetDest(t, site, name)
}

// routedName says whether an enabled inbound behind the router asks for name.
func routedName(ins []db.Inbound, nodeDomain, name string) bool {
	for _, in := range ins {
		t, err := proto.Parse(in.Config)
		if err != nil || in.Enabled == 0 || !proto.SNI443(t) || !proto.CanSNI443(t) {
			continue
		}
		if slices.ContainsFunc(proto.SNINames(t, nodeDomain), func(n string) bool { return strings.EqualFold(strings.TrimSuffix(n, "."), name) }) {
			return true
		}
	}
	return false
}

// writeExit sends a new inbound's traffic out as the admin asked, on the caller's
// transaction: through the node's WARP, or through another node, whose chain is checked and
// which gets its relay and a key for this node (UseExit). Straight out is how it was made.
func (s *Inbounds) writeExit(ctx context.Context, q *db.Queries, row db.Inbound, p preparedInbound) (db.Inbound, error) {
	exit := sql.NullInt64{}
	switch p.outbound {
	case "", "direct":
		return row, nil
	case "node":
		if p.exitNodeID == 0 {
			return db.Inbound{}, ErrNotFound
		}
		if err := UseExit(ctx, q, row.NodeID, p.exitNodeID, s.now(), s.host); err != nil {
			return db.Inbound{}, err
		}
		exit = sql.NullInt64{Int64: p.exitNodeID, Valid: true}
	}
	outbound := p.outbound
	if exit.Valid {
		outbound = "direct"
	}
	if err := q.SetInboundExit(ctx, db.SetInboundExitParams{ExitNodeID: exit, Outbound: outbound, ID: row.ID}); err != nil {
		return db.Inbound{}, err
	}
	return q.GetInbound(ctx, row.ID)
}

// sni443Port is the port of an inbound an edit puts behind the router (next, from prev):
// never 443, which the router holds. One the edit puts behind it on 443 moves to a free
// internal port by itself; 443 named in the edit, or a port pinned by an address of its own
// (ListenPinsPort), is ErrSNI443Port. One that was so before the edit is left as it is.
func (s *Inbounds) sni443Port(ctx context.Context, prev, next db.Inbound, p InboundPatch) (string, error) {
	if next.Port != routerPort || !routedTCP(next) {
		return next.Port, nil
	}
	named := p.Port != nil && *p.Port != prev.Port
	turnedOn := !routedTCP(prev)
	switch {
	case named || turnedOn && (p.Port != nil || ListenPinsPort(next.Listen)):
		return "", ErrSNI443Port
	case !turnedOn:
		return next.Port, nil
	}
	node, err := s.node(ctx, next.NodeID)
	if err != nil {
		return "", err
	}
	return s.internalPort(ctx, node, "", nil, map[int64]bool{prev.ID: true})
}

// routedTCP says whether the inbound is behind the router: marked for it, over TCP.
func routedTCP(in db.Inbound) bool {
	t, err := proto.Parse(in.Config)
	return err == nil && proto.SNI443(t) && t.Network() == "tcp"
}
