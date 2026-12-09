package app

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"mikan/internal/nodeapi"
	"mikan/internal/nodetls"
	"mikan/internal/panel/config"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/nodesync"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// A panel installed alone runs no syncer for an own node its database has all the same (a
// backup's), however Connect would reach it, and serves none of its servers: the clients
// get the remote nodes' alone.
func TestPanelWithoutLocalNodeServesRemoteNodesAlone(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	h := newHarness(t, func(o *Options) {
		o.LocalNodeOff = true
		o.Connect = func(n db.Node) (nodesync.Target, error) {
			return nodesync.Target{Node: reportNode{}, Local: n.Address == "", Address: n.Address, TLS: func() (*nodeapi.TLSFiles, string, error) {
				return &nodeapi.TLSFiles{CertPEM: "c", KeyPEM: "k"}, "", nil
			}}, nil
		}
	})
	if err := domain.Seed(ctx, h.st, h.now); err != nil {
		t.Fatal(err)
	}
	set := settings.New(h.st.Q)
	for k, v := range map[string]any{settings.KeyPublicHost: "203.0.113.10", settings.KeyPanelPort: 21355} {
		if err := settings.Set(ctx, set, k, v); err != nil {
			t.Fatal(err)
		}
	}
	panel, _ := nodetls.Generate("mikan-panel", x509.ExtKeyUsageClientAuth, time.Now())
	nl, _, err := domain.AddNode(ctx, h.st, panel, domain.NodeInput{Name: "🇳🇱 NL", Host: "198.51.100.20", APIPort: 40000}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	go h.p.Nodes.Run(ctx)
	waitFor(t, func() bool { _, ok := h.p.Nodes.Syncer(nl.ID); return ok })
	if _, ok := h.p.Nodes.Syncer(store.LocalNode); ok {
		t.Fatal("the own node a panel installed alone does not run has a syncer")
	}

	tariffs, err := h.st.Q.ListTariffs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	clock := func() time.Time { return h.now }
	u, err := domain.NewUsers(h.st, domain.NewPool(h.st, clock), noChanges{}, clock).Create(ctx, domain.CreateInput{Name: "a", TariffID: tariffs[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	resp, body := h.do(http.MethodGet, "/"+subPath+"/"+u.SubToken+"?format=uri", nil, map[string]string{"User-Agent": "Happ/3.4.1"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("subscription: %d %s", resp.StatusCode, body)
	}
	raw, err := base64.StdEncoding.DecodeString(string(body))
	if err != nil {
		t.Fatal(err)
	}
	var hosts []string
	for _, l := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		link, err := url.Parse(strings.TrimSpace(l))
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(hosts, link.Hostname()) {
			hosts = append(hosts, link.Hostname())
		}
	}
	if !slices.Equal(hosts, []string{"198.51.100.20"}) {
		t.Errorf("the subscription leads to %v, want the remote node alone", hosts)
	}
}

// MIKAN_LOCAL_NODE=off leaves the panel no way to its own node, so Serve's Connect skips it
// quietly as it does a node of a panel run without one.
func TestNodeClientWithoutLocalNode(t *testing.T) {
	t.Setenv("MIKAN_LOCAL_NODE", "off")
	t.Setenv("MIKAN_NODE_SOCKET", "/run/mikan/node.sock")
	cfg, err := config.FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NodeClient(cfg, db.Node{ID: store.LocalNode}); !errors.Is(err, nodesync.ErrNoNode) {
		t.Fatalf("the own node of a panel installed alone: %v", err)
	}
}
