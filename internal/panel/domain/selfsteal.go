package domain

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"strconv"
	"strings"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// A REALITY inbound shows a site to whoever is not its client. On the node's own domain the
// best site is the node itself, on its own certificate (self-steal): the name, the address
// and the certificate agree. On the panel's own node the panel's HTTPS stands in for it; a
// remote node serves a site of its own on loopback (its front page or a plain 404), on a
// port the panel picks once (ClaimSelfStealPort) and keeps, since the inbounds name it.

// ErrNoSelfStealPort: the node's server has no free port left for its own site.
var ErrNoSelfStealPort = errors.New("no free port for the node's own site")

// SelfStealPort is the loopback port a REALITY inbound of node may show as its site
// (proto.Options.SelfStealPort): the panel's port on the panel's own node; on a remote one
// the port of its own site, while the node has a domain the site stands for; 0 otherwise.
func SelfStealPort(ctx context.Context, q *db.Queries, node db.Node) (int, error) {
	if node.Address == "" {
		p, _, err := settings.Get[int](ctx, settings.New(q), settings.KeyPanelPort)
		return p, err
	}
	if node.SelfStealPort > 0 && node.Domain != "" {
		return int(node.SelfStealPort), nil
	}
	return 0, nil
}

// SelfStealDest is the REALITY target that stands for node's own site on port: its HTTPS
// on loopback, asked for by name.
func SelfStealDest(port int) string {
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
}

// OwnName is the name a REALITY inbound of a remote node shows its own site under: the
// node's domain, lowercase; "" when the node cannot show its own site.
func OwnName(node db.Node) string {
	if node.Address == "" || node.SelfStealPort == 0 {
		return ""
	}
	return siteName(node.Domain)
}

// siteName is a domain as an own site is shown under it: lowercase, without the final dot.
func siteName(domain string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
}

// ClaimSelfStealPort gives remote node id the port of its own site and returns it: a free
// TCP port of the node's server (host is what the node last reported listening, nil when
// unknown), picked from the top of the spare range down, away from the automatic moves that
// start at its bottom. A node that has one keeps it. Two panels that claim at once agree on
// one: the serializable transaction that writes second fails over the other's write and
// reads it on its retry.
func ClaimSelfStealPort(ctx context.Context, st *store.Store, id int64, host *nodeapi.HostPorts) (int, error) {
	var port int
	err := st.Tx(ctx, func(q *db.Queries) error {
		n, err := q.GetNode(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrUnknownNode
		}
		if err != nil {
			return err
		}
		if n.Address == "" {
			return ErrLocalNode
		}
		if n.SelfStealPort > 0 {
			port = int(n.SelfStealPort)
			return nil
		}
		m, err := NodePorts(ctx, q, n)
		if err != nil {
			return err
		}
		pick, ok := selfStealPick(m.WithHost(host))
		if !ok {
			return ErrNoSelfStealPort
		}
		got, err := q.ClaimSelfStealPort(ctx, db.ClaimSelfStealPortParams{SelfStealPort: int32(pick), ID: id})
		if err != nil {
			return err
		}
		port = int(got)
		return nil
	})
	return port, err
}

// selfStealPick is the port of a node's own site: the highest free one of the spare range.
func selfStealPick(m PortMap) (int, bool) {
	for p := SpareHi; p >= SpareLo; p-- {
		if m.Free(p, "tcp") {
			return p, true
		}
	}
	return 0, false
}
