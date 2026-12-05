package domain

import (
	"context"
	"crypto/x509"
	"errors"
	"strconv"
	"testing"
	"time"

	"mikan/internal/nodeapi"
	"mikan/internal/nodetls"
	"mikan/internal/panel/presets"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/proto"
)

// selfStealDry is a node that takes every template and remembers the port of its own site
// it was asked with last.
type selfStealDry struct{ selfSteal int }

func (d *selfStealDry) Validate(_ context.Context, _ int64, req nodeapi.ValidateRequest) error {
	d.selfSteal = req.SelfStealPort
	return nil
}

// remoteWithDomain adds a remote node with a domain, in manual mode: no default inbounds.
func remoteWithDomain(t *testing.T, st *store.Store, now time.Time, name, host, domain string) int64 {
	t.Helper()
	panel, err := nodetls.Generate("mikan-panel", x509.ExtKeyUsageClientAuth, now)
	if err != nil {
		t.Fatal(err)
	}
	n, _, err := AddNode(context.Background(), st, panel, NodeInput{Name: name, Host: host, Domain: domain, APIPort: 40000, Mode: NodeModeManual}, now)
	if err != nil {
		t.Fatal(err)
	}
	return n.ID
}

// A remote node gets the port of its own site once: the highest free one of the spare range,
// past what its server reported listening. Asking again, as another panel or after a restart,
// gives the same port: it is the database's. The panel's own node has none of its own.
func TestSelfStealPortIsClaimedOnce(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, _ := inbounds(t, &now, nil)
	ctx := context.Background()
	id := remoteWithDomain(t, st, now, "B", "198.51.100.20", "b.example.com")
	port, err := ClaimSelfStealPort(ctx, st, id, &nodeapi.HostPorts{TCP: []int{SpareHi}})
	if err != nil || port != SpareHi-1 {
		t.Fatalf("claimed %d %v, want %d", port, err, SpareHi-1)
	}
	if again, err := ClaimSelfStealPort(ctx, st, id, nil); err != nil || again != port {
		t.Fatalf("claimed again: %d %v, want %d", again, err, port)
	}
	if n, err := st.Q.GetNode(ctx, id); err != nil || int(n.SelfStealPort) != port {
		t.Fatalf("stored: %d %v", n.SelfStealPort, err)
	}
	if _, err := ClaimSelfStealPort(ctx, st, 1, nil); !errors.Is(err, ErrLocalNode) {
		t.Fatalf("the panel's own node: %v", err)
	}
	if _, err := ClaimSelfStealPort(ctx, st, 999, nil); !errors.Is(err, ErrUnknownNode) {
		t.Fatalf("no such node: %v", err)
	}
}

// The port of a node's own site is reserved on its server: an inbound named on it is
// refused, no automatic pick takes it, a relay keeps off it; over UDP it is free.
func TestSelfStealPortIsReserved(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, s := inbounds(t, &now, nil)
	ctx := context.Background()
	id := remoteWithDomain(t, st, now, "B", "198.51.100.20", "b.example.com")
	port, err := ClaimSelfStealPort(ctx, st, id, nil)
	if err != nil {
		t.Fatal(err)
	}
	n, _ := st.Q.GetNode(ctx, id)
	var busy *PortInUseError
	if err := CheckPort(ctx, st.Q, n, strconv.Itoa(port), "tcp", PortHolder{}); !errors.As(err, &busy) || busy.Kind != PortSelfSteal {
		t.Fatalf("an inbound on the site's port: %v", err)
	}
	if err := CheckPort(ctx, st.Q, n, strconv.Itoa(port), "udp", PortHolder{}); err != nil {
		t.Fatalf("UDP on the same number: %v", err)
	}
	if _, err := s.Create(ctx, NewInbound{NodeID: id, Preset: "trojan_reality", Port: strconv.Itoa(port)}); !errors.As(err, &busy) || busy.Kind != PortSelfSteal {
		t.Fatalf("a new inbound on the site's port: %v", err)
	}
	// Everything else a pick may take is held on the node's server: the site's port is the
	// one left, and it is not free.
	host := &nodeapi.HostPorts{TCP: append([]int(nil), PortPool...)}
	for p := SpareLo; p <= SpareHi; p++ {
		if p != port {
			host.TCP = append(host.TCP, p)
		}
	}
	m, err := NodePorts(ctx, st.Q, n)
	if err != nil {
		t.Fatal(err)
	}
	m = m.WithHost(host)
	if picks := m.PickPorts("tcp", true, nil); len(picks) != 0 {
		t.Fatalf("an automatic pick took the site's port: %v", picks)
	}
	if p, ok := RelayPort(m, nil); ok && p == port {
		t.Fatalf("the relay took the site's port %d", p)
	}
}

