package addonspec

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// trustSigners are who signs a document of trust.yaml; "" is a document held by a hash.
var trustSigners = []string{"", "publisher", "catalog", "timestamp", "registry", "source"}

// trustFile is a file name of a release: flat, with <ns>, <name> and <sha256> to fill in.
var trustFile = regexp.MustCompile(`^[a-z0-9.<>]+\.json$`)

// Each document of trust.yaml names a schema that is there, a context of its own, and every
// trust schema is some document's.
func TestTrustDocuments(t *testing.T) {
	c := load(t)
	contexts := map[string]string{}
	named := map[string]bool{}
	for _, name := range c.Trust.Documents.Keys {
		d, w := c.Trust.Documents.Items[name], "trust.yaml "+name
		named[d.Schema] = true
		if _, ok := c.TrustSchemas[d.Schema]; !ok && d.Schema != manifestSchemaFile {
			t.Errorf("%s: schema %s is not in spec/addons", w, d.Schema)
		}
		if !slices.Contains(trustSigners, d.Signer) || (d.Signer == "") != (d.Context == "") {
			t.Errorf("%s: signer %q with context %q: a signed document has both, a hashed one neither", w, d.Signer, d.Context)
		}
		if d.Context != "" && (!strings.HasPrefix(d.Context, "mikan ") || !strings.HasSuffix(d.Context, " v3\n")) {
			t.Errorf("%s: context %q is not «mikan … v3» with a newline", w, d.Context)
		}
		if prev, dup := contexts[d.Context]; dup && d.Context != "" {
			t.Errorf("%s: context of %s too; a signature of one kind would pass for the other", w, prev)
		}
		contexts[d.Context] = name
		if !trustFile.MatchString(d.File) || d.MaxBytes <= 0 || len(d.Title["ru"]) == 0 || len(d.Title["en"]) == 0 {
			t.Errorf("%s: file %q, max_bytes %d or title", w, d.File, d.MaxBytes)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(c.TrustSchemas)) {
		if !named[name] {
			t.Errorf("%s: no document of trust.yaml names it", name)
		}
	}
}

// The prefixes of trust.yaml and the key and fingerprint patterns of the schemas say the
// same: ed25519: and base64 of the 44-byte SPKI, SHA256: and base64 without padding. A key is
// written one way in every schema, the manifest's publisher.key included: a validator built
// on a laxer pattern would pass a key the panel refuses.
func TestTrustKeyForm(t *testing.T) {
	c := load(t)
	sig := c.Trust.Signature
	der, err := hex.DecodeString(sig.KeySPKIPrefix)
	if err != nil || len(der)+32 != 44 {
		t.Fatalf("key_spki_prefix %q: want the hex of the 12 bytes before the key (%v)", sig.KeySPKIPrefix, err)
	}
	keyStart := "^" + sig.KeyPrefix + base64.StdEncoding.EncodeToString(der)
	schemas := contractSchemas(t, c)
	for name, s := range schemas {
		defs, _ := s.root.(map[string]any)["$defs"].(map[string]any)
		if fp, ok := defs["fingerprint"].(map[string]any); ok && !strings.HasPrefix(fp["pattern"].(string), "^"+sig.FingerprintPrefix) {
			t.Errorf("%s: $defs/fingerprint does not start with %s", name, sig.FingerprintPrefix)
		}
		walkSchema(s.root, "", func(at string, obj map[string]any) {
			if p, _ := obj["pattern"].(string); strings.HasPrefix(p, "^"+sig.KeyPrefix) && !strings.HasPrefix(p, keyStart) {
				t.Errorf("%s%s: a key pattern that does not start with %s", name, at, keyStart)
			}
		})
	}
	key, err := schemas[manifestSchemaFile].resolve("/properties/publisher/properties/key")
	if ref, _ := key.(map[string]any)["$ref"].(string); err != nil || ref != "#/$defs/key" {
		t.Errorf("manifest publisher.key is %v, want the $ref of $defs/key the trust schemas share (%v)", key, err)
	}
	if sig.Suffix != ".sig" || c.Trust.ClockSkewS <= 0 {
		t.Errorf("suffix %q, clock_skew_s %d", sig.Suffix, c.Trust.ClockSkewS)
	}
}

// The examples of each trust schema pass it; the rotations a publisher doc carries are
// rotation documents themselves.
func TestTrustSchemaExamples(t *testing.T) {
	c := load(t)
	schemas := contractSchemas(t, c)
	for _, name := range slices.Sorted(maps.Keys(c.TrustSchemas)) {
		s := schemas[name]
		examples, _ := s.root.(map[string]any)["examples"].([]any)
		if len(examples) == 0 {
			t.Errorf("%s: no examples", name)
		}
		for i, ex := range examples {
			for _, e := range s.validate(ex, "") {
				t.Errorf("%s examples/%d: %s", name, i, e)
			}
		}
	}
	rotate := schemas["trust/publisher_rotate.schema.json"]
	doc, _ := schemas["trust/publisher_doc.schema.json"].root.(map[string]any)["examples"].([]any)[0].(map[string]any)
	for i, r := range doc["rotations"].([]any) {
		raw, err := base64.StdEncoding.DecodeString(r.(map[string]any)["doc"].(string))
		if err != nil {
			t.Fatalf("rotation %d: %v", i, err)
		}
		v, err := decodeJSON(raw)
		if err != nil {
			t.Fatalf("rotation %d: %v", i, err)
		}
		for _, e := range rotate.validate(v, "") {
			t.Errorf("publisher_doc rotation %d: %s", i, e)
		}
	}
}

// The seq of a catalog's freshness is when it was signed, unix seconds, and no count of the
// publications (trust.yaml): the example is of a signing within the term its expires leaves.
func TestFreshnessExampleIsSignedInItsTerm(t *testing.T) {
	c := load(t)
	example := contractSchemas(t, c)["trust/catalog_timestamp.schema.json"].root.(map[string]any)["examples"].([]any)[0].(map[string]any)
	seq, err := example["seq"].(json.Number).Int64()
	if err != nil {
		t.Fatal(err)
	}
	expires, err := time.Parse(time.RFC3339, example["expires"].(string))
	if err != nil {
		t.Fatal(err)
	}
	term := time.Duration(c.Trust.Documents.Items["catalog_timestamp"].ExpiresMaxDays) * 24 * time.Hour
	if signed := time.Unix(seq, 0).UTC(); !signed.Before(expires) || expires.Sub(signed) > term {
		t.Errorf("signed at %s, expires at %s: want at most %s between them", signed, expires, term)
	}
}

// Each schema refuses what a strict parser refuses at the schema level: an unknown field and
// a wrong format, so a validator built on them is not laxer than the panel.
func TestTrustSchemasAreClosed(t *testing.T) {
	c := load(t)
	for name, s := range contractSchemas(t, c) {
		if name == manifestSchemaFile {
			continue
		}
		example := s.root.(map[string]any)["examples"].([]any)[0].(map[string]any)
		extra := maps.Clone(example)
		extra["comment"] = "an unknown field"
		if len(s.validate(extra, "")) == 0 {
			t.Errorf("%s: an unknown top-level field passed", name)
		}
		other := maps.Clone(example)
		other["format"] = json.Number("4")
		if len(s.validate(other, "")) == 0 {
			t.Errorf("%s: format 4 passed", name)
		}
	}
}
