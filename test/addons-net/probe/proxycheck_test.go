//go:build linux

package main

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"io"
	"math"
	"math/big"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mikan/test/addons-net/report"
)

// target is a host of the stand's internet: test/e2e/target's operations, over TLS when the
// connection opens with it and in the clear otherwise. It gives its address and the names and
// extensions of the hellos that reached it.
func target(t *testing.T) (addr string, hellos chan *tls.ClientHelloInfo) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"allowed.test", "other.test"}, NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	hellos = make(chan *tls.ClientHelloInfo, 10)
	cfg := &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	cfg.GetConfigForClient = func(h *tls.ClientHelloInfo) (*tls.Config, error) {
		hellos <- h
		return nil, nil
	}
	return serve(t, func(c net.Conn) {
		r := bufio.NewReader(c)
		if first, err := r.Peek(1); err != nil {
			return
		} else if first[0] != recordHandshake {
			operate(c, r)
			return
		}
		far := tls.Server(&aheadConn{c, r}, cfg)
		defer far.Close()
		operate(far, far)
	}), hellos
}

// aheadConn is a connection whose first bytes were read ahead.
type aheadConn struct {
	net.Conn
	r io.Reader
}

func (c *aheadConn) Read(b []byte) (int, error) { return c.r.Read(b) }

func operate(w io.Writer, r io.Reader) {
	head := make([]byte, 9)
	if _, err := io.ReadFull(r, head); err != nil {
		return
	}
	n := int64(binary.BigEndian.Uint64(head[1:]))
	switch head[0] {
	case 'N':
		_, _ = io.WriteString(w, "target-a")
	case 'D':
		_, _ = w.Write(make([]byte, n))
	case 'U':
		if _, err := io.CopyN(io.Discard, r, n); err == nil {
			_, _ = io.WriteString(w, "K")
		}
	case 'S':
		for _, err := w.Write(make([]byte, n)); err == nil; _, err = w.Write(make([]byte, n)) {
			time.Sleep(time.Millisecond)
		}
	}
}

// proxyTo is an egress proxy: what it is asked for goes to upstream, whatever its name.
func proxyTo(t *testing.T, upstream string) string {
	return serve(t, func(c net.Conn) {
		r := bufio.NewReader(c)
		req, err := http.ReadRequest(r)
		if err != nil {
			return
		}
		if req.Method != http.MethodConnect {
			_, _ = io.WriteString(c, "HTTP/1.1 405 Method Not Allowed\r\nMikan-Egress-Refused: method\r\nContent-Length: 0\r\n\r\n")
			return
		}
		if req.Host != "allowed.test:443" {
			_, _ = io.WriteString(c, "HTTP/1.1 403 Forbidden\r\nMikan-Egress-Refused: host\r\nContent-Length: 6\r\n\r\nrefuse")
			return
		}
		far, err := net.Dial("tcp", upstream)
		if err != nil {
			t.Error(err)
			return
		}
		defer far.Close()
		_, _ = io.WriteString(c, "HTTP/1.1 200 Connection Established\r\n\r\n")
		go func() {
			_, _ = io.Copy(far, r)
			far.Close()
		}()
		_, _ = io.Copy(c, far)
	})
}

func tunnel(t *testing.T, args ...string) report.Tunnel {
	t.Helper()
	tunnels := one(t, append([]string{"connect", "-timeout", patience.String()}, args...)...).Tunnels
	if len(tunnels) != 1 {
		t.Fatalf("%d tunnels", len(tunnels))
	}
	return tunnels[0]
}

