package nodesync

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"mikan/internal/frontpage"
	"mikan/internal/keyhash"
	"mikan/internal/nodeapi"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/warp"
	"mikan/internal/proto"
	"mikan/internal/sub/build"
	"mikan/internal/sub/mihomo"
)

// desiredPin builds the node's full state from snap and the database, with the pin of the
// certificate in it.
func (s *Syncer) desiredPin(ctx context.Context, snap *snapshot) (st nodeapi.DesiredState, pin string, err error) {
	n, err := s.m.st.Q.GetNode(ctx, s.id)
	if err != nil {
		return st, "", err
	}
	transit, err := s.desiredWays(ctx, n, snap.inbounds, &st)
	if err != nil {
		return st, "", err
	}
	endpoint, err := domain.EndpointName(ctx, s.m.set, n)
	if err != nil {
		return st, "", err
	}
	st.Inbounds = s.desiredInbounds(n, snap, st.SelfStealPort, endpoint)
	for _, sl := range snap.slots {
		st.Slots = append(st.Slots, nodeapi.Slot{Name: sl.Name, UUID: sl.Uuid, Secret: sl.Secret})
	}
	if st.TLS, pin, err = s.tls(); err != nil {
		return st, "", err
	}
	st.Torrent = snap.torrent.Block()
	st.Filters = nodeFilters(snap)
	if err := s.routing(ctx, n, snap, transit, &st); err != nil {
		return st, "", err
	}
	st.DNS = snap.exitDNS.State()
	st.Detail = snap.detail
	if err := s.desiredAccess(ctx, n, &st); err != nil {
		return st, "", err
	}
	s.frontPage(n, &st)
	if err := s.desiredRouter(ctx, n, endpoint, &st); err != nil {
		return st, "", err
	}
	if n.FairShare != 0 && n.ChannelMbps.Valid {
		st.Shaping = &nodeapi.Shaping{ChannelMbps: int(n.ChannelMbps.Int64)}
	}
	st.Epoch, st.Policies, _, st.PaymentAccess = s.policiesFrom(snap)
	if p := st.PaymentAccess; p != nil && !slices.ContainsFunc(st.Inbounds, func(in nodeapi.Inbound) bool { return in.Name == p.Inbound }) {
		st.PaymentAccess = nil
	}
	return st, pin, nil
}

// desiredWays fills the ways out of node n that st carries besides its inbounds: the
// cascade's relay and exits, WARP, the REALITY target on the node's own domain and the IP
// version of its egress. transit says whether the relay runs and takes the node's rules
// (node_relays.rules): the node's routing marks its transit rules then (routing).
func (s *Syncer) desiredWays(ctx context.Context, n db.Node, inbounds []db.Inbound, st *nodeapi.DesiredState) (transit bool, err error) {
	cas, err := domain.LoadCascadeWith(ctx, s.m.st.Q, inbounds)
	if err != nil {
		return false, err
	}
	var relay *db.NodeRelay
	if st.Relay, relay, st.Exits, err = s.cascade(ctx, n, inbounds, cas); err != nil {
		return false, err
	}
	if st.Warp, err = s.warp(ctx, n, inbounds, relay); err != nil {
		return false, err
	}
	// The REALITY target on the node's own domain: the panel's HTTPS next to its own node, a
	// remote node's own site on loopback (selfsteal.go).
	if st.SelfStealPort, st.SelfStealServe, err = s.selfSteal(ctx, n); err != nil {
		return false, err
	}
	st.EgressIPVersion = n.EgressIpVersion
	return relay != nil && relay.Rules != 0, nil
}

