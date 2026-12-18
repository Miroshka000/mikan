package addontrust

import (
	"crypto/ed25519"
	"errors"
	"testing"
)

// testKey is the key of RFC 8032, 7.1, TEST 1.
func testKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	return ed25519.NewKeyFromSeed(fromHex(t, "9d61b19deffd5a60ba844af492ec2cc44449c5697b326919703bac031cae7f60"))
}

// A signature holds in its own context and in no other: one kind of document never passes
// for another, whoever holds which key.
func TestSignAndVerifyInContext(t *testing.T) {
	key := testKey(t)
	pub := key.Public().(ed25519.PublicKey)
	msg := []byte(`{"format": 3}`)
	for _, ctx := range contexts {
		sig, err := Sign(ctx, key, msg)
		if err != nil {
			t.Fatal(err)
		}
		for _, other := range contexts {
			err := Verify(other, pub, msg, sig)
			if (err == nil) != (other == ctx) {
				t.Errorf("signed in %q, checked in %q: %v", ctx, other, err)
			}
			if err != nil && !errors.Is(err, ErrSignature) {
				t.Errorf("signed in %q, checked in %q: %v does not wrap ErrSignature", ctx, other, err)
			}
		}
	}
}

// A signature over the bare bytes or in a context of v2 does not pass in v3.
func TestVerifyRefusesAnotherPrefix(t *testing.T) {
	key := testKey(t)
	pub := key.Public().(ed25519.PublicKey)
	msg := []byte(`{"format": 3}`)
	for prefix, ctx := range map[string]Context{
		"":                     ContextManifest,
		"mikan catalog v1\n":   ContextCatalogIndex,
		"mikan community v1\n": ContextCommunityIndex,
	} {
		sig := ed25519.Sign(key, append([]byte(prefix), msg...))
		if err := Verify(ctx, pub, msg, sig); !errors.Is(err, ErrSignature) {
			t.Errorf("signed after %q, checked in %q: %v", prefix, ctx, err)
		}
	}
}

func TestVerifyRefusesAChange(t *testing.T) {
	key := testKey(t)
	pub := key.Public().(ed25519.PublicKey)
	msg := []byte(`{"format": 3}`)
	sig, err := Sign(ContextSourceIndex, key, msg)
	if err != nil {
		t.Fatal(err)
	}
	other := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize)).Public().(ed25519.PublicKey)
	for name, c := range map[string]struct {
		pub      ed25519.PublicKey
		msg, sig []byte
	}{
		"another key":         {other, msg, sig},
		"a byte of the bytes": {pub, []byte(`{"format": 4}`), sig},
		"a byte of the sig":   {pub, msg, append([]byte{sig[0] ^ 1}, sig[1:]...)},
		"63 bytes of the sig": {pub, msg, sig[:63]},
		"65 bytes of the sig": {pub, msg, append(sig, 0)},
		"a key of 31 bytes":   {pub[:31], msg, sig},
	} {
		if err := Verify(ContextSourceIndex, c.pub, c.msg, c.sig); !errors.Is(err, ErrSignature) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A context that is not one of trust.yaml's is a mistake of the caller, not a bad signature.
func TestUnknownContext(t *testing.T) {
	key := testKey(t)
	pub := key.Public().(ed25519.PublicKey)
	sig, err := Sign(ContextManifest, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, ctx := range []Context{"", "mikan addon manifest v3", "mikan catalog v1\n"} {
		if _, err := Sign(ctx, key, nil); err == nil {
			t.Errorf("Sign in %q: no error", ctx)
		}
		if err := Verify(ctx, pub, nil, sig); err == nil || errors.Is(err, ErrSignature) {
			t.Errorf("Verify in %q: %v", ctx, err)
		}
	}
}

func TestSignRefusesABrokenKey(t *testing.T) {
	if _, err := Sign(ContextManifest, testKey(t)[:32], nil); err == nil {
		t.Error("a 32-byte private key: no error")
	}
	damaged := append(ed25519.PrivateKey(nil), testKey(t)...)
	damaged[40] ^= 1
	if _, err := Sign(ContextManifest, damaged, nil); err == nil {
		t.Error("a public half that is not the seed's: no error")
	}
}
