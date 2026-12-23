package proxy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"mikan/internal/egress"
	"mikan/internal/pace"
	"mikan/internal/panel/safefetch"
)

var (
	testSubnet = netip.MustParsePrefix("172.30.0.0/24")
	hostAddr   = netip.MustParseAddr("198.41.0.4")   // where api.acme.dev is
	serverAddr = netip.MustParseAddr("203.0.114.77") // of the proxy's own server
)

// connectLine is a request for a tunnel that testDoc lets crm have.
const connectLine = "CONNECT api.acme.dev:443 HTTP/1.1\r\n\r\n"

// testDoc is the policy of the tests: crm has a list, idle has none, and so no budget either, as
// the panel makes it.
func testDoc() egress.Doc {
	return egress.Doc{
		Format: egress.PolicyFormat, Seq: 1,
		Closed: egress.Closed{Panel: []string{"panel.example.net"}, Nodes: []string{"n1.example.net", "n2.nodes.example"}, Addrs: []string{"203.0.114.7"}},
		Installs: []egress.Installation{
			{IID: "crm", Addr: addrA.String(), Budget: budget(1 << 30), Rules: []egress.Rule{
				{Host: "api.acme.dev"}, {Host: "mail.acme.dev", Ports: []int{465}}, {Host: "*.example.com"},
				{Host: "*.telegram.org"}, {Host: "*.example.net"},
			}},
			{IID: "idle", Addr: addrB.String(), Budget: budget(0)},
		},
	}
}

func budget(limit int64) egress.Budget {
	return egress.Budget{Day: egress.Day(time.Now()), Limit: limit}
}

// world is a proxy at work with all that is around it: addons, hosts, DNS and the panel are the
// test's. Its connections are pipes, so it lives in a bubble of synctest and its hours pass at
// once.
type world struct {
	t *testing.T
	*Server
	log  *logged
	ln   *pipes
	stop func()

	mu        sync.Mutex
	names     map[string][]string // what DNS knows
	asked     []string            // the names it was asked for
	down      map[string]bool     // addresses nobody answers at
	delay     time.Duration       // how long a connection takes
	serveHost func(net.Conn)      // a host, once it has a connection
	reached   []*tapped           // the connections to hosts
}

// startWorld runs a proxy with the policy of doc until the end of the test.
func startWorld(t *testing.T, doc egress.Doc) *world {
	t.Helper()
	w := newWorld(t)
	w.policyIs(doc)
	w.start()
	return w
}

// newWorld is a proxy that does not run yet and has no policy.
func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, log: new(logged), ln: newPipes(), down: map[string]bool{}, serveHost: echo(t), names: map[string][]string{
		"api.acme.dev": {hostAddr.String()}, "mail.acme.dev": {hostAddr.String()}, "a.example.com": {hostAddr.String()},
	}}
	w.Server = w.newServer(t.TempDir(), t.TempDir())
	return w
}

func (w *world) newServer(policyDir, spoolDir string) *Server {
	w.t.Helper()
	log := slog.New(slog.NewTextHandler(w.log, nil))
	s, err := New(Options{Subnet: testSubnet, PolicyDir: policyDir, SpoolDir: spoolDir, Log: log})
	if err != nil {
		w.t.Fatal(err)
	}
	s.local = egress.NewLocal(egress.Options{Subnet: testSubnet, Names: s.panelNames, Lookup: w.lookup, Interfaces: w.interfaces, Log: log})
	s.bind = func(context.Context) (net.Listener, error) { return w.ln, nil }
	s.dial = w.connectHost
	return s
}

// start runs the proxy; stop ends it, and so does the end of the test.
func (w *world) start() {
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		w.Run(ctx)
	}()
	w.stop = sync.OnceFunc(func() { cancel(); <-ended })
	w.t.Cleanup(w.stop)
}