// desiredInbounds are the inbounds of snap node n runs, endpoint its name for the clients.
func (s *Syncer) desiredInbounds(n db.Node, snap *snapshot, selfStealPort int, endpoint string) []nodeapi.Inbound {
	out := []nodeapi.Inbound{}
	var bad []string
	for _, in := range snap.inbounds {
		// A disabled node keeps running but serves nothing.
		if in.NodeID != s.id || in.Enabled == 0 || n.Enabled == 0 {
			continue
		}
		// Saved configs were validated when they were saved, but what holds then may not
		// later: the panel's port moved (REALITY self-steal), or the rules got stricter. The
		// node refuses such a state as a whole, so the inbound stays out of it, and the
		// others, the new users and the policies still reach the node.
		t, err := proto.Parse(in.Config)
		if err == nil {
			err = proto.Validate(t, proto.Options{SelfStealPort: selfStealPort})
		}
		if err != nil {
			bad = append(bad, in.Name+": "+err.Error())
			continue
		}
		ni := nodeapi.Inbound{Name: in.Name, Listen: in.Listen, Port: in.Port, Config: t.JSON(), TLSCertPEM: in.CertPem, TLSKeyPEM: in.KeyPem,
			ServerNames: snap.addresses.serverNames(t, in, endpoint)}
		if in.PoolID.Valid {
			ni.Pool = strconv.FormatInt(in.PoolID.Int64, 10)
		}
		out = append(out, ni)
	}
	s.noteBadInbounds(bad)
	return out
}

// desiredAccess fills how node n is reached and what of its own it keeps: the redirect of
// plain HTTP, who may call its API, the panel's address for its hello and its own ports.
func (s *Syncer) desiredAccess(ctx context.Context, n db.Node, st *nodeapi.DesiredState) (err error) {
	st.HTTPRedirect = n.HttpRedirect != 0 && n.Address != ""
	st.APIAllow = s.apiAllow(ctx, n)
	if n.Address != "" {
		// Where the node says hello: the panel's address now, not the one in its join key.
		if ep, err := s.m.set.Endpoint(ctx); err == nil {
			st.PanelURL = ep.URL()
		}
	}
	st.OwnPorts, err = s.ownPorts(ctx, n)
	return err
}

// frontPage fills the front page of node n: what the inbounds on an HTTP transport give a
// stranger's request, and with the shared 443 what the node's own domain gives.
func (s *Syncer) frontPage(n db.Node, st *nodeapi.DesiredState) {
	st.FrontPage = n.FrontPage
	if n.FrontPage == frontpage.Custom {
		s.customFrontPage(st)
	}
	if st.FrontPage != "" {
		st.FrontSeed = s.m.frontSeed
	}
}

// customFrontPage fills the admin's own page, which goes whole. A node from before it knows
// only the built-in ones and would show nothing: it gets the built-in page of this
// installation.
func (s *Syncer) customFrontPage(st *nodeapi.DesiredState) {
	page := frontpage.Page(frontpage.Custom)
	version := s.version()
	switch {
	case page == nil:
		st.FrontPage = ""
	case nodeapi.VersionLacks(version, nodeapi.CustomPageSince):
		st.FrontPage = frontpage.Pick(s.m.frontSeed)
	default:
		st.FrontHTML = string(page)
		// The site's files go to a node that answers addresses with them; one from
		// before them shows the first page alone.
		if !nodeapi.VersionLacks(version, nodeapi.SiteFilesSince) {
			for _, f := range frontpage.Site() {
				st.FrontFiles = append(st.FrontFiles, nodeapi.FrontFile{Path: f.Path, Type: f.Type, Data: f.Data})
			}
			slices.SortFunc(st.FrontFiles, func(a, b nodeapi.FrontFile) int { return strings.Compare(a.Path, b.Path) })
		}
	}
}

// desiredRouter fills the SNI router of node n, when it has it on: by the names of st's
// inbounds, endpoint and the panel's own.
func (s *Syncer) desiredRouter(ctx context.Context, n db.Node, endpoint string, st *nodeapi.DesiredState) error {
	if n.SniRouter == 0 {
		return nil
	}
	own, err := s.ownNames(ctx)
	if err != nil {
		return err
	}
	st.Router = sniRouter(st.Inbounds, endpoint, st.FrontPage != "", own...)
	if st.Router != nil && n.SniByKey != 0 {
		st.Router.ByKey = true
	}
	return nil
}

func (s *Syncer) applyState(ctx context.Context) {
	s.syncState(ctx, false)
}

// A policy change can move users into or out of an egress or routing audience as well as
// change their quotas. Push the policies even when the route state did not change.
func (s *Syncer) applyPolicyChange(ctx context.Context) {
	if snap, err := s.m.snapshot(ctx, s.id); err == nil {
		key := audienceKey(nodeFilters(snap), s.routedAudience(snap))
		s.m.unpin(s.id)
		s.mu.Lock()
		changed := key != s.filterKey
		s.mu.Unlock()
		if changed && s.syncState(ctx, true) {
			return
		}
	}
	// A rejected routing update must not prevent policy changes on the listeners
	// that are already running.
	s.pushPolicies(ctx)
}

