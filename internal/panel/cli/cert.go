package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"mikan/internal/panel/audit"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/tlscert"
)

// certCmd installs the admin's own certificate from the server (GitHub issue #9): the
// host's `mikan cert set` pipes the chain and the key in, which suits a certbot or
// acme.sh renewal hook. The running panel is told to serve it at once.
func certCmd(ctx context.Context, st *store.Store, set *settings.Settings, dataDir string, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("mikan admin cert set|clear|show [--node NODE]; set reads the chain and the key (PEM) on stdin")
	}
	fs := flag.NewFlagSet("cert "+args[0], flag.ContinueOnError)
	node := fs.Int64("node", 0, "a node's own certificate instead of the panel's (see mikan admin node list)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	target, err := newCertTarget(ctx, st, set, dataDir, *node)
	if err != nil {
		return err
	}
	switch args[0] {
	case "set":
		return target.install(ctx, st, set, stdin, stdout, stderr)
	case "clear":
		return target.remove(ctx, st, stdout, stderr)
	case "show":
		target.show(ctx, set, stdout)
		return nil
	}
	return fmt.Errorf("unknown cert command %q: set, clear or show", args[0])
}

// certTarget is whose own certificate a cert command acts on: the node's, or the panel's when
// node is 0. name is how the output and the activity log call it.
type certTarget struct {
	node int64
	// nodeHost is where clients reach the node: a certificate is publicly trusted for a name.
	nodeHost string
	name     string
	now      time.Time
	panelDir string
	nodes    *tlscert.NodeStore
}

// newCertTarget looks up the node --node names, 0 for the panel; the own certificates are
// kept under dataDir.
func newCertTarget(ctx context.Context, st *store.Store, set *settings.Settings, dataDir string, node int64) (certTarget, error) {
	now := time.Now()
	panelDir := filepath.Join(dataDir, "tls", "custom")
	nodes := tlscert.NewNodeStore(filepath.Join(dataDir, "tls", "custom-nodes"), time.Now)
	var nodeHost string
	if node != 0 {
		n, err := st.Q.GetNode(ctx, node)
		if err != nil {
			return certTarget{}, fmt.Errorf("no node %d: see mikan admin node list", node)
		}
		nodeHost = domain.NodeHost(n)
		if n.Address == "" { // the panel's own node
			if nodeHost, err = panelHost(ctx, set); err != nil {
				return certTarget{}, err
			}
		}
	}
	name := "the panel"
	if node != 0 {
		name = fmt.Sprintf("node %d", node)
	}
	return certTarget{node: node, nodeHost: nodeHost, name: name, now: now, panelDir: panelDir, nodes: nodes}, nil
}

// install makes the chain and the key on stdin the target's own certificate.
func (t certTarget) install(ctx context.Context, st *store.Store, set *settings.Settings, stdin io.Reader, stdout, stderr io.Writer) error {
	// One stream with both: the certificate blocks and the key block are told apart.
	raw, err := io.ReadAll(io.LimitReader(stdin, 2*tlscert.MaxPEM))
	if err != nil {
		return err
	}
	if t.node != 0 {
		err = t.installOnNode(raw, stdout)
	} else {
		err = t.installOnPanel(ctx, set, raw, stdout)
	}
	if err != nil {
		return err
	}
	journal(ctx, st, audit.Entry{Action: "cli.certificate", TargetType: "certificate", TargetID: t.name, Details: map[string]any{"kind": "custom"}}, stderr)
	return nil
}

// installOnNode keeps raw as the node's own certificate, which the node takes with its next
// sync.
func (t certTarget) installOnNode(raw []byte, stdout io.Writer) error {
	cert, err := t.nodes.Set(t.node, raw, raw)
	if err != nil {
		return certCLIError(err, "")
	}
	describe(stdout, t.name, tlscert.Describe(cert, t.nodeHost, t.now))
	fmt.Fprintln(stdout, "The node gets it with its next sync, within a minute.")
	return nil
}

