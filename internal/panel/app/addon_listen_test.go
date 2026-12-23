package app

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mikan/internal/egress"
	"mikan/internal/panel/addons/v3auth"
)

// gatewayAndLocal are the addresses of the listener as config.AddonListeners gives them on a server.
var gatewayAndLocal = []netip.AddrPort{netip.MustParseAddrPort("172.30.0.1:9311"), netip.MustParseAddrPort("127.0.0.1:9311")}

// The addon listener hands the API only its own requests, marked: a browser's, another Host's and a
// path outside /api/v1 never reach it. Either of its addresses is its Host at both sockets, since the
// handler is one, and a name is none (§5.3).
func TestAddonListenerGuards(t *testing.T) {
	var marked, reached bool
	h := addonListener(gatewayAndLocal, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		reached, marked = true, v3auth.OnAddonListener(r.Context())
	}), slog.New(slog.DiscardHandler))
	const path = "/api/v1/users"
	for _, tc := range []struct {
		host, path, origin string
		want               int
	}{
		{"172.30.0.1:9311", path, "", http.StatusOK},
		{"127.0.0.1:9311", path, "", http.StatusOK},
		{"[::ffff:127.0.0.1]:9311", path, "", http.StatusOK},
		{"172.30.0.1:9311", path, "https://evil.example", http.StatusForbidden},
		{"172.30.0.1:9311", "/admin/", "", http.StatusNotFound},
		{"panel.example:9311", path, "", http.StatusMisdirectedRequest},
		{"localhost:9311", path, "", http.StatusMisdirectedRequest},
		{"172.30.0.1:9312", path, "", http.StatusMisdirectedRequest},
		{"172.30.0.1", path, "", http.StatusMisdirectedRequest},
		{"172.30.0.2:9311", path, "", http.StatusMisdirectedRequest},
	} {
		reached, marked = false, false
		r := httptest.NewRequest(http.MethodGet, "http://placeholder"+tc.path, nil)
		r.Host = tc.host
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want || reached != (tc.want == http.StatusOK) || marked != reached {
			t.Errorf("%s%s from %q: status %d, reached %v, marked %v", tc.host, tc.path, tc.origin, w.Code, reached, marked)
		}
	}
}

// testServer is the listener at two addresses whose sockets listen gives, and its log.
func testServer(listen func(context.Context, netip.AddrPort) (net.Listener, error)) (*addonServer, *strings.Builder) {
	var log strings.Builder
	return &addonServer{addrs: gatewayAndLocal, externals: func() int { return 0 }, closePolls: func() {}, over: func() {}, listen: listen, again: time.Millisecond,
		api: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), log: slog.New(slog.NewTextHandler(&log, nil))}, &log
}

// anyPort is a socket of the test's own in the place of an address.
func anyPort(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	return ln
}

// ask is the status of a request to host at the socket of addr.
func ask(addr net.Addr, host string) (int, error) {
	r, err := http.NewRequest(http.MethodGet, "http://"+addr.String()+"/api/v1/users", nil)
	if err != nil {
		return 0, err
	}
	r.Host = host
	client := http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(r)
	if err != nil {
		return 0, err
	}
	return resp.StatusCode, resp.Body.Close()
}

// The gateway is not there before the host has made the bridge: it is tried until it is, while
// 127.0.0.1 is served from the start, and the log says once why and once that it came.
func TestAddonServerWaitsForItsAddress(t *testing.T) {
	gateway, local := anyPort(t), anyPort(t)
	var made atomic.Bool
	var tries atomic.Int64
	s, log := testServer(func(_ context.Context, addr netip.AddrPort) (net.Listener, error) {
		switch {
		case addr == gatewayAndLocal[1]:
			return local, nil
		case made.Load():
			return gateway, nil
		}
		tries.Add(1)
		return nil, errors.New("cannot assign requested address")
	})
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- s.run(ctx) }()
	if code, err := ask(local.Addr(), "172.30.0.1:9311"); code != http.StatusOK || err != nil {
		t.Errorf("127.0.0.1 without the gateway: %d %v", code, err)
	}
	for tries.Load() < 3 {
		time.Sleep(time.Millisecond)
	}
	made.Store(true)
	if code, err := ask(gateway.Addr(), "127.0.0.1:9311"); code != http.StatusOK || err != nil {
		t.Errorf("the gateway once it is there: %d %v", code, err)
	}
	cancel()
	if err := <-served; err != nil {
		t.Error(err)
	}
	if got := log.String(); strings.Count(got, "cannot assign") != 1 || strings.Count(got, "is taken now") != 1 {
		t.Errorf("the log:\n%s", got)
	}
}