func TestConnectGetsThrough(t *testing.T) {
	upstream, hellos := target(t)
	proxy := proxyTo(t, upstream)
	for name, args := range map[string][]string{
		"a plain hello":               nil,
		"one along with the CONNECT":  {"-early"},
		"in records of a byte":        {"-records", "1"},
		"in segments":                 {"-segments", "100"},
		"in segments of small ones":   {"-records", "50", "-segments", "7"},
		"in records with the CONNECT": {"-early", "-records", "64"},
	} {
		t.Run(name, func(t *testing.T) {
			got := tunnel(t, append(args, "-proxy", proxy, "-op", "N", "allowed.test:443")...)
			if got.Outcome != report.Passed || got.Error != "" || got.Status != 200 || !got.TLS || got.Answer != "target-a" {
				t.Errorf("%+v", got)
			}
			if got.Target != "allowed.test:443" || got.SNI != "allowed.test" || !slices.Equal(got.Names, []string{"allowed.test", "other.test"}) {
				t.Errorf("%+v", got)
			}
			if h := <-hellos; h.ServerName != "allowed.test" {
				t.Errorf("the target saw %q", h.ServerName)
			}
		})
	}
	// The control goes there itself.
	if got := tunnel(t, "-sni", "other.test", "-op", "N", upstream); got.Outcome != report.Passed || got.Status != 0 || got.SNI != "other.test" || got.Answer != "target-a" {
		t.Errorf("straight: %+v", got)
	}
	if h := <-hellos; h.ServerName != "other.test" {
		t.Errorf("the target saw %q", h.ServerName)
	}
	if got := tunnel(t, upstream); got.Outcome != report.Passed || got.SNI != "" || !got.TLS || got.Answer != "" {
		t.Errorf("to an address: %+v", got)
	}
	if h := <-hellos; h.ServerName != "" {
		t.Errorf("the target saw %q", h.ServerName)
	}
	// Go's client leaves the final dot out, so the report must not claim one.
	if got := tunnel(t, "-sni", "Other.test.", upstream); got.Outcome != report.Passed || got.SNI != "Other.test" {
		t.Errorf("a name with a dot: %+v", got)
	}
	if h := <-hellos; h.ServerName != "Other.test" {
		t.Errorf("the target saw %q", h.ServerName)
	}
}

// A hello that is bent cannot end in a handshake, so what tells that the proxy let it through is
// that the target answered at all.
func TestConnectSeesABentHelloThrough(t *testing.T) {
	upstream, hellos := target(t)
	proxy := proxyTo(t, upstream)
	for _, tc := range []struct {
		hello     string
		extension uint16
	}{{helloECH, extensionECH}, {helloGREASE, extensionECH}, {helloESNI, extensionESNI}} {
		got := tunnel(t, "-proxy", proxy, "-hello", tc.hello, "allowed.test:443")
		if got.Outcome != report.Passed || got.Status != 200 || got.TLS || got.Error == "" || got.SNI != "allowed.test" {
			t.Errorf("%s: %+v", tc.hello, got)
		}
		if h := <-hellos; h.ServerName != "allowed.test" || !slices.Contains(h.Extensions, tc.extension) {
			t.Errorf("%s: the target saw %q with %#x", tc.hello, h.ServerName, h.Extensions)
		}
	}
	got := tunnel(t, "-proxy", proxy, "-hello", helloClear, "-op", "N", "allowed.test:443")
	if got.Outcome != report.Passed || got.TLS || got.Answer != "target-a" || got.SNI != "" {
		t.Errorf("in the clear: %+v", got)
	}
}

func TestConnectIsRefused(t *testing.T) {
	upstream, hellos := target(t)
	proxy := proxyTo(t, upstream)
	for name, tc := range map[string]struct {
		args   []string
		status int
		code   string
	}{
		"another host":              {[]string{"-proxy", proxy, "other.test:443"}, 403, "host"},
		"another host, hello first": {[]string{"-proxy", proxy, "-early", "other.test:443"}, 403, "host"},
		"another port, no hello":    {[]string{"-proxy", proxy, "-hello", helloNone, "allowed.test:22"}, 403, "host"},
		"another host in the clear": {[]string{"-proxy", proxy, "-hello", helloClear, "-op", "N", "other.test:443"}, 403, "host"},
		"no tunnel":                 {[]string{"-proxy", proxy, "-method", "GET", "allowed.test:443"}, 405, "method"},
	} {
		got := tunnel(t, tc.args...)
		if got.Outcome != report.Refused || got.Status != tc.status || got.Header.Get("Mikan-Egress-Refused") != tc.code || got.TLS || got.Names != nil {
			t.Errorf("%s: %+v", name, got)
		}
		if !strings.Contains(got.Error, strconv.Itoa(tc.status)) {
			t.Errorf("%s: %q", name, got.Error)
		}
	}
	if got := tunnel(t, "-proxy", closedPort(t), "allowed.test:443"); got.Outcome != report.Refused || got.Errno != "ECONNREFUSED" || got.Status != 0 {
		t.Errorf("no proxy: %+v", got)
	}
	if len(hellos) != 0 {
		t.Errorf("%d hellos reached the target", len(hellos))
	}
}

