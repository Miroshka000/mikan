package nodesync

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"slices"
	"testing"
	"time"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/db"
	"mikan/internal/proto"
)

// certFor is a self-signed certificate of names, PEM.
func certFor(t *testing.T, names ...string) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: names[0]}, DNSNames: names,
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

// The names a node's TLS inbound is held to are every name the panel gives its clients:
// the node's, the template's, those of its addresses and of the groups' addresses. Where a
// client may come with a name the panel does not know (a CDN, another server in front) or
// with none, the node keeps answering any name.
func TestServerNames(t *testing.T) {
	const vlessTLS = `{"type":"vless","mikan":{"tls":"node"}}`
	ownCert := certFor(t, "*.example.net", "own.example.net")
	for _, c := range []struct {
		name     string
		config   string
		cert     string
		hosts    []db.InboundHost
		groups   []domain.GroupAddress
		endpoint string
		want     []string
	}{
		{name: "the node's domain", config: vlessTLS, endpoint: "Node.Example.com.", want: []string{"node.example.com"}},
		{name: "AnyTLS", config: `{"type":"anytls"}`, endpoint: "node.example.com", want: []string{"node.example.com"}},
		{name: "every name of the addresses", config: `{"type":"trojan","mikan":{"tls":"node","client":{"sni":"front.example.org"}}}`, endpoint: "node.example.com",
			hosts: []db.InboundHost{
				{Position: 0, Sni: "front.example.org", Snis: []string{"front.example.org", "alt.example.org"}},
				{Position: 1, Sni: "b.example.org"},
				{Position: 2},
			},
			groups: []domain.GroupAddress{{SNI: "group.example.org"}, {}},
			want:   []string{"alt.example.org", "b.example.org", "front.example.org", "group.example.org", "node.example.com"}},
		{name: "no domain: a name of the inbound's own certificate", config: vlessTLS, cert: ownCert, want: []string{"own.example.net"}},
		{name: "no domain, no name: any name", config: vlessTLS},
		{name: "an address with no name on a node with none", config: `{"type":"vless","mikan":{"tls":"node","client":{"sni":"x.example.org"}}}`,
			hosts: []db.InboundHost{{Position: 1}}},
		{name: "an address behind a CDN", config: vlessTLS, endpoint: "node.example.com", hosts: []db.InboundHost{{Position: 1, Cdn: true, Sni: "cdn.example.org"}}},
		{name: "an address on another server", config: vlessTLS, endpoint: "node.example.com", hosts: []db.InboundHost{{Position: 1, Address: "203.0.113.9"}}},
		{name: "more addresses of an address", config: vlessTLS, endpoint: "node.example.com", hosts: []db.InboundHost{{Position: 1, Addresses: []string{"", "front.example.org"}}}},
		{name: "a group's own address", config: vlessTLS, endpoint: "node.example.com", groups: []domain.GroupAddress{{Address: "cdn.example.org"}}},
		{name: "a group's CDN", config: vlessTLS, endpoint: "node.example.com", groups: []domain.GroupAddress{{CDN: true}}},
		{name: "the template behind a CDN", config: `{"type":"vless","ws-path":"/w","mikan":{"tls":"node","client":{"server":"cdn.example.com","port":443},"cdn":{}}}`, endpoint: "node.example.com"},
		{name: "the template behind another server", config: `{"type":"vless","mikan":{"tls":"node","client":{"server":"203.0.113.9"}}}`, endpoint: "node.example.com"},
		{name: "REALITY", config: `{"type":"vless","reality-config":{"dest":"www.example.com:443","server-names":["www.example.com"]}}`, endpoint: "node.example.com"},
		{name: "a template's own server-names", config: `{"type":"vless","server-names":["own.example.com"],"mikan":{"tls":"node","expert":true}}`, endpoint: "node.example.com"},
		{name: "Hysteria2", config: `{"type":"hysteria2","alpn":["h3"]}`, endpoint: "node.example.com"},
	} {
		tpl, err := proto.Parse(c.config)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		in := db.Inbound{ID: 7, CertPem: c.cert}
		a := addresses{hosts: map[int64][]db.InboundHost{7: c.hosts}, groups: map[int64][]domain.GroupAddress{7: c.groups}}
		if got := a.serverNames(tpl, in, c.endpoint); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
