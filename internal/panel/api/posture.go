package api

import (
	"slices"
	"strings"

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
	nodes []postureNode
	own   []string // the panel's names that serve as a REALITY site on its own node
	// addons is the addons' domain ("" none): a protocol of the panel's own node on it keeps
	// it, as a name of the panel's own, but none is given it (panelNames).
	addons    string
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