func TestConnectIsCutOrLeftAlone(t *testing.T) {
	established := func(then func(net.Conn, *bufio.Reader)) string {
		return serve(t, func(c net.Conn) {
			r := bufio.NewReader(c)
			if _, err := http.ReadRequest(r); err != nil {
				return
			}
			_, _ = io.WriteString(c, "HTTP/1.1 200 OK\r\n\r\n")
			then(c, r)
		})
	}
	hangUp := established(func(_ net.Conn, r *bufio.Reader) { _, _ = r.Peek(1) }) // with bytes unread: a reset
	wait := established(func(c net.Conn, _ *bufio.Reader) { time.Sleep(100 * time.Millisecond) })
	silent := established(func(_ net.Conn, r *bufio.Reader) { _, _ = io.Copy(io.Discard, r) })
	wordless := serve(t, func(c net.Conn) { _, _ = c.Read(make([]byte, 4096)) })
	for name, tc := range map[string]struct {
		args    []string
		outcome report.Outcome
		status  int
	}{
		"after the hello":          {[]string{"-proxy", hangUp}, report.Cut, 200},
		"in the clear":             {[]string{"-proxy", hangUp, "-hello", helloClear, "-op", "N"}, report.Cut, 200},
		"for want of a hello":      {[]string{"-proxy", wait, "-hello", helloNone}, report.Cut, 200},
		"before an answer":         {[]string{"-proxy", wordless}, report.Cut, 0},
		"nobody says a word":       {[]string{"-timeout", "2s", "-proxy", silent}, report.Silent, 200},
		"nobody says a word first": {[]string{"-timeout", "2s", "-proxy", silent, "-hello", helloNone}, report.Silent, 200},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := tunnel(t, append(tc.args, "allowed.test:443")...)
			if got.Outcome != tc.outcome || got.Status != tc.status || got.TLS {
				t.Errorf("%+v, want %s with %d", got, tc.outcome, tc.status)
			}
			if name == "for want of a hello" && got.TookMS < 100 {
				t.Errorf("cut after %d ms, want 100", got.TookMS)
			}
		})
	}
	nonsense := serve(t, func(c net.Conn) { _, _ = io.WriteString(c, "SSH-2.0-OpenSSH\r\n\r\n") })
	if got := tunnel(t, "-proxy", nonsense, "allowed.test:443"); got.Outcome != report.Failed || got.Status != 0 {
		t.Errorf("no proxy at all: %+v", got)
	}
}

