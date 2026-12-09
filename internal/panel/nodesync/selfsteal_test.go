package nodesync

import (
	"context"
	"crypto/x509"
	"slices"
	"testing"
	"time"

	"mikan/internal/nodeapi"
	"mikan/internal/nodetls"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
)

// publicTLS is a node's certificate clients trust: no pin.
func publicTLS() (*nodeapi.TLSFiles, string, error) {
	return &nodeapi.TLSFiles{CertPEM: "c", KeyPEM: "k"}, "", nil
}

// addRemoteWithDomain registers a remote node with a domain and no inbounds, served by tls.
func addRemoteWithDomain(t *testing.T, s *Syncer, st *store.Store, tls TLSSource) *Syncer {
	t.Helper()
	panel, err := nodetls.Generate("mikan-panel", x509.ExtKeyUsageClientAuth, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	n, _, err := domain.AddNode(context.Background(), st, panel, domain.NodeInput{Name: "🇳🇱 NL", Host: "198.51.100.20", Domain: "b.example.com",
		APIPort: 40000, Mode: domain.NodeModeManual}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return s.m.attach(t, n.ID, Target{Node: &fakeNode{}, TLS: tls, Address: n.Address})
}

func inState(st nodeapi.DesiredState, name string) bool {
	return slices.ContainsFunc(st.Inbounds, func(in nodeapi.Inbound) bool { return in.Name == name })
}

// A remote node new enough, with a domain on a public certificate, serves a site of its own
// on loopback: the panel picks its port once and sends it with the state. A node that has
// not said its version yet, or an older one, is not given a site.
func TestRemoteNodeGetsItsOwnSite(t *testing.T) {
	local, _, st, _, _ := setup(t)
	ctx := context.Background()
	remote := addRemoteWithDomain(t, local, st, publicTLS)
	for _, v := range []string{"", "0.5.2.1-rc.15"} {
		remote.nodeVersion = v
		got, err := remote.desired(ctx)
		if err != nil || got.SelfStealPort != 0 || got.SelfStealServe {
			t.Fatalf("version %q: %d %v %v", v, got.SelfStealPort, got.SelfStealServe, err)
		}
	}
	remote.nodeVersion = "0.5.2.1-rc.16"
	got, err := remote.desired(ctx)
	if err != nil || got.SelfStealPort == 0 || !got.SelfStealServe {
		t.Fatalf("a node that serves its site: %d %v %v", got.SelfStealPort, got.SelfStealServe, err)
	}
	n, err := st.Q.GetNode(ctx, remote.id)
	if err != nil || int(n.SelfStealPort) != got.SelfStealPort {
		t.Fatalf("the port is not the database's: %d, sent %d (%v)", n.SelfStealPort, got.SelfStealPort, err)
	}
	if again, _ := remote.desired(ctx); again.SelfStealPort != got.SelfStealPort {
		t.Fatalf("the port moved: %d, then %d", got.SelfStealPort, again.SelfStealPort)
	}
	// The panel's own node shows the panel, which the panel serves itself.
	if err := settings.Set(ctx, settings.New(st.Q), settings.KeyPanelPort, 21355); err != nil {
		t.Fatal(err)
	}
	if own, err := local.desired(ctx); err != nil || own.SelfStealPort != 21355 || own.SelfStealServe {
		t.Fatalf("the panel's node: %d %v %v", own.SelfStealPort, own.SelfStealServe, err)
	}
}

// A self-signed certificate would give the node's own site away: it gets none.
func TestSelfSignedNodeGetsNoOwnSite(t *testing.T) {
	local, _, st, _, _ := setup(t)
	ctx := context.Background()
	remote := addRemoteWithDomain(t, local, st, fakeTLS)
	remote.nodeVersion = "0.5.2.1-rc.16"
	got, err := remote.desired(ctx)
	if err != nil || got.SelfStealPort != 0 || got.SelfStealServe {
		t.Fatalf("self-signed: %d %v %v", got.SelfStealPort, got.SelfStealServe, err)
	}
	if n, _ := st.Q.GetNode(ctx, remote.id); n.SelfStealPort != 0 {
		t.Fatalf("a port was picked for a self-signed node: %d", n.SelfStealPort)
	}
}

// After a restart of the panel the node's version is not known until it answers, but the
// port of its own site is the database's: the first state keeps the site and the REALITY
// inbound that shows it. Only a node that reports an older version is sent none, and the
// inbound stays out of its state until it is new again.
func TestOwnSiteSurvivesARestartOfThePanel(t *testing.T) {
	local, _, st, _, _ := setup(t)
	ctx := context.Background()
	remote := addRemoteWithDomain(t, local, st, publicTLS)
	remote.nodeVersion = "0.5.2.1-rc.16"
	before, err := remote.desired(ctx)
	if err != nil || before.SelfStealPort == 0 {
		t.Fatalf("no site: %v", err)
	}
	in, err := domain.NewInbounds(st, nil, time.Now).Create(ctx, domain.NewInbound{NodeID: remote.id, Preset: "trojan_reality", Dest: "b.example.com:443"})
	if err != nil {
		t.Fatal(err)
	}
	local.m.SlotsChanged() // as the API tells the nodes of a new inbound
	restarted := local.m.attach(t, remote.id, Target{Node: &fakeNode{}, TLS: publicTLS, Address: remote.address})
	got, err := restarted.desired(ctx)
	if err != nil || got.SelfStealPort != before.SelfStealPort || !got.SelfStealServe || !inState(got, in.Name) {
		t.Fatalf("after a restart: port %d (was %d), serve %v, inbound kept %v, %v", got.SelfStealPort, before.SelfStealPort, got.SelfStealServe, inState(got, in.Name), err)
	}
	restarted.nodeVersion = "0.5.2.1-rc.15"
	if got, _ = restarted.desired(ctx); got.SelfStealPort != 0 || inState(got, in.Name) {
		t.Fatalf("an older node: port %d, inbound kept %v", got.SelfStealPort, inState(got, in.Name))
	}
}

func TestServesSelfSteal(t *testing.T) {
	for v, want := range map[string]bool{"": false, "0.5.2.1-rc.15": false, "0.5.2.1-rc.16": true, "0.5.2.1": true, "0.5.3.0": true, "dev": true} {
		if got := ServesSelfSteal(v); got != want {
			t.Errorf("%q: %v, want %v", v, got, want)
		}
	}
}
