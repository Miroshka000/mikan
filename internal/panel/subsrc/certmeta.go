package subsrc

import (
	"crypto/sha256"
	"slices"
	"sync"
	"time"
)

// A subscription asks for the pin and names of an inbound's own certificate on every
// request (Inbound), and checking the chain against the system roots is the costly part of
// working them out: certMetas keeps what certMetaOf found, by the certificate, for
// certMetaTTL. A certificate that expires or a root that changes shows within that time.
const (
	certMetaTTL = 10 * time.Minute
	// certMetaMax is how many certificates are kept; past it the cache starts over, so
	// ones replaced long ago do not pile up.
	certMetaMax = 256
)

type certMeta struct {
	pin, sni string
	names    []string
	at       time.Time
}

var certMetas = struct {
	sync.Mutex
	m map[[sha256.Size]byte]certMeta
}{m: map[[sha256.Size]byte]certMeta{}}

// customCertMeta is certMetaOf(certPEM), worked out at most once per certMetaTTL. The check
// runs outside the lock: two requests that miss together both do it, and neither waits.
func customCertMeta(certPEM string) (pin, sni string, names []string) {
	key := sha256.Sum256([]byte(certPEM))
	now := time.Now()
	certMetas.Lock()
	m, ok := certMetas.m[key]
	certMetas.Unlock()
	if !ok || now.Sub(m.at) >= certMetaTTL {
		m.pin, m.sni, m.names = certMetaOf(certPEM)
		m.at = now
		certMetas.Lock()
		if len(certMetas.m) >= certMetaMax {
			clear(certMetas.m)
		}
		certMetas.m[key] = m
		certMetas.Unlock()
	}
	// The names go to every request's build: each gets its own copy.
	return m.pin, m.sni, slices.Clone(m.names)
}
