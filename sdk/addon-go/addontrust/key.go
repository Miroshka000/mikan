package addontrust

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
)

// strictBase64 is standard base64 with its padding and no bits past the data, so a value has
// one form; line breaks inside it are refused apart (decodeBase64).
var strictBase64 = base64.StdEncoding.Strict()

// The numbers of edwards25519 (RFC 8032, 5.1): the field's prime p, d of the curve
// -x^2 + y^2 = 1 + d*x^2*y^2 and the order L of the base point.
var (
	fieldP = new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 255), big.NewInt(19))
	curveD = new(big.Int).Mod(new(big.Int).Mul(big.NewInt(-121665), new(big.Int).ModInverse(big.NewInt(121666), fieldP)), fieldP)
	groupL = new(big.Int).Add(new(big.Int).Lsh(big.NewInt(1), 252), bigDecimal("27742317777372353535851937790883648493"))
)

// smallOrderY are the y of the eight points of small order, as an encoding has them without
// its sign bit: 0 (order 4), 1 (the identity), p-1 (order 2) and the two of order 8. Under
// such a key one signature passes for many messages, and verify_strict, which the host
// checks with, refuses it as a key and as R.
var smallOrderY = [...][32]byte{
	hex32("0000000000000000000000000000000000000000000000000000000000000000"),
	hex32("0100000000000000000000000000000000000000000000000000000000000000"),
	hex32("ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f"),
	hex32("26e8958fc2b227b045c3f489f2ef98f0d5dfac05d3c63339b13802886d53fc05"),
	hex32("c7176a703d4dd84fba3c0b760d10670f2a2053fa2c39ccc64ec7fd7792ac037a"),
}

// ParsePublisherKey reads a key of trust v3 as the documents write it, publisher.key and the
// keys of the catalog's roots alike: "ed25519:" and the standard base64, with padding, of the
// 44-byte DER of its SubjectPublicKeyInfo (§2.3). Any other form of the DER, of base64 or of
// the point is refused, so Go, Rust and TypeScript cannot read one key two ways; so is a
// point of small order, under which a signature can be forged.
func ParsePublisherKey(s string) (ed25519.PublicKey, error) {
	text, ok := strings.CutPrefix(s, keyPrefix)
	if !ok {
		return nil, fmt.Errorf("addontrust: a key starts with %q", keyPrefix)
	}
	der, err := decodeBase64(text)
	if err != nil {
		return nil, fmt.Errorf("addontrust: the key: %w", err)
	}
	raw, ok := bytes.CutPrefix(der, []byte(keySPKI))
	if !ok || len(raw) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("addontrust: a key is the %d-byte SubjectPublicKeyInfo of an Ed25519 key",
			len(keySPKI)+ed25519.PublicKeySize)
	}
	if err := checkPoint(raw); err != nil {
		return nil, fmt.Errorf("addontrust: the key: %w", err)
	}
	return ed25519.PublicKey(raw), nil
}

// Fingerprint is how an admin sees a key and how revocations name it, publisher_fp and
// revoked_keys[].fp: "SHA256:" and base64 without padding of sha256 over the key's 32 bytes
// (§2.3). It panics if pub is not 32 bytes long, as crypto/ed25519 does: no fingerprint
// stands for what is not a key, and the empty one is how an unsigned local addon is written.
func Fingerprint(pub ed25519.PublicKey) string {
	if len(pub) != ed25519.PublicKeySize {
		panic("addontrust: Fingerprint of a key that is not 32 bytes long")
	}
	sum := sha256.Sum256(pub)
	return fingerprintPrefix + base64.RawStdEncoding.EncodeToString(sum[:])
}

// decodeBase64 reads strict base64: Go's decoder skips line breaks, which would give one
// value many forms.
func decodeBase64(s string) ([]byte, error) {
	if strings.ContainsAny(s, "\r\n") {
		return nil, errors.New("a line break inside base64")
	}
	return strictBase64.DecodeString(s)
}

// checkPoint refuses an encoded point that verify_strict of the host refuses, as a key or as
// R, and one it would let through: a point of small order, an encoding that is not canonical
// (RFC 8032, 5.1.3) and bytes that are no point of the curve.
func checkPoint(enc []byte) error {
	if len(enc) != ed25519.PublicKeySize {
		return fmt.Errorf("a point is %d bytes, not %d", ed25519.PublicKeySize, len(enc))
	}
	y := littleEndian(enc)
	y.SetBit(y, 255, 0)
	negative := enc[31]>>7 == 1
	switch {
	case y.Cmp(fieldP) >= 0:
		return errors.New("the point is not encoded canonically: its y is not below p")
	case negative && (y.Cmp(big.NewInt(1)) == 0 || y.Cmp(new(big.Int).Sub(fieldP, big.NewInt(1))) == 0):
		return errors.New("the point is not encoded canonically: its x is 0 and has no sign")
	case isSmallOrder(enc):
		return errors.New("the point is of small order")
	case !onCurve(y):
		return errors.New("the bytes are no point of the curve")
	}
	return nil
}

// isSmallOrder says whether a canonical encoding is a point of small order: its sign bit
// aside, it is one of smallOrderY.
func isSmallOrder(enc []byte) bool {
	y := [32]byte(enc)
	y[31] &= 0x7f
	return slices.Contains(smallOrderY[:], y)
}

// onCurve says whether y, below p, is the y of a point: x^2 = (y^2 - 1) / (d*y^2 + 1) has a
// root modulo p, that is, the quotient is 0 or a square.
func onCurve(y *big.Int) bool {
	yy := new(big.Int).Mul(y, y)
	num := new(big.Int).Sub(yy, big.NewInt(1))
	den := new(big.Int).Mul(curveD, yy)
	den.Add(den, big.NewInt(1)).Mod(den, fieldP)
	inv := new(big.Int).ModInverse(den, fieldP)
	if inv == nil {
		return false
	}
	xx := num.Mul(num, inv).Mod(num, fieldP)
	return xx.Sign() == 0 || big.Jacobi(xx, fieldP) == 1
}

// canonicalScalar says whether s, the S of a signature, is below L (RFC 8032, 5.1.7): S + L
// would pass for the same signature.
func canonicalScalar(s []byte) bool {
	return littleEndian(s).Cmp(groupL) < 0
}

// littleEndian reads b as Ed25519 writes numbers.
func littleEndian(b []byte) *big.Int {
	be := slices.Clone(b)
	slices.Reverse(be)
	return new(big.Int).SetBytes(be)
}

func bigDecimal(s string) *big.Int {
	n, ok := new(big.Int).SetString(s, 10)
	if !ok {
		panic("addontrust: bad decimal constant " + s)
	}
	return n
}

func hex32(s string) [32]byte {
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != 32 {
		panic("addontrust: bad 32-byte constant " + s)
	}
	return [32]byte(b)
}