func (s *Syncer) syncState(ctx context.Context, forcePolicies bool) bool {
	snap, err := s.m.snapshot(ctx, s.id)
	if err != nil {
		s.log.Error("build node state", "err", err)
		return false
	}
	defer s.m.unpin(s.id)
	st, pin, err := s.desiredPin(ctx, snap)
	if err != nil {
		s.log.Error("build node state", "err", err)
		return false
	}
	s.pushGeo(ctx, st.Geo)
	key := stateKey(st)
	now := s.m.now()
	s.mu.Lock()
	running := key == s.stateKey
	// A node that refused this very state is not asked again at once: the pause grows
	// while it keeps refusing, and a different state is tried straight away.
	paused := key == s.failedKey && s.retry.waiting(now)
	// The state the node runs goes again for the listeners it could not start, not while
	// the node refuses it: it runs the state all the same, and the policies go on.
	again := running && s.relisten.due(now) && !paused
	s.mu.Unlock()
	if running && !again {
		s.sendPolicies(ctx, st.Epoch, st.Policies, forcePolicies || s.policiesStale(now))
		return true
	}
	if paused {
		return false
	}
	return s.sendState(ctx, key, st, pin, now)
}

// sendState sends st, of key, to the node as the next revision; false when it was not taken.
func (s *Syncer) sendState(ctx context.Context, key uint64, st nodeapi.DesiredState, pin string, now time.Time) bool {
	rev, err := s.nextRevision(ctx)
	if err != nil {
		s.log.Error("revision", "err", err)
		return false
	}
	st.Revision = rev
	res, err := s.node.Apply(ctx, st)
	if err != nil {
		s.mu.Lock()
		s.failedKey = key
		log := s.retry.fail(now, err)
		s.mu.Unlock()
		if log {
			s.log.Warn("apply node state", "err", err)
		}
		return false
	}
	if err := s.saveRevision(ctx, rev); err != nil {
		s.log.Error("revision", "err", err)
	}
	s.took(key, st, res, now)
	s.log.Info("node state applied", "revision", rev, "recreated", res.Recreated)
	// The node serves this certificate now: links may follow it (drop the pin for a public
	// one, or pin a self-signed one again).
	if old := s.served.Swap(&pin); old == nil || *old != pin {
		s.m.tlsGen.Add(1)
	}
	return true
}

// took records that the node runs st (of key) as res says, and the listeners of it that did
// not start, to try them again (relisten).
func (s *Syncer) took(key uint64, st nodeapi.DesiredState, res nodeapi.ApplyResult, now time.Time) {
	ports := make(map[string]string, len(st.Inbounds)+1)
	for _, in := range st.Inbounds {
		ports[in.Name] = in.Port
	}
	if st.Relay != nil {
		ports[nodeapi.RelayListener] = st.Relay.Port
	}
	down := downListeners(res.Listeners)
	s.mu.Lock()
	fresh := key != s.stateKey // not the state the node ran: what it refused of it is news
	s.stateKey = key
	s.filterKey = audienceKey(st.Filters, routedSlots(st.RoutingRules))
	s.policyKey = nodeapi.PolicyShape(st.Policies)
	s.lastPush = now
	s.lastApplied = res
	s.ports = ports
	s.failedKey = 0
	recovered := s.retry.ok()
	relog := false
	if down != nil {
		relog = s.relisten.fail(now, down)
	} else {
		s.relisten.ok()
	}
	s.mu.Unlock()
	if recovered {
		s.log.Info("node answers again")
	}
	// The same failure at every try is said once, and every ten minutes while it lasts; a
	// listener the node refused by its config, once for each state that has it.
	s.logListeners(res.Listeners, relog, fresh)
}

