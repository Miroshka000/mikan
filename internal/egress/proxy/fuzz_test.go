package proxy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mikan/internal/egress"
	"mikan/internal/panel/safefetch"
)

// script is a connection whose other side has said all it has to say, and takes what it is told.
type script struct {
	in     *bytes.Reader
	size   int // of a piece
	out    bytes.Buffer
	remote net.Addr
	closed atomic.Bool
	late   atomic.Bool // the deadline of a read has passed

	// waits: it does not hang up once it has said all, but waits for its answer until the proxy
	// has looked for a word of it in vain (stream.watch) or sends the last one (hangUp).
	waits  bool
	waited chan struct{}
	once   sync.Once
}

func newScript(in []byte, size int, remote string) *script {
	return &script{in: bytes.NewReader(in), size: size, remote: tcpAddr(remote), waited: make(chan struct{})}
}

func (c *script) Read(b []byte) (int, error) {
	if c.closed.Load() {
		return 0, net.ErrClosed
	}
	if c.late.Load() {
		return 0, os.ErrDeadlineExceeded
	}
	n, err := c.in.Read(b[:min(len(b), c.size)])
	if err == nil || !c.waits {
		return n, err
	}
	select {
	case <-c.waited:
		return 0, io.EOF
	default:
		<-c.waited
		return 0, os.ErrDeadlineExceeded
	}
}

func (c *script) Write(b []byte) (int, error) {
	if c.closed.Load() {
		return 0, net.ErrClosed
	}
	return c.out.Write(b)
}

func (c *script) SetReadDeadline(t time.Time) error {
	late := !t.IsZero() && !t.After(time.Now())
	c.late.Store(late)
	if late {
		c.goOn()
	}
	return nil
}

func (c *script) goOn()                            { c.once.Do(func() { close(c.waited) }) }
func (c *script) SetDeadline(time.Time) error      { c.goOn(); return nil }
func (c *script) SetWriteDeadline(time.Time) error { return nil }
func (c *script) Close() error                     { c.closed.Store(true); c.goOn(); return nil }
func (c *script) CloseWrite() error                { return nil }
func (c *script) LocalAddr() net.Addr              { return tcpAddr("172.30.0.1:3128") }
func (c *script) RemoteAddr() net.Addr             { return c.remote }

// tunnelLine is the only first line that may get a connection, as the test reads it.
var tunnelLine = regexp.MustCompile(`^CONNECT ([^ :]+):0*([1-9][0-9]*) HTTP/1\.[0-9]$`)

// openTo says, by the policy of testDoc written down once more, whether crm may go there.
func openTo(host string, port int) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	switch label, base, _ := strings.Cut(host, "."); {
	case port == 465:
		return host == "mail.acme.dev"
	case port != 443:
		return false
	case base == "example.net":
		return label != "" && label != "panel" && label != "n1"
	default:
		return host == "api.acme.dev" || base == "example.com" && label != ""
	}
}

// splitHead reads the first line of a request and finds what follows its head, as the test sees
// them: the head ends with the first empty line.
func splitHead(sent []byte) (line string, rest []byte, ok bool) {
	for at, n := 0, 0; ; n++ {
		end := bytes.IndexByte(sent[at:], '\n')
		if end < 0 || at+end+1 > egress.ConnectMaxBytes {
			return "", nil, false
		}
		text := strings.TrimSuffix(string(sent[at:at+end]), "\r")
		at += end + 1
		switch {
		case n == 0:
			line = text
		case text == "":
			return line, sent[at:], true
		}
	}
}