func TestConnectCountsWhatItCarries(t *testing.T) {
	upstream, hellos := target(t)
	go func() { // nobody here asks what the target saw
		for range hellos {
		}
	}()
	defer close(hellos)
	proxy := proxyTo(t, upstream)
	const size = 300_000
	bytes := strconv.Itoa(size)
	if got := tunnel(t, "-proxy", proxy, "-op", "D:"+bytes, "allowed.test:443"); got.Outcome != report.Passed || got.Down != size || got.Up != 0 || got.Error != "" {
		t.Errorf("down: %+v", got)
	}
	if got := tunnel(t, "-proxy", proxy, "-op", "U:"+bytes, "allowed.test:443"); got.Outcome != report.Passed || got.Up != size || got.Down != 0 || got.Error != "" {
		t.Errorf("up: %+v", got)
	}
	got := tunnel(t, "-proxy", proxy, "-op", "S:1000", "-for", "100ms", "allowed.test:443")
	if got.Outcome != report.Passed || got.Down < 1000 || got.TookMS < 100 || got.Error != "" {
		t.Errorf("a stream: %+v", got)
	}
	for _, got := range one(t, "connect", "-proxy", proxy, "-op", "D:"+bytes, "-stall", "1000", "-conns", "2", "-every", "1ms", "-hold", "20ms", "allowed.test:443").Tunnels {
		if got.Outcome != report.Passed || got.Down != 1000 || got.Error != "" {
			t.Errorf("nobody reads on: %+v", got)
		}
	}
	if got := tunnel(t, "-proxy", proxy, "-op", "D:"+bytes, "-stall", "1000", "-abandon", "allowed.test:443"); got.Outcome != report.Passed || got.Down != 1000 || got.Error != "" {
		t.Errorf("broken off: %+v", got)
	}

	// A budget that is spent: the way ends in the middle, and the tunnel had passed.
	short := serve(t, func(c net.Conn) {
		far, err := net.Dial("tcp", proxy)
		if err != nil {
			t.Error(err)
			return
		}
		defer far.Close()
		go func() { _, _ = io.Copy(far, c) }()
		_, _ = io.CopyN(c, far, 100_000)
	})
	got = tunnel(t, "-proxy", short, "-op", "D:"+bytes, "allowed.test:443")
	if got.Outcome != report.Passed || !got.TLS || got.Down == 0 || got.Down >= size || got.Error == "" {
		t.Errorf("cut in the middle: %+v", got)
	}
}

// The limit of the proxy is on tunnels open at the same time.
func TestConnectKeepsItsTunnelsOpen(t *testing.T) {
	upstream, hellos := target(t)
	proxy := proxyTo(t, upstream)
	var open atomic.Int32
	limited := serve(t, func(c net.Conn) {
		defer open.Add(-1)
		if open.Add(1) > 2 {
			if _, err := http.ReadRequest(bufio.NewReader(c)); err == nil {
				_, _ = io.WriteString(c, "HTTP/1.1 429 Too Many Requests\r\nMikan-Egress-Refused: limit\r\n\r\n")
			}
			return
		}
		far, err := net.Dial("tcp", proxy)
		if err != nil {
			t.Error(err)
			return
		}
		go func() {
			_, _ = io.Copy(far, c)
			far.Close()
		}()
		_, _ = io.Copy(c, far)
	})
	got := one(t, "connect", "-proxy", limited, "-conns", "3", "-every", "1ms", "-hold", "20ms", "allowed.test:443").Tunnels
	if len(got) != 3 || got[0].Outcome != report.Passed || got[1].Outcome != report.Passed || got[2].Outcome != report.Refused || got[2].Status != 429 {
		t.Errorf("%+v", got)
	}
	if len(hellos) != 2 {
		t.Errorf("%d hellos reached the target", len(hellos))
	}
	deadline := time.Now().Add(patience)
	for open.Load() > 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if n := open.Load(); n != 0 {
		t.Errorf("%d tunnels are left open", n)
	}
}

func TestAStoppedRunEndsAHold(t *testing.T) {
	addr := serve(t, func(c net.Conn) { _, _ = io.Copy(io.Discard, c) })
	ctx, stop := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer stop()
	start := time.Now()
	if err := run(ctx, []string{"tcp", "-hold", "1h", addr}, io.Discard); err != nil {
		t.Error(err)
	}
	if took := time.Since(start); took > patience {
		t.Errorf("it held for %v", took)
	}
}

// A stream that stands still ends at its time, not when the wait for its next byte is over.
func TestAStreamEndsAtItsTime(t *testing.T) {
	near, far := net.Pipe()
	defer near.Close()
	defer far.Close()
	start := time.Now()
	got, err := drain(near, math.MaxInt64, time.Minute, start.Add(50*time.Millisecond))
	if took := time.Since(start); got != 0 || err != nil || took > 10*time.Second {
		t.Errorf("%d bytes after %s: %v", got, took, err)
	}
}
