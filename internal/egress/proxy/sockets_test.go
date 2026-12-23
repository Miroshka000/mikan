package proxy

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mikan/internal/dnstest"
	"mikan/internal/egress"
)

// loopback is the bridge of a proxy on real sockets: its addons and its hosts are on 127.0.0.1.
var loopback = netip.MustParsePrefix("127.0.0.0/8")

// startOnSockets runs a proxy as it runs on a server, but that a host may be at 127.0.0.1. crm calls
// from there, and may go to the rules' hosts. It gives the proxy's address and its spool.
func startOnSockets(t *testing.T, rules ...egress.Rule) (address, spool string, stop func()) {
	t.Helper()
	s, address, stop := serverOnSockets(t, rules...)
	return address, s.o.SpoolDir, stop
}

func serverOnSockets(t *testing.T, rules ...egress.Rule) (s *Server, address string, stop func()) {
	t.Helper()
	policyDir, spoolDir := t.TempDir(), t.TempDir()
	s, err := New(Options{Listen: netip.MustParseAddrPort("127.0.0.1:0"), Subnet: loopback, PolicyDir: policyDir, SpoolDir: spoolDir,
		Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	policy, err := egress.NewPolicy(egress.Doc{Format: egress.PolicyFormat, Seq: 1,
		Installs: []egress.Installation{{IID: "crm", Addr: "127.0.0.1", Rules: rules, Budget: budget(1 << 30)}}}, loopback)
	if err == nil {
		err = policy.Write(s.policyPath())
	}
	if err != nil {
		t.Fatal(err)
	}
	s.local = egress.NewLocal(egress.Options{Subnet: loopback, Names: s.panelNames,
		Allowed: func(a netip.Addr) bool { return a == netip.MustParseAddr("127.0.0.1") }})
	s.sendOffTime = 2 * time.Second
	bind, bound := s.bind, make(chan string, 1)
	s.bind = func(ctx context.Context) (net.Listener, error) {
		ln, err := bind(ctx)
		if err == nil {
			bound <- ln.Addr().String()
		}
		return ln, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() { defer close(ended); s.Run(ctx) }()
	stop = func() { cancel(); <-ended }
	t.Cleanup(stop)
	return s, <-bound, stop
}

// through is a client as an addon's HTTPS_PROXY makes it. It keeps the last answer to a CONNECT.
func through(proxy string) (*http.Client, *atomic.Pointer[http.Response]) {
	var answer atomic.Pointer[http.Response]
	transport := &http.Transport{
		Proxy:           http.ProxyURL(&url.URL{Scheme: "http", Host: proxy}),
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		OnProxyConnectResponse: func(_ context.Context, _ *url.URL, _ *http.Request, resp *http.Response) error {
			answer.Store(resp)
			return nil
		},
	}
	return &http.Client{Transport: transport, Timeout: 20 * time.Second}, &answer
}

func portOf(t *testing.T, address string) int {
	t.Helper()
	_, port, err := net.SplitHostPort(address)
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// The proxy between real ends: net/http with a proxy on one side, an HTTPS server on the other,
// and the dialer, the resolver and the listener as they are on a server.
func TestOverSockets(t *testing.T) {
	host := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "for "+r.Host+": ")
		_, _ = io.Copy(w, r.Body)
	}))
	host.EnableHTTP2 = true
	host.TLS = &tls.Config{CurvePreferences: []tls.CurveID{tls.CurveP256}} // so it asks for a second ClientHello
	host.StartTLS()
	defer host.Close()
	nobody, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := portOf(t, nobody.Addr().String())
	nobody.Close()
	port := portOf(t, host.Listener.Addr().String())
	queries := dnstest.Resolve(t, map[string]string{"api.acme.dev": "127.0.0.1", "a.example.com": "127.0.0.1", "b.example.com": "127.0.0.2", "evil.example": "127.0.0.1"})
	proxy, spool, stop := startOnSockets(t, egress.Rule{Host: "api.acme.dev", Ports: []int{port, closed}}, egress.Rule{Host: "*.example.com", Ports: []int{port}})

	want := map[string]int64{}
	for _, c := range []struct {
		host    string
		port    int
		code    egress.Code
		queries bool
	}{
		{"api.acme.dev", port, egress.CodeOK, true},
		{"a.example.com", port, egress.CodeOK, true},
		{"evil.example", port, egress.CodeHost, false},
		{"example.com", port, egress.CodeHost, false},
		{"a.example.com", closed, egress.CodePort, false},
		{"b.example.com", port, egress.CodeAddress, true},
		{"nowhere.example.com", port, egress.CodeDNS, true},
		{"api.acme.dev", closed, egress.CodeConnect, false}, // the answer of before stands
	} {
		target := net.JoinHostPort(c.host, strconv.Itoa(c.port))
		before := queries.Load()
		client, answer := through(proxy)
		resp, err := client.Post("https://"+target+"/"+secret+"?token="+secret, "text/plain", strings.NewReader("a body"))
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if string(body) != "for "+target+": a body" {
				t.Errorf("%s: %q", target, body)
			}
		}
		client.CloseIdleConnections()
		if (err == nil) != (c.code == egress.CodeOK) {
			t.Errorf("%s: %v, want %s", target, err, c.code)
		}
		got := answer.Load()
		if got == nil || c.code == egress.CodeOK && got.StatusCode != http.StatusOK || c.code != egress.CodeOK && got.StatusCode != egress.Statuses[c.code] {
			t.Errorf("%s: the answer %+v, want %s", target, got, c.code)
		}
		if asked := queries.Load() != before; asked != c.queries {
			t.Errorf("%s: DNS was asked: %v", target, asked)
		}
		want["crm "+target+" "+string(c.code)]++
	}
	stop()
	batch := takeSpool(t, spool)
	if got := counts(batch.Rows); !maps.Equal(got, want) {
		t.Errorf("the journal has %v\nwant %v", got, want)
	}
	var carried int64
	for _, r := range batch.Rows {
		if (r.Up > 0 && r.Down > 0) != (r.Result == egress.CodeOK) {
			t.Errorf("%+v", r)
		}
		carried += r.Up + r.Down
	}
	var counted int64
	for _, r := range batch.Readings {
		counted = max(counted, r.Bytes)
	}
	if counted != carried {
		t.Errorf("%d bytes on the odometer, %d in the journal", counted, carried)
	}
}

