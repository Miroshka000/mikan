package tlscert

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mikan/internal/fsutil"
	"mikan/internal/nodetls"
)

// Holder lets the certificate be swapped (ACME renewal, host change) without a restart.
type Holder struct {
	cert atomic.Pointer[tls.Certificate]
}

func (h *Holder) Set(c *tls.Certificate) { h.cert.Store(c) }

func (h *Holder) Get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	c := h.cert.Load()
	if c == nil {
		return nil, errors.New("no certificate")
	}
	return c, nil
}

// load is the certificate held now; nil without one, and for no holder at all.
func (h *Holder) load() *tls.Certificate {
	if h == nil {
		return nil
	}
	return h.cert.Load()
}

// covering is the certificate held now when it is valid for name, else nil. A domain moved
// without its certificate made ready (saved without waiting, or written to the database)
// leaves the one of the name before in its holder until its manager settles: served to the new
// name, it would not do, and it would tell the old name to whoever asks.
func (h *Holder) covering(name string) *tls.Certificate {
	if c := h.load(); c != nil && c.Leaf != nil && Covers(c.Leaf, name) {
		return c
	}
	return nil
}

// selfMu keeps the pair dir/self.{crt,key} whole: a certificate is made and written, or
// read, by one caller at a time, so concurrent callers (a subscription, a node's sync)
// never generate two pairs or read one half of each.
var selfMu sync.Mutex

// LoadOrCreateSelfSigned reuses dir/self.{crt,key} when it covers host and is not
// about to expire, otherwise writes a fresh ECDSA P-256 certificate.
func LoadOrCreateSelfSigned(dir, host string, now time.Time) (*tls.Certificate, error) {
	selfMu.Lock()
	defer selfMu.Unlock()
	certPath, keyPath := filepath.Join(dir, "self.crt"), filepath.Join(dir, "self.key")
	if c, err := tls.LoadX509KeyPair(certPath, keyPath); err == nil && c.Leaf != nil && Covers(c.Leaf, host) && now.Add(30*24*time.Hour).Before(c.Leaf.NotAfter) {
		return &c, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	var (
		names []string
		ips   []net.IP
	)
	if ip := net.ParseIP(host); ip != nil {
		ips = []net.IP{ip}
	} else if host != "" {
		names = []string{host}
	}
	key, der, err := selfSigned(host, names, ips, now)
	if err != nil {
		return nil, err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, err
	}
	if err := fsutil.WriteFileAtomic(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		return nil, err
	}
	if err := fsutil.WriteFileAtomic(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		return nil, err
	}
	c, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		return nil, fmt.Errorf("reload self-signed: %w", err)
	}
	return &c, nil
}

// selfSignedValidity is how long a self-signed certificate is valid: 825 days, the most
// Apple's systems accept for a server certificate.
const selfSignedValidity = 825 * 24 * time.Hour

// selfSigned makes an ECDSA P-256 key and a server certificate for names and ips signed by
// it, valid from an hour before now for selfSignedValidity.
func selfSigned(commonName string, names []string, ips []net.IP, now time.Time) (*ecdsa.PrivateKey, []byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: commonName},
		DNSNames:              names,
		IPAddresses:           ips,
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(selfSignedValidity),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	return key, der, nil
}

// NewLocalCert is a certificate for the server's loopback alone (localhost, 127.0.0.1, ::1),
// made in memory at each start: what a client on the panel's own server that names nothing
// gets (BySNI.Local). Such a client checks no certificate, and this one shows nothing of the
// panel's names to the strangers the panel's own node hands over on loopback.
func NewLocalCert(now time.Time) (*tls.Certificate, error) {
	key, der, err := selfSigned("localhost", []string{"localhost"}, []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback}, now)
	if err != nil {
		return nil, err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, nil
}

// PEM returns the certificate and key files as text plus the hex SHA-256 of the leaf,
// which clients pin when the certificate is self-signed.
func PEM(dir string) (certPEM, keyPEM, pin string, err error) {
	selfMu.Lock()
	defer selfMu.Unlock()
	c, err := os.ReadFile(filepath.Join(dir, "self.crt"))
	if err != nil {
		return "", "", "", err
	}
	k, err := os.ReadFile(filepath.Join(dir, "self.key"))
	if err != nil {
		return "", "", "", err
	}
	block, _ := pem.Decode(c)
	if block == nil {
		return "", "", "", errors.New("self.crt: no PEM block")
	}
	return string(c), string(k), nodetls.PinOfDER(block.Bytes), nil
}

// BySNI serves the subscription domain's certificate to clients that name that domain, the
// addons' domain's to clients that name it, a former name's own to clients that still name
// it (links handed out before the domain changed), and the panel's to the rest, the
// domains' own clients included while they have none valid for them yet. A panel with a
// domain (SetPanelName) serves the names it answers at alone (Get).
type BySNI struct {
	Panel, Sub *Holder
	// Addons is the addons' domain's certificate; nil: none.
	Addons *Holder
	// Local is what a client on the panel's own server that names nothing gets from a panel
	// with a domain (NewLocalCert); nil: nothing.
	Local  *tls.Certificate
	name   atomic.Pointer[string]
	panel  atomic.Pointer[string]
	addons atomic.Pointer[string]
	former atomic.Pointer[Former]
}

// Former are the names the panel answered at before (acme.Formers), lower-case and without
// the final dot: Certs has the certificate each keeps ("" for clients that name none, the
// former address of a panel that had no domain), Sub those that were the subscription
// domain's.
type Former struct {
	Certs map[string]*Holder
	Sub   map[string]bool
}

