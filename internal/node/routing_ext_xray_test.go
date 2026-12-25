package node

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	C "github.com/metacubex/mihomo/constant"

	"mikan/internal/nodeapi"
)

// xrayPKIEnv names, to the process the test runs its checks in, the directory of the test's
// root and certificates.
const xrayPKIEnv = "MIKAN_TEST_XRAY_PKI"

// The external proxies of the panel's form held to the servers of xray-core: a proxy set as its
// server is passes the check and carries TCP and UDP, and the check of one with a field the
// server does not take names what to look at (extCause), from the very words the core and Xray
// fail with. It needs an Xray ($XRAY, which ci.yml sets, else xray on the PATH) and is skipped
// without one. The checks run in a process of their own: REALITY's client verifies the site a
// server hands an unknown client to by the system's roots, which a process loads once, and that
// process trusts the test's root (SSL_CERT_FILE).
func TestExtProxiesAgainstXray(t *testing.T) {
	bin := os.Getenv("XRAY")
	if bin == "" {
		bin, _ = exec.LookPath("xray")
	}
	if bin == "" {
		t.Skip("neither $XRAY nor xray on the PATH to hold the external proxies to")
	}
	dir := os.Getenv(xrayPKIEnv)
	if dir == "" {
		dir = t.TempDir()
		issueTestPKI(t, dir)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestExtProxiesAgainstXray$", "-test.v")
		cmd.Env = append(os.Environ(), xrayPKIEnv+"="+dir, "SSL_CERT_FILE="+filepath.Join(dir, "root.pem"))
		out, err := cmd.CombinedOutput()
		t.Logf("%s", out)
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	checkAgainstXray(t, bin, dir)
}

// The certificates of the test: proxy.test for the proxies' TLS, www.example.com for the site
// REALITY hands unknown clients to, www.cloudflare.com for the stand-in of Cloudflare's trace
// page, all three by the root; stray is proxy.test signed by itself.
var testPKINames = []string{"proxy.test", "www.example.com", "www.cloudflare.com"}

// issueTestPKI writes root.pem and every certificate of the test with its key, <name>.pem and
// <name>.key, into dir.
func issueTestPKI(t *testing.T, dir string) {
	t.Helper()
	now := time.Now()
	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rootTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "mikan test root"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	rootDER, err := x509.CreateCertificate(rand.Reader, rootTemplate, rootTemplate, &rootKey.PublicKey, rootKey)
	if err != nil {
		t.Fatal(err)
	}
	root, err := x509.ParseCertificate(rootDER)
	if err != nil {
		t.Fatal(err)
	}
	writePEM(t, filepath.Join(dir, "root.pem"), "CERTIFICATE", rootDER)
	issue := func(file, name string, serial int64, parent *x509.Certificate, parentKey *ecdsa.PrivateKey) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		template := &x509.Certificate{
			SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: name}, DNSNames: []string{name},
			NotBefore: now.Add(-time.Hour), NotAfter: now.Add(24 * time.Hour),
			KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		}
		if parent == nil {
			parent, parentKey = template, key
		}
		der, err := x509.CreateCertificate(rand.Reader, template, parent, &key.PublicKey, parentKey)
		if err != nil {
			t.Fatal(err)
		}
		keyDER, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			t.Fatal(err)
		}
		writePEM(t, filepath.Join(dir, file+".pem"), "CERTIFICATE", der)
		writePEM(t, filepath.Join(dir, file+".key"), "PRIVATE KEY", keyDER)
	}
	for i, name := range testPKINames {
		issue(name, name, int64(i+2), root, rootKey)
	}
	issue("stray", "proxy.test", 1, nil, nil)
}

func writePEM(t *testing.T, path, kind string, der []byte) {
	t.Helper()
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
}

// but is v with f's changes.
func but[T any](v T, f func(*T)) T {
	f(&v)
	return v
}