// wait lets d go by, and what the proxy has to do in it.
func (w *world) wait(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

// restart is the proxy anew, with the directories it had.
func (w *world) restart() {
	w.stop()
	w.ln = newPipes()
	w.Server = w.newServer(w.o.PolicyDir, w.o.SpoolDir)
	w.start()
}

// policyIs puts the policy into its file, as the panel does.
func (w *world) policyIs(doc egress.Doc) {
	w.t.Helper()
	p, err := egress.NewPolicy(doc, testSubnet)
	if err == nil {
		err = p.Write(w.policyPath())
	}
	if err != nil {
		w.t.Fatal(err)
	}
}

// know is what DNS says of a name from now on; no address: there is no such name.
func (w *world) know(name string, addrs ...string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.names[name] = addrs
}

// breaks: nobody answers at addr.
func (w *world) breaks(addr string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.down[addr] = true
}

// takes is how long a connection takes from now on.
func (w *world) takes(d time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.delay = d
}

// hostIs is what a host does with its connections from now on.
func (w *world) hostIs(serve func(net.Conn)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.serveHost = serve
}

func (w *world) lookup(_ context.Context, name string) ([]netip.Addr, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.resolve(name)
}

// resolve answers as DNS does; w.mu is held.
func (w *world) resolve(name string) ([]netip.Addr, error) {
	var out []netip.Addr
	for _, a := range w.names[name] {
		out = append(out, netip.MustParseAddr(a))
	}
	if len(out) == 0 {
		return nil, &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
	}
	return out, nil
}

func (w *world) interfaces() ([]net.Addr, error) {
	own := []net.Addr{&net.IPNet{IP: net.IPv4(127, 0, 0, 1), Mask: net.CIDRMask(8, 32)}}
	for _, a := range []string{serverAddr.String(), "2a01:4f8:c0c:1::1"} {
		own = append(own, &net.IPAddr{IP: net.ParseIP(a)})
	}
	return own, nil
}

// connectHost stands in for safefetch.Dialer: it asks DNS, then tries each address, the ones the
// policy lets it.
func (w *world) connectHost(ctx context.Context, policy safefetch.Policy, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	w.mu.Lock()
	name, rooted := strings.CutSuffix(host, ".")
	if !rooted {
		w.t.Errorf("%s would be tried in the search domains", host)
	}
	w.asked = append(w.asked, name)
	list, err := w.resolve(name)
	delay := w.delay
	w.mu.Unlock()
	if !pace.Sleep(ctx, min(delay, egress.DialTimeout)) {
		return nil, ctx.Err()
	}
	if delay >= egress.DialTimeout {
		return nil, &net.OpError{Op: "dial", Err: os.ErrDeadlineExceeded}
	}
	for _, a := range list {
		if bad := policy(a); bad != nil {
			err = errors.Join(err, fmt.Errorf("%w: %s", bad, a))
			continue
		}
		if w.isDown(a) {
			err = errors.Join(err, &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED})
			continue
		}
		return w.connected(net.JoinHostPort(a.String(), port)), nil
	}
	return nil, err
}

func (w *world) isDown(a netip.Addr) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.down[a.String()]
}

func (w *world) connected(address string) net.Conn {
	near, far := net.Pipe()
	host := &tapped{Conn: far}
	w.mu.Lock()
	w.reached = append(w.reached, host)
	serve := w.serveHost
	w.mu.Unlock()
	go func() {
		defer far.Close()
		serve(host)
	}()
	return &pipeEnd{Conn: near, remote: tcpAddr(address)}
}

// hosts are the connections the proxy has made so far.
func (w *world) hosts() []*tapped {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.reached)
}

func (w *world) lookups() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.asked)
}

// from opens a connection to the proxy from an address on the bridge.
func (w *world) from(addr netip.Addr) *addon {
	near, far := net.Pipe()
	w.ln.conns <- &pipeEnd{Conn: far, remote: tcpAddr(netip.AddrPortFrom(addr, 40000).String())}
	w.t.Cleanup(func() { near.Close() })
	conn := &tapped{Conn: near}
	return &addon{tapped: conn, r: bufio.NewReader(conn), w: w}
}

// addon is a connection to the proxy as an addon sees it.
type addon struct {
	*tapped
	r *bufio.Reader
	w *world
}

func (a *addon) Read(b []byte) (int, error) { return a.r.Read(b) }

// ask sends raw and gives the answer; nil: the proxy hung up without one.
func (a *addon) ask(raw string) *http.Response {
	a.w.t.Helper()
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		_, _ = io.WriteString(a, raw)
	}()
	resp, err := http.ReadResponse(a.r, &http.Request{Method: http.MethodConnect})
	if err != nil {
		if !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.ErrClosedPipe) && !errors.Is(err, io.EOF) {
			a.w.t.Errorf("%q: the answer: %v", raw, err)
		}
		a.Close()
		<-sent
		return nil
	}
	if resp.StatusCode == http.StatusOK {
		<-sent
	}
	return resp
}

// connect asks for target and gives the code of the answer: CodeOK for a tunnel, "" for a
// connection that was closed.
func (a *addon) connect(target string) egress.Code {
	a.w.t.Helper()
	return codeOf(a.ask("CONNECT " + target + " HTTP/1.1\r\nHost: " + target + "\r\n\r\n"))
}

