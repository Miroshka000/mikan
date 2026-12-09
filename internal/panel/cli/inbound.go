package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"mikan/internal/panel/audit"
	"mikan/internal/panel/config"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/presets"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/proto"
)

// inboundCmd lists, adds and moves inbounds from the server shell. The running panel pushes
// the change to the node on its next reconcile, within 30 seconds. --node is the panel's own
// node by default, which a panel installed alone (cfg.LocalNodeOff) has not.
func inboundCmd(ctx context.Context, st *store.Store, cfg config.Config, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("inbound needs list, add or set\n\n" + usage)
	}
	ins := newInbounds(st)
	ins.SetLocalNodeOff(cfg.LocalNodeOff)
	switch args[0] {
	case "list":
		return listInbounds(ctx, st, stdout)
	case "add":
		return addInbound(ctx, st, ins, args[1:], stdout, stderr)
	case "set":
		return moveInbound(ctx, st, ins, args[1:], stdout, stderr)
	default:
		return fmt.Errorf("unknown inbound subcommand %q\n\n%s", args[0], usage)
	}
}

func listInbounds(ctx context.Context, st *store.Store, stdout io.Writer) error {
	inbounds, err := st.Q.ListInbounds(ctx)
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "NODE\tNAME\tPRESET\tPORT\tENABLED")
	for _, in := range inbounds {
		on := "yes"
		if in.Enabled == 0 {
			on = "no"
		}
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s/%s\t%s\n", in.NodeID, in.Name, in.Preset, in.Port, domain.InboundNetwork(in), on)
	}
	return tw.Flush()
}

// addInbound is inbound add PRESET [--port PORT] [--node NODE]: an inbound from a preset with
// fresh keys.
func addInbound(ctx context.Context, st *store.Store, ins *domain.Inbounds, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return errors.New("name a preset: mikan admin inbound add PRESET [--port PORT] [--node NODE]\nPresets: " + presetIDs())
	}
	preset := args[0]
	fs := flag.NewFlagSet("inbound add", flag.ContinueOnError)
	port := fs.String("port", "", "port or range (the preset's port by default)")
	node := fs.Int64("node", 1, "node (1 is the panel's own, see mikan admin node list)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	// The shell has no way to pass a template: presets only.
	if preset == presets.Custom {
		return unknownPreset(preset)
	}
	row, err := ins.Create(ctx, domain.NewInbound{NodeID: *node, Preset: preset, Port: *port})
	if err != nil {
		return addRefusal(err, preset, *node, *port)
	}
	journal(ctx, st, audit.Entry{Action: "cli.inbound_create", TargetType: "inbound", TargetID: row.Name,
		Details: map[string]any{"preset": row.Preset, "port": row.Port}}, stderr)
	fmt.Fprintf(stderr, "Inbound %s added on %s/%s. The node gets it within 30 seconds.\n", row.Name, row.Port, domain.InboundNetwork(row))
	return openPort(ctx, st, row, stdout, stderr)
}

// moveInbound is inbound set NAME --port PORT [--node NODE]. Keys and the REALITY target stay:
// clients only need to refresh the subscription.
func moveInbound(ctx context.Context, st *store.Store, ins *domain.Inbounds, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return errors.New("name an inbound: mikan admin inbound set NAME --port PORT [--node NODE]\nNames: mikan admin inbound list")
	}
	name := args[0]
	fs := flag.NewFlagSet("inbound set", flag.ContinueOnError)
	port := fs.String("port", "", "new port or range")
	node := fs.Int64("node", 1, "the inbound's node (see mikan admin inbound list)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if *port == "" {
		return errors.New("--port is required")
	}
	in, err := ins.Find(ctx, *node, name)
	if err != nil {
		return moveRefusal(err, name, *node, *port)
	}
	prev, row, err := ins.Update(ctx, in.ID, domain.InboundPatch{Port: port})
	if err != nil {
		return moveRefusal(err, name, *node, *port)
	}
	journal(ctx, st, audit.Entry{Action: "cli.inbound_update", TargetType: "inbound", TargetID: row.Name,
		Details: map[string]any{"node": row.NodeID, "port": row.Port, "old_port": prev.Port}}, stderr)
	fmt.Fprintf(stderr, "Inbound %s: port %s → %s/%s. The node gets the change within 30 seconds; clients need to refresh their subscription.\n",
		row.Name, prev.Port, row.Port, domain.InboundNetwork(row))
	return openPort(ctx, st, row, stdout, stderr)
}