// The server itself holds an address to its share of connections: with all of them open and nothing
// asked at them, the next is closed as it comes, and one that ends lets another in.
func TestAddonServerLimitsConnections(t *testing.T) {
	local := anyPort(t)
	s, _ := testServer(func(ctx context.Context, addr netip.AddrPort) (net.Listener, error) {
		if addr == gatewayAndLocal[1] {
			return local, nil
		}
		<-ctx.Done()
		return nil, ctx.Err()
	})
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- s.run(ctx) }()
	open := func() net.Conn {
		conn, err := net.Dial("tcp", local.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		return conn
	}
	// The connections are accepted in the order they were made, so the request below comes after them.
	held := make([]net.Conn, egress.GatewayConnsPerAddress)
	for i := range held {
		held[i] = open()
	}
	if code, err := ask(local.Addr(), "127.0.0.1:9311"); err == nil {
		t.Errorf("a connection past the %d open ones is served: %d", len(held), code)
	}
	_ = held[0].Close()
	again := false
	for deadline := time.Now().Add(10 * time.Second); !again && time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		code, err := ask(local.Addr(), "127.0.0.1:9311") // the server sees the end of the other a moment later
		again = err == nil && code == http.StatusOK
	}
	if !again {
		t.Error("no connection is let in after one ended")
	}
	for _, conn := range held {
		_ = conn.Close()
	}
	cancel()
	if err := <-served; err != nil {
		t.Error(err)
	}
}

// A stop of the panel does not wait for an address that is not there, and ends with what was counted.
func TestAddonServerStopsWhileItWaits(t *testing.T) {
	tried := make(chan struct{}, len(gatewayAndLocal))
	s, _ := testServer(func(context.Context, netip.AddrPort) (net.Listener, error) {
		tried <- struct{}{}
		return nil, errors.New("cannot assign requested address")
	})
	s.again = time.Hour
	polls, counted := false, false
	s.closePolls = func() { polls = true }
	s.over = func() { counted = polls }
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- s.run(ctx) }()
	for range gatewayAndLocal {
		<-tried
	}
	cancel()
	select {
	case err := <-served:
		if err != nil || !polls || !counted {
			t.Errorf("the stop: %v, the polls closed %t, what is counted written after them %t", err, polls, counted)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the stop waits for the address")
	}
}

// comingConns is a listener whose connections come from the addresses of from, one after another.
type comingConns struct {
	net.Listener
	from   []string
	closed int
}

func (c *comingConns) Accept() (net.Conn, error) {
	if len(c.from) == 0 {
		return nil, net.ErrClosed
	}
	addr := c.from[0]
	c.from = c.from[1:]
	return &comingConn{addr: net.TCPAddrFromAddrPort(netip.AddrPortFrom(netip.MustParseAddr(addr), 40000)), of: c}, nil
}

type comingConn struct {
	net.Conn
	addr net.Addr
	of   *comingConns
}

func (c *comingConn) RemoteAddr() net.Addr { return c.addr }

func (c *comingConn) Close() error {
	c.of.closed++
	return nil
}

// An address gets GatewayConnsPerAddress connections at once at both sockets together, and the next is
// closed as it comes; its neighbour has its own. A connection that ends, closed twice as the server may
// do, gives one place back. 127.0.0.1 gets as many for each addon there (§10.2).
func TestAddonConnectionsPerAddress(t *testing.T) {
	const most = egress.GatewayConnsPerAddress
	conns := &addonConns{externals: func() int { return 2 }, open: map[netip.Addr]int{}}
	take := func(from string, n int) (taken []net.Conn, refused int) {
		coming := &comingConns{}
		for range n {
			coming.from = append(coming.from, from)
		}
		ln := limitedListener{Listener: coming, conns: conns}
		for {
			conn, err := ln.Accept()
			if err != nil {
				return taken, coming.closed
			}
			taken = append(taken, conn)
		}
	}
	held, refused := take("172.30.0.5", most-1)
	if len(held) != most-1 || refused != 0 {
		t.Fatalf("%d taken, %d refused of %d", len(held), refused, most-1)
	}
	if got, refused := take("::ffff:172.30.0.5", 3); len(got) != 1 || refused != 2 {
		t.Errorf("at the other socket: %d taken, %d refused; want 1 and 2", len(got), refused)
	}
	if got, _ := take("172.30.0.6", 1); len(got) != 1 {
		t.Error("the neighbour is refused")
	}
	for range 2 {
		_ = held[0].Close()
	}
	if got, _ := take("172.30.0.5", 2); len(got) != 1 {
		t.Errorf("%d taken after one ended, want 1", len(got))
	}
	if got, _ := take("127.0.0.1", 2*most+1); len(got) != 2*most {
		t.Errorf("127.0.0.1: %d taken, want %d for two addons", len(got), 2*most)
	}
}
