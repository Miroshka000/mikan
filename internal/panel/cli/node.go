package cli

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"mikan/internal/nodetls"
	"mikan/internal/panel/audit"
	"mikan/internal/panel/config"
	"mikan/internal/panel/dnscheck"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/subsrc"
	"mikan/internal/release"
)

// nodeCmd manages the panel's nodes from the server shell. Join keys go to stdout alone,
// so a script can pass them to the node's installer; they are shown once. version is the
// panel's: the node's install command takes the installer of that release.
func nodeCmd(ctx context.Context, st *store.Store, dataDir, version string, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("node needs list, add, key or set\n\n" + usage)
	}
	switch args[0] {
	case "list":
		return listNodes(ctx, st, stdout)
	case "add":
		return addNode(ctx, st, dataDir, version, args, stdout, stderr)
	case "key":
		return rekeyNode(ctx, st, dataDir, args, stdout, stderr)
	case "set":
		return updateNode(ctx, st, args, stderr)
	default:
		return fmt.Errorf("unknown node subcommand %q\n\n%s", args[0], usage)
	}
}

func listNodes(ctx context.Context, st *store.Store, stdout io.Writer) error {
	nodes, err := st.Q.ListNodes(ctx)
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tNAME\tMODE\tAPI ADDRESS\tCLIENTS CONNECT TO\tENABLED")
	for _, n := range nodes {
		addr, host := n.Address, domain.NodeHost(n)
		if addr == "" {
			addr, host = "local", "the panel's address"
		}
		on := "yes"
		if n.Enabled == 0 {
			on = "no"
		}
		mode := n.Mode
		if mode == "" {
			mode = domain.NodeModeAuto
		}
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\n", n.ID, n.Name, mode, addr, host, on)
	}
	return tw.Flush()
}

// addNode is node add --name NAME --host IP [--domain] [--api-port] [--mode]: the node's join
// key goes to stdout, and the command that installs the node with it to stderr.
func addNode(ctx context.Context, st *store.Store, dataDir, version string, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("node add", flag.ContinueOnError)
	name := fs.String("name", "", "name, the node's group in subscriptions, e.g. \"🇺🇸 USA\"")
	host := fs.String("host", "", "IP or host name of the node's server")
	dom := fs.String("domain", "", "the node's domain for Hysteria2/TUIC (optional)")
	port := fs.Int("api-port", 0, "port of the node's API (random by default)")
	mode := fs.String("mode", "", "node mode: auto, manual, or expert (panel default if omitted)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if strings.TrimSpace(*name) == "" || strings.TrimSpace(*host) == "" {
		return errors.New("--name and --host are required")
	}
	panel, err := panelCert(dataDir)
	if err != nil {
		return err
	}
	rules, err := nodeRules(ctx, st)
	if err != nil {
		return err
	}
	n, key, err := domain.AddNode(ctx, st, panel, domain.NodeInput{Name: *name, Host: *host, Domain: *dom, APIPort: *port, Mode: *mode, PanelURL: helloURL(ctx, st), Rules: rules}, time.Now())
	if err != nil {
		return nodeError(err)
	}
	journal(ctx, st, audit.Entry{Action: "cli.node_create", TargetType: "node", TargetID: strconv.FormatInt(n.ID, 10),
		Details: map[string]any{"name": n.Name, "address": n.Address}}, stderr)
	fmt.Fprintln(stdout, key)
	fmt.Fprintf(stderr, "Node %d %q added, its API is %s. On the node's server, as root, run this and paste the key above when it asks:\n  %s\n", n.ID, n.Name, n.Address, release.NodeJoinCommand(version))
	return nil
}

