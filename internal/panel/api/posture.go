package api

import (
	"slices"
	"strings"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/presets"
	"mikan/internal/panel/store/db"
	"mikan/internal/proto"
	"mikan/internal/scan"
	submodel "mikan/internal/sub/model"
)

// The security presets of Settings → Security: two ways the whole installation is set up,
// each a list of changes the admin reads before anything is written.
//
// "standard" is how the panel sets itself up: every protocol on a port of its own. "secure"
// is the least a server can show: one TCP port 443 a node, its protocols behind it told
// apart by the name a client asks for, every REALITY protocol with a name of its own or, on a
// node whose router tells them apart by key (router_by_key, which the preset turns on), with
// one of the panel's names it shares, the node's API closed to anyone but the panel and a
// front page everywhere. The names are the
// node's own: the panel's domain and the subscriptions' domain on the panel's node, a remote
// node's domain on its own site (domain.OwnName). The server then shows its own certificate
// and nobody else's. A stranger's site next to the server is taken only when the
// admin asks for it in the plan (neighbors). The clients split their TLS hello (fragment):
// a REALITY protocol on the panel's own name shows that name to whoever reads the hello. What
// a preset cannot do for the admin (no name left, a port another program holds) is a line of
// its own, never a silent skip.

const (
	postureStandard = "standard"
	postureSecure   = "secure"
	postureCustom   = "custom"
)

// PostureChange is one change of a preset.
type PostureChange struct {
	Node      int64             `json:"node" doc:"Нода; 0: сама панель"`
	NodeName  string            `json:"node_name,omitempty"`
	InboundID int64             `json:"inbound_id,omitempty"`
	Inbound   string            `json:"inbound,omitempty"`
	Code      string            `json:"code" enum:"panel_page,fragment,front_page,site,port,through_443,direct,router_on,router_by_key,router_off,api_lockdown,auto_off,disable,port_443_busy,port_443_panel,same_name,no_site,stranger_site,no_port,udp_ports,ssh_open" doc:"Что меняется; у строки manual: что остаётся сделать самому"`
	Params    map[string]string `json:"params,omitempty"`
	Manual    bool              `json:"manual" doc:"Пресет этого сделать не может: строка для админа"`
	Optional  bool              `json:"optional,omitempty" doc:"Изменение по желанию: применяется, только если админ его отметил"`
	Error     string            `json:"error,omitempty" doc:"После применения: почему не получилось"`
}

// postureNode is a node as a preset reads it.
type postureNode struct {
	node     db.Node
	inbounds []db.Inbound
	spare    []string      // free TCP ports for an inbound that leaves 443 to the router
	sites    []scan.Result // the sites next to the server, the best first
	scanned  bool          // sites were looked for: none left means none
	// byKey: the node's router can tell REALITY protocols that share a name apart by key,
	// so they may share the panel's names (domain.SNIClashes).
	byKey bool
	// endpoint is the name the node's TLS protocols answer without one of their own
	// (domain.EndpointName): the panel's on the panel's own node.
	endpoint string
	// own is the name a remote node shows its own site under and selfSteal the site's port on
	// loopback (domain.OwnName): the node's names, as posture.own and panelPort are the panel's
	// node's. None: nil and 0.
	own       []string
	selfSteal int
}

// posture is the installation as a preset reads it.
type posture struct {
	nodes     []postureNode
	own       []string // the panel's names that serve as a REALITY site on its own node
	panelPort int
	page      string // the panel's front page, "" none
	pagePick  string // the page for where there is none
	fragment  string // how the clients split the TLS hello by default (settings.KeyTLSFragment)
	// neighbors: a protocol the panel's own names do not cover may take a stranger's site
	// next to the server. Off, it stays as it is and the admin is told.
	neighbors bool
}

// standard is what turns the installation back to the panel's own setup.
func (p posture) standard() []PostureChange {
	var out []PostureChange
	for _, pn := range p.nodes {
		n := pn.node
		if n.Enabled == 0 {
			continue
		}
		for _, in := range pn.inbounds {
			t, err := proto.Parse(in.Config)
			if err != nil || in.Enabled == 0 || !proto.SNI443(t) {
				continue
			}
			out = append(out, PostureChange{Node: n.ID, NodeName: n.Name, InboundID: in.ID, Inbound: in.Name, Code: "direct", Params: map[string]string{"port": in.Port}})
		}
		if n.SniRouter != 0 {
			out = append(out, PostureChange{Node: n.ID, NodeName: n.Name, Code: "router_off"})
		}
	}
	return out
}