// SelfStealPort is the panel's port on the panel's own node; on a remote one the port of its
// own site while the node has a domain, and none before the port is picked.
func TestSelfStealPortOf(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, _ := inbounds(t, &now, nil)
	ctx := context.Background()
	if err := settings.Set(ctx, settings.New(st.Q), settings.KeyPanelPort, 21355); err != nil {
		t.Fatal(err)
	}
	local, _ := st.Q.GetNode(ctx, 1)
	if p, err := SelfStealPort(ctx, st.Q, local); err != nil || p != 21355 {
		t.Fatalf("the panel's node: %d %v", p, err)
	}
	id := remoteWithDomain(t, st, now, "B", "198.51.100.20", "b.example.com")
	n, _ := st.Q.GetNode(ctx, id)
	if p, _ := SelfStealPort(ctx, st.Q, n); p != 0 || OwnName(n) != "" {
		t.Fatalf("before the port is picked: %d %q", p, OwnName(n))
	}
	port, err := ClaimSelfStealPort(ctx, st, id, nil)
	if err != nil {
		t.Fatal(err)
	}
	n, _ = st.Q.GetNode(ctx, id)
	if p, _ := SelfStealPort(ctx, st.Q, n); p != port || OwnName(n) != "b.example.com" {
		t.Fatalf("with the port: %d %q", p, OwnName(n))
	}
	n.Domain = ""
	if p, _ := SelfStealPort(ctx, st.Q, n); p != 0 {
		t.Fatalf("a node without a domain shows no site of its own: %d", p)
	}
}

// A REALITY inbound of a remote node that names the node's domain as its site shows the
// node's own site on loopback, asked for by that name, once the node has one; until then the
// name is taken as written. A loopback target on another port is refused, and the node is
// asked to try the template with the site's port allowed.
func TestOwnSiteOfARemoteNode(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	dry := &selfStealDry{}
	st, s := inbounds(t, &now, dry)
	ctx := context.Background()
	id := remoteWithDomain(t, st, now, "B", "198.51.100.20", "b.example.com")
	before, err := s.Create(ctx, NewInbound{NodeID: id, Preset: "trojan_reality", Dest: "b.example.com:443"})
	if err != nil {
		t.Fatal(err)
	}
	if dest, _ := destOf(t, before.Config); dest != "b.example.com:443" {
		t.Fatalf("before the node serves its site: %s", dest)
	}
	port, err := ClaimSelfStealPort(ctx, st, id, nil)
	if err != nil {
		t.Fatal(err)
	}
	site := SelfStealDest(port)
	in, err := s.Create(ctx, NewInbound{NodeID: id, Preset: "trojan_reality", Dest: "B.Example.com.:8443"})
	if err != nil {
		t.Fatal(err)
	}
	if dest, names := destOf(t, in.Config); dest != site || len(names) != 1 || names[0] != "b.example.com" {
		t.Fatalf("own site: %s %v", dest, names)
	}
	if _, next, err := s.Update(ctx, before.ID, InboundPatch{Dest: ptr("b.example.com:443")}); err != nil {
		t.Fatal(err)
	} else if dest, _ := destOf(t, next.Config); dest != site {
		t.Fatalf("an edit to the own domain: %s", dest)
	}
	var pe *proto.Error
	if _, _, err := s.Update(ctx, before.ID, InboundPatch{Dest: ptr(SelfStealDest(port + 1)), ServerName: ptr("b.example.com")}); !errors.As(err, &pe) || pe.Code != "reality_dest_private" {
		t.Fatalf("loopback on another port: %v", err)
	}
	if dry.selfSteal != port {
		t.Fatalf("the node tried the template with self-steal port %d, want %d", dry.selfSteal, port)
	}
	// The relay of the node shows the same site as its protocols.
	n, _ := st.Q.GetNode(ctx, id)
	r, err := EnsureRelay(ctx, st.Q, n, now, nil)
	if err != nil {
		t.Fatal(err)
	}
	if dest, sni := RelayTargetOf(r); dest != site || sni != "b.example.com" {
		t.Fatalf("relay: %s %s", dest, sni)
	}
}

func destOf(t *testing.T, config string) (string, []string) {
	t.Helper()
	tpl, err := proto.Parse(config)
	if err != nil {
		t.Fatal(err)
	}
	return presets.Dest(tpl)
}

// A copy of an inbound on a node's own site to another node shows that node's own site under
// its own name: the ports of the nodes' sites tend to be one number, and the original's name
// on the other node's site would give it away. A node with no site of its own gets the stock
// site; a copy on the same node keeps the site.
func TestCopyLeavesTheOwnSiteOfAnotherNode(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, s := inbounds(t, &now, nil)
	ctx := context.Background()
	a := remoteWithDomain(t, st, now, "A", "198.51.100.20", "a.example.com")
	b := remoteWithDomain(t, st, now, "B", "198.51.100.21", "b.example.com")
	bare := remoteWithDomain(t, st, now, "C", "198.51.100.22", "")
	for _, id := range []int64{a, b} {
		if _, err := ClaimSelfStealPort(ctx, st, id, nil); err != nil {
			t.Fatal(err)
		}
	}
	src, err := s.Create(ctx, NewInbound{NodeID: a, Preset: "trojan_reality", Dest: "a.example.com:443"})
	if err != nil {
		t.Fatal(err)
	}
	srcDest, _ := destOf(t, src.Config)
	bn, _ := st.Q.GetNode(ctx, b)
	for _, want := range []struct {
		node       int64
		dest, name string
	}{
		{a, srcDest, "a.example.com"},
		{b, SelfStealDest(int(bn.SelfStealPort)), "b.example.com"},
		{bare, presets.DefaultDest, "www.microsoft.com"},
	} {
		cp, err := s.Copy(ctx, src.ID, CopyInbound{NodeID: want.node})
		if err != nil {
			t.Fatalf("to node %d: %v", want.node, err)
		}
		if dest, names := destOf(t, cp.Config); dest != want.dest || names[0] != want.name {
			t.Errorf("to node %d: %s %v, want %s %s", want.node, dest, names, want.dest, want.name)
		}
	}
}
