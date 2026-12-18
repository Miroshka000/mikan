package addonspec

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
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

// sigVectorsFile holds the test keys of addontrust's vectors, by fingerprint.
const sigVectorsFile = "../../testdata/addons-v3/signatures.json"

// Every key the examples of the contract's schemas write is a key addontrust takes: the
// marketplace and the CLI build their validators on the examples, and $defs/key alone takes
// bytes that are no point of the curve. The keys inside rotation documents are
// TestTrustExampleRotationHolds's.
func TestTrustExampleKeysAreKeys(t *testing.T) {
	c := load(t)
	found := 0
	for name, s := range contractSchemas(t, c) {
		examples, _ := s.root.(map[string]any)["examples"].([]any)
		for _, key := range stringsWithPrefix(examples, c.Trust.Signature.KeyPrefix) {
			found++
			if _, err := addontrust.ParsePublisherKey(key); err != nil {
				t.Errorf("%s: %s: %v", name, key, err)
			}
		}
	}
	if found == 0 {
		t.Fatal("no example writes a key")
	}
}

// stringsWithPrefix are the strings anywhere in node that start with prefix.
func stringsWithPrefix(node any, prefix string) []string {
	var out []string
	switch n := node.(type) {
	case string:
		if strings.HasPrefix(n, prefix) {
			out = append(out, n)
		}
	case []any:
		for _, item := range n {
			out = append(out, stringsWithPrefix(item, prefix)...)
		}
	case map[string]any:
		for _, item := range n {
			out = append(out, stringsWithPrefix(item, prefix)...)
		}
	}
	return out
}

// publisherRotation is mikan.publisher.rotate.json, publisher_rotate.schema.json.
type publisherRotation struct {
	Format int    `json:"format"`
	NS     string `json:"ns"`
	OldFP  string `json:"old_fp"`
	NewKey string `json:"new_key"`
	Seq    int64  `json:"seq"`
	At     string `json:"at"`
}

// The chain of rotations in the publisher doc's example holds as the panel checks it (§2.6):
// each document reads strictly, the key named by its old_fp signed it in the context of
// rotations, each new key is the next document's old one, and the last is the doc's key.
// The old keys are test keys of addontrust's vectors.
func TestTrustExampleRotationHolds(t *testing.T) {
	c := load(t)
	doc := contractSchemas(t, c)["trust/publisher_doc.schema.json"].root.(map[string]any)["examples"].([]any)[0].(map[string]any)
	keys := vectorKeys(t)
	limit := c.Trust.Documents.Items["publisher_rotate"].MaxBytes
	rotations, _ := doc["rotations"].([]any)
	if len(rotations) == 0 {
		t.Fatal("the publisher doc's example has no rotation")
	}
	fp := ""
	for i, item := range rotations {
		r := item.(map[string]any)
		body, err := base64.StdEncoding.DecodeString(r["doc"].(string))
		if err != nil {
			t.Fatalf("rotation %d: %v", i, err)
		}
		var rot publisherRotation
		if err := addontrust.DecodeStrict(body, limit, &rot); err != nil {
			t.Fatalf("rotation %d: %v", i, err)
		}
		if fp != "" && rot.OldFP != fp {
			t.Errorf("rotation %d: old_fp %s, want the fingerprint of the key before it, %s", i, rot.OldFP, fp)
		}
		checkRotationSignature(t, keys[rot.OldFP], body, r["sig"].(string))
		next, err := addontrust.ParsePublisherKey(rot.NewKey)
		if err != nil {
			t.Fatalf("rotation %d: new_key: %v", i, err)
		}
		fp = addontrust.Fingerprint(next)
	}
	if want := addontrust.Fingerprint(parseExampleKey(t, doc["key"].(string))); fp != want {
		t.Errorf("the last new_key has the fingerprint %s, the doc's key %s", fp, want)
	}
}

func checkRotationSignature(t *testing.T, old ed25519.PublicKey, body []byte, sig string) {
	t.Helper()
	if old == nil {
		t.Errorf("%s: old_fp is no test key of %s", body, sigVectorsFile)
		return
	}
	raw, err := addontrust.ParseSig(sig)
	if err == nil {
		err = addontrust.Verify(addontrust.ContextPublisherRotate, old, body, raw)
	}
	if err != nil {
		t.Errorf("%s: %v", body, err)
	}
}

func parseExampleKey(t *testing.T, s string) ed25519.PublicKey {
	t.Helper()
	pub, err := addontrust.ParsePublisherKey(s)
	if err != nil {
		t.Fatalf("%s: %v", s, err)
	}
	return pub
}

// vectorKeys are the keys addontrust's vectors take, by fingerprint.
func vectorKeys(t *testing.T) map[string]ed25519.PublicKey {
	t.Helper()
	raw, err := os.ReadFile(sigVectorsFile)
	if err != nil {
		t.Fatal(err)
	}
	var vectors struct {
		Keys []struct {
			Key   string `json:"key"`
			Error bool   `json:"error"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(raw, &vectors); err != nil {
		t.Fatal(err)
	}
	out := map[string]ed25519.PublicKey{}
	for _, k := range vectors.Keys {
		if !k.Error {
			pub := parseExampleKey(t, k.Key)
			out[addontrust.Fingerprint(pub)] = pub
		}
	}
	return out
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
