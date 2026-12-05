package node

import (
	"crypto/tls"
	"net"
	"os"
	"slices"
	"testing"
	"time"

	"mikan/internal/nodeapi"
	"mikan/internal/proto"
)

// handshake is a TLS handshake with 127.0.0.1:port under sni ("" sends no name, as a scan of
// the address does); nil when the server gave its certificate.
func handshake(port, sni string) error {
	c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", port), 3*time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	if err := c.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	return tls.Client(c, &tls.Config{ServerName: sni, InsecureSkipVerify: true}).Handshake()
}

// A VLESS, Trojan or AnyTLS listener on a certificate, given its clients' names by the panel,
// takes a ClientHello with one of them or of its certificate (one label under a wildcard of
// it), in any case, and ends any other, one with no name included, with an alert before the
// certificate goes out: the Citrus core's server-names. Without the names it answers any name.
func TestServerNamesRefuseStrangers(t *testing.T) {
	e, err := Start(Options{DataDir: t.TempDir(), Version: "test", Log: quiet()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = e.Apply(nodeapi.DesiredState{Revision: 99}) })
	certPEM, keyPEM := testCertPEM(t, "node.example.com", "*.wild.example.com")
	given := []string{"given.example.org"}
	ins := []nodeapi.Inbound{
		{Name: "vless", Listen: "127.0.0.1", Port: freePort(t), Config: []byte(`{"type":"vless","mikan":{"tls":"node"}}`), ServerNames: given},
		{Name: "trojan", Listen: "127.0.0.1", Port: freePort(t), Config: []byte(`{"type":"trojan","mikan":{"tls":"node"}}`), ServerNames: given},
		{Name: "anytls", Listen: "127.0.0.1", Port: freePort(t), Config: []byte(`{"type":"anytls"}`), ServerNames: given},
		{Name: "open", Listen: "127.0.0.1", Port: freePort(t), Config: []byte(`{"type":"vless","mikan":{"tls":"node"}}`)},
	}
	res, err := e.Apply(nodeapi.DesiredState{Revision: 1, Inbounds: ins, TLS: &nodeapi.TLSFiles{CertPEM: certPEM, KeyPEM: keyPEM},
		Slots: []nodeapi.Slot{{Name: "s1", UUID: "00000000-0000-4000-8000-000000000001", Secret: "x"}}})
	if err != nil {
		t.Fatal(err)
	}
	st := statusOf(res.Listeners)
	for _, in := range ins {
		if !st[in.Name].OK {
			t.Fatalf("%s does not start: %+v", in.Name, st[in.Name])
		}
	}
	for _, in := range ins[:3] {
		for _, sni := range []string{"node.example.com", "x.wild.example.com", "given.example.org", "Given.Example.ORG"} {
			if err := handshake(in.Port, sni); err != nil {
				t.Errorf("%s refuses %q: %v", in.Name, sni, err)
			}
		}
		for _, sni := range []string{"", "evil.example.net", "a.b.wild.example.com", "wild.example.com", "example.com"} {
			if handshake(in.Port, sni) == nil {
				t.Errorf("%s gives its certificate to %q", in.Name, sni)
			}
		}
	}
	for _, sni := range []string{"", "evil.example.net"} {
		if err := handshake(ins[3].Port, sni); err != nil {
			t.Errorf("an inbound with no names refuses %q: %v", sni, err)
		}
	}
}

// The names reach the listener only where the core takes them: VLESS, Trojan and AnyTLS on a
// certificate, with the template's own server-names kept, not REALITY's, not another protocol.
func TestStrictNamesListener(t *testing.T) {
	certPEM, _ := testCertPEM(t, "node.example.com", "*.wild.example.com")
	path := t.TempDir() + "/c.pem"
	if err := os.WriteFile(path, []byte(certPEM), 0o600); err != nil {
		t.Fatal(err)
	}
	cert := proto.Cert{CertPath: path, KeyPath: path}
	slots := []nodeapi.Slot{{Name: "s1", UUID: "00000000-0000-4000-8000-000000000001", Secret: "x"}}
	given := []string{"Given.Example.org.", "*.", "a.*.example.com"}
	for name, c := range map[string]struct {
		config string
		want   []string
	}{
		"vless":     {`{"type":"vless","mikan":{"tls":"node"}}`, []string{"*.wild.example.com", "given.example.org", "node.example.com"}},
		"anytls":    {`{"type":"anytls"}`, []string{"*.wild.example.com", "given.example.org", "node.example.com"}},
		"own names": {`{"type":"vless","server-names":["own.example.com"],"mikan":{"tls":"node","expert":true}}`, []string{"own.example.com"}},
		"hysteria2": {`{"type":"hysteria2","alpn":["h3"]}`, nil},
	} {
		l, err := listenerFor(nodeapi.Inbound{Name: name, Port: "2443", Config: []byte(c.config)}, slots, cert, proto.Options{})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		strictNames(l, given, cert)
		got, _ := l["server-names"]
		if want := c.want; !sameNames(got, want) {
			t.Errorf("%s: server-names %v, want %v", name, got, want)
		}
	}
}

// sameNames says whether server-names v, as a listener holds them, are want.
func sameNames(v any, want []string) bool {
	var got []string
	switch x := v.(type) {
	case []string:
		got = x
	case []any:
		for _, s := range x {
			n, _ := s.(string)
			got = append(got, n)
		}
	}
	return slices.Equal(got, want)
}
