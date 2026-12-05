package node

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"maps"
	"net"
	"net/http"
	"strconv"
	"testing"
	"time"

	"mikan/internal/nodeapi"
	"mikan/internal/proto"
)

// ownSite asks the node's own site on loopback port for / under name, the way REALITY passes
// a stranger on: TLS with the name, HTTP/2 when the site offers it. It returns the status,
// the protocol and the TLS version the site answered with.
func ownSite(t *testing.T, port int, name string) (status int, protocol string, version uint16) {
	t.Helper()
	tr := &http.Transport{
		TLSClientConfig:   &tls.Config{ServerName: name, InsecureSkipVerify: true},
		ForceAttemptHTTP2: true,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		},
	}
	defer tr.CloseIdleConnections()
	resp, err := (&http.Client{Transport: tr, Timeout: 5 * time.Second}).Get("https://" + name + "/")
	if err != nil {
		t.Fatalf("the node's own site on %d: %v", port, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.TLS == nil || resp.TLS.PeerCertificates[0].VerifyHostname(name) != nil {
		t.Fatalf("the site's certificate is not for %s", name)
	}
	return resp.StatusCode, resp.Proto, resp.TLS.Version
}

// refused says whether nothing listens on 127.0.0.1:port.
func refused(port int) bool {
	c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), time.Second)
	if err == nil {
		c.Close()
		return false
	}
	return true
}

