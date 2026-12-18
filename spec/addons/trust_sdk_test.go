package addonspec

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"regexp"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
)

// The SDK writes and reads keys and fingerprints in the form trust.yaml and the trust
// schemas give them: a fingerprint of addontrust passes every schema's $defs/fingerprint,
// which the CHECK of addon_installs.publisher_fp repeats, and a key written with trust.yaml's
// prefixes passes every $defs/key and reads back to its bytes.
func TestTrustFormsAreTheSDKs(t *testing.T) {
	c := load(t)
	sig := c.Trust.Signature
	der, err := hex.DecodeString(sig.KeySPKIPrefix)
	if err != nil {
		t.Fatal(err)
	}
	fingerprints, keys := schemaDefPatterns(t, c, "fingerprint"), schemaDefPatterns(t, c, "key")
	for i := range 32 {
		seed := sha256.Sum256([]byte{byte(i)})
		pub := ed25519.NewKeyFromSeed(seed[:]).Public().(ed25519.PublicKey)
		fp := addontrust.Fingerprint(pub)
		key := sig.KeyPrefix + base64.StdEncoding.EncodeToString(append(der, pub...))
		if !strings.HasPrefix(fp, sig.FingerprintPrefix) {
			t.Errorf("%s does not start with %s", fp, sig.FingerprintPrefix)
		}
		for name, form := range fingerprints {
			if !form.MatchString(fp) {
				t.Errorf("%s: $defs/fingerprint refuses %s", name, fp)
			}
		}
		for name, form := range keys {
			if !form.MatchString(key) {
				t.Errorf("%s: $defs/key refuses %s", name, key)
			}
		}
		if got, err := addontrust.ParsePublisherKey(key); err != nil || !bytes.Equal(got, pub) {
			t.Errorf("%s reads to %x (%v), want %x", key, got, err, pub)
		}
	}
}

// schemaDefPatterns are the patterns of $defs/<def> of the contract's schemas that have it.
func schemaDefPatterns(t *testing.T, c *Contract, def string) map[string]*regexp.Regexp {
	t.Helper()
	out := map[string]*regexp.Regexp{}
	for name, s := range contractSchemas(t, c) {
		defs, _ := s.root.(map[string]any)["$defs"].(map[string]any)
		if d, ok := defs[def].(map[string]any); ok {
			out[name] = regexp.MustCompile(d["pattern"].(string))
		}
	}
	if len(out) == 0 {
		t.Fatalf("no schema has $defs/%s", def)
	}
	return out
}