// checkAgainstXray runs the checks against an Xray of bin with the certificates in dir.
func checkAgainstXray(t *testing.T, bin, dir string) {
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	other, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	b64 := base64.RawURLEncoding.EncodeToString
	pub, otherPub := b64(key.PublicKey().Bytes()), b64(other.PublicKey().Bytes())
	site := tlsSite(t, dir, "www.example.com", http.NotFoundHandler())
	trace := tlsSite(t, dir, "www.cloudflare.com", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ip=203.0.113.7\ncolo=TST\nwarp=off\n")
	}))
	tcpEcho, udpEcho := echoTCP(t), echoUDP(t)
	port := map[string]int{}
	for _, tag := range []string{"reality-vision", "reality-xhttp", "tls-xhttp", "tls-xhttp-h3", "plain-xhttp", "tls-ws",
		"tls-grpc", "tls-stray", "plain", "socks", "http", "ss"} {
		port[tag] = closedPort(t)
	}
	startXray(t, bin, xrayServers(dir, port, site, trace, b64(key.Bytes())))
	e := startNode(t, true)

	vision := "xtls-rprx-vision"
	vless := func(tag string, s nodeapi.ExtSettings) nodeapi.ExtOutbound {
		s.UDP = true
		return nodeapi.ExtOutbound{Type: nodeapi.ExtVLESS, Server: "127.0.0.1", Port: port[tag], Secret: extUUID, ExtSettings: s}
	}
	reality := func(s nodeapi.ExtSettings) nodeapi.ExtSettings {
		s.TLS, s.SNI, s.RealityPublicKey, s.RealityShortID = true, "www.example.com", pub, "0123456789abcdef"
		return s
	}
	tlsOn := func(s nodeapi.ExtSettings) nodeapi.ExtSettings {
		s.TLS, s.SNI = true, "proxy.test"
		return s
	}
	login := func(typ, tag, password string) nodeapi.ExtOutbound {
		return nodeapi.ExtOutbound{Type: typ, Server: "127.0.0.1", Port: port[tag], Secret: password,
			ExtSettings: nodeapi.ExtSettings{Username: "u", UDP: true}}
	}
	rv := vless("reality-vision", reality(nodeapi.ExtSettings{Flow: vision}))
	rx := vless("reality-xhttp", reality(nodeapi.ExtSettings{Network: "xhttp", Path: "/xh"}))
	tx := vless("tls-xhttp", tlsOn(nodeapi.ExtSettings{Network: "xhttp", Path: "/xh"}))
	h3 := vless("tls-xhttp-h3", tlsOn(nodeapi.ExtSettings{Network: "xhttp", Path: "/xh", ALPN: []string{"h3"}}))
	ws := vless("tls-ws", tlsOn(nodeapi.ExtSettings{Network: "ws", Path: "/ws"}))
	grpc := vless("tls-grpc", tlsOn(nodeapi.ExtSettings{Network: "grpc", ServiceName: "svc"}))
	ss := nodeapi.ExtOutbound{Type: nodeapi.ExtShadowsocks, Server: "127.0.0.1", Port: port["ss"], Secret: "pw",
		ExtSettings: nodeapi.ExtSettings{Cipher: "aes-256-gcm", UDP: true}}
	mode := func(x nodeapi.ExtOutbound, m string) nodeapi.ExtOutbound {
		return but(x, func(x *nodeapi.ExtOutbound) { x.Mode = m })
	}
	stranger := func(x *nodeapi.ExtOutbound) { x.Secret = "b1c2d3e4-0000-4000-8000-000000000002" }
	cases := []struct {
		name  string
		x     nodeapi.ExtOutbound
		cause string // "" for a proxy that passes the check; a|b when either error may come first
	}{
		{"REALITY over TCP with Vision", rv, ""},
		{"REALITY over XHTTP, the mode of the core", rx, ""},
		{"REALITY over XHTTP, stream-up", mode(rx, "stream-up"), ""},
		{"REALITY over XHTTP, packet-up", mode(rx, "packet-up"), ""},
		{"TLS over XHTTP, the mode of the core", tx, ""},
		{"TLS over XHTTP, stream-one with the Host", but(mode(tx, "stream-one"), func(x *nodeapi.ExtOutbound) { x.Host = "proxy.test" }), ""},
		{"TLS over XHTTP, stream-up", mode(tx, "stream-up"), ""},
		{"TLS over XHTTP on HTTP/1.1", but(tx, func(x *nodeapi.ExtOutbound) { x.ALPN = []string{"http/1.1"} }), ""},
		{"TLS over XHTTP on HTTP/3", h3, ""},
		{"TLS over XHTTP on HTTP/3, stream-one", mode(h3, "stream-one"), ""},
		{"XHTTP without TLS", vless("plain-xhttp", nodeapi.ExtSettings{Network: "xhttp", Path: "/xh"}), ""},
		{"TLS over WebSocket", ws, ""},
		{"TLS over gRPC", grpc, ""},
		{"SOCKS5", login(nodeapi.ExtSOCKS5, "socks", "p"), ""},
		{"HTTP", login(nodeapi.ExtHTTP, "http", "p"), ""},
		{"Shadowsocks", ss, ""},

		{"a UUID the server does not have", but(rv, stranger), causeProxyClosed},
		{"a UUID the server does not have, over XHTTP", but(rx, stranger), causeProxyClosed},
		{"a UUID the server does not have, over XHTTP, packet-up", but(mode(rx, "packet-up"), stranger), causeProxyClosed},
		{"a UUID the server does not have, over WebSocket", but(ws, stranger), causeProxyClosed},
		{"a UUID the server does not have, over gRPC", but(grpc, stranger), causeProxyClosed},
		{"no flow to a server of Vision", but(rv, func(x *nodeapi.ExtOutbound) { x.Flow = "" }), causeProxyClosed},
		{"the public key of another REALITY server", but(rv, func(x *nodeapi.ExtOutbound) { x.RealityPublicKey = otherPub }), causeRealityAuth},
		{"a short id the server does not have", but(rv, func(x *nodeapi.ExtOutbound) { x.RealityShortID = "abcdef" }), causeRealityAuth},
		{"an SNI the REALITY server does not serve", but(rv, func(x *nodeapi.ExtOutbound) { x.SNI = "www.example.org" }), causeRealitySNI},
		{"TLS without REALITY to a REALITY server", but(rv, func(x *nodeapi.ExtOutbound) { x.RealityPublicKey, x.RealityShortID = "", "" }), causeNotVLESS},
		{"TCP to a server of XHTTP", but(rx, func(x *nodeapi.ExtOutbound) { x.Network, x.Path = "", "" }), causeNotVLESS},
		{"an XHTTP path the server does not serve", but(rx, func(x *nodeapi.ExtOutbound) { x.Path = "/nope" }), causeTransport},
		{"an XHTTP Host the server does not serve", but(tx, func(x *nodeapi.ExtOutbound) { x.Host = "other.test" }), causeTransport},
		// The server takes the request for one of its own and closes the connection: before
		// HTTP/2 has it (the transport) or after (closed, as on a UUID it does not have).
		{"XHTTP to a server of TCP", vless("plain", nodeapi.ExtSettings{Network: "xhttp", Path: "/xh"}), causeTransport + "|" + causeProxyClosed},
		{"a WebSocket path the server does not serve", but(ws, func(x *nodeapi.ExtOutbound) { x.Path = "/nope" }), causeTransport},
		{"WebSocket to a server of gRPC", vless("tls-grpc", tlsOn(nodeapi.ExtSettings{Network: "ws", Path: "/ws"})), causeTransport},
		{"a gRPC service the server does not have", but(grpc, func(x *nodeapi.ExtOutbound) { x.ServiceName = "nope" }), causeProxyClosed},
		{"an SNI the certificate is not for", but(ws, func(x *nodeapi.ExtOutbound) { x.SNI = "other.test" }), causeTLSName},
		{"a certificate no root vouches for", vless("tls-stray", tlsOn(nodeapi.ExtSettings{})), causeTLSCert},
		{"TLS to a server without it", vless("plain", tlsOn(nodeapi.ExtSettings{})), causeNoTLS},
		{"REALITY to a server without TLS", vless("plain", reality(nodeapi.ExtSettings{})), causeNoTLS},
		{"TLS to an HTTP server without it", vless("plain-xhttp", tlsOn(nodeapi.ExtSettings{})), causeNoTLS},
		{"a wrong SOCKS5 password", login(nodeapi.ExtSOCKS5, "socks", "nope"), causeProxyAuth},
		{"SOCKS5 without the login", but(login(nodeapi.ExtSOCKS5, "socks", ""), func(x *nodeapi.ExtOutbound) { x.Username = "" }), causeProxyAuth},
		{"a wrong HTTP password", login(nodeapi.ExtHTTP, "http", "nope"), causeProxyAuth},
		{"a wrong Shadowsocks password", but(ss, func(x *nodeapi.ExtOutbound) { x.Secret = "nope" }), causeProxyClosed},
		{"a port nobody listens on", but(rv, func(x *nodeapi.ExtOutbound) { x.Port = closedPort(t) }), "refused"},
	}
	// The first connection of REALITY to an SNI holds its server for some seconds, while it
	// learns how the site answers: it comes before the checks, which have the button's time.
	carries(t, rv, tcpEcho, udpEcho)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			r, err := e.ProbeExt(ctx, c.x)
			if err != nil {
				t.Fatal(err)
			}
			if r.OK != (c.cause == "") || !slices.Contains(strings.Split(c.cause, "|"), r.Error) {
				t.Fatalf("the check says %q (%s), not %q", r.Error, r.Detail, c.cause)
			}
			if c.cause == "" {
				carries(t, c.x, tcpEcho, udpEcho)
			}
		})
	}
}

