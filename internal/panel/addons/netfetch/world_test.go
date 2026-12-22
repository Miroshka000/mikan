package netfetch

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/dnstest"
	"mikan/internal/egress"
)

const (
	apiHost   = "api.example.com" // httptest's certificate has *.example.com
	otherHost = "other.example.com"
	testIID   = "acme.test"
)

var signedAt = time.Date(2026, 12, 13, 10, 20, 30, 0, time.UTC)

// host is a server on 127.0.0.1 that keeps each request as it came over TLS and answers with a
// text written by hand.
type host struct {
	port  uint16
	roots *x509.CertPool
	seen  chan string
}

func newHost(t testing.TB, answer func(request string) string) *host {
	t.Helper()
	cert := httptest.NewTLSServer(http.NotFoundHandler()) // for its certificate alone
	t.Cleanup(cert.Close)
	l, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: cert.TLS.Certificates, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	h := &host{port: netip.MustParseAddrPort(l.Addr().String()).Port(), roots: x509.NewCertPool(), seen: make(chan string, 16)}
	h.roots.AddCert(cert.Certificate())
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go h.serve(conn, answer)
		}
	}()
	return h
}

func (h *host) serve(conn net.Conn, answer func(string) string) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	var raw bytes.Buffer
	r, err := http.ReadRequest(bufio.NewReader(io.TeeReader(conn, &raw)))
	if err != nil {
		return
	}
	_, _ = io.Copy(io.Discard, r.Body)
	h.seen <- raw.String()
	_, _ = io.WriteString(conn, answer(raw.String()))
}

// at is an address on the host under a name.
func (h *host) at(name, rest string) string {
	return "https://" + name + ":" + strconv.Itoa(int(h.port)) + rest
}

// request is the one request the host has got.
func (h *host) request(t *testing.T) string {
	t.Helper()
	select {
	case raw := <-h.seen:
		return raw
	case <-time.After(5 * time.Second):
		t.Fatal("the host got no request")
		return ""
	}
}

func (h *host) gotNothing(t *testing.T) {
	t.Helper()
	select {
	case raw := <-h.seen:
		t.Errorf("the host got a request: %s", raw)
	default:
	}
}

// answering is an answer of status with headers, one to a line, and a body.
func answering(status int, headers, body string) func(string) string {
	return func(string) string {
		if headers != "" {
			headers = strings.TrimSuffix(headers, "\r\n") + "\r\n"
		}
		return "HTTP/1.1 " + strconv.Itoa(status) + " x\r\n" + headers + "Content-Length: " + strconv.Itoa(len(body)) + "\r\n\r\n" + body
	}
}

// resolve leads names to 127.0.0.1 for the length of the test, and counts the look-ups.
func resolve(t testing.TB, names ...string) *atomic.Int32 {
	t.Helper()
	known := map[string]string{}
	for _, name := range names {
		known[name] = "127.0.0.1"
	}
	return dnstest.Resolve(t, known)
}

// way lets hosts out on their ports, to 127.0.0.1 when loopback.
type way struct {
	hosts    map[string]uint16
	loopback bool
}

func (w way) Allow(host string, port uint16) egress.Code {
	switch open, ok := w.hosts[host]; {
	case strings.HasSuffix(host, ".telegram.org"):
		return egress.CodeTelegram
	case !ok:
		return egress.CodeHost
	case open != port:
		return egress.CodePort
	}
	return egress.CodeOK
}

func (w way) Dial(ctx context.Context, host string, port uint16) (net.Conn, error) {
	return egress.NewNames(egress.NamesOptions{}).Dial(ctx, "crm", egress.Verdict{Host: host}, int(port), func(a netip.Addr) error {
		if w.loopback && a == netip.MustParseAddr("127.0.0.1") {
			return nil
		}
		return egress.ErrAddress
	})
}

// vault holds the secrets of an installation by name.
type vault map[string]Secret

func (v vault) Open(_ context.Context, names []string) ([]Secret, error) {
	out := make([]Secret, len(names))
	for i, name := range names {
		s, ok := v[name]
		if !ok {
			return nil, UnknownSecret(name)
		}
		if s.Value == "" {
			return nil, UnsetSecret(name, name == "reenter")
		}
		out[i] = s
	}
	return out, nil
}

// ref is a secret by reference for the hosts of the tests.
func ref(value string, in manifest.Inject) Secret {
	return Secret{Value: value, Hosts: []string{apiHost, otherHost}, Inject: &in}
}

// fetch sends a request with secrets to h, which answers under both names of the tests.
func (h *host) fetch(t *testing.T, r *Request, secrets vault) (*Answer, Traffic, error) {
	t.Helper()
	resolve(t, apiHost, otherHost)
	call, err := Prepare(t.Context(), r, way{map[string]uint16{apiHost: h.port, otherHost: h.port}, true}, secrets, signedAt)
	if err != nil {
		return nil, Traffic{}, err
	}
	return (&Client{Roots: h.roots, Agent: "mikan-test"}).Do(t.Context(), testIID, call)
}

// refusal gives the Error in err; the test fails on any other.
func refusal(t *testing.T, err error) *Error {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("%v (%T) is no Error", err, err)
	}
	return e
}