// secure is what makes the installation show the least.
func (p posture) secure() []PostureChange {
	var out []PostureChange
	page := p.page
	if page == "" {
		page = p.pagePick
		out = append(out, PostureChange{Code: "panel_page", Params: map[string]string{"page": page}})
	}
	// Into TLS records, sent at once: the way that costs the clients no time. One that splits
	// already, either way, is left as it is.
	if p.fragment == "" {
		out = append(out, PostureChange{Code: "fragment", Params: map[string]string{"mode": submodel.FragmentRecord}})
	}
	for _, pn := range p.nodes {
		if pn.node.Enabled == 0 {
			continue
		}
		out = append(out, p.secureNode(pn, page)...)
	}
	return out
}

// nodeChanges collects the changes of one node.
type nodeChanges struct {
	n   db.Node
	out []PostureChange
}

func (c *nodeChanges) add(ch PostureChange) {
	ch.Node, ch.NodeName = c.n.ID, c.n.Name
	c.out = append(c.out, ch)
}

// secureNode is what makes node pn show the least; page is the front page it gets.
func (p posture) secureNode(pn postureNode, page string) []PostureChange {
	n := pn.node
	nc := &nodeChanges{n: n}
	p.secureRouter(pn, nc)
	secureRest(pn, nc)
	if n.Address != "" && n.ApiLockdown == 0 {
		nc.add(PostureChange{Code: "api_lockdown"})
	}
	if n.FrontPage == "" {
		nc.add(PostureChange{Code: "front_page", Params: map[string]string{"page": page}})
	}
	// SSH among the ports the server answers on by itself is the admin's own way in: the
	// preset names it and leaves it.
	if slices.Contains(n.OwnPorts, 22) {
		nc.add(PostureChange{Code: "ssh_open", Manual: true})
	}
	return nc.out
}

// routableInbound is an inbound a node's router can take, with its template.
type routableInbound struct {
	in db.Inbound
	t  proto.Template
}

// routableInbounds are node pn's enabled inbounds its router can take; holder is one it
// cannot take that holds TCP 443.
func routableInbounds(pn postureNode) (routable []routableInbound, holder string) {
	for _, in := range pn.inbounds {
		t, err := proto.Parse(in.Config)
		if err != nil || in.Enabled == 0 {
			continue
		}
		if proto.CanSNI443(t) && !domain.ListenPinsPort(in.Listen) {
			routable = append(routable, routableInbound{in, t})
		} else if in.Port == "443" && t.Network() != "udp" {
			holder = in.Name
		}
	}
	return routable, holder
}

// secureRouter puts node pn's protocols behind its router on TCP 443, as many as can go.
func (p posture) secureRouter(pn postureNode, nc *nodeChanges) {
	routable, holder := routableInbounds(pn)
	switch {
	case pn.node.Address == "" && p.panelPort == 443 && len(routable) > 0:
		// The panel itself listens on 443 of this server: the node's router has no port.
		nc.add(PostureChange{Code: "port_443_panel", Manual: true})
	case holder != "":
		nc.add(PostureChange{Inbound: holder, Code: "port_443_busy", Manual: true})
	case len(routable) > 0:
		p.planRouter(pn, routable, nc)
	}
}

// planRouter plans the routable inbounds of node pn behind its router, and the router.
func (p posture) planRouter(pn postureNode, routable []routableInbound, nc *nodeChanges) {
	// The node's own names and the port of the site they stand for: the panel's on the
	// panel's node, a remote node's own site on another.
	own, selfSteal := pn.own, pn.selfSteal
	if pn.node.Address == "" && p.panelPort > 0 {
		own, selfSteal = p.own, p.panelPort
	}
	r := &routerPlan{pn: pn, nc: nc, routable: routable, own: own, selfSteal: selfSteal, neighbors: p.neighbors, spare: pn.spare,
		names: nameClaims{share: pn.byKey, taken: map[string]bool{}, plain: map[string]bool{}}}
	r.keep()
	r.pick()
	for i := range routable {
		r.place(i)
	}
	n := pn.node
	if r.behind > 0 && !r.blocked && n.SniRouter == 0 {
		nc.add(PostureChange{Code: "router_on"})
	}
	if r.behind > 0 && !r.blocked && r.names.share && n.SniByKey == 0 {
		nc.add(PostureChange{Code: "router_by_key"})
	}
}

// What a routable inbound's name does under the secure preset.
const (
	siteNeeds    = iota // no name it can keep
	siteKeeps           // its name stays
	siteStranger        // its name stays, and is somebody else's site
)

