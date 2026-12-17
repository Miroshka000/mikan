package credscan

import (
	"crypto/x509"
	"strings"
	"testing"
	"time"

	"mikan/internal/nodetls"
	"mikan/internal/panel/store/db"
)

// A node's key is found however it was pasted: after a prefix with no key, after a doubled
// prefix, right before or after another key with nothing between.
func TestScanFindsNodeKeysNextToOthers(t *testing.T) {
	key, pin := nodeKey(t)
	other, _ := nodeKey(t)
	s := secrets(t, db.CredscanSecretsRow{Source: fromNodes, Secret: pin})
	for _, c := range []struct{ name, value string }{
		{"alone", key},
		{"after a doubled prefix", nodeKeyPrefix + key},
		{"after a prefix and a letter", nodeKeyPrefix + "x" + key},
		{"right before another key", key + other},
		{"right after another key", other + key},
		{"apart by a space", other + " " + key},
	} {
		wantKind(t, c.name, Scan(c.value, s), KindNodeKey, key)
	}
}

// A value decodes at most maxNodeKeys keys, each body once: a key is checked as a pair of a
// certificate and its private key, and a value of keys alone would cost tens of times one of
// words. Past them the scan stops as too large; a key met again is not counted twice.
func TestScanBoundsTheNodeKeysItDecodes(t *testing.T) {
	keys := make([]string, maxNodeKeys+1)
	for i := range keys {
		keys[i], _ = nodeKey(t)
	}
	if f := Scan(strings.Join(keys[:maxNodeKeys], " "), PanelSecrets{}); f != nil {
		t.Fatalf("keys at the limit: %+v", f)
	}
	if f := Scan(strings.Join(keys, " "), PanelSecrets{}); f == nil || f.Kind != KindTooLarge {
		t.Fatalf("keys past the limit: %+v", f)
	}
	live, pin := nodeKey(t)
	s := secrets(t, db.CredscanSecretsRow{Source: fromNodes, Secret: pin})
	wantKind(t, "after one key met again and again", Scan(strings.Repeat(keys[0]+" ", 10*maxNodeKeys)+live, s), KindNodeKey, live)
}

// The keys the panel makes lie within the lengths of a body the scan decodes, with the longest
// names, host and address a node's key can carry and with none.
func TestNodeKeysOfThePanelFitTheBodiesDecoded(t *testing.T) {
	name, err := nodetls.HostName()
	if err != nil {
		t.Fatal(err)
	}
	cert, err := nodetls.Generate(name, x509.ExtKeyUsageServerAuth, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	host := strings.Repeat("a", 61) + "." + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + "." + strings.Repeat("d", 63)
	for _, k := range []nodetls.Key{
		{Port: 1, PanelPin: strings.Repeat("ab", 32), CertPEM: cert.CertPEM, KeyPEM: cert.KeyPEM},
		// A node's name is up to 200 characters, each "<" of it written as six (<).
		{Port: 65535, PanelPin: strings.Repeat("ab", 32), CertPEM: cert.CertPEM, KeyPEM: cert.KeyPEM,
			NodeLabel: strings.Repeat("<", 200), PanelURL: "https://" + host + ":65535", Host: host},
	} {
		key, err := k.Encode()
		if err != nil {
			t.Fatal(err)
		}
		if body := strings.TrimPrefix(key, nodeKeyPrefix); len(body) < minNodeKeyBody || len(body) > maxNodeKeyBody {
			t.Fatalf("a key's body of %d characters, the scan decodes %d to %d", len(body), minNodeKeyBody, maxNodeKeyBody)
		}
	}
}