// installOnPanel saves raw as the panel's own certificate, which has to cover the panel's
// address, and has the running panel serve it.
func (t certTarget) installOnPanel(ctx context.Context, set *settings.Settings, raw []byte, stdout io.Writer) error {
	cert, err := tlscert.ParseCustom(raw, raw, t.now)
	if err != nil {
		return certCLIError(err, "")
	}
	host, err := panelHost(ctx, set)
	if err != nil {
		return err
	}
	if host != "" && !tlscert.Covers(cert.Leaf, host) {
		return certCLIError(tlscert.ErrWrongHost, host)
	}
	if err := tlscert.SaveCustom(t.panelDir, cert); err != nil {
		return err
	}
	describe(stdout, t.name, tlscert.Describe(cert, host, t.now))
	reloadPanel(stdout)
	return nil
}

// remove drops the target's own certificate for the automatic one; the running panel is told
// of its own.
func (t certTarget) remove(ctx context.Context, st *store.Store, stdout, stderr io.Writer) error {
	var err error
	if t.node != 0 {
		err = t.nodes.Clear(t.node)
	} else {
		err = tlscert.RemoveCustom(t.panelDir)
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Removed the own certificate of %s.\n", t.name)
	if t.node == 0 {
		reloadPanel(stdout)
	}
	journal(ctx, st, audit.Entry{Action: "cli.certificate", TargetType: "certificate", TargetID: t.name, Details: map[string]any{"kind": "automatic"}}, stderr)
	return nil
}

// show says what the target's own certificate is, or why one that is there is not used.
func (t certTarget) show(ctx context.Context, set *settings.Settings, stdout io.Writer) {
	var (
		cert *tlscert.Info
		err  error
	)
	if t.node != 0 {
		c, _, e := t.nodes.Get(t.node, t.nodeHost)
		if c != nil {
			i := tlscert.Describe(c, t.nodeHost, t.now)
			cert = &i
		}
		err = e
	} else if tlscert.HasCustom(t.panelDir) {
		c, e := tlscert.LoadCustom(t.panelDir, t.now)
		if e == nil {
			host, _ := panelHost(ctx, set)
			i := tlscert.Describe(c, host, t.now)
			cert = &i
		}
		err = e
	}
	switch {
	case err != nil:
		fmt.Fprintf(stdout, "%s has an own certificate that is not used: %v\n", t.name, err)
	case cert == nil:
		fmt.Fprintf(stdout, "%s has no own certificate.\n", t.name)
	default:
		describe(stdout, t.name, *cert)
	}
}

func panelHost(ctx context.Context, set *settings.Settings) (string, error) {
	d, err := set.String(ctx, settings.KeyDomain)
	if err != nil || d != "" {
		return d, err
	}
	return set.String(ctx, settings.KeyPublicHost)
}

func describe(w io.Writer, target string, i tlscert.Info) {
	trust := "not publicly trusted: clients pin it"
	if i.Trusted {
		trust = "publicly trusted"
	}
	fmt.Fprintf(w, "Own certificate of %s: %s, by %s, until %s (%s).\n", target, strings.Join(i.Names, ", "), i.Issuer, i.NotAfter.Format("2006-01-02"), trust)
}

// signalPanel asks the running panel, process 1 of its container, to serve the files now. A
// variable for the tests: where they run as process 1 (in a container), that is go test.
var signalPanel = func() error {
	p, err := os.FindProcess(1)
	if err != nil {
		return err
	}
	return p.Signal(syscall.SIGHUP)
}

// reloadPanel has the panel serve the files now; without it the panel notices them within
// half a minute anyway.
func reloadPanel(w io.Writer) {
	if signalPanel() == nil {
		fmt.Fprintln(w, "The panel serves it now.")
		return
	}
	fmt.Fprintln(w, "The panel serves it within half a minute.")
}

var certHints = map[error]string{
	tlscert.ErrCertPEM:     "no certificate in PEM: pass fullchain.pem",
	tlscert.ErrKeyPEM:      "no private key in PEM: pass privkey.pem",
	tlscert.ErrKeyMismatch: "the key is not the certificate's",
	tlscert.ErrKeyWeak:     "the key is too weak: RSA of 2048 bits or more, ECDSA P-256/384/521 or Ed25519",
	tlscert.ErrExpired:     "the certificate has expired",
	tlscert.ErrNotYet:      "the certificate is not valid yet",
}

func certCLIError(err error, host string) error {
	if errors.Is(err, tlscert.ErrWrongHost) {
		return fmt.Errorf("the certificate is not for %s, the panel's address: clients would refuse it", host)
	}
	for e, hint := range certHints {
		if errors.Is(err, e) {
			return errors.New(hint)
		}
	}
	return err
}