// nameClaims are the names a node's protocols keep or get. With the router telling REALITY
// protocols apart by key (share, router_by_key) they share names: a REALITY one is never in
// another's way, and one that is no REALITY one only of another such.
type nameClaims struct {
	share bool
	taken map[string]bool // the names protocols keep or get
	plain map[string]bool // of them, the names a protocol that is no REALITY one holds
}

func (c nameClaims) inWay(name string, reality bool) bool {
	switch {
	case !c.share:
		return c.taken[name]
	case reality:
		return false
	}
	return c.plain[name]
}

func (c nameClaims) hold(name string, reality bool) {
	c.taken[name] = true
	if !reality {
		c.plain[name] = true
	}
}

// routerPlan is the plan of one node's protocols behind its router.
type routerPlan struct {
	pn        postureNode
	nc        *nodeChanges
	routable  []routableInbound
	own       []string // the node's own names
	selfSteal int      // the port of the site they stand for
	neighbors bool     // a stranger's site next to the server may be taken (posture.neighbors)
	names     nameClaims
	state     []int          // by routable inbound: siteNeeds, siteKeeps or siteStranger
	picks     map[int]string // by routable inbound: a name of the node's own it gets
	spare     []string       // the free TCP ports left for inbounds that leave 443
	behind    int            // the inbounds that go behind the router
	blocked   bool           // an inbound that stays on 443 leaves the router no port
}

// keep decides the names that stay: an inbound keeps its site while no other has it and it is
// a site worth showing. One that keeps a stranger's site is noted apart: it moves to a name of
// the node's own while there is one free.
func (r *routerPlan) keep() {
	r.state = make([]int, len(r.routable))
	for i, e := range r.routable {
		names := lowerNames(proto.SNINames(e.t, r.pn.endpoint))
		reality := proto.Reality(e.t)
		ok, foreign := true, false
		if reality {
			dest, _ := presets.Dest(e.t)
			ok = len(names) > 0 && dest != presets.DefaultDest
		}
		for _, name := range names {
			ok = ok && !r.names.inWay(name, reality) && !(reality && scan.Weak(name))
			foreign = foreign || !slices.Contains(r.own, name)
		}
		if !ok {
			continue
		}
		for _, name := range names {
			r.names.hold(name, reality)
		}
		if r.state[i] = siteKeeps; reality && foreign {
			r.state[i] = siteStranger
		}
	}
}

// pick gives the node's own names nobody has yet: first to the protocols with no name to keep,
// then to those on a stranger's site, in the order of the list.
func (r *routerPlan) pick() {
	r.picks = map[int]string{}
	for _, want := range []int{siteNeeds, siteStranger} {
		for i, e := range r.routable {
			if r.state[i] != want || !proto.Reality(e.t) {
				continue
			}
			if name := r.freeOwnName(); name != "" {
				r.picks[i] = name
				r.names.hold(name, true)
			}
		}
	}
}

// freeOwnName is the first of the node's own names nobody has; when they ran out and the
// protocols share names, the first that no other kind holds. "": none.
func (r *routerPlan) freeOwnName() string {
	for _, name := range r.own {
		if !r.names.taken[name] {
			return name
		}
	}
	if !r.names.share {
		return ""
	}
	for _, name := range r.own {
		if !r.names.plain[name] {
			return name
		}
	}
	return ""
}

// place plans routable inbound i behind the router: its site, a port off 443 and the way
// through 443.
func (r *routerPlan) place(i int) {
	e := r.routable[i]
	c := PostureChange{InboundID: e.in.ID, Inbound: e.in.Name}
	if !r.placeSite(i, c) {
		return
	}
	if e.in.Port == "443" {
		if len(r.spare) == 0 {
			r.stays(e, c, "no_port", nil)
			return
		}
		m := c
		m.Code, m.Params = "port", map[string]string{"from": e.in.Port, "to": r.spare[0]}
		r.spare = r.spare[1:]
		r.nc.add(m)
	}
	if !proto.SNI443(e.t) {
		m := c
		m.Code, m.Params = "through_443", map[string]string{"port": e.in.Port}
		r.nc.add(m)
	}
	r.behind++
}