// rekeyNode is node key NODE: a new join key goes to stdout, and the node's old one stops
// working.
func rekeyNode(ctx context.Context, st *store.Store, dataDir string, args []string, stdout, stderr io.Writer) error {
	id, err := nodeID(args)
	if err != nil {
		return err
	}
	panel, err := panelCert(dataDir)
	if err != nil {
		return err
	}
	key, err := domain.RekeyNode(ctx, st, panel, id, helloURL(ctx, st), time.Now())
	switch {
	case errors.Is(err, domain.ErrUnknownNode):
		return fmt.Errorf("no node %d", id)
	case errors.Is(err, domain.ErrLocalNode):
		return errors.New("the panel's own node needs no key")
	case err != nil:
		return err
	}
	journal(ctx, st, audit.Entry{Action: "cli.node_rekey", TargetType: "node", TargetID: strconv.FormatInt(id, 10)}, stderr)
	fmt.Fprintln(stdout, key)
	fmt.Fprintln(stderr, "The node's old key no longer works.")
	return nil
}

// updateNode is node set NODE [--name] [--host] [--domain] [--enabled] [--mode]; the running
// panel applies the change.
func updateNode(ctx context.Context, st *store.Store, args []string, stderr io.Writer) error {
	id, err := nodeID(args)
	if err != nil {
		return err
	}
	n, err := st.Q.GetNode(ctx, id)
	if err != nil {
		return fmt.Errorf("no node %d", id)
	}
	// Only what the flags change is checked and written: the rules are the panel's own.
	patch, err := nodePatch(n, args)
	if err != nil {
		return err
	}
	if patch.Rules, err = nodeRules(ctx, st); err != nil {
		return err
	}
	formerDomain := n.Domain
	n, err = domain.UpdateNode(ctx, st, n.ID, patch, time.Now())
	if err != nil {
		return nodeError(err)
	}
	journal(ctx, st, audit.Entry{Action: "cli.node_update", TargetType: "node", TargetID: strconv.FormatInt(id, 10),
		Details: map[string]any{"name": n.Name, "enabled": n.Enabled != 0}}, stderr)
	fmt.Fprintf(stderr, "Node %d %q saved. The panel applies the changes within 30 seconds.\n", n.ID, n.Name)
	// The inbounds that show the node's own site follow its domain, or leave the site when
	// the domain is gone (domain.FollowNodeDomain), as from the admin panel.
	changed, err := newInbounds(st).FollowNodeDomain(ctx, n, formerDomain)
	for _, in := range changed {
		fmt.Fprintf(stderr, "Inbound %q follows the node's own site.\n", in.Name)
	}
	if err != nil {
		return fmt.Errorf("the node's own site did not follow its domain: %w", err)
	}
	return nil
}

// nodePatch is what the flags of node set (args[2:]) change of node n: a flag left out keeps
// n's own value.
func nodePatch(n db.Node, args []string) (domain.NodePatch, error) {
	fs := flag.NewFlagSet("node set", flag.ContinueOnError)
	name := fs.String("name", n.Name, "name, the node's group in subscriptions")
	host := fs.String("host", n.PublicHost, "IP or host name of the node's server")
	dom := fs.String("domain", n.Domain, "the node's domain")
	enabled := fs.Bool("enabled", n.Enabled != 0, "whether the node serves clients")
	mode := fs.String("mode", n.Mode, "node mode: auto, manual, or expert")
	if err := fs.Parse(args[2:]); err != nil {
		return domain.NodePatch{}, err
	}
	patch := domain.NodePatch{}
	if v := strings.TrimSpace(*name); v != n.Name {
		patch.Name = &v
	}
	if v := strings.TrimSpace(*host); v != n.PublicHost {
		patch.Host = &v
	}
	if v := strings.TrimSpace(*dom); v != n.Domain {
		patch.Domain = &v
	}
	if on := *enabled; on != (n.Enabled != 0) {
		patch.Enabled = &on
	}
	if v := strings.TrimSpace(*mode); v != "" && v != n.Mode {
		patch.Mode = &v
	}
	return patch, nil
}

// panelCert is the panel's client certificate, which its nodes pin; it is made on first use.
func panelCert(dataDir string) (nodetls.Pair, error) {
	return nodetls.LoadOrCreate(filepath.Join(dataDir, "tls", "nodes"), time.Now())
}

// helloURL is where the node's hello goes (nodetls.Key.PanelURL): the panel's address, ""
// while it cannot be read.
func helloURL(ctx context.Context, st *store.Store) string {
	ep, err := settings.New(st.Q).Endpoint(ctx)
	if err != nil {
		return ""
	}
	return ep.URL()
}

