package node

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/metacubex/mihomo/adapter"
	"github.com/metacubex/mihomo/adapter/outboundgroup"
	"github.com/metacubex/mihomo/component/egress"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/hub/executor"
	"github.com/metacubex/mihomo/tunnel"

	"mikan/internal/nodeapi"
)

// startNode starts a node of its own; it drops its state when the test ends.
func startNode(t *testing.T, allowPrivate bool) *Engine {
	t.Helper()
	e, err := Start(Options{DataDir: t.TempDir(), Version: "test", AllowPrivate: allowPrivate, Log: quiet()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = e.Apply(nodeapi.DesiredState{Revision: 99}) })
	return e
}

func mustApply(t *testing.T, e *Engine, st nodeapi.DesiredState) {
	t.Helper()
	if _, err := e.Apply(st); err != nil {
		t.Fatal(err)
	}
}

// closedPort is a TCP port on the loopback nobody listens on: a dial there is refused at once.
func closedPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	return port
}

// groupState sends a.example to a url-test group of one external proxy on the loopback,
// whose health checks are refused at once.
func groupState(revision int64, port, interval int) nodeapi.DesiredState {
	return nodeapi.DesiredState{
		Revision:     revision,
		ExtOutbounds: []nodeapi.ExtOutbound{{Name: "EXT-1", Type: nodeapi.ExtSOCKS5, Server: "127.0.0.1", Port: port}},
		ProxyGroups:  []nodeapi.ProxyGroup{{Name: "GRP-1", Strategy: nodeapi.GroupURLTest, Members: []string{"EXT-1"}, IntervalSec: interval}},
		RoutingRules: []nodeapi.RoutingRule{{ID: 1, DomainSuffixes: []string{"a.example"}, Target: "GRP-1"}},
	}
}

