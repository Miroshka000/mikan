package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"syscall"
	"testing"
	"time"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/nodesync"
	"mikan/internal/panel/store/db"
)

// ipv6Runtime is the nodes as far as their IPv6 goes: the health each one reported.
type ipv6Runtime struct {
	NodeRuntime
	health map[int64]nodesync.HealthView
}

func (r *ipv6Runtime) Health(id int64) (nodesync.HealthView, bool) {
	hv, ok := r.health[id]
	return hv, ok
}
func (r *ipv6Runtime) Hello(int64) (nodesync.HelloView, bool) { return nodesync.HelloView{}, false }
func (r *ipv6Runtime) NodesChanged()                          {}
func (r *ipv6Runtime) Probe(context.Context, int64, string) (nodeapi.ProbeResult, error) {
	return nodeapi.ProbeResult{}, errors.New("no probe here")
}

func reported(addr string, ok bool) nodesync.HealthView {
	return nodesync.HealthView{OK: true, CheckedAt: time.Unix(1_800_000_000, 0), Health: nodeapi.Health{IPv6: &nodeapi.IPv6Status{Addr: addr, OK: ok}}}
}

// The node's network fields are checked and written one way: a public IPv6 address of its
// own, the way its traffic leaves, a country of two letters; each refusal names its field.
func TestNodeNetworkFields(t *testing.T) {
	f := newHostFixture(t, false, func(d *Deps) { d.Nodes = nil })
	for _, bad := range []string{"203.0.113.5", "::1", "fe80::1", "fd00::1", "::ffff:198.51.100.1", "2a01:4f8::1%eth0", "2a01:4f8::/64", "node.example.com"} {
		code, body := f.send(http.MethodPatch, hostRemote, `{"ipv6_host": "`+bad+`"}`)
		if code != http.StatusUnprocessableEntity || !strings.Contains(body, "ipv6_host_invalid") || !strings.Contains(body, "body.ipv6_host") {
			t.Errorf("ipv6_host %q: %d %s", bad, code, body)
		}
	}
	for _, bad := range []string{"RUS", "1A", "N"} {
		code, body := f.send(http.MethodPatch, hostRemote, `{"country": "`+bad+`"}`)
		if code != http.StatusUnprocessableEntity || !strings.Contains(body, "country_invalid") || !strings.Contains(body, "body.country") {
			t.Errorf("country %q: %d %s", bad, code, body)
		}
	}
	if code, body := f.send(http.MethodPatch, hostRemote, `{"egress_ip_version": "ipv5"}`); code != http.StatusUnprocessableEntity {
		t.Errorf("egress ipv5: %d %s", code, body)
	}
	code, body := f.send(http.MethodPatch, hostRemote, `{"ipv6_host": "[2A01:4F8::1]", "egress_ip_version": "ipv4", "country": "nl"}`)
	if code != http.StatusOK {
		t.Fatalf("%d %s", code, body)
	}
	var got NodeInfo
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if got.IPv6Host != "2a01:4f8::1" || got.EgressIPVersion != "ipv4" || got.Country != "NL" {
		t.Fatalf("written: %q %q %q", got.IPv6Host, got.EgressIPVersion, got.Country)
	}
	// Dual is the system's way, as none; one field changes alone.
	if code, body = f.send(http.MethodPatch, hostRemote, `{"egress_ip_version": "dual"}`); code != http.StatusOK {
		t.Fatalf("%d %s", code, body)
	}
	n, err := f.st.GetNode(context.Background(), 2)
	if err != nil || n.EgressIpVersion != "" || n.Ipv6Host != "2a01:4f8::1" || n.Country != "NL" {
		t.Fatalf("after dual: %q %q %q %v", n.EgressIpVersion, n.Ipv6Host, n.Country, err)
	}
}

// What a node found of its IPv6 shows with it, as the node said it; a private address from a
// node is not taken, and a node that has not answered shows what was kept.
func TestNodeIPv6AsTheNodeSaysIt(t *testing.T) {
	rt := &ipv6Runtime{health: map[int64]nodesync.HealthView{2: reported("2a01:4f8::30", true)}}
	f := newHostFixture(t, false, func(d *Deps) { d.Nodes = rt })
	view := func() NodeInfo {
		t.Helper()
		code, body := f.do(http.MethodGet, "/api/v1/nodes", "")
		if code != http.StatusOK {
			t.Fatalf("%d %s", code, body)
		}
		var list []NodeInfo
		if err := json.Unmarshal([]byte(body), &list); err != nil {
			t.Fatal(err)
		}
		for _, n := range list {
			if n.ID == 2 {
				return n
			}
		}
		t.Fatal("no node 2")
		return NodeInfo{}
	}
	if v := view(); v.IPv6Detected != "2a01:4f8::30" || !v.IPv6OK {
		t.Fatalf("the node's word: %q %v", v.IPv6Detected, v.IPv6OK)
	}
	rt.health[2] = reported("fd00::5", true)
	if v := view(); v.IPv6Detected != "" || v.IPv6OK {
		t.Fatalf("a private address: %q %v", v.IPv6Detected, v.IPv6OK)
	}
	delete(rt.health, 2)
	if err := f.st.SetNodeIPv6Seen(context.Background(), db.SetNodeIPv6SeenParams{Ipv6Detected: "2a01:4f8::20", Ipv6Ok: 1, ID: 2}); err != nil {
		t.Fatal(err)
	}
	if v := view(); v.IPv6Detected != "2a01:4f8::20" || !v.IPv6OK {
		t.Fatalf("kept: %q %v", v.IPv6Detected, v.IPv6OK)
	}
}