func freePortNumber(t *testing.T) int {
	t.Helper()
	p, err := strconv.Atoi(freePort(t))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// The node's own site answers its domain on its certificate, over TLS 1.3 with HTTP/2: what
// a REALITY target must speak. It gives the front page while the page is on and a plain 404
// otherwise, listens on 127.0.0.1 alone, moves with its port and stops with a state that
// asks for none.
func TestOwnSiteOnLoopback(t *testing.T) {
	certPEM, keyPEM := testCertPEM(t, "node.example.com")
	files := &nodeapi.TLSFiles{CertPEM: certPEM, KeyPEM: keyPEM}
	e := &Engine{log: quiet(), front: newFrontPage()}
	t.Cleanup(func() {
		e.Close()
		_ = e.front.srv.Close()
		_ = e.front.ln.Close()
	})
	e.front.set("", files)
	port := freePortNumber(t)
	e.setSelfSteal(port, true)
	if st := e.selfStealStatus.Load(); st == nil || !st.OK {
		t.Fatalf("status %+v", st)
	}
	if a, ok := e.selfSteal.ln.Addr().(*net.TCPAddr); !ok || !a.IP.Equal(net.IPv4(127, 0, 0, 1)) || a.Port != port {
		t.Fatalf("the site listens on %v, not on loopback alone", e.selfSteal.ln.Addr())
	}
	if status, protocol, version := ownSite(t, port, "node.example.com"); status != http.StatusNotFound || protocol != "HTTP/2.0" || version != tls.VersionTLS13 {
		t.Fatalf("no page: %d %s %x", status, protocol, version)
	}
	e.front.set("cats", files)
	if status, _, _ := ownSite(t, port, "node.example.com"); status != http.StatusOK {
		t.Fatalf("with the page: %d", status)
	}

	// The same port again changes nothing: the site keeps running.
	running := e.selfSteal
	if e.setSelfSteal(port, true); e.selfSteal != running {
		t.Fatal("the same port started the site anew")
	}
	moved := freePortNumber(t)
	e.setSelfSteal(moved, true)
	if !refused(port) {
		t.Fatal("the old port still listens after the move")
	}
	if status, _, _ := ownSite(t, moved, "node.example.com"); status != http.StatusOK {
		t.Fatalf("after the move: %d", status)
	}
	e.setSelfSteal(moved, false)
	if !refused(moved) || e.selfStealStatus.Load() != nil || e.selfSteal != nil {
		t.Fatal("a state without the site leaves it running")
	}
}

// A port another program holds does not stop the node: Health says why, and the next state
// tries again.
func TestOwnSiteOnABusyPort(t *testing.T) {
	certPEM, keyPEM := testCertPEM(t, "node.example.com")
	e := &Engine{log: quiet(), front: newFrontPage()}
	t.Cleanup(func() {
		e.Close()
		_ = e.front.srv.Close()
		_ = e.front.ln.Close()
	})
	e.front.set("", &nodeapi.TLSFiles{CertPEM: certPEM, KeyPEM: keyPEM})
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := busy.Addr().(*net.TCPAddr).Port
	e.setSelfSteal(port, true)
	if st := e.selfStealStatus.Load(); st == nil || st.OK || st.Error == "" || e.selfSteal != nil {
		t.Fatalf("a busy port: %+v", st)
	}
	e.RetrySelfSteal()
	if e.selfSteal != nil {
		t.Fatal("the site started on a port still held")
	}
	// The panel sends no state while nothing changes: the node's ticker tries the port again.
	busy.Close()
	e.RetrySelfSteal()
	if st := e.selfStealStatus.Load(); st == nil || !st.OK || e.selfSteal == nil {
		t.Fatalf("the port came free: %+v", st)
	}
	if status, _, _ := ownSite(t, port, "node.example.com"); status != http.StatusNotFound {
		t.Fatalf("the site on the freed port: %d", status)
	}
	// A state without the site leaves nothing for the ticker to start.
	e.setSelfSteal(port, false)
	if e.RetrySelfSteal(); e.selfSteal != nil || !refused(port) {
		t.Fatal("the ticker started a site no state asks for")
	}
}

// The site answers the names the REALITY inbounds that show it send, on the node's
// certificate even when that names another domain (an admin's own certificate): REALITY passes
// their clients' ClientHello on to the site and its clients never read the names in the answer.
// Any other name is refused as before, and an inbound with another target adds nothing.
func TestOwnSiteAnswersItsInboundsNames(t *testing.T) {
	e, err := Start(Options{DataDir: t.TempDir(), Version: "test", Log: quiet()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = e.Apply(nodeapi.DesiredState{Revision: 99})
		e.Close()
	})
	certPEM, keyPEM := testCertPEM(t, "other.example.com")
	site := freePortNumber(t)
	reality := func(dest string, names ...any) json.RawMessage {
		return proto.Template{"type": "vless", "reality-config": map[string]any{"dest": dest, "private-key": relayKey,
			"short-id": []any{"a1b2c3d4"}, "server-names": names}}.JSON()
	}
	st := nodeapi.DesiredState{Revision: 1, Inbounds: []nodeapi.Inbound{
		{Name: "own", Port: freePort(t), Config: reality(net.JoinHostPort("127.0.0.1", strconv.Itoa(site)), "Node.Example.com.", "")},
		{Name: "elsewhere", Port: freePort(t), Config: reality("www.example.org:443", "www.example.org")},
	},
		Slots: []nodeapi.Slot{{Name: "s1", UUID: "00000000-0000-4000-8000-000000000001", Secret: "a"}},
		TLS:   &nodeapi.TLSFiles{CertPEM: certPEM, KeyPEM: keyPEM}, SelfStealPort: site, SelfStealServe: true}
	if _, err := e.Apply(st); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"node.example.com": true, "other.example.com": true, "www.example.org": false, "stranger.example.net": false, "": false} {
		if got := handshakes(site, name); got != want {
			t.Errorf("%q: a handshake %v, want %v", name, got, want)
		}
	}
}