// A side that has said its last word may still listen: the end of one way does not end the other.
func TestHalfClosedTunnel(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	cert := identity(t)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		far := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{cert}})
		got, err := io.ReadAll(far)
		if err != nil {
			return
		}
		// TLS has ended this way, and now TCP does.
		if n, err := conn.Read(make([]byte, 1)); n != 0 || !errors.Is(err, io.EOF) {
			t.Errorf("the host reads %d bytes more: %v", n, err)
		}
		_, _ = io.WriteString(far, "got "+strconv.Itoa(len(got)))
	}()
	port := portOf(t, ln.Addr().String())
	dnstest.Resolve(t, map[string]string{"api.acme.dev": "127.0.0.1"})
	proxy, _, _ := startOnSockets(t, egress.Rule{Host: "api.acme.dev", Ports: []int{port}})

	conn := dialProxy(t, proxy)
	if _, err := io.WriteString(conn, "CONNECT api.acme.dev:"+strconv.Itoa(port)+" HTTP/1.1\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(conn, make([]byte, len(established))); err != nil {
		t.Fatal(err)
	}
	near := tls.Client(conn, &tls.Config{ServerName: "api.acme.dev", InsecureSkipVerify: true})
	if _, err := near.Write(make([]byte, 100)); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(near.CloseWrite(), conn.CloseWrite()); err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(near); err != nil || string(got) != "got 100" {
		t.Errorf("%q %v", got, err)
	}
}

