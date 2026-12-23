package egresspolicy

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/egress"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

const (
	// nodeNamesEvery is how often the names of the nodes are resolved, and nodeNamesAgain how soon one
	// that gave no answer is.
	nodeNamesEvery = 10 * time.Minute
	nodeNamesAgain = time.Minute
	// lookupsTimeout bounds one round of them, which the policy waits for, and lookupsAtOnce how many go
	// side by side.
	lookupsTimeout = 5 * time.Second
	lookupsAtOnce  = 8
	// nodeAddrsSetting keeps where the names of the nodes led last (map[string][]netip.Addr): the policy's
	// file is gone after a boot, when DNS may be out as well.
	nodeAddrsSetting = "addon_egress_node_addrs"
)

// closer finds what is closed to every installation: the names and addresses of the panel and its nodes.
type closer struct {
	q      *db.Queries
	set    *settings.Settings
	lookup func(ctx context.Context, name string) ([]netip.Addr, error)
	now    func() time.Time
	nodes  map[string]answer // of the names of the nodes; nil until recall
	// kept is what nodeAddrsSetting has.
	kept map[string][]netip.Addr
}

// answer is where a name of a node leads.
type answer struct {
	addrs []netip.Addr
	next  time.Time // when to ask again
	err   error     // of the last time; addrs are then of the time before
}

// lookupRooted asks for the name as a whole, past the search domains of resolv.conf.
func lookupRooted(ctx context.Context, name string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", name+".")
}

func (c *closer) closed(ctx context.Context, f faults) (egress.Closed, error) {
	panel, err := c.panelHosts(ctx)
	if err != nil {
		return egress.Closed{}, err
	}
	nodes, err := c.nodeHosts(ctx)
	if err != nil {
		return egress.Closed{}, err
	}
	if err := c.recall(ctx, f); err != nil {
		return egress.Closed{}, err
	}
	var out egress.Closed
	var ofPanel, ofNodes []string
	out.Panel, ofPanel = split("the panel's name", panel, f)
	out.Nodes, ofNodes = split("the node's name", nodes, f)
	out.Addrs = slices.Concat(ofPanel, ofNodes, c.resolve(ctx, out.Nodes, f))
	slices.Sort(out.Addrs)
	out.Addrs = slices.Compact(out.Addrs)
	c.keep(ctx, f)
	return out, nil
}

// recall starts with the last answers the panel before this one got. Each name is asked for again at
// once. What does not read is left out and told of: DNS may have it all the same.
func (c *closer) recall(ctx context.Context, f faults) error {
	if c.nodes != nil {
		return nil
	}
	raw, found, err := c.set.Raw(ctx, nodeAddrsSetting)
	if err != nil {
		return fmt.Errorf("the last addresses of the nodes' names: %w", err)
	}
	if found {
		if err := json.Unmarshal([]byte(raw), &c.kept); err != nil {
			c.kept = nil
			f["the last addresses of the nodes' names"] = err.Error()
		}
	}
	c.nodes = make(map[string]answer, len(c.kept))
	for name, addrs := range c.kept {
		c.nodes[name] = answer{addrs: addrs}
	}
	return nil
}

// keep stores the answers for the panel after this one when they are not those kept. One that is not
// stored is tried again with the next policy.
func (c *closer) keep(ctx context.Context, f faults) {
	now := map[string][]netip.Addr{}
	for name, a := range c.nodes {
		if len(a.addrs) > 0 {
			now[name] = a.addrs
		}
	}
	if maps.EqualFunc(now, c.kept, slices.Equal) {
		return
	}
	if err := settings.Set(ctx, c.set, nodeAddrsSetting, now); err != nil {
		f["the last addresses of the nodes' names"] = "they are not stored, a panel that starts without DNS will not have them: " + err.Error()
		return
	}
	c.kept = now
}

// panelHosts are what the panel answers at and answered at before, the subscriptions' domain among them
// when another server has it.
func (c *closer) panelHosts(ctx context.Context) ([]string, error) {
	a, err := c.set.Address(ctx)
	if err != nil {
		return nil, fmt.Errorf("the panel's address: %w", err)
	}
	formers, err := c.set.Formers(ctx)
	if err != nil {
		return nil, fmt.Errorf("the panel's former names: %w", err)
	}
	hosts := slices.Concat(a.Names(), []string{a.SubDomain, a.PublicHost})
	for _, former := range formers {
		hosts = append(hosts, former.Name)
	}
	return hosts, nil
}

func (c *closer) nodeHosts(ctx context.Context) ([]string, error) {
	rows, err := c.q.ListNodeAddresses(ctx)
	if err != nil {
		return nil, fmt.Errorf("the nodes: %w", err)
	}
	var hosts []string
	for _, n := range rows {
		api := n.Address
		if host, _, err := net.SplitHostPort(api); err == nil {
			api = host
		}
		hosts = append(hosts, api, n.PublicHost, n.Domain, n.Ipv6Host, n.Ipv6Detected)
	}
	return hosts, nil
}

// split tells the names among hosts, normalized, from the addresses, each once and in order. What is
// neither closes nothing, as no list can have it.
func split(what string, hosts []string, f faults) (names, addrs []string) {
	for _, host := range hosts {
		host = strings.TrimSpace(host)
		if host == "" {
			continue
		}
		if a, err := netip.ParseAddr(host); err == nil {
			addrs = append(addrs, a.String())
			continue
		}
		name, err := manifest.NormalizeHost(host)
		if err != nil {
			f[what+" "+host] = err.Error()
			continue
		}
		names = append(names, name)
	}
	slices.Sort(names)
	return slices.Compact(names), addrs
}

// resolve gives the addresses the names of the nodes lead to and asks DNS for those whose time has come.
// A name that gives no answer keeps its last one, that of the panel before this one too: an outage of DNS
// opens no address that was closed.
func (c *closer) resolve(ctx context.Context, names []string, f faults) []string {
	answers := make([]answer, len(names))
	ctx, cancel := context.WithTimeout(ctx, lookupsTimeout)
	defer cancel()
	var group errgroup.Group
	group.SetLimit(lookupsAtOnce)
	for i, name := range names {
		had, known := c.nodes[name]
		if answers[i] = had; known && c.now().Before(had.next) {
			continue
		}
		group.Go(func() error {
			answers[i] = c.ask(ctx, name, had)
			return nil
		})
	}
	_ = group.Wait() // an answer has its own error
	c.nodes = make(map[string]answer, len(names))
	var addrs []string
	for i, name := range names {
		c.nodes[name] = answers[i]
		if err := answers[i].err; err != nil {
			f["the node's name "+name] = fmt.Sprintf("it does not resolve, its last %d addresses stay closed: %v", len(answers[i].addrs), err)
		}
		for _, a := range answers[i].addrs {
			addrs = append(addrs, a.String())
		}
	}
	return addrs
}

// ask has DNS answer for name, of which had is the last answer.
func (c *closer) ask(ctx context.Context, name string, had answer) answer {
	addrs, err := c.lookup(ctx, name)
	if err != nil {
		return answer{addrs: had.addrs, next: c.now().Add(nodeNamesAgain), err: err}
	}
	slices.SortFunc(addrs, netip.Addr.Compare) // DNS gives them in any order
	return answer{addrs: slices.Compact(addrs), next: c.now().Add(nodeNamesEvery)}
}