// checked waits for the first health check of the applied config to have tried proxy name. The
// check dials on a goroutine of its own and reads the core's globals, which every apply sets
// again, and a dial through the group reads its result: its result read here, under the lock
// it was written with, puts the check before whatever the test does next.
func checked(t *testing.T, name string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if p, ok := tunnel.Proxies()[name]; ok && len(p.ExtraDelayHistories()[nodeapi.DefaultTestURL].History) > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no health check has tried %s", name)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// goroutinesDownTo waits for the process to run at most n goroutines.
func goroutinesDownTo(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > n {
		if time.Now().After(deadline) {
			t.Fatalf("%d goroutines, want at most %d", runtime.NumGoroutine(), n)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// The health checks of a group stop when another config replaces it: a node whose admin edits
// the routing all day must not pile up a goroutine per edit.
func TestGroupHealthChecksStop(t *testing.T) {
	e := startNode(t, true)
	port := closedPort(t)
	mustApply(t, e, nodeapi.DesiredState{Revision: 1})
	time.Sleep(100 * time.Millisecond)
	base := runtime.NumGoroutine()
	for i := range 6 {
		mustApply(t, e, groupState(int64(2+i), port, 60+i))
		checked(t, "EXT-1")
	}
	// One group runs: its health check, and a check in flight at most.
	goroutinesDownTo(t, base+2)
	mustApply(t, e, nodeapi.DesiredState{Revision: 10})
	goroutinesDownTo(t, base)
}

// Probe asks about the routing's external proxies and groups of the applied config, and
// nothing else of it.
func TestProbeKnowsTheRouting(t *testing.T) {
	e := startNode(t, true)
	mustApply(t, e, groupState(1, closedPort(t), 300))
	checked(t, "EXT-1")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for name, want := range map[string]bool{"EXT-1": true, "GRP-1": true, guardedPrefix: false, "EXT-2": false, "DIRECT": false} {
		r, known := e.Probe(ctx, name)
		if known != want {
			t.Errorf("%s known: %v", name, known)
		}
		// Nothing listens behind the proxy: the check fails, and says where.
		if known && (r.OK || r.Error == "" || r.LatencyMs != 0) {
			t.Errorf("%s: %+v", name, r)
		}
	}
}

// The guarded way refuses what the egress guard refuses, for any connection: the server's
// own networks are out of reach of an external proxy's dial and of a group's health check.
func TestGuardedWayRefusesTheNodesNetwork(t *testing.T) {
	port := echoTCP(t)
	way, err := adapter.ParseProxy(guardedWayConfig(guardedPrefix))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	dst := func() *C.Metadata { return &C.Metadata{Type: C.INNER, NetWork: C.TCP, DstIP: loopback, DstPort: port} }
	c, err := way.DialContext(ctx, dst())
	if err != nil {
		t.Fatalf("the plain way: %v", err)
	}
	_ = c.Close()
	if _, err := (guardedDirect{way.Adapter()}).DialContext(ctx, dst()); !errors.Is(err, egress.ErrBlocked) {
		t.Fatalf("the guarded way reached the loopback: %v", err)
	}
	if _, err := (guardedDirect{way.Adapter()}).ListenPacketContext(ctx, &C.Metadata{Type: C.INNER, NetWork: C.UDP, DstIP: loopback, DstPort: port}); err != nil {
		t.Fatalf("UDP: %v", err)
	}
}

// The guard goes on the very proxies the groups hold, and not on a test bench's node.
func TestGuardDialsInPlace(t *testing.T) {
	raw, _, err := buildConfig(routingState(t), testCert, false, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, allowPrivate := range []bool{false, true} {
		cfg, err := executor.ParseWithBytes(raw)
		if err != nil {
			t.Fatal(err)
		}
		if err := guardDials(cfg.Proxies, allowPrivate); err != nil {
			t.Fatal(err)
		}
		way := cfg.Proxies[guardedPrefix]
		if _, guarded := way.(*adapter.Proxy).ProxyAdapter.(guardedDirect); guarded == allowPrivate {
			t.Fatalf("allowPrivate %v: the way is guarded: %v", allowPrivate, guarded)
		}
		group, _ := cfg.Proxies["GRP-1"].Adapter().(outboundgroup.ProxyGroup)
		if group == nil || !slices.Contains(group.Proxies(), way) {
			t.Fatal("GRP-1 does not hold the guarded way")
		}
	}
}

// An external proxy dials its server through the guarded way: an address no host on the
// internet holds is refused when the proxy connects, though it passed the checks as text, and
// the one-off check names it as the cause.
func TestExternalProxyDialsGuarded(t *testing.T) {
	e := startNode(t, false)
	st := groupState(1, 1080, 300)
	st.ExtOutbounds[0].Server = "203.0.113.10" // documentation: public as text, refused by the guard
	mustApply(t, e, st)
	checked(t, "EXT-1")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	r, known := e.Probe(ctx, "EXT-1")
	if !known || r.OK || !strings.Contains(r.Detail, "egress guard") {
		t.Fatalf("%v %+v", known, r)
	}
	r, err := e.ProbeExt(ctx, st.ExtOutbounds[0])
	if err != nil || r.OK || !strings.Contains(r.Detail, "egress guard") || r.Error != causeProxyPrivate {
		t.Fatalf("one-off: %+v %v", r, err)
	}
}

func TestProbeExtRefusesWhatCannotRun(t *testing.T) {
	e := startNode(t, false)
	var ne *nodeapi.Error
	_, err := e.ProbeExt(context.Background(), nodeapi.ExtOutbound{Type: nodeapi.ExtSOCKS5, Server: "10.0.0.1", Port: 1080})
	if !errors.As(err, &ne) || ne.Code != nodeapi.CodeInvalidExt || ne.Message != "server" {
		t.Fatalf("%v", err)
	}
}

// The names of the external proxies are looked up before the apply: one that leads into the
// node's network fails closed, and Health says so. Health always says how the routing went.
func TestApplyLooksTheNamesUp(t *testing.T) {
	e := startNode(t, false)
	if r := e.Health().Routing; r == nil || r.Rules != 0 || r.Geo != nil {
		t.Fatalf("before a state: %+v", r)
	}
	asked := []string{}
	e.resolve = func(_ context.Context, host string) ([]netip.Addr, error) {
		asked = append(asked, host)
		return []netip.Addr{mustAddr("127.0.0.1")}, nil
	}
	st := groupState(1, 1080, 300)
	st.ExtOutbounds[0].Server = "proxy.example.com"
	mustApply(t, e, st)
	r := e.Health().Routing
	want := []nodeapi.RoutingSkip{
		{Name: "EXT-1", Reason: nodeapi.SkipExtPrivate},
		{Name: "GRP-1", Reason: nodeapi.SkipTargetMissing},
		{Rule: 1, Reason: nodeapi.SkipTargetMissing},
	}
	if !slices.Equal(asked, []string{"proxy.example.com"}) || r.Rules != 1 || !slices.Equal(r.Skipped, want) {
		t.Fatalf("asked %v, status %+v", asked, r)
	}
	if _, known := e.Probe(context.Background(), "EXT-1"); known {
		t.Fatal("a proxy left out is probed")
	}
}

// The panel's client and the node's API agree: a geo base goes with its hash in a header, and
// a refusal comes back as the node's code.
func TestRoutingOverTheAPI(t *testing.T) {
	e := startNode(t, true)
	sock := filepath.Join(t.TempDir(), "node.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: Handler(e, quiet()), ReadHeaderTimeout: time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	c := nodeapi.NewUnixClient(sock)
	ctx := context.Background()

	site := geositeBase([]string{"CN", "cn.example"})
	asset := nodeapi.GeoAsset{SHA256: sha(site), Size: int64(len(site))}
	if err := c.PutGeo(ctx, nodeapi.GeoSite, bytes.NewReader(site), asset); err != nil {
		t.Fatal(err)
	}
	if h, err := c.Health(ctx); err != nil || h.Routing == nil || h.Routing.Geo[nodeapi.GeoSite] != asset.SHA256 {
		t.Fatalf("health: %+v %v", h.Routing, err)
	}
	var ne *nodeapi.Error
	err = c.PutGeo(ctx, nodeapi.GeoSite, bytes.NewReader(site), nodeapi.GeoAsset{SHA256: sha([]byte("x")), Size: asset.Size})
	if !errors.As(err, &ne) || ne.Code != "geo_sha256_mismatch" {
		t.Fatalf("another hash: %v", err)
	}
	var se *nodeapi.StatusError
	if err := c.PutGeo(ctx, "asn", bytes.NewReader(site), asset); !errors.As(err, &ne) || ne.Code != "bad_geo_kind" || errors.As(err, &se) {
		t.Fatalf("another kind: %v", err)
	}
	_, err = c.ProbeExt(ctx, nodeapi.ExtOutbound{Name: "EXT-1", Type: "wireguard", Server: "203.0.113.1", Port: 1})
	if !errors.As(err, &ne) || ne.Code != nodeapi.CodeInvalidExt || ne.Message != "type" {
		t.Fatalf("a proxy of no type: %v", err)
	}
}
