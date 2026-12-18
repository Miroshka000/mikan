package addontrust

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Context is the line a signature of trust v3 covers before a document's bytes (§2.3), one for
// each kind of signed document, so a signature of one kind never passes for another. Its
// values are the Context constants; Sign and Verify refuse any other, the empty one too: a
// signature over the bare bytes is the one each kind would share.
type Context string

// ErrSignature is the error Verify wraps when a signature does not hold.
var ErrSignature = errors.New("addontrust: the signature does not hold")

// Sign signs msg in ctx with key: the signature covers the context line and then msg as it
// is, with no canonical form (§2.3). It returns the 64 bytes of the signature; a .sig file
// holds them as base64 and a newline (ParseSigFile), a document's field as base64 alone
// (ParseSig).
func Sign(ctx Context, key ed25519.PrivateKey, msg []byte) ([]byte, error) {
	signed, err := ctx.signed(msg)
	if err != nil {
		return nil, err
	}
	if len(key) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("addontrust: a private key is %d bytes, not %d", ed25519.PrivateKeySize, len(key))
	}
	// crypto/ed25519 signs with the public half as it finds it: a damaged key file would give
	// signatures nobody can check.
	if !bytes.Equal(ed25519.NewKeyFromSeed(key.Seed())[ed25519.SeedSize:], key[ed25519.SeedSize:]) {
		return nil, errors.New("addontrust: the public half of the private key is not its seed's")
	}
	return ed25519.Sign(key, signed), nil
}

// Verify checks that sig, 64 bytes, signs msg in ctx under pub. It takes no more than
// verify_strict of ed25519-dalek, with which the host checks the same bytes: a key or an R of
// small order and a non-canonical encoding of S or of a point are refused, where
// crypto/ed25519 alone takes a forgery under such a key. A signature that does not hold gives
// an error that wraps ErrSignature.
func Verify(ctx Context, pub ed25519.PublicKey, msg, sig []byte) error {
	signed, err := ctx.signed(msg)
	if err != nil {
		return err
	}
	if err := checkSignature(pub, sig); err != nil {
		return fmt.Errorf("%w: %w", ErrSignature, err)
	}
	if !ed25519.Verify(pub, signed, sig) {
		return ErrSignature
	}
	return nil
}

// checkSignature refuses what verify_strict refuses before it solves the equation of the
// signature; crypto/ed25519 checks S as well, and is not trusted to go on doing so.
func checkSignature(pub ed25519.PublicKey, sig []byte) error {
	if err := checkPoint(pub); err != nil {
		return fmt.Errorf("the key: %w", err)
	}
	if len(sig) != ed25519.SignatureSize {
		return fmt.Errorf("a signature is %d bytes, not %d", ed25519.SignatureSize, len(sig))
	}
	if err := checkPoint(sig[:32]); err != nil {
		return fmt.Errorf("the signature's R: %w", err)
	}
	if !canonicalScalar(sig[32:]) {
		return errors.New("the signature's S is not below the order of the group")
	}
	return nil
}

// signed is what a signature in c covers: the context line, then msg. A context that is not
// one of trust.yaml's is a mistake of the caller, not a signature that does not hold.
func (c Context) signed(msg []byte) ([]byte, error) {
	if !slices.Contains(contexts, c) {
		return nil, fmt.Errorf("addontrust: unknown context %q", c)
	}
	return append([]byte(c), msg...), nil
}

// sigFileEnd is what a .sig file may hold after its signature: a file ends in a newline, and
// an editor may leave a CR, spaces or tabs.
const sigFileEnd = " \t\r\n"

// ParseSig reads a signature as a document's field holds it, manifest_sig and
// rotations[].sig: the standard base64, with padding, of its 64 bytes (§2.3) and nothing else,
// as the trust schemas' $defs/sig has it. A .sig file is ParseSigFile's.
func ParseSig(s string) ([]byte, error) {
	sig, err := decodeBase64(s)
	if err != nil {
		return nil, fmt.Errorf("addontrust: the signature: %w", err)
	}
	if len(sig) != ed25519.SignatureSize {
		return nil, fmt.Errorf("addontrust: a signature is %d bytes, not %d", ed25519.SignatureSize, len(sig))
	}
	return sig, nil
}

// ParseSigFile reads a .sig file next to a document: the signature as ParseSig reads it, and
// after it spaces, tabs, CR and LF, which are dropped. Anything else is refused, before the
// signature or inside it too.
func ParseSigFile(b []byte) ([]byte, error) {
	return ParseSig(strings.TrimRight(string(b), sigFileEnd))
}
