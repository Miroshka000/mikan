package node

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/metacubex/mihomo/hub/executor"
	"github.com/metacubex/mihomo/listener"

	"mikan/internal/nodeapi"
	"mikan/internal/proto"
)

// The relay listens on both families where the server has IPv6, so another node may come
// over it, and on IPv4 alone where IPv6 is off in the kernel; either way the core takes it.
func TestRelayListensOnBothFamilies(t *testing.T) {
	prev := canListenIPv6
	t.Cleanup(func() { canListenIPv6 = prev })
	r := cascadeState(t).Relay
	for v6, want := range map[bool]string{true: "::", false: "0.0.0.0"} {
		canListenIPv6 = func() bool { return v6 }
		l, err := relayListener(r, proto.Cert{}, 0)
		if err != nil {
			t.Fatal(err)
		}
		if l["listen"] != want {
			t.Fatalf("IPv6 %v: the relay listens on %v, want %s", v6, l["listen"], want)
		}
		if _, err := listener.ParseListener(l); err != nil {
			t.Fatalf("IPv6 %v: the core refuses the relay: %v", v6, err)
		}
	}
}

// A look at the node's IPv6: the first public IPv6 address of the server, never loopback,
// link-local or a private one, and whether a connect over IPv6 to one of the probes goes
// through. A server without a public address is not dialed at all.
func TestIPv6Look(t *testing.T) {
	ctx := context.Background()
	var dials atomic.Int32
	w := ipv6Watch{
		addrs: func() ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("203.0.113.7"), netip.MustParseAddr("::1"), netip.MustParseAddr("fe80::1"),
				netip.MustParseAddr("fd00::5"), netip.MustParseAddr("::ffff:198.51.100.1"), netip.MustParseAddr("2a01:4f8:c17::1")}, nil
		},
		dial: func(_ context.Context, addr string) error {
			dials.Add(1)
			if addr == ipv6Probes[0] {
				return errors.New("timeout")
			}
			return nil
		},
	}
	s := w.lookNow(ctx)
	if s.Addr != "2a01:4f8:c17::1" || !s.OK || dials.Load() != 2 || s.CheckedAt.IsZero() {
		t.Fatalf("a public address, the second probe answers: %+v after %d dials", s, dials.Load())
	}
	if it := ipv6DiagItem(s); it.ID != "ipv6" || it.Status != nodeapi.CheckOK || it.Params["addr"] != s.Addr {
		t.Fatalf("diag: %+v", it)
	}
	w.dial = func(context.Context, string) error { return errors.New("network is unreachable") }
	if s = w.lookNow(ctx); s.Addr == "" || s.OK {
		t.Fatalf("no probe answers: %+v", s)
	}
	if it := ipv6DiagItem(s); it.Status != nodeapi.CheckWarn || it.Code != "unreachable" {
		t.Fatalf("diag of an address the internet does not answer over: %+v", it)
	}
	dials.Store(0)
	w.addrs = func() ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("fd00::5"), netip.MustParseAddr("203.0.113.7")}, nil
	}
	w.dial = func(context.Context, string) error { dials.Add(1); return nil }
	if s = w.lookNow(ctx); s.Addr != "" || s.OK || dials.Load() != 0 {
		t.Fatalf("no public IPv6: %+v, %d dials", s, dials.Load())
	}
	if it := ipv6DiagItem(s); it.Status != nodeapi.CheckSkip || it.Code != "none" {
		t.Fatalf("diag without IPv6: %+v", it)
	}
}

// Health never waits on a dial: the first asks start one look in the background and get
// nothing yet, the next get its answer, and a fresh answer is not looked at again.
func TestIPv6StatusLooksInTheBackground(t *testing.T) {
	release := make(chan struct{})
	var looks atomic.Int32
	w := &ipv6Watch{
		addrs: func() ([]netip.Addr, error) { return []netip.Addr{netip.MustParseAddr("2a01:4f8:c17::1")}, nil },
		dial: func(context.Context, string) error {
			looks.Add(1)
			<-release
			return nil
		},
	}
	if w.status() != nil || w.status() != nil {
		t.Fatal("an answer before the first look")
	}
	close(release)
	deadline := time.Now().Add(5 * time.Second)
	for w.status() == nil && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if s := w.status(); s == nil || !s.OK || looks.Load() != 1 {
		t.Fatalf("after the look: %+v, %d looks", s, looks.Load())
	}
}

// The way straight out takes the state's IP version: a direct outbound of the core of its
// own, as the core's DIRECT cannot be redefined (a proxy of the config named DIRECT is
// refused), and the last rule and the payment renewals go there. With none, dual or a word
// the node does not know, DIRECT stays the way out as before.
func TestEgressIPVersion(t *testing.T) {
	redefined := []byte(`{"mode":"rule","proxies":[{"name":"DIRECT","type":"direct","ip-version":"ipv4"}],"rules":["MATCH,DIRECT"]}`)
	if _, err := executor.ParseWithBytes(redefined); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("a proxy named DIRECT: %v", err)
	}
	for _, c := range []struct{ version, way string }{
		{"ipv4", egressProxy}, {"ipv6-prefer", egressProxy}, {"", "DIRECT"}, {"dual", "DIRECT"}, {"ipv5", "DIRECT"},
	} {
		st := nodeapi.DesiredState{EgressIPVersion: c.version}
		raw, _, err := buildConfig(st, proto.Cert{}, false, "")
		if err != nil {
			t.Fatal(err)
		}
		var cfg struct {
			Proxies []map[string]any `json:"proxies"`
			Rules   []string         `json:"rules"`
		}
		if err := json.Unmarshal(raw, &cfg); err != nil {
			t.Fatal(err)
		}
		if last := cfg.Rules[len(cfg.Rules)-1]; last != "MATCH,"+c.way {
			t.Errorf("%q: the last rule is %s", c.version, last)
		}
		parsed, err := executor.ParseWithBytes(raw)
		if err != nil {
			t.Fatalf("%q: the core refuses the config: %v", c.version, err)
		}
		p, ok := parsed.Proxies[egressProxy]
		if ok != (c.way == egressProxy) {
			t.Fatalf("%q: EGRESS in the core's proxies %v", c.version, ok)
		}
		if ok && !strings.Contains(string(mustJSON(t, cfg.Proxies)), `"ip-version":"`+c.version+`"`) || ok && p.Type().String() != "Direct" {
			t.Fatalf("%q: the way out %v %v", c.version, cfg.Proxies, p.Type())
		}
	}
	// A change of the version alone gives the core its outbounds again.
	if outboundKey(nodeapi.DesiredState{EgressIPVersion: "ipv4"}, routing{}) == outboundKey(nodeapi.DesiredState{}, routing{}) {
		t.Fatal("the outbounds' key does not follow the way out")
	}
	pay := nodeapi.DesiredState{EgressIPVersion: "ipv4", PaymentAccess: &nodeapi.PaymentAccess{Inbound: "in"}}
	if way := paymentWayOut(pay); way != egressProxy {
		t.Fatalf("the renewals go out by %s", way)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