// A client that stops reading costs the proxy its buffers and no more: the kernel does not let them
// grow, however much the host has to send. Of its memory the kernel tells Go nothing.
func TestStalledTunnelHoldsLittle(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	cert, sent := identity(t), make(chan int64, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		boundBuffers(conn, clientBuffer, clientBuffer)
		counted := &tapped{Conn: conn}
		far := tls.Server(counted, &tls.Config{Certificates: []tls.Certificate{cert}})
		if err := far.Handshake(); err != nil {
			t.Error(err)
		}
		piece := make([]byte, chunk)
		for err == nil {
			_ = conn.SetWriteDeadline(time.Now().Add(time.Second)) // the way is full by then
			_, err = far.Write(piece)
		}
		sent <- counted.sent.Load()
	}()
	port := portOf(t, ln.Addr().String())
	dnstest.Resolve(t, map[string]string{"api.acme.dev": "127.0.0.1"})
	proxy, _, _ := startOnSockets(t, egress.Rule{Host: "api.acme.dev", Ports: []int{port}})

	conn := dialProxy(t, proxy)
	boundBuffers(conn, clientBuffer, clientBuffer)
	if _, err := io.WriteString(conn, "CONNECT api.acme.dev:"+strconv.Itoa(port)+" HTTP/1.1\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(conn, make([]byte, len(established))); err != nil {
		t.Fatal(err)
	}
	if err := tls.Client(conn, &tls.Config{ServerName: "api.acme.dev", InsecureSkipVerify: true}).Handshake(); err != nil {
		t.Fatal(err)
	}
	// The buffers of both ends are the test's own, and no larger than the proxy's.
	if n := <-sent; n > 2*tunnelMemory {
		t.Errorf("the host got rid of %d bytes nobody reads", n)
	}
}

func dialProxy(t *testing.T, proxy string) *net.TCPConn {
	t.Helper()
	conn, err := net.Dial("tcp", proxy)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
		t.Fatal(err)
	}
	return conn.(*net.TCPConn)
}

// A client may send its ClientHello, and more, along with the CONNECT. Refused, it still gets the
// answer, and at once: a connection closed over bytes nobody has read would be reset.
func TestRefusalReachesAHastyClient(t *testing.T) {
	proxy, _, _ := startOnSockets(t)
	start := time.Now()
	for range 10 {
		conn := dialProxy(t, proxy)
		sent := "CONNECT evil.example:443 HTTP/1.1\r\n\r\n" + strings.Repeat("x", 3*egress.ConnectMaxBytes)
		if _, err := io.WriteString(conn, sent); err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(conn)
		if err != nil || !strings.Contains(string(got), egress.RefusedHeader+": "+string(egress.CodeHost)) {
			t.Errorf("%q %v", got, err)
		}
		conn.Close()
	}
	if took := time.Since(start); took > answerTimeout*5 {
		t.Errorf("ten answers took %s: the client waits for the end of each", took)
	}
}

// The proxy that New makes knows its server: the bridge is closed to it, whatever addresses that
// has, and so are the addresses the panel's names lead to.
func TestNewKnowsItsServer(t *testing.T) {
	dnstest.Resolve(t, map[string]string{"panel.example.net": "198.41.9.9"})
	bridge := netip.MustParsePrefix("11.78.0.0/24")
	s, err := New(Options{Subnet: bridge, SpoolDir: t.TempDir(), Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	policy, err := egress.NewPolicy(egress.Doc{Format: egress.PolicyFormat, Seq: 1, Closed: egress.Closed{Panel: []string{"panel.example.net"}}}, bridge)
	if err != nil {
		t.Fatal(err)
	}
	s.policy.Store(policy)
	go s.local.Run(t.Context())
	closed := func(addr string) bool { return egress.AddrPolicy(policy, s.local)(netip.MustParseAddr(addr)) != nil }
	for deadline := time.Now().Add(20 * time.Second); !closed("198.41.9.9") && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	for addr, want := range map[string]bool{"198.41.9.9": true, "198.41.9.8": false, "11.78.0.5": true, "11.78.1.5": false} {
		if got := closed(addr); got != want {
			t.Errorf("%s: closed %v, want %v", addr, got, want)
		}
	}
}

// A proxy without the directory of its spool does not start: what it lets out would go unseen.
func TestNoSpool(t *testing.T) {
	if s, err := New(Options{SpoolDir: t.TempDir() + "/gone"}); s != nil || err == nil {
		t.Errorf("%v %v", s, err)
	}
	if _, err := ReadStatus(t.TempDir()); err == nil || errors.Is(err, io.EOF) {
		t.Errorf("a proxy that never ran: %v", err)
	}
}
