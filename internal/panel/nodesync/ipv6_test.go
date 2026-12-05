package nodesync

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"testing"
	"time"

	"mikan/internal/nodeapi"
	"mikan/internal/nodetls"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/db"
)

// cascadeToB sends an inbound of the panel's node A out through a remote node B (IPv4
// 198.51.100.20, a domain when named), as the API does; B's syncer answers health with
// health.
func cascadeToB(t *testing.T, a *Syncer, domainName string, health *nodeapi.Health) (b *Syncer, bID int64) {
	t.Helper()
	ctx := context.Background()
	q := a.m.st.Q
	panel, _ := nodetls.Generate("mikan-panel", x509.ExtKeyUsageClientAuth, time.Now())
	nb, _, err := domain.AddNode(ctx, a.m.st, panel, domain.NodeInput{Name: "B", Host: "198.51.100.20", Domain: domainName, APIPort: 40000}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := domain.UseExit(ctx, q, a.id, nb.ID, time.Now(), nil); err != nil {
		t.Fatal(err)
	}
	ins, _ := q.ListNodeInbounds(ctx, a.id)
	if err := q.SetInboundExit(ctx, db.SetInboundExitParams{ExitNodeID: nullID(nb.ID), Outbound: "direct", ID: ins[0].ID}); err != nil {
		t.Fatal(err)
	}
	fake := &fakeNode{}
	if health != nil {
		fake.health = *health
	}
	return a.m.attach(t, nb.ID, Target{Node: fake, TLS: fakeTLS, Address: nb.Address}), nb.ID
}

// exitProxy is A's way to B as the state has it: the server and the ip-version of the outbound.
func exitProxy(t *testing.T, a *Syncer) (server, ipVersion string) {
	t.Helper()
	st, err := a.desired(context.Background())
	if err != nil || len(st.Exits) != 1 {
		t.Fatalf("A's exits: %+v %v", st.Exits, err)
	}
	var p map[string]any
	if err := json.Unmarshal(st.Exits[0].Proxy, &p); err != nil {
		t.Fatal(err)
	}
	server, _ = p["server"].(string)
	ipVersion, _ = p["ip-version"].(string)
	return server, ipVersion
}

func setLink(t *testing.T, a *Syncer, exit int64, version string) {
	t.Helper()
	if _, err := a.m.st.Q.SetRelayLinkIPVersion(context.Background(), db.SetRelayLinkIPVersionParams{IpVersion: version, ExitNodeID: exit, SrcNodeID: a.id}); err != nil {
		t.Fatal(err)
	}
}

func seenIPv6(t *testing.T, a *Syncer, id int64, addr string, ok bool) {
	t.Helper()
	if err := a.m.st.Q.SetNodeIPv6Seen(context.Background(), db.SetNodeIPv6SeenParams{Ipv6Detected: addr, Ipv6Ok: domain.Flag(ok), ID: id}); err != nil {
		t.Fatal(err)
	}
}

func setIPv6Host(t *testing.T, a *Syncer, id int64, host string) {
	t.Helper()
	if err := a.m.st.Q.SetNodeNetwork(context.Background(), db.SetNodeNetworkParams{Ipv6Host: host, ID: id}); err != nil {
		t.Fatal(err)
	}
}

// Client over IPv4 → A → over IPv6 → B → internet: a link's IP version decides where A dials
// B and with which ip-version. Auto stays on B's address, which is IPv4 here: an IPv6 address
// alone leaves the core nothing to fall back to when B's firewall opens the relay for IPv4
// only. IPv6 alone without an IPv6 address of B leaves B unreachable, IPv6 first falls back
// to B's IPv4 address.
func TestExitTransportByLink(t *testing.T) {
	a, _, _, _, _ := setup(t)
	_, b := cascadeToB(t, a, "", nil)
	for _, c := range []struct {
		name              string
		link, host, found string
		aOK, bOK          bool
		server, version   string
	}{
		{"auto, nothing known", "", "", "", false, false, "198.51.100.20", ""},
		{"auto, B has IPv6 but A does not reach it", "", "", "2a01:4f8::20", false, true, "198.51.100.20", ""},
		{"auto, both over IPv6", "", "", "2a01:4f8::20", true, true, "198.51.100.20", ""},
		{"auto, both over IPv6, the admin's address", "", "2a01:4f8::1", "2a01:4f8::20", true, true, "198.51.100.20", ""},
		{"IPv4 alone", "ipv4", "", "2a01:4f8::20", true, true, "198.51.100.20", "ipv4"},
		{"IPv4 first", "ipv4-prefer", "", "2a01:4f8::20", true, true, "198.51.100.20", "ipv4-prefer"},
		{"IPv6 alone to the found address", "ipv6", "", "2a01:4f8::20", false, false, "2a01:4f8::20", "ipv6"},
		{"IPv6 alone to the admin's address", "ipv6", "2a01:4f8::1", "", false, false, "2a01:4f8::1", "ipv6"},
		{"IPv6 alone, none known", "ipv6", "", "", true, true, "192.0.2.1", ""},
		{"IPv6 first, none known", "ipv6-prefer", "", "", false, false, "198.51.100.20", "ipv6-prefer"},
	} {
		setLink(t, a, b, c.link)
		setIPv6Host(t, a, b, c.host)
		seenIPv6(t, a, b, c.found, c.bOK)
		seenIPv6(t, a, a.id, "2a01:4f8::10", c.aOK)
		if server, version := exitProxy(t, a); server != c.server || version != c.version {
			t.Errorf("%s: %s %q, want %s %q", c.name, server, version, c.server, c.version)
		}
	}
}

// An exit reached by a name keeps the name over IPv6 unless the admin gave it an address:
// the core takes the name's IPv6 record. Auto tries IPv6 first by the name alone, the admin's
// address or not: the core falls back to the name's IPv4 address when IPv6 does not connect.
func TestExitTransportByName(t *testing.T) {
	a, _, _, _, _ := setup(t)
	_, b := cascadeToB(t, a, "b.example.com", nil)
	setLink(t, a, b, "ipv6")
	seenIPv6(t, a, b, "2a01:4f8::20", true)
	if server, version := exitProxy(t, a); server != "b.example.com" || version != "ipv6" {
		t.Fatalf("by name: %s %s", server, version)
	}
	setIPv6Host(t, a, b, "2a01:4f8::1")
	if server, _ := exitProxy(t, a); server != "2a01:4f8::1" {
		t.Fatalf("the admin's address: %s", server)
	}
	setLink(t, a, b, "")
	seenIPv6(t, a, a.id, "2a01:4f8::10", true)
	if server, version := exitProxy(t, a); server != "b.example.com" || version != "ipv6-prefer" {
		t.Fatalf("auto by name: %s %q", server, version)
	}
}

// What a node says of its IPv6 beats what the database kept and is written there, so the
// links go the same way after a restart of the panel; an address that is no public IPv6 one
// is not taken from a node.
func TestNodeIPv6FromItsHealth(t *testing.T) {
	ctx := context.Background()
	a, _, st, _, _ := setup(t)
	health := &nodeapi.Health{Version: "0.5.2.1-rc.16", IPv6: &nodeapi.IPv6Status{Addr: "2a01:4f8::30", OK: true}}
	bs, b := cascadeToB(t, a, "", health)
	seenIPv6(t, a, b, "2a01:4f8::20", false)
	setLink(t, a, b, "ipv6")
	bs.refreshHealth(ctx)
	if server, _ := exitProxy(t, a); server != "2a01:4f8::30" {
		t.Fatalf("the node's word: %s", server)
	}
	if n, _ := st.Q.GetNode(ctx, b); n.Ipv6Detected != "2a01:4f8::30" || n.Ipv6Ok != 1 {
		t.Fatalf("kept: %q %d", n.Ipv6Detected, n.Ipv6Ok)
	}
	bs.node.(*fakeNode).health.IPv6 = &nodeapi.IPv6Status{Addr: "fd00::5", OK: true}
	bs.refreshHealth(ctx)
	if server, _ := exitProxy(t, a); server != "192.0.2.1" {
		t.Fatalf("a private address from a node: %s", server)
	}
}

// The way a node's traffic leaves for the internet goes to the node with its state.
func TestEgressIPVersionInTheState(t *testing.T) {
	ctx := context.Background()
	a, _, st, _, _ := setup(t)
	if err := st.Q.SetNodeNetwork(ctx, db.SetNodeNetworkParams{EgressIpVersion: "ipv4", ID: a.id}); err != nil {
		t.Fatal(err)
	}
	if got, err := a.desired(ctx); err != nil || got.EgressIPVersion != "ipv4" {
		t.Fatalf("egress: %q %v", got.EgressIPVersion, err)
	}
}