// logListeners says in the log which listeners of ls did not start: every one when relog,
// else those the node refused by their config in a state that is news to it (fresh).
func (s *Syncer) logListeners(ls []nodeapi.ListenerStatus, relog, fresh bool) {
	for _, l := range ls {
		if !l.OK && (relog || fresh && l.Code == nodeapi.ListenerRejected) {
			s.log.Error("listener failed", "name", l.Name, "err", l.Error)
		}
	}
}

// noteBadInbounds logs the inbounds left out of the node's state when that set changes,
// not at every tick.
func (s *Syncer) noteBadInbounds(bad []string) {
	sort.Strings(bad)
	now := strings.Join(bad, "\n")
	s.mu.Lock()
	changed := now != s.badInbounds
	s.badInbounds = now
	s.mu.Unlock()
	if changed {
		for _, b := range bad {
			s.log.Error("inbound left out of the node's state", "inbound", b)
		}
	}
}

// nextRevision is the revision the next Apply carries; saveRevision keeps it once the node
// took the state, so attempts that fail do not each cost a write.
func (s *Syncer) nextRevision(ctx context.Context) (int64, error) {
	raw, err := s.m.st.Q.GetNodeState(ctx, stateKeyOf("revision", s.id))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	rev, _ := strconv.ParseInt(raw, 10, 64)
	return rev + 1, nil
}

func (s *Syncer) saveRevision(ctx context.Context, rev int64) error {
	return s.m.st.Q.SetNodeState(ctx, db.SetNodeStateParams{Key: stateKeyOf("revision", s.id), Value: strconv.FormatInt(rev, 10)})
}

// stateKey is what the node holds of st besides the policies: the whole state, the
// revision, the counters' epoch and the policies left out. It is written by reflection
// (keyhash), so a field added to the state is in the key without being named here (a list
// of the fields forgot some before).
func stateKey(st nodeapi.DesiredState) uint64 {
	st.Revision, st.Epoch, st.Policies = 0, "", nil
	return keyhash.Of(st)
}