// exitThroughFar sends an inbound of the panel's node out through node 2, as the API does.
func exitThroughFar(t *testing.T, f *hostFixture) {
	t.Helper()
	ctx := context.Background()
	if err := domain.UseExit(ctx, f.st, 1, 2, time.Now(), nil); err != nil {
		t.Fatal(err)
	}
	ins, err := f.st.ListNodeInbounds(ctx, 1)
	if err != nil || len(ins) == 0 {
		t.Fatalf("inbounds: %v", err)
	}
	if err := f.st.SetInboundExit(ctx, db.SetInboundExitParams{ExitNodeID: sql.NullInt64{Int64: 2, Valid: true}, Outbound: "direct", ID: ins[0].ID}); err != nil {
		t.Fatal(err)
	}
}

func cascadeOf(t *testing.T, f *hostFixture, id string) CascadeView {
	t.Helper()
	code, body := f.do(http.MethodGet, "/api/v1/nodes/"+id+"/cascade", "")
	if code != http.StatusOK {
		t.Fatalf("%d %s", code, body)
	}
	var v CascadeView
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// A node's way to each of its exits is set with the cascade, alone: the relay of the node is
// left as it is. IPv6 alone needs an IPv6 address of the exit, and only an exit of the node's
// takes a way. IPv6 is ready once both nodes reach the internet over it; auto tries it first
// only by the exit's name, an exit reached by an address stays on it.
func TestCascadeLinkTransport(t *testing.T) {
	rt := &ipv6Runtime{health: map[int64]nodesync.HealthView{}}
	f := newHostFixture(t, false, func(d *Deps) { d.Nodes = rt })
	exitThroughFar(t, f)
	if v := cascadeOf(t, f, "1"); len(v.Exits) != 1 || v.Exits[0].TransportIPVersion != "auto" || v.Exits[0].IPv6Ready {
		t.Fatalf("before: %+v", v.Exits)
	}
	code, body := f.send(http.MethodPatch, "/api/v1/nodes/1/cascade", `{"exits": [{"node_id": 2, "transport_ip_version": "ipv6"}]}`)
	if code != http.StatusUnprocessableEntity || !strings.Contains(body, "ipv6_unavailable") || !strings.Contains(body, "body.exits[0].transport_ip_version") {
		t.Fatalf("IPv6 to an exit without IPv6: %d %s", code, body)
	}
	code, body = f.send(http.MethodPatch, "/api/v1/nodes/1/cascade", `{"exits": [{"node_id": 2, "transport_ip_version": "ipv4"}, {"node_id": 99, "transport_ip_version": "auto"}]}`)
	if code != http.StatusUnprocessableEntity || !strings.Contains(body, "exit_not_found") || !strings.Contains(body, "body.exits[1].node_id") {
		t.Fatalf("an exit that is none of the node's: %d %s", code, body)
	}
	if v := cascadeOf(t, f, "1"); v.Exits[0].TransportIPVersion != "auto" {
		t.Fatalf("a refused patch was written: %+v", v.Exits[0])
	}
	if code, body = f.send(http.MethodPatch, hostRemote, `{"ipv6_host": "2a01:4f8::1"}`); code != http.StatusOK {
		t.Fatalf("%d %s", code, body)
	}
	if code, body = f.send(http.MethodPatch, "/api/v1/nodes/1/cascade", `{"exits": [{"node_id": 2, "transport_ip_version": "ipv6"}]}`); code != http.StatusOK {
		t.Fatalf("IPv6 to an address of the admin's: %d %s", code, body)
	}
	if v := cascadeOf(t, f, "1"); v.Exits[0].TransportIPVersion != "ipv6" || v.Relay != nil {
		t.Fatalf("after: %+v relay %+v", v.Exits[0], v.Relay)
	}
	if _, err := f.st.GetNodeRelay(context.Background(), 1); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("a way to an exit made the node a relay: %v", err)
	}
	rt.health[1], rt.health[2] = reported("2a01:4f8::10", true), reported("2a01:4f8::30", true)
	if v := cascadeOf(t, f, "1"); !v.Exits[0].IPv6Ready || v.Exits[0].AutoIPv6 {
		t.Fatalf("both over IPv6, the exit by address: %+v", v.Exits[0])
	}
	if code, body = f.send(http.MethodPatch, hostRemote, `{"domain": "far.example.com"}`); code != http.StatusOK {
		t.Fatalf("%d %s", code, body)
	}
	if v := cascadeOf(t, f, "1"); !v.Exits[0].IPv6Ready || !v.Exits[0].AutoIPv6 {
		t.Fatalf("both over IPv6, the exit by name: %+v", v.Exits[0])
	}
}