// FuzzConnect: whatever a client sends and whatever a host answers, the proxy connects only where
// the first line asks it to and the policy lets it. The host gets the client's own bytes behind
// the request, from the first on and only once they are a ClientHello for that name; the client
// gets one answer of the contract, and behind a 200 the host's own bytes. What the journal has of
// it the panel can read.
func FuzzConnect(f *testing.F) {
	const connect = "CONNECT api.acme.dev:443 HTTP/1.1\r\nHost: api.acme.dev:443\r\n\r\n"
	hello := clientHello(f, "api.acme.dev")
	answer := serverHello(f)
	for _, seed := range []struct {
		sent   string
		answer []byte
		size   byte
	}{
		{connect + string(hello), answer, 255},
		{connect + string(hello), answer, 0},
		{connect + string(hello), []byte("220 smtp.acme.dev\r\n"), 7},
		{connect + string(clientHello(f, "evil.example")), answer, 255},
		{connect + "GET / HTTP/1.1\r\n\r\n", nil, 255},
		{connect, answer, 255},
		{"CONNECT A.Example.COM.:0443 HTTP/1.0\n\n" + string(clientHello(f, "a.example.com")), answer, 255},
		{"CONNECT api.telegram.org:443 HTTP/1.1\r\n\r\n", nil, 255},
		{"CONNECT 127.0.0.1:443 HTTP/1.1\r\nHost: api.acme.dev\r\n\r\n", nil, 255},
		{"CONNECT [::1]:443 HTTP/1.1\r\n\r\n", nil, 255},
		{"CONNECT x@api.acme.dev:443 HTTP/1.1\r\n\r\n", nil, 255},
		{"GET http://api.acme.dev/ HTTP/1.1\r\nHost: api.acme.dev\r\n\r\n", nil, 255},
		{"CONNECT api.acme.dev:443 HTTP/1.1\r\nTransfer-Encoding: chunked\r\nX: a\r\n b\r\n\r\n5\r\nhello", nil, 255},
		{"PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n", nil, 255},
		{connectOf(egress.ConnectMaxBytes) + string(hello), answer, 255},
		{connectOf(egress.ConnectMaxBytes + 1), nil, 255},
	} {
		f.Add([]byte(seed.sent), seed.answer, seed.size)
	}

	spool := f.TempDir()
	s, err := New(Options{Subnet: testSubnet, SpoolDir: spool, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		f.Fatal(err)
	}
	policy, err := egress.NewPolicy(testDoc(), testSubnet)
	if err != nil {
		f.Fatal(err)
	}
	s.policy.Store(policy)

	f.Fuzz(func(t *testing.T, sent, answer []byte, size byte) {
		line, rest, whole := splitHead(sent)
		near := newScript(sent, int(size)+1, "172.30.0.7:40000")
		near.waits = whole
		far := newScript(answer, int(size)+1, "198.41.0.4:443")
		dialled := ""
		s.names = egress.NewNames(egress.NamesOptions{
			Lookup: func(_ context.Context, name string) ([]netip.Addr, error) {
				dialled = name
				return []netip.Addr{hostAddr}, nil
			},
			Dial: func(_ context.Context, _ safefetch.Policy, address string) (net.Conn, error) {
				dialled += strings.TrimPrefix(address, hostAddr.String())
				return far, nil
			},
		})
		peer := newGate(testSubnet).of(addrA) // nobody has asked for anything yet
		s.serve(t.Context(), &client{conn: near, addr: addrA, pass: pass{peer: peer}})

		checkAnswer(t, near.out.Bytes(), dialled != "", answer)
		if dialled != "" {
			m := tunnelLine.FindStringSubmatch(line)
			if !whole || m == nil {
				t.Fatalf("a connection to %s for %q", dialled, line)
			}
			port, err := strconv.Atoi(m[2])
			if want := strings.TrimSuffix(strings.ToLower(m[1]), ".") + ":" + m[2]; err != nil || dialled != want || !openTo(m[1], port) {
				t.Fatalf("a connection to %s for %q", dialled, line)
			}
		}
		if got := far.out.Bytes(); len(got) > 0 {
			name := serverName(got)
			if !bytes.HasPrefix(rest, got) || got[0] != handshake || name != "" && name != nameOf(dialled) {
				t.Fatalf("the host %s got %q of %q, and reads %q", dialled, got, rest, name)
			}
		}
		if len(sent)%8 == 0 { // it writes a file
			checkSpool(t, s, spool)
		}
	})
}

// nameOf is the name in an address to dial.
func nameOf(address string) string {
	host, _, _ := strings.Cut(address, ":")
	return host
}

// handshake is the first byte of a TLS record that begins a handshake.
const handshake = 0x16

// serverName is the name crypto/tls reads in a client's first bytes, in small letters; "" when it
// does not take them, as it does not every ClientHello whose name is right (package hello).
func serverName(sent []byte) string {
	name := ""
	_ = tls.Server(newScript(sent, len(sent), "172.30.0.7:1"), &tls.Config{GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		name = hello.ServerName
		return nil, io.EOF
	}}).Handshake()
	return strings.ToLower(name)
}

// checkAnswer wants what a client got to be one answer of the contract or none.
func checkAnswer(t *testing.T, got []byte, connected bool, answer []byte) {
	t.Helper()
	if rest, ok := bytes.CutPrefix(got, []byte(established)); ok {
		if !connected || !bytes.HasPrefix(answer, rest) {
			t.Fatalf("behind the 200 the client got %q of %q", rest, answer)
		}
		return
	}
	if connected {
		t.Fatalf("connected, and the client got %q", got)
	}
	if len(got) == 0 {
		return
	}
	r := bufio.NewReader(bytes.NewReader(got))
	resp, err := http.ReadResponse(r, &http.Request{Method: http.MethodConnect})
	if err != nil || r.Buffered() != 0 {
		t.Fatalf("the client got %q: %v", got, err)
	}
	code := egress.Code(resp.Header.Get(egress.RefusedHeader))
	switch {
	case code == "":
		if !slices.Contains([]int{http.StatusBadRequest, http.StatusRequestHeaderFieldsTooLarge, http.StatusHTTPVersionNotSupported}, resp.StatusCode) {
			t.Fatalf("the client got %q", got)
		}
	case resp.StatusCode != egress.Statuses[code]:
		t.Fatalf("the client got %q", got)
	}
}

// checkSpool brings the journal to the spool, reads it as the panel does and takes it away.
func checkSpool(t *testing.T, s *Server, dir string) {
	t.Helper()
	now := time.Now()
	if err := s.journal.Flush(s.meter.Changed(now), now); err != nil {
		t.Fatal(err)
	}
	names, err := egress.SpoolFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		batch, err := egress.ReadSpool(dir, name, now)
		if err != nil || batch.Bad != 0 || batch.Lost != 0 {
			t.Fatalf("%+v %v", batch, err)
		}
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
}

// serverHello is what crypto/tls answers first to a ClientHello for api.acme.dev.
func serverHello(t testing.TB) []byte {
	t.Helper()
	conn := newScript(clientHello(t, "api.acme.dev"), 1<<20, "172.30.0.7:1")
	_ = tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{identity(t)}}).Handshake() // the client says no more
	if conn.out.Len() == 0 {
		t.Fatal("crypto/tls gave no answer")
	}
	return conn.out.Bytes()
}
