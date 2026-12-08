package proto

import (
	"crypto/ecdh"
	"encoding/base64"
	"encoding/hex"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"mikan/internal/netaddr"
)

// Options relax checks for one installation.
type Options struct {
	// SelfStealPort allows REALITY dest 127.0.0.1:<port>: the panel's own HTTPS with a
	// real certificate for the server's domain, so the SNI matches the IP.
	SelfStealPort int
	// AnyDest skips the dest check (rendering clients of an already accepted template).
	AnyDest bool
	// AllowExtraKeys allows extra non-managed listener keys for nodes in expert mode.
	AllowExtraKeys bool
}

func validateReality(r RealityConfig, o Options) error {
	host, port, err := net.SplitHostPort(r.Dest)
	if err != nil || host == "" {
		return fail("reality_dest", "reality-config.dest")
	}
	if p, err := strconv.Atoi(port); err != nil || p < 1 || p > 65535 {
		return fail("reality_dest", "reality-config.dest")
	}
	// The node dials dest for every probe of the port, so an internal address here would
	// publish that service to the internet.
	if !o.AnyDest && !netaddr.PublicHost(host) && !(o.SelfStealPort > 0 && (host == "127.0.0.1" || host == "localhost") && port == strconv.Itoa(o.SelfStealPort)) {
		return fail("reality_dest_private", "reality-config.dest")
	}
	if _, err := RealityPublicKey(r.PrivateKey); err != nil {
		return fail("reality_key", "reality-config.private-key")
	}
	if len(r.Names()) == 0 {
		return fail("reality_sni", "reality-config.server-names")
	}
	if r.ClientShortID() == "" {
		return fail("reality_sid", "reality-config.short-id")
	}
	// An empty short ID passes: the core takes a client that sends none.
	for _, s := range r.ShortIDs {
		if len(s) > 16 || len(s)%2 != 0 {
			return fail("reality_sid", "reality-config.short-id")
		}
		if _, err := hex.DecodeString(s); err != nil {
			return fail("reality_sid", "reality-config.short-id")
		}
	}
	if _, ok := r.Extra["proxy"]; ok {
		return fail("config_key", "reality-config.proxy")
	}
	return nil
}

// realityKeys remembers the public key of each private key asked about (a panel has a
// handful): deriving it is an x25519 scalar multiplication, and every subscription fetch
// and every validation of a REALITY template does it.
var realityKeys sync.Map

// RealityPublicKey derives the client's public key from the server's private key.
func RealityPublicKey(private string) (string, error) {
	if pub, ok := realityKeys.Load(private); ok {
		return pub.(string), nil
	}
	pub, err := realityPublicKey(private)
	if err == nil {
		realityKeys.Store(private, pub)
	}
	return pub, err
}

func realityPublicKey(private string) (string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(private, "="))
	if err != nil {
		return "", err
	}
	k, err := ecdh.X25519().NewPrivateKey(raw)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(k.PublicKey().Bytes()), nil
}

func publicHTTPS(s string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.User == nil && netaddr.PublicHost(u.Hostname())
}

func str(v any) string {
	s, _ := v.(string)
	return s
}