// placeSite plans the site of routable inbound i: the node's own name picked for it, a line
// for a stranger's site it keeps, or a site for one with no name to keep. false: the inbound
// stays as it is.
func (r *routerPlan) placeSite(i int, c PostureChange) bool {
	e := r.routable[i]
	names := lowerNames(proto.SNINames(e.t, r.pn.endpoint))
	from := strings.Join(names, ", ")
	if name, ok := r.picks[i]; ok {
		s := c
		s.Code, s.Params = "site", map[string]string{"from": from, "dest": domain.SelfStealDest(r.selfSteal), "sni": name}
		r.nc.add(s)
		return true
	}
	switch {
	case r.state[i] == siteStranger && len(r.own) > 0:
		// It keeps somebody else's site only because the node's own names ran out: said, so
		// the admin can add one more.
		m := c
		m.Code, m.Params, m.Manual = "stranger_site", map[string]string{"sni": from}, true
		r.nc.add(m)
	case r.state[i] == siteNeeds:
		return r.placeNeighborSite(e, c, from)
	}
	return true
}

// placeNeighborSite plans a site for inbound e, with no name of the node's own left for it:
// a stranger's site next to the server is the admin's call (neighbors), and without it the
// protocol stays where it is. from are its names now. false: it stays as it is.
func (r *routerPlan) placeNeighborSite(e routableInbound, c PostureChange, from string) bool {
	if !proto.Reality(e.t) {
		r.stays(e, c, "same_name", map[string]string{"name": from})
		return false
	}
	if !r.neighbors {
		r.stays(e, c, "no_site", map[string]string{"from": from})
		return false
	}
	dest, sni := "", ""
	for _, site := range r.pn.sites {
		if name := strings.ToLower(site.SNI); dest == "" && site.OK && name != "" && !scan.Weak(name) && !r.names.taken[name] {
			dest, sni = site.Dest, name
		}
	}
	if dest == "" && r.pn.scanned {
		r.stays(e, c, "no_site", map[string]string{"from": from})
		return false
	}
	s := c
	s.Code, s.Params = "site", map[string]string{"from": from}
	if dest != "" {
		s.Params["dest"], s.Params["sni"] = dest, sni
		r.names.taken[sni] = true
	}
	r.nc.add(s)
	return true
}

// stays leaves inbound e as it is, with a line for the admin; on port 443 it leaves the router
// no port.
func (r *routerPlan) stays(e routableInbound, c PostureChange, code string, params map[string]string) {
	c.Code, c.Params, c.Manual = code, params, true
	r.nc.add(c)
	r.blocked = r.blocked || e.in.Port == "443"
}

// secureRest is what cannot go behind 443. A protocol with no handshake to read keeps a TCP
// port that answers nothing: turning it off is offered and is the admin's call, since its
// clients lose it. The ones over UDP are named: no TCP scan finds them, and nothing puts them
// behind a TCP port.
func secureRest(pn postureNode, nc *nodeChanges) {
	var udp []string
	for _, in := range pn.inbounds {
		t, err := proto.Parse(in.Config)
		if err != nil || in.Enabled == 0 {
			continue
		}
		// The automatic moves are off: a port the panel picks by itself is a new port
		// outside, and a site it picks by itself may be a stranger's again.
		if in.AutoPort != 0 || in.AutoSni != 0 {
			nc.add(PostureChange{InboundID: in.ID, Inbound: in.Name, Code: "auto_off"})
		}
		switch {
		case proto.Silent(t):
			nc.add(PostureChange{InboundID: in.ID, Inbound: in.Name, Code: "disable", Optional: true, Params: map[string]string{"port": in.Port, "type": t.Type()}})
		case t.Network() == "udp":
			udp = append(udp, in.Name)
		}
	}
	if len(udp) > 0 {
		nc.add(PostureChange{Code: "udp_ports", Manual: true, Params: map[string]string{"inbounds": strings.Join(udp, ", ")}})
	}
}

func lowerNames(names []string) []string {
	out := make([]string, 0, len(names))
	for _, n := range names {
		if n = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(n), ".")); n != "" {
			out = append(out, n)
		}
	}
	return out
}

// pending counts what a preset would change, the admin's own lines aside.
func pending(changes []PostureChange) int {
	n := 0
	for _, c := range changes {
		if !c.Manual && !c.Optional {
			n++
		}
	}
	return n
}

// current names the preset the installation is on: secure when that preset has nothing
// left to change, standard when nothing is behind a shared 443, custom between the two.
func (p posture) current() (name string, secure, standard int) {
	secure, standard = pending(p.secure()), len(p.standard())
	switch {
	case secure == 0:
		return postureSecure, secure, standard
	case standard == 0:
		return postureStandard, secure, standard
	}
	return postureCustom, secure, standard
}