// warp is the node's WARP outbound, nil when it has none or it is off. Inbounds set to
// WARP on a node without it simply leave directly. relay is the node's relay while it runs
// (cascade), nil otherwise.
func (s *Syncer) warp(ctx context.Context, n db.Node, inbounds []db.Inbound, relay *db.NodeRelay) (*nodeapi.Warp, error) {
	w, err := s.m.st.Q.GetNodeWarp(ctx, n.ID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && w.Enabled == 0 {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := &nodeapi.Warp{PrivateKey: w.PrivateKey, PeerPublicKey: w.PeerPublicKey, Endpoint: w.Endpoint, IPv4: w.Ipv4, IPv6: w.Ipv6,
		MTU: int(w.Mtu), Inbounds: []string{}}
	if r, err := base64.StdEncoding.DecodeString(w.Reserved); err == nil && len(r) == 3 {
		out.Reserved = r
	}
	var routes []string
	_ = json.Unmarshal([]byte(w.Routes), &routes)
	rs, _ := warp.ParseRoutes(routes)
	out.Domains, out.CIDRs = rs.Domains, rs.CIDRs
	for _, in := range inbounds {
		if in.NodeID == n.ID && in.Enabled != 0 && in.Outbound == "warp" && !in.ExitNodeID.Valid {
			out.Inbounds = append(out.Inbounds, in.Name)
		}
	}
	// Traffic other nodes relay through this one may leave by WARP too.
	if relay != nil && relay.Outbound == "warp" && !relay.ExitNodeID.Valid {
		out.Inbounds = append(out.Inbounds, nodeapi.RelayListener)
	}
	return out, nil
}

// cascade is the node's part in cascades: its relay listener when other nodes leave
// through it now (cas), with the relay's row (relayOf), and the other nodes it sends inbounds
// (and its own relay) to. Keys and relays are made by the API when an exit is chosen; a
// missing one leaves that exit out, and the inbounds behind it fail instead of going direct.
// A key of a node that no longer leaves through this one stays in the database, out of the
// listener.
func (s *Syncer) cascade(ctx context.Context, n db.Node, inbounds []db.Inbound, cas *domain.Cascade) (*nodeapi.Relay, *db.NodeRelay, []nodeapi.Exit, error) {
	if n.Enabled == 0 {
		return nil, nil, nil, nil
	}
	relay, own, err := s.relayOf(ctx, n, cas)
	if err != nil {
		return nil, nil, nil, err
	}
	// Which listeners go to which exit, in the order exits first appear.
	routes := map[int64][]string{}
	var order []int64
	add := func(exit int64, name string) {
		if _, ok := routes[exit]; !ok {
			order = append(order, exit)
		}
		routes[exit] = append(routes[exit], name)
	}
	for _, in := range inbounds {
		if in.NodeID == n.ID && in.Enabled != 0 && in.ExitNodeID.Valid {
			add(in.ExitNodeID.Int64, in.Name)
		}
	}
	if own != nil && own.ExitNodeID.Valid {
		add(own.ExitNodeID.Int64, nodeapi.RelayListener)
	}
	var exits []nodeapi.Exit
	for _, id := range order {
		e, err := s.exitTo(ctx, n, id)
		if err != nil {
			s.log.Warn("cascade exit", "exit", id, "err", err)
			// Still name the exit, with no way to reach it: the inbounds fail, not leak.
			e = nodeapi.Exit{Name: nodeapi.ExitName(id), Proxy: unreachableExit(id)}
		}
		e.Inbounds = routes[id]
		exits = append(exits, e)
	}
	return relay, own, exits, nil
}

// relayOf is node n's relay listener while other nodes leave through it now (cas), with the
// relay's row; both nil while it does not run.
func (s *Syncer) relayOf(ctx context.Context, n db.Node, cas *domain.Cascade) (*nodeapi.Relay, *db.NodeRelay, error) {
	q := s.m.st.Q
	own, err := q.GetNodeRelay(ctx, n.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	users, err := q.ListRelayUsers(ctx, n.ID)
	if err != nil {
		return nil, nil, err
	}
	if users = cas.RelaySources(n.ID, users); len(users) == 0 {
		return nil, nil, nil
	}
	t, err := proto.Parse(own.Config)
	if err != nil {
		return nil, nil, err
	}
	relay := &nodeapi.Relay{Port: own.Port, Config: t.JSON()}
	for _, u := range users {
		relay.Users = append(relay.Users, nodeapi.Slot{Name: domain.RelayUserName(u.SrcNodeID), UUID: u.Uuid})
	}
	return relay, &own, nil
}

// exitTo is the outbound from node src to node id's relay, over the IP version of their link
// (domain.ExitTransport): an IPv6 address the exit no longer has is an error, which leaves
// the exit unreachable until the admin or the exit puts it right.
func (s *Syncer) exitTo(ctx context.Context, src db.Node, id int64) (nodeapi.Exit, error) {
	q := s.m.st.Q
	x, err := q.GetNode(ctx, id)
	if err != nil {
		return nodeapi.Exit{}, err
	}
	if x.Enabled == 0 {
		return nodeapi.Exit{}, errors.New("exit node is off")
	}
	r, err := q.GetNodeRelay(ctx, id)
	if err != nil {
		return nodeapi.Exit{}, err
	}
	link, err := q.GetRelayLink(ctx, db.GetRelayLinkParams{ExitNodeID: id, SrcNodeID: src.ID})
	if err != nil {
		return nodeapi.Exit{}, err
	}
	host, err := domain.RelayHost(ctx, s.m.set, x)
	if err != nil {
		return nodeapi.Exit{}, err
	}
	port, err := strconv.Atoi(r.Port)
	if err != nil || host == "" {
		return nodeapi.Exit{}, errors.New("exit node has no address")
	}
	way, err := domain.ExitTransport(link.IpVersion, host, s.m.nodeIPv6(ctx, src), s.m.nodeIPv6(ctx, x))
	if err != nil {
		return nodeapi.Exit{}, err
	}
	t, err := proto.Parse(r.Config)
	if err != nil {
		return nodeapi.Exit{}, err
	}
	p, err := build.Proxy(t, build.Input{Name: nodeapi.ExitName(id), Host: way.Host, Port: port, Keys: proto.Slot{Name: domain.RelayUserName(src.ID), UUID: link.Uuid},
		Options: build.Options{IPVersion: way.IPVersion}})
	if err != nil {
		return nodeapi.Exit{}, err
	}
	// Node to node is Citrus on both ends: the key exchange is post-quantum, said here
	// rather than left to the core's default (mihomo's was the other way).
	if p.TLS != nil && p.TLS.Reality != nil {
		p.TLS.Reality.MLKEM = true
	}
	raw, _ := json.Marshal(mihomo.Proxy(p))
	return nodeapi.Exit{Name: nodeapi.ExitName(id), Proxy: raw}, nil
}

// unreachableExit is a VLESS outbound to nowhere (TEST-NET-1, port 9): it keeps an
// exit's rules in place while the exit itself is not usable.
func unreachableExit(id int64) json.RawMessage {
	raw, _ := json.Marshal(map[string]any{"name": nodeapi.ExitName(id), "type": "vless", "server": "192.0.2.1", "port": 9,
		"uuid": "00000000-0000-4000-8000-000000000000", "udp": true})
	return raw
}

// RoutesByKey says whether a node that reported version v tells REALITY inbounds that share a
// name apart by key.
func RoutesByKey(v string) bool { return nodeapi.VersionHas(v, nodeapi.ByKeySince) }

// mayRouteByKey says whether the panel may put REALITY inbounds that share a name behind the
// router of a node that reported version v, as the node's setting asks: not on a node known to
// be older than nodeapi.ByKeySince, which ignores the setting and hands the name to one inbound
// alone. A node that has not reported yet (right after the panel starts) is left to its setting.
func mayRouteByKey(v string) bool { return !nodeapi.VersionLacks(v, nodeapi.ByKeySince) }

// sniRouter is the node's SNI router for the inbounds marked for it: each by the names its
// clients ask for, the first REALITY one taking any other name (it passes a stranger on to
// its target, as on a port of its own). With front, the node's front page takes the node's
// names, nodeDomain and own (the panel's own node has the panel's), unless an inbound asks
// for one, and a ClientHello with no name only on a node with no name at all (frontStub).
// nil when no inbound is marked, and with only the page when an inbound of its own holds
// TCP 443.
//
// An inbound behind a CDN or another server (its clients are given that server's address)
// takes any other name instead, and a ClientHello with no name too: what connects to the
// node for it is the CDN, which asks for the name its own settings give the origin (the
// origin's host, the zone's apex, no name at all when the origin is an address), and that
// name is nothing the panel knows. A stranger with a name of his own gets what the inbound
// gives a request that is not its client's: the node's certificate and its front page.
func sniRouter(inbounds []nodeapi.Inbound, nodeDomain string, front bool, own ...string) *nodeapi.SNIRouter {
	r := &nodeapi.SNIRouter{}
	taken, busy, cdn := routeMarked(r, inbounds, nodeDomain)
	if front {
		r.Stub = frontStub(append([]string{nodeDomain}, own...), taken, cdn)
	}
	if len(r.Routes) == 0 && (len(r.Stub) == 0 || busy) {
		return nil
	}
	return r
}

// routeMarked puts the inbounds marked for the router r behind it, each by the names its
// clients ask for, the first REALITY one as the default; the first inbound behind a CDN or
// another server is the default over it. It says which names they take, whether an inbound
// outside the router holds TCP 443, and whether one is behind a CDN or another server.
func routeMarked(r *nodeapi.SNIRouter, inbounds []nodeapi.Inbound, nodeDomain string) (taken map[string]bool, busy, cdn bool) {
	taken = map[string]bool{}
	origin := "" // the first inbound behind a CDN or another server
	for _, in := range inbounds {
		t, err := proto.Parse(string(in.Config))
		if err != nil {
			continue
		}
		if !proto.SNI443(t) || !proto.CanSNI443(t) {
			busy = busy || in.Port == "443" && t.Network() != "udp"
			continue
		}
		names := proto.SNINames(t, nodeDomain)
		for _, n := range names {
			taken[strings.ToLower(strings.TrimSuffix(n, "."))] = true
		}
		r.Routes = append(r.Routes, nodeapi.SNIRoute{Inbound: in.Name, Names: names})
		if r.Default == "" && proto.Reality(t) {
			r.Default = in.Name
		}
		if origin == "" && !proto.Reality(t) && t.Ext().Client.Server != "" {
			origin = in.Name
		}
	}
	if origin != "" {
		r.Default = origin
	}
	return taken, busy, origin != ""
}