// codeOf is the contract's word for an answer.
func codeOf(resp *http.Response) egress.Code {
	switch {
	case resp == nil:
		return ""
	case resp.StatusCode == http.StatusOK:
		return egress.CodeOK
	case resp.Header.Get(egress.RefusedHeader) != "":
		return egress.Code(resp.Header.Get(egress.RefusedHeader))
	}
	for _, code := range []egress.Code{egress.CodeDNS, egress.CodeConnect, egress.CodeTimeout} {
		if egress.Statuses[code] == resp.StatusCode {
			return code // dns and connect have one status: the journal tells them apart
		}
	}
	return egress.Code(resp.Status)
}

// tls shakes hands over the tunnel as an addon that asked for name.
func (a *addon) tls(name string) (*tls.Conn, error) {
	conn := tls.Client(a, &tls.Config{ServerName: name, InsecureSkipVerify: true})
	err := conn.Handshake()
	return conn, err
}

// open is a tunnel to api.acme.dev with TLS in it.
func (w *world) open(addr netip.Addr) *tls.Conn {
	w.t.Helper()
	a := w.from(addr)
	if code := a.connect("api.acme.dev:443"); code != egress.CodeOK {
		w.t.Fatalf("CONNECT: %q", code)
	}
	conn, err := a.tls("api.acme.dev")
	if err != nil {
		w.t.Fatal(err)
	}
	return conn
}

// spooled reads the spool to its end and takes its files away, as the panel does.
func (w *world) spooled() egress.Batch {
	w.t.Helper()
	return takeSpool(w.t, w.o.SpoolDir)
}

// secret is what the clients of the tests put into paths, queries and headers: into everything but
// the name of a host. Neither the journal nor the log may ever have it.
const secret = "s3cret"

func takeSpool(t *testing.T, dir string) egress.Batch {
	t.Helper()
	names, err := egress.SpoolFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	var all egress.Batch
	for _, name := range names {
		path := filepath.Join(dir, name)
		raw, err := os.ReadFile(path)
		if err != nil || bytes.Contains(raw, []byte(secret)) {
			t.Errorf("%s: %v: %s", name, err, raw)
		}
		b, err := egress.ReadSpool(dir, name, time.Now())
		if err == nil {
			err = os.Remove(path)
		}
		if err != nil {
			t.Fatal(err)
		}
		all.Rows, all.Readings = append(all.Rows, b.Rows...), append(all.Readings, b.Readings...)
		all.Lost, all.Bad = all.Lost+b.Lost, all.Bad+b.Bad
	}
	if all.Lost != 0 || all.Bad != 0 {
		t.Errorf("the spool has %d lost records and %d bad lines", all.Lost, all.Bad)
	}
	return all
}

// counts are the connections of rows by host, port and result.
func counts(rows []egress.Row) map[string]int64 {
	out := map[string]int64{}
	for _, r := range rows {
		out[fmt.Sprintf("%s %s:%d %s", r.IID, r.Host, r.Port, r.Result)] += r.Conns
	}
	return out
}

// echo is a host that speaks TLS and sends back what it gets.
func echo(t *testing.T) func(net.Conn) {
	cert := identity(t)
	return func(conn net.Conn) {
		far := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{cert}})
		_, _ = io.Copy(far, far)
	}
}

// identity is a certificate for every host of the tests. No client of theirs checks it.
func identity(t testing.TB) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"api.acme.dev"}}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// tapped is a connection that counts what comes and goes.
type tapped struct {
	net.Conn
	got, sent atomic.Int64
}

func (c *tapped) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	c.got.Add(int64(n))
	return n, err
}

func (c *tapped) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	c.sent.Add(int64(n))
	return n, err
}

// pipeEnd is an end of a pipe with an address on the other side.
type pipeEnd struct {
	net.Conn
	remote net.Addr
}

func (c *pipeEnd) RemoteAddr() net.Addr { return c.remote }

func tcpAddr(s string) net.Addr { return net.TCPAddrFromAddrPort(netip.MustParseAddrPort(s)) }

// pipes is a listener that takes the ends of pipes.
type pipes struct {
	conns  chan net.Conn
	closed chan struct{}
	close  func()
}

func newPipes() *pipes {
	l := &pipes{conns: make(chan net.Conn), closed: make(chan struct{})}
	l.close = sync.OnceFunc(func() { close(l.closed) })
	return l
}

func (l *pipes) Accept() (net.Conn, error) {
	select {
	case conn := <-l.conns:
		return conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *pipes) Close() error   { l.close(); return nil }
func (l *pipes) Addr() net.Addr { return tcpAddr("172.30.0.1:3128") }

// logged is the proxy's log.
type logged struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logged) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(b)
}

func (l *logged) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}