// The site's names come from the inbounds and the relay whose REALITY target it is, on
// 127.0.0.1 or localhost; another port, another target, an empty name or a state without the
// site adds none.
func TestSiteNames(t *testing.T) {
	reality := func(dest string, names ...any) json.RawMessage {
		return proto.Template{"type": "vless", "reality-config": map[string]any{"dest": dest, "server-names": names}}.JSON()
	}
	st := nodeapi.DesiredState{SelfStealPort: 32767, SelfStealServe: true,
		Inbounds: []nodeapi.Inbound{
			{Name: "a", Config: reality("127.0.0.1:32767", "a.example.com")},
			{Name: "b", Config: reality("LocalHost:32767", "B.example.com.")},
			{Name: "c", Config: reality("127.0.0.1:2053", "c.example.com")},
			{Name: "d", Config: reality("www.example.org:443", "www.example.org")},
			{Name: "e", Config: proto.Template{"type": "trojan"}.JSON()},
			{Name: "f", Config: reality("127.0.0.1:32767", "", ".")},
		},
		Relay: &nodeapi.Relay{Config: reality("127.0.0.1:32767", "relay.example.com")},
	}
	got := siteNames(st)
	want := map[string]bool{"a.example.com": true, "b.example.com": true, "relay.example.com": true}
	if !maps.Equal(got, want) {
		t.Fatalf("names %v, want %v", got, want)
	}
	st.SelfStealServe = false
	if got := siteNames(st); len(got) != 0 {
		t.Fatalf("no site, names %v", got)
	}
}

// handshakes says whether the site on 127.0.0.1:port finishes a TLS handshake for name,
// whatever certificate it gives.
func handshakes(port int, name string) bool {
	c, err := tls.DialWithDialer(&net.Dialer{Timeout: 5 * time.Second}, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)),
		&tls.Config{ServerName: name, InsecureSkipVerify: true})
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// A state that asks for the node's own site starts it once the certificate is in place: the
// REALITY inbound whose target it is runs, the node lets the panel check that target, and
// Health says the site listens. A state without it stops it.
func TestStateServesTheOwnSite(t *testing.T) {
	e, err := Start(Options{DataDir: t.TempDir(), Version: "test", Log: quiet()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = e.Apply(nodeapi.DesiredState{Revision: 99})
		e.Close()
	})
	certPEM, keyPEM := testCertPEM(t, "node.example.com")
	site := freePortNumber(t)
	dest := net.JoinHostPort("127.0.0.1", strconv.Itoa(site))
	config := proto.Template{"type": "vless", "reality-config": map[string]any{"dest": dest, "private-key": relayKey,
		"short-id": []any{"a1b2c3d4"}, "server-names": []any{"node.example.com"}}}
	st := nodeapi.DesiredState{Revision: 1, Inbounds: []nodeapi.Inbound{{Name: "reality", Port: freePort(t), Config: config.JSON()}},
		Slots: []nodeapi.Slot{{Name: "s1", UUID: "00000000-0000-4000-8000-000000000001", Secret: "a"}},
		TLS:   &nodeapi.TLSFiles{CertPEM: certPEM, KeyPEM: keyPEM}, SelfStealPort: site, SelfStealServe: true}
	res, err := e.Apply(st)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range res.Listeners {
		if !l.OK {
			t.Fatalf("listener %s: %s", l.Name, l.Error)
		}
	}
	if status, protocol, _ := ownSite(t, site, "node.example.com"); status != http.StatusNotFound || protocol != "HTTP/2.0" {
		t.Fatalf("the own site: %d %s", status, protocol)
	}
	if !e.TargetAllowed(dest) || e.TargetOptions().LoopbackPort != site {
		t.Fatal("the node does not let the panel check its own site")
	}
	if h := e.Health(); h.SelfSteal == nil || !h.SelfSteal.OK {
		t.Fatalf("health: %+v", h.SelfSteal)
	}
	st.Revision, st.SelfStealServe, st.SelfStealPort, st.Inbounds = 2, false, 0, nil
	if _, err := e.Apply(st); err != nil {
		t.Fatal(err)
	}
	if !refused(site) || e.Health().SelfSteal != nil {
		t.Fatal("the own site outlives the state that asked for it")
	}
}
