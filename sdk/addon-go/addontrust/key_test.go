package addontrust

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"regexp"
	"testing"
)

// fingerprintForm is the form of publisher_fp and revoked_keys[].fp: the trust schemas'
// $defs/fingerprint, which the CHECK of addon_installs.publisher_fp repeats.
var fingerprintForm = regexp.MustCompile(`^SHA256:[A-Za-z0-9+/]{42}[AEIMQUYcgkosw048]$`)

func fromHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// publisherKey writes pub as a document does: ed25519: and base64 of the SubjectPublicKeyInfo.
func publisherKey(pub []byte) string {
	return keyPrefix + base64.StdEncoding.EncodeToString(append([]byte(keySPKI), pub...))
}

// The key and fingerprint publish.mdx gives authors for the test key of the SDK examples.
func TestParsePublisherKeyOfTheExamples(t *testing.T) {
	pub, err := ParsePublisherKey("ed25519:MCowBQYDK2VwAyEA2Ms8lqKe/oZm3IE5CoD2uJxTPbLoCRKlr6kJYrFnDDI=")
	if err != nil {
		t.Fatal(err)
	}
	if fp := Fingerprint(pub); fp != "SHA256:b94bf04Ixp0s0kWxderOE1IeUDgzm+FmMum/VLe4ebY" {
		t.Errorf("fingerprint %s", fp)
	}
}

func TestParsePublisherKeyRefuses(t *testing.T) {
	seed := make([]byte, ed25519.SeedSize)
	pub := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)
	good := publisherKey(pub)
	if _, err := ParsePublisherKey(good); err != nil {
		t.Fatalf("%s: %v", good, err)
	}
	for name, key := range map[string]string{
		"the zero key of the former examples": publisherKey(make([]byte, 32)),
		"a point not encoded canonically":     publisherKey(fromHex(t, "f0ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f")),
		"no point":                            publisherKey(fromHex(t, "0200000000000000000000000000000000000000000000000000000000000000")),
		"the 32 bytes without the DER":        keyPrefix + base64.StdEncoding.EncodeToString(pub),
		"a byte more":                         keyPrefix + base64.StdEncoding.EncodeToString(append(append([]byte(keySPKI), pub...), 0)),
		"the OID of X25519":                   keyPrefix + base64.StdEncoding.EncodeToString(append(fromHex(t, "302a300506032b656e032100"), pub...)),
		"no prefix":                           good[len(keyPrefix):],
		"the prefix in capitals":              "ED25519:" + good[len(keyPrefix):],
		"a newline after it":                  good + "\n",
		"a line break inside":                 good[:30] + "\n" + good[30:],
		"base64 without padding":              good[:len(good)-1],
	} {
		if got, err := ParsePublisherKey(key); err == nil {
			t.Errorf("%s: %x, want an error", name, got)
		}
	}
}

func TestFingerprint(t *testing.T) {
	for i := range 64 {
		seed := sha256.Sum256([]byte{byte(i)})
		pub := ed25519.NewKeyFromSeed(seed[:]).Public().(ed25519.PublicKey)
		sum := sha256.Sum256(pub)
		fp := Fingerprint(pub)
		if !fingerprintForm.MatchString(fp) || fp != "SHA256:"+base64.RawStdEncoding.EncodeToString(sum[:]) {
			t.Fatalf("%x: fingerprint %s", pub, fp)
		}
	}
}

// No fingerprint stands for what is not a key: the empty one is an unsigned local addon's.
func TestFingerprintPanicsOnAShortKey(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("no panic")
		}
	}()
	Fingerprint(make([]byte, 31))
}
