package addonspec

// TrustFile is trust.yaml: signatures, keys and the documents of the catalog, the registry,
// third-party sources and key rotation (§2.3–§2.7).
type TrustFile struct {
	Format     int                    `yaml:"format"`
	Signature  TrustSignature         `yaml:"signature"`
	StrictJSON Text                   `yaml:"strict_json"`
	ClockSkewS int                    `yaml:"clock_skew_s"`
	Documents  Ordered[TrustDocument] `yaml:"documents"`
}

// TrustSignature is the form of signatures, keys and fingerprints. KeySPKIPrefix is the hex
// of the DER that comes before the 32 raw bytes of a key.
type TrustSignature struct {
	Suffix            string `yaml:"suffix"`
	KeyPrefix         string `yaml:"key_prefix"`
	KeySPKIPrefix     string `yaml:"key_spki_prefix"`
	FingerprintPrefix string `yaml:"fingerprint_prefix"`
	Note              Text   `yaml:"note"`
}

// TrustDocument is one kind of document. Context is the signature's context line, newline
// included, or "" when a hash in the document above holds it. File is its name in a release
// with <ns>, <name> and <sha256> to fill in; Schema is its JSON Schema's path in spec/addons;
// ExpiresMaxDays is how far its expires may be from now, 0 when it has none.
type TrustDocument struct {
	Context        string `yaml:"context"`
	File           string `yaml:"file"`
	Schema         string `yaml:"schema"`
	MaxBytes       int    `yaml:"max_bytes"`
	ExpiresMaxDays int    `yaml:"expires_max_days"`
	Signer         string `yaml:"signer"`
	Title          Text   `yaml:"title"`
	Note           Text   `yaml:"note"`
}