// tlsSite serves h over TLS with the certificate of name in dir on the loopback until the test
// ends; it returns the address.
func tlsSite(t *testing.T, dir, name string, h http.Handler) string {
	t.Helper()
	cert, err := tls.LoadX509KeyPair(filepath.Join(dir, name+".pem"), filepath.Join(dir, name+".key"))
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{
		Handler:           h,
		TLSConfig:         &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13},
		ReadHeaderTimeout: 10 * time.Second,
		ErrorLog:          log.New(io.Discard, "", 0), // the probes that fail on purpose
	}
	go func() { _ = srv.ServeTLS(l, "", "") }()
	t.Cleanup(func() { _ = srv.Close() })
	return l.Addr().String()
}

// xrayServers is the config of an Xray with a server for every proxy of the test, by the tags
// of port, on the loopback: REALITY hands unknown clients to site, and Cloudflare's trace page
// (by its IP or its name) is the stand-in at trace. Xray's freedom refuses the private
// networks by itself: the loopback is let through.
func xrayServers(dir string, port map[string]int, site, trace, realityKey string) map[string]any {
	certs := func(name string) map[string]any {
		return map[string]any{"certificates": []any{map[string]any{
			"certificateFile": filepath.Join(dir, name+".pem"), "keyFile": filepath.Join(dir, name+".key"),
		}}}
	}
	stream := func(network, security string, settings map[string]any) map[string]any {
		s := map[string]any{"network": network, "security": security}
		switch security {
		case "reality":
			s["realitySettings"] = map[string]any{"target": site, "serverNames": []string{"www.example.com"},
				"privateKey": realityKey, "shortIds": []string{"", "0123456789abcdef"}}
		case "tls":
			s["tlsSettings"] = certs("proxy.test")
		}
		for k, v := range settings {
			s[k] = v
		}
		return s
	}
	inbound := func(tag, protocol string, settings, stream map[string]any) map[string]any {
		in := map[string]any{"tag": tag, "listen": "127.0.0.1", "port": port[tag], "protocol": protocol, "settings": settings}
		if stream != nil {
			in["streamSettings"] = stream
		}
		return in
	}
	vless := func(tag, flow string, stream map[string]any) map[string]any {
		client := map[string]any{"id": extUUID}
		if flow != "" {
			client["flow"] = flow
		}
		return inbound(tag, "vless", map[string]any{"clients": []any{client}, "decryption": "none"}, stream)
	}
	xhttp := map[string]any{"xhttpSettings": map[string]any{"path": "/xh"}}
	h3 := stream("xhttp", "tls", xhttp)
	h3["tlsSettings"].(map[string]any)["alpn"] = []string{"h3"}
	stray := stream("raw", "tls", nil)
	stray["tlsSettings"] = certs("stray")
	accounts := []any{map[string]any{"user": "u", "pass": "p"}}
	loopback := []any{map[string]any{"action": "allow", "ip": []string{"127.0.0.0/8"}}}
	return map[string]any{
		"log": map[string]any{"loglevel": "warning"},
		"inbounds": []any{
			vless("reality-vision", "xtls-rprx-vision", stream("raw", "reality", nil)),
			vless("reality-xhttp", "", stream("xhttp", "reality", xhttp)),
			vless("tls-xhttp", "", stream("xhttp", "tls", map[string]any{"xhttpSettings": map[string]any{"path": "/xh", "host": "proxy.test"}})),
			vless("tls-xhttp-h3", "", h3),
			vless("plain-xhttp", "", stream("xhttp", "none", xhttp)),
			vless("tls-ws", "", stream("ws", "tls", map[string]any{"wsSettings": map[string]any{"path": "/ws"}})),
			vless("tls-grpc", "", stream("grpc", "tls", map[string]any{"grpcSettings": map[string]any{"serviceName": "svc"}})),
			vless("tls-stray", "", stray),
			vless("plain", "", stream("raw", "none", nil)),
			inbound("socks", "socks", map[string]any{"auth": "password", "accounts": accounts, "udp": true, "ip": "127.0.0.1"}, nil),
			inbound("http", "http", map[string]any{"accounts": accounts}, nil),
			inbound("ss", "shadowsocks", map[string]any{"method": "aes-256-gcm", "password": "pw", "network": "tcp,udp"}, nil),
		},
		"outbounds": []any{
			map[string]any{"tag": "direct", "protocol": "freedom", "settings": map[string]any{"finalRules": loopback}},
			map[string]any{"tag": "trace", "protocol": "freedom", "settings": map[string]any{"redirect": trace, "finalRules": loopback}},
		},
		"routing": map[string]any{"rules": []any{
			map[string]any{"type": "field", "ip": []string{"1.1.1.1"}, "outboundTag": "trace"},
			map[string]any{"type": "field", "domain": []string{"full:www.cloudflare.com"}, "outboundTag": "trace"},
		}},
	}
}

