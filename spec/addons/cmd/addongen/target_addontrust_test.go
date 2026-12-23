package main

import (
	"bytes"
	"strings"
	"testing"

	addonspec "mikan/spec/addons"
)

// A context of two lines, without its newline or outside printable ASCII would let the bytes
// one context signs read as another context and other bytes, or would not go into Go source
// as it is.
func TestWriteTrustContextsRefusesABadLine(t *testing.T) {
	for _, line := range []string{
		"mikan addon manifest v3",
		"mikan addon\nmanifest v3\n",
		"\n",
		"mikan addon manifest v3\r\n",
		"mikan аддон manifest v3\n",
	} {
		c, err := addonspec.Load()
		if err != nil {
			t.Fatal(err)
		}
		doc := c.Trust.Documents.Items["manifest"]
		doc.Context = line
		c.Trust.Documents.Items["manifest"] = doc
		if err := writeTrustContexts(&bytes.Buffer{}, c.Trust.Documents); err == nil {
			t.Errorf("context %q: no error", line)
		}
	}
}

// Two documents of one context: a signature of one kind would pass for the other.
func TestWriteTrustContextsWritesEachSignedDocument(t *testing.T) {
	c, err := addonspec.Load()
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := writeTrustContexts(&b, c.Trust.Documents); err != nil {
		t.Fatal(err)
	}
	for _, name := range c.Trust.Documents.Keys {
		doc := c.Trust.Documents.Items[name]
		const decl = " Context = "
		if got := strings.Contains(b.String(), goName("Context", name)+decl); got != (doc.Context != "") {
			t.Errorf("%s with context %q: constant written %v", name, doc.Context, got)
		}
	}
}

func TestWriteTrustKeyFormRefusesBadPrefixes(t *testing.T) {
	c, err := addonspec.Load()
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*addonspec.TrustSignature){
		"spki not hex":         func(s *addonspec.TrustSignature) { s.KeySPKIPrefix = "30zz" },
		"spki empty":           func(s *addonspec.TrustSignature) { s.KeySPKIPrefix = "" },
		"key prefix with tab":  func(s *addonspec.TrustSignature) { s.KeyPrefix = "ed25519:\t" },
		"no fingerprint start": func(s *addonspec.TrustSignature) { s.FingerprintPrefix = "" },
	} {
		sig := c.Trust.Signature
		change(&sig)
		if err := writeTrustKeyForm(&bytes.Buffer{}, sig); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