// The panel dials a node's relay over IPv6 when the node has an IPv6 address: a port that
// answers is fine, one a firewall drops is to open, one nothing listens on is an older node,
// and from a panel with no IPv6 of its own it cannot tell.
func TestRelayOverIPv6(t *testing.T) {
	f := newHostFixture(t, false, func(d *Deps) { d.Nodes = nil })
	h := &handlers{d: f.deps}
	exitThroughFar(t, f)
	ctx := context.Background()
	far, _ := f.st.GetNode(ctx, 2)
	if got := h.relayIPv6Items(ctx, far); len(got) != 0 {
		t.Fatalf("no IPv6 address: %+v", got)
	}
	if err := f.st.SetNodeNetwork(ctx, db.SetNodeNetworkParams{Ipv6Host: "2a01:4f8::1", ID: 2}); err != nil {
		t.Fatal(err)
	}
	far, _ = f.st.GetNode(ctx, 2)
	prevPanel, prevDial := panelHasIPv6, dialIPv6
	t.Cleanup(func() { panelHasIPv6, dialIPv6 = prevPanel, prevDial })
	var dialed string
	for _, c := range []struct {
		name         string
		panel        bool
		err          error
		status, code string
	}{
		{"no IPv6 at the panel", false, nil, nodeapi.CheckSkip, "no_route"},
		{"open", true, nil, nodeapi.CheckOK, ""},
		{"dropped", true, &timeoutErr{}, nodeapi.CheckWarn, "closed"},
		{"nothing listens", true, syscall.ECONNREFUSED, nodeapi.CheckWarn, "refused"},
		{"no route", true, syscall.ENETUNREACH, nodeapi.CheckSkip, "no_route"},
	} {
		panelHasIPv6 = func() bool { return c.panel }
		dialIPv6 = func(_ context.Context, addr string) error { dialed = addr; return c.err }
		got := h.relayIPv6Items(ctx, far)
		if len(got) != 1 || got[0].ID != "relay_ipv6" || got[0].Status != c.status || got[0].Code != c.code || got[0].Params["addr"] != "2a01:4f8::1" {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
	if !strings.HasPrefix(dialed, "[2a01:4f8::1]:") {
		t.Fatalf("dialed %s", dialed)
	}
	// A node new enough has its relay listen over IPv6: a refusal there is a firewall's that
	// answers with a reset, not the node's age.
	panelHasIPv6 = func() bool { return true }
	dialIPv6 = func(context.Context, string) error { return syscall.ECONNREFUSED }
	for version, want := range map[string]string{"0.5.2.1-rc.16": "closed", "0.6.0": "closed", "dev": "closed", "0.5.2.1-rc.15": "refused", "": "refused"} {
		h.d.Nodes = versionNodes{version: version}
		got := h.relayIPv6Items(ctx, far)
		if len(got) != 1 || got[0].Code != want || got[0].Fix != map[string]string{"closed": "open_port", "refused": "update_node"}[want] {
			t.Errorf("version %q refused: %+v", version, got)
		}
	}
}

// versionNodes is the runtime of nodes that reported version and nothing else.
type versionNodes struct {
	NodeRuntime
	version string
}

func (n versionNodes) Health(int64) (nodesync.HealthView, bool) {
	return nodesync.HealthView{OK: true, Health: nodeapi.Health{Version: n.version}}, true
}

type timeoutErr struct{}

func (timeoutErr) Error() string { return "i/o timeout" }
func (timeoutErr) Timeout() bool { return true }

// All of a node's traffic goes out over IPv6 alone only from a node that reaches the internet
// over IPv6; IPv6 first falls back by itself and needs nothing.
func TestEgressOverIPv6NeedsIPv6(t *testing.T) {
	rt := &ipv6Runtime{health: map[int64]nodesync.HealthView{}}
	f := newHostFixture(t, false, func(d *Deps) { d.Nodes = rt })
	code, body := f.send(http.MethodPatch, hostRemote, `{"egress_ip_version": "ipv6"}`)
	if code != http.StatusUnprocessableEntity || !strings.Contains(body, "ipv6_no_internet") || !strings.Contains(body, "body.egress_ip_version") {
		t.Fatalf("IPv6 alone without IPv6: %d %s", code, body)
	}
	if code, body = f.send(http.MethodPatch, hostRemote, `{"egress_ip_version": "ipv6-prefer"}`); code != http.StatusOK {
		t.Fatalf("IPv6 first: %d %s", code, body)
	}
	rt.health[2] = reported("2a01:4f8::30", true)
	if code, body = f.send(http.MethodPatch, hostRemote, `{"egress_ip_version": "ipv6"}`); code != http.StatusOK {
		t.Fatalf("IPv6 alone with IPv6: %d %s", code, body)
	}
}