// addRefusal says why adding an inbound of preset on node at port failed with err.
func addRefusal(err error, preset string, node int64, port string) error {
	var busy *domain.PortInUseError
	var pe *proto.Error
	switch {
	case errors.Is(err, domain.ErrUnknownPreset):
		return unknownPreset(preset)
	case errors.As(err, &busy):
		return fmt.Errorf("%s, choose another: --port", portHolder(busy.PortHolder))
	case errors.As(err, &pe):
		return fmt.Errorf("preset %s: %w", preset, err)
	}
	return inboundRefusal(err, node, port)
}

// moveRefusal says why moving inbound name of node to port failed with err.
func moveRefusal(err error, name string, node int64, port string) error {
	var busy *domain.PortInUseError
	switch {
	case errors.Is(err, domain.ErrUnknownInbound):
		return fmt.Errorf("node %d has no inbound %q: see mikan admin inbound list", node, name)
	case errors.As(err, &busy):
		return fmt.Errorf("%s, choose another", portHolder(busy.PortHolder))
	}
	return inboundRefusal(err, node, port)
}

// inboundRefusal says why adding or moving an inbound failed with err, for the refusals the
// two share; any other error as it is.
func inboundRefusal(err error, node int64, port string) error {
	switch {
	case errors.Is(err, domain.ErrUnknownNode):
		return fmt.Errorf("no node %d", node)
	case errors.Is(err, domain.ErrNoLocalNode):
		return errNoLocalNode
	case errors.Is(err, domain.ErrBadPort):
		return fmt.Errorf("bad port %q", port)
	case errors.Is(err, domain.ErrPortRangeWide):
		return portRangeWide(port)
	}
	return err
}

// resolveTarget looks up a REALITY target given by name, as the admin panel does; the tests
// put a fake here.
var resolveTarget = domain.SystemResolve

// newInbounds is the inbounds' rules as the shell has them. The running panel is another
// process: it tries a listener on the node, and it alone knows what listens on the nodes'
// servers. A REALITY target given by name is looked up here as there: the node dials it
// past the rules that fence its users in.
func newInbounds(st *store.Store) *domain.Inbounds {
	ins := domain.NewInbounds(st, nil, time.Now)
	ins.SetResolver(resolveTarget)
	return ins
}

// portRangeWide refuses a hopping range wider than the panel takes.
func portRangeWide(spec string) error {
	return fmt.Errorf("range %s is %d ports, at most %d: the node opens a socket on each of them", spec, domain.HopPorts(spec), domain.MaxHopPorts)
}

// portTexts say what holds a port the admin asked for, by kind; another inbound is named.
// Every kind of domain.PortKinds has one (TestEveryPortKindHasAText).
var portTexts = map[string]string{
	domain.PortInbound:   "the port is taken by inbound ",
	domain.PortRelay:     "the cascade relay of the node listens on this port",
	domain.PortSub:       "the panel serves subscriptions on this port",
	domain.PortPanel:     "the panel itself listens on this port",
	domain.PortNodeAPI:   "the node API listens on this port",
	domain.PortSelfSteal: "the node's own site (the REALITY target of its domain) listens on this port on loopback",
	domain.PortSNIRouter: "the node's SNI router holds TCP 443 for the protocols behind it",
}

// portHolder says what holds a port the admin asked for.
func portHolder(h domain.PortHolder) string {
	if h.Kind == domain.PortInbound {
		return portTexts[h.Kind] + h.Name
	}
	return portTexts[h.Kind]
}

// openPort prints "port/network" on stdout for the server script, which opens it in ufw.
// A remote node's port is opened on that node's server, so only a hint goes out then.
func openPort(ctx context.Context, st *store.Store, in db.Inbound, stdout, stderr io.Writer) error {
	n, err := st.Q.GetNode(ctx, in.NodeID)
	if err != nil {
		return err
	}
	rule := in.Port + "/" + domain.InboundNetwork(in)
	if domain.ListenPinsPort(in.Listen) {
		// Behind a proxy on the server: only the proxy's port is open to clients.
		fmt.Fprintf(stderr, "The inbound listens on %s only: point the proxy in front at port %s.\n", in.Listen, rule)
		return nil
	}
	if n.Address != "" {
		fmt.Fprintf(stderr, "Open the port on the node's server %s: ufw allow %s\n", n.PublicHost, strings.Replace(rule, "-", ":", 1))
		return nil
	}
	fmt.Fprintln(stdout, rule)
	return nil
}

// unknownPreset refuses a preset the shell does not add: an unknown one, or custom, which needs
// a template the shell cannot pass.
func unknownPreset(id string) error {
	return fmt.Errorf("no preset %q. Presets: %s", id, presetIDs())
}

func presetIDs() string {
	var ids []string
	for _, p := range presets.All {
		if p.ID != presets.Custom {
			ids = append(ids, p.ID)
		}
	}
	return strings.Join(ids, ", ")
}
