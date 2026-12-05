package subsrc

import (
	"crypto/sha256"
	"crypto/x509"
	"slices"
	"testing"
	"time"

	"mikan/internal/nodetls"
)

// An inbound's own certificate is worked out once per certMetaTTL, not on every
// subscription request: within it the kept pin is given, past it the certificate is
// checked again, and the cache does not grow past certMetaMax certificates.
func TestCustomCertMetaKept(t *testing.T) {
	pair, err := nodetls.Generate("custom.example.com", x509.ExtKeyUsageServerAuth, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	wantPin, wantSNI, wantNames := certMetaOf(pair.CertPEM)
	if wantPin == "" {
		t.Fatal("a self-signed certificate has a pin")
	}
	if pin, sni, names := customCertMeta(pair.CertPEM); pin != wantPin || sni != wantSNI || !slices.Equal(names, wantNames) {
		t.Fatalf("first: %q %q %v, want %q %q %v", pin, sni, names, wantPin, wantSNI, wantNames)
	}
	key := sha256.Sum256([]byte(pair.CertPEM))
	certMetas.Lock()
	kept := certMetas.m[key]
	kept.pin = "kept"
	certMetas.m[key] = kept
	certMetas.Unlock()
	if pin, _, _ := customCertMeta(pair.CertPEM); pin != "kept" {
		t.Fatalf("worked out again within the TTL: %q", pin)
	}
	certMetas.Lock()
	kept.at = kept.at.Add(-certMetaTTL)
	certMetas.m[key] = kept
	certMetas.Unlock()
	if pin, _, _ := customCertMeta(pair.CertPEM); pin != wantPin {
		t.Fatalf("an aged entry was given: %q", pin)
	}
	// A caller that changes its names does not change the kept ones.
	if _, _, names := customCertMeta(pair.CertPEM); len(names) > 0 {
		names[0] = "changed"
		if _, _, again := customCertMeta(pair.CertPEM); again[0] != wantNames[0] {
			t.Fatalf("kept names changed through a caller: %v", again)
		}
	}

	certMetas.Lock()
	for i := range certMetaMax {
		certMetas.m[sha256.Sum256([]byte{byte(i), byte(i >> 8)})] = certMeta{at: time.Now()}
	}
	certMetas.Unlock()
	other, err := nodetls.Generate("other.example.com", x509.ExtKeyUsageServerAuth, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	customCertMeta(other.CertPEM)
	certMetas.Lock()
	n := len(certMetas.m)
	certMetas.Unlock()
	if n != 1 {
		t.Fatalf("%d certificates kept past the bound of %d", n, certMetaMax)
	}
}