// SetName is the subscription domain now; "" when there is none.
func (b *BySNI) SetName(name string) { b.name.Store(&name) }

// Name is the subscription domain, "" when there is none.
func (b *BySNI) Name() string {
	if n := b.name.Load(); n != nil {
		return *n
	}
	return ""
}

// SetPanelName is the panel's domain now; "" when it has none and is reached at its address.
func (b *BySNI) SetPanelName(name string) {
	name = sniName(strings.TrimSpace(name))
	b.panel.Store(&name)
}

// PanelName is the panel's domain as SNI names come (lower-case, no final dot); "" when
// there is none.
func (b *BySNI) PanelName() string {
	if n := b.panel.Load(); n != nil {
		return *n
	}
	return ""
}

// SetAddonsName is the addons' domain now, as the panel serves it (never its own name:
// settings.Address.AddonsName); "" when there is none.
func (b *BySNI) SetAddonsName(name string) {
	name = sniName(strings.TrimSpace(name))
	b.addons.Store(&name)
}

// AddonsName is the addons' domain as SNI names come (lower-case, no final dot); "" when
// there is none.
func (b *BySNI) AddonsName() string {
	if n := b.addons.Load(); n != nil {
		return *n
	}
	return ""
}

// IsAddons says whether a request's host is the addons' domain: such requests reach nothing
// of the panel's but the addons' pages.
func (b *BySNI) IsAddons(host string) bool {
	n := b.AddonsName()
	return n != "" && sniName(host) == n
}

// SetFormer is the former names now; nil when there are none.
func (b *BySNI) SetFormer(f *Former) { b.former.Store(f) }

// IsSub says whether a request's host is the subscription domain, now or before it
// changed: such requests reach the subscriptions alone.
func (b *BySNI) IsSub(host string) bool {
	host = sniName(host)
	if n := b.Name(); n != "" && strings.EqualFold(host, n) {
		return true
	}
	f := b.former.Load()
	return f != nil && host != "" && f.Sub[host]
}

func sniName(s string) string { return strings.ToLower(strings.TrimSuffix(s, ".")) }

// Get is tls.Config.GetCertificate. A panel with a domain serves the names it answers at
// alone (strict); one reached at its address serves everyone, the panel's certificate going
// to every name that has none of its own.
func (b *BySNI) Get(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	if hello == nil {
		return b.Panel.Get(hello)
	}
	name := sniName(hello.ServerName)
	if panel := b.PanelName(); panel != "" {
		return b.strict(hello, name, panel), nil
	}
	if n := b.Name(); n != "" && strings.EqualFold(name, n) {
		if c := b.Sub.covering(name); c != nil {
			return c, nil
		}
	}
	if b.IsAddons(name) {
		if c := b.Addons.covering(name); c != nil {
			return c, nil
		}
	}
	if f := b.former.Load(); f != nil {
		if h := f.Certs[name]; h != nil {
			if c, err := h.Get(hello); err == nil {
				return c, nil
			}
		}
	}
	return b.Panel.Get(hello)
}

// strict is the certificate for name at a panel whose domain is panel: the panel's own, the
// subscription domain's, the addons' domain's, a former name's, and for a client on the
// panel's own server that names nothing Local. Anyone else gets none, and the panel's, which
// names its domain, is not shown to whoever scans the address. nil goes back to crypto/tls
// with no error: it then answers unrecognized_name, as a web server does for a name it has
// no site for, where an error would answer internal_error, which ordinary sites do not.
func (b *BySNI) strict(hello *tls.ClientHelloInfo, name, panel string) *tls.Certificate {
	if name == panel {
		return b.Panel.cert.Load()
	}
	if sub := b.Name(); name != "" && strings.EqualFold(name, sub) {
		return b.ownCert(b.Sub, name)
	}
	if b.IsAddons(name) {
		return b.ownCert(b.Addons, name)
	}
	if f := b.former.Load(); f != nil {
		if h := f.Certs[name]; h != nil {
			return h.cert.Load() // one whose certificate is gone gets none, not the panel's
		}
	}
	if name == "" && fromHere(hello.Conn) {
		return b.Local
	}
	return nil
}

// ownCert is the certificate h keeps for name, a domain of the panel's besides its own (the
// subscription domain, the addons' domain); until it has one valid for the name the panel's,
// when that is valid for the name as well (a wildcard) and so shows no other domain; else none.
func (b *BySNI) ownCert(h *Holder, name string) *tls.Certificate {
	if c := h.covering(name); c != nil {
		return c
	}
	return b.Panel.covering(name)
}

// fromHere says whether c comes from the panel's own server: over loopback, or from the
// very address it reached (a panel bound to one address of its server, MIKAN_PANEL_LISTEN).
// A packet from elsewhere does not carry an address of the server's own as its source: the
// kernel drops such martians, and the answers would go to the server itself anyway.
func fromHere(c net.Conn) bool {
	if c == nil {
		return false
	}
	remote, ok := c.RemoteAddr().(*net.TCPAddr)
	if !ok {
		return false
	}
	local, ok := c.LocalAddr().(*net.TCPAddr)
	if !ok {
		return false
	}
	from, to := remote.AddrPort().Addr().Unmap(), local.AddrPort().Addr().Unmap()
	return from.IsValid() && (from.IsLoopback() || from == to)
}
