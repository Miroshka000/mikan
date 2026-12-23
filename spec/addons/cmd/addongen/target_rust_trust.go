package main

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"math"
	"strconv"

	addonspec "mikan/spec/addons"
)

// rustTrustTypes is the struct the trust documents are written as.
const rustTrustTypes = `
/// A document of trust v3 (§2.3, §2.4): the context its signature covers, its file name in a
/// release with ` + "`<ns>`, `<name>` and `<sha256>`" + ` to fill in, and its limits.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct TrustDocument {
    pub name: &'static str,
    /// The signature's context line, newline included; empty when a hash above it holds it.
    pub context: &'static str,
    pub file: &'static str,
    pub max_bytes: u32,
    /// How far ` + "`expires`" + ` may be from now; 0 when the document has none.
    pub expires_max_days: u16,
}
`

// writeRustTrust writes the signature form and one constant a document of trust.yaml.
func writeRustTrust(b *bytes.Buffer, t addonspec.TrustFile) error {
	der, err := hex.DecodeString(t.Signature.KeySPKIPrefix)
	if err != nil {
		return fmt.Errorf("key_spki_prefix: %w", err)
	}
	b.WriteString(rustTrustTypes)
	for _, c := range []struct{ doc, name, value string }{
		{"`<file>.sig`: base64 of the 64 signature bytes and a newline (§2.3).", "SIGNATURE_SUFFIX", t.Signature.Suffix},
		{"A key is this and base64 of the 44-byte SubjectPublicKeyInfo DER.", "KEY_PREFIX", t.Signature.KeyPrefix},
		{"A fingerprint is this and base64 without padding of sha256 over the 32 raw key bytes.", "FINGERPRINT_PREFIX", t.Signature.FingerprintPrefix},
	} {
		lit, err := rustString(c.value)
		if err != nil {
			return fmt.Errorf("%s: %w", c.name, err)
		}
		fmt.Fprintf(b, "\n/// %s\npub const %s: &str = %s;\n", c.doc, c.name, lit)
	}
	bytesLit := make([]string, len(der))
	for i, x := range der {
		bytesLit[i] = fmt.Sprintf("0x%02x", x)
	}
	fmt.Fprintf(b, "\n/// The DER of a key before its 32 raw bytes.\n")
	b.WriteString(rustItems(fmt.Sprintf("pub const KEY_SPKI_PREFIX: [u8; %d] =", len(der)), "[", "]", false, bytesLit...))
	fmt.Fprintf(b, "\n/// The tolerance for the server's clock when `expires`, `at` or the `seq` of the catalog's\n/// freshness is checked.\npub const CLOCK_SKEW_SECS: u64 = %d;\n", t.ClockSkewS)
	return writeRustTrustDocuments(b, t.Documents)
}

func writeRustTrustDocuments(b *bytes.Buffer, docs addonspec.Ordered[addonspec.TrustDocument]) error {
	idents := make([]string, 0, len(docs.Keys))
	for _, name := range docs.Keys {
		d := docs.Items[name]
		ident, err := rustConstName("trust_" + name)
		if err != nil {
			return err
		}
		if d.MaxBytes <= 0 || d.MaxBytes > math.MaxUint32 || d.ExpiresMaxDays < 0 || d.ExpiresMaxDays > math.MaxUint16 {
			return fmt.Errorf("%s: max_bytes %d or expires_max_days %d out of range", name, d.MaxBytes, d.ExpiresMaxDays)
		}
		fields := []string{"name: " + strconv.Quote(name)}
		for _, f := range []struct{ field, value string }{{"context", d.Context}, {"file", d.File}} {
			lit, err := rustString(f.value)
			if err != nil {
				return fmt.Errorf("%s %s: %w", name, f.field, err)
			}
			fields = append(fields, f.field+": "+lit)
		}
		fields = append(fields, fmt.Sprintf("max_bytes: %d", d.MaxBytes), fmt.Sprintf("expires_max_days: %d", d.ExpiresMaxDays))
		fmt.Fprintf(b, "\n/// %s.\n", d.Title["en"])
		b.WriteString(rustItems("pub const "+ident+": TrustDocument =", "TrustDocument {", "}", true, fields...))
		idents = append(idents, ident)
	}
	b.WriteString("\n/// Every document of trust v3.\n")
	b.WriteString(rustItems("pub const TRUST_DOCUMENTS: &[TrustDocument] =", "&[", "]", false, idents...))
	return nil
}

// rustString is a Rust string literal of printable ASCII and newlines: Go's quoting of them is
// Rust's too, and anything else would need Rust's own escapes.
func rustString(s string) (string, error) {
	for _, r := range s {
		if r != '\n' && (r < 0x20 || r > 0x7e) {
			return "", fmt.Errorf("%q: only printable ASCII and newlines go into Rust source as they are", s)
		}
	}
	return strconv.Quote(s), nil
}