// nodeDNS checks a node's domain against public DNS, as the admin panel does; the tests
// put a fake resolver here.
var nodeDNS = dnscheck.New()

// nodeRules are what a node's name and domain are checked against: the same as in the
// admin panel, the subscription's groups and public DNS.
func nodeRules(ctx context.Context, st *store.Store) (domain.NodeRules, error) {
	g, err := subsrc.LoadGroups(ctx, settings.New(st.Q))
	if err != nil {
		return domain.NodeRules{}, err
	}
	return domain.NodeRules{Name: g.CheckName, DNS: nodeDNS}, nil
}

// nameText says in words what a node's name is refused for.
var nameText = map[string]string{
	"name_in_use":   "another node has this name",
	"name_is_group": "this is the name of a group in the subscription",
	"name_blank":    "the name is empty",
	"name_too_long": "the name is longer than 48 characters",
	"name_bad_char": "the name has a comma, a quote, a backslash or a control character",
	"name_reserved": "the name is one of Clash's own policies",
}

// errNoLocalNode is what a command that would act on the panel's own node, the default of
// --node, says on a panel installed without one (MIKAN_LOCAL_NODE=off).
var errNoLocalNode = fmt.Errorf("this panel is installed without a node of its own: name another node with --node (mikan admin node list), or add a node on this server with %s", config.AddLocalNodeCommand)

// cliNode is the node --node names; store.LocalNode, its default, is the panel's own node,
// which a panel installed alone has not.
func cliNode(ctx context.Context, st *store.Store, cfg config.Config, id int64) (db.Node, error) {
	if id == store.LocalNode && cfg.LocalNodeOff {
		return db.Node{}, errNoLocalNode
	}
	n, err := st.Q.GetNode(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return db.Node{}, fmt.Errorf("no node %d", id)
	}
	return n, err
}

// nodeError says in words what the rules of a node refused.
func nodeError(err error) error {
	var name *domain.NameError
	var dom *domain.DomainError
	var out []error
	switch {
	case errors.As(err, &name):
		text := nameText[name.Code]
		if text == "" {
			text = name.Code
		}
		return errors.New("--name: " + text)
	case errors.Is(err, domain.ErrUnknownNode):
		return errors.New("no such node")
	case errors.Is(err, domain.ErrLocalNode):
		return errors.New("the panel's own node has the panel's address: change it in the panel's settings")
	case errors.Is(err, domain.ErrChannelRequired):
		return errors.New("the fair share needs the width of the node's channel")
	case errors.Is(err, domain.ErrBadNodeMode):
		return errors.New("--mode: want auto, manual or expert")
	}
	if errors.Is(err, domain.ErrBadHost) {
		out = append(out, errors.New("--host: want an IP address or a host name like vpn.example.com"))
	}
	if errors.Is(err, domain.ErrBadDomain) {
		out = append(out, errors.New("--domain: want a host name like vpn.example.com"))
	}
	if errors.As(err, &dom) {
		out = append(out, errors.New(domainText(dom)))
	}
	if len(out) == 0 {
		return err
	}
	return errors.Join(out...)
}

// domainText says in words why a domain was refused.
func domainText(e *domain.DomainError) string {
	switch e.Code {
	case "domain_elsewhere":
		return fmt.Sprintf("--domain: %s does not lead to the node (%s)", e.Domain, e.Value)
	case "domain_not_found":
		return fmt.Sprintf("--domain: %s has no A or AAAA record in public DNS", e.Domain)
	case "server_ip_unknown":
		return "--domain: the node's address is not known, so the domain cannot be compared with it"
	}
	return fmt.Sprintf("--domain: %s could not be checked against public DNS: %v", e.Domain, e.Err)
}

func nodeID(args []string) (int64, error) {
	if len(args) < 2 {
		return 0, errors.New("name the node by its ID: mikan admin node list")
	}
	id, err := strconv.ParseInt(args[1], 10, 64)
	if err != nil || id < 1 {
		return 0, fmt.Errorf("bad node ID %q", args[1])
	}
	return id, nil
}