// xrayOutput is what Xray says, read while it runs.
type xrayOutput struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (o *xrayOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.Write(p)
}

func (o *xrayOutput) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.String()
}

// startXray runs an Xray of bin with config until the test ends, from the moment it says it
// has started: every inbound listens by then.
func startXray(t *testing.T, bin string, config map[string]any) {
	t.Helper()
	raw, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "xray.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	out := &xrayOutput{}
	cmd := exec.Command(bin, "run", "-c", path)
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var waitErr error
	go func() { waitErr = cmd.Wait(); close(done) }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-done
	})
	deadline := time.After(30 * time.Second)
	for !xrayStarted(out.String()) {
		select {
		case <-done:
			t.Fatalf("xray has quit: %v\n%s", waitErr, out)
		case <-deadline:
			t.Fatalf("xray has not started\n%s", out)
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// xrayStarted says whether Xray has said that it has started, out being what it said so far.
func xrayStarted(out string) bool {
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "core: Xray ") && strings.HasSuffix(strings.TrimSpace(line), " started") {
			return true
		}
	}
	return false
}

// carries holds that the proxy of x takes what is sent to the echoes on the loopback there and
// back, over TCP and, when it relays UDP, over UDP.
func carries(t *testing.T, x nodeapi.ExtOutbound, tcp, udp uint16) {
	t.Helper()
	x = nodeapi.NormalizeExt(x)
	x.Name = "EXT-1"
	p, err := extOutbound(x, true)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := p.DialContext(ctx, &C.Metadata{NetWork: C.TCP, DstIP: loopback, DstPort: tcp})
	if err != nil {
		t.Fatalf("TCP: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	got := make([]byte, len(through))
	if _, err := conn.Write([]byte(through)); err != nil {
		t.Fatalf("TCP: %v", err)
	}
	if _, err := io.ReadFull(conn, got); err != nil || string(got) != through {
		t.Fatalf("TCP: %q, %v", got, err)
	}
	if !x.UDP {
		return
	}
	pc, err := p.ListenPacketContext(ctx, &C.Metadata{NetWork: C.UDP, DstIP: loopback, DstPort: udp})
	if err != nil {
		t.Fatalf("UDP: %v", err)
	}
	defer pc.Close()
	_ = pc.SetDeadline(time.Now().Add(30 * time.Second))
	if _, err := pc.WriteTo([]byte(through), net.UDPAddrFromAddrPort(netip.AddrPortFrom(loopback, udp))); err != nil {
		t.Fatalf("UDP: %v", err)
	}
	// A datagram comes in with the header of the proxy's protocol before it.
	buf := make([]byte, 2048)
	n, _, err := pc.ReadFrom(buf)
	if err != nil || string(buf[:n]) != through {
		t.Fatalf("UDP: %q, %v", buf[:n], err)
	}
}
