package addontrust

import (
	"bytes"
	"crypto/ed25519"
	"math/big"
	"testing"
)

// point is an affine point of edwards25519 with arithmetic of the tests' own, apart from
// crypto/ed25519, to check the numbers and the list of small order key.go relies on.
type point struct{ x, y *big.Int }

var identity = point{x: big.NewInt(0), y: big.NewInt(1)}

func modP(n *big.Int) *big.Int { return n.Mod(n, fieldP) }

// decodePoint reads a canonical encoding (RFC 8032, 5.1.3); ok is false for anything else.
func decodePoint(enc []byte) (point, bool) {
	y := littleEndian(enc)
	y.SetBit(y, 255, 0)
	if y.Cmp(fieldP) >= 0 {
		return point{}, false
	}
	yy := new(big.Int).Mul(y, y)
	num := modP(new(big.Int).Sub(yy, big.NewInt(1)))
	den := modP(new(big.Int).Add(new(big.Int).Mul(curveD, yy), big.NewInt(1)))
	xx := modP(new(big.Int).Mul(num, new(big.Int).ModInverse(den, fieldP)))
	x := new(big.Int).ModSqrt(xx, fieldP)
	sign := uint(enc[31] >> 7)
	if x == nil || (x.Sign() == 0 && sign == 1) {
		return point{}, false
	}
	if x.Bit(0) != sign {
		x = modP(x.Sub(fieldP, x))
	}
	return point{x: x, y: y}, true
}

// add is the complete addition law of -x^2 + y^2 = 1 + d*x^2*y^2.
func (a point) add(b point) point {
	xy := modP(new(big.Int).Mul(new(big.Int).Mul(a.x, b.x), new(big.Int).Mul(a.y, b.y)))
	dxy := modP(new(big.Int).Mul(curveD, xy))
	xNum := new(big.Int).Add(new(big.Int).Mul(a.x, b.y), new(big.Int).Mul(a.y, b.x))
	yNum := new(big.Int).Add(new(big.Int).Mul(a.y, b.y), new(big.Int).Mul(a.x, b.x))
	xDen := modP(new(big.Int).Add(big.NewInt(1), dxy))
	yDen := modP(new(big.Int).Sub(big.NewInt(1), dxy))
	return point{
		x: modP(xNum.Mul(xNum, new(big.Int).ModInverse(xDen, fieldP))),
		y: modP(yNum.Mul(yNum, new(big.Int).ModInverse(yDen, fieldP))),
	}
}

func (a point) equal(b point) bool { return a.x.Cmp(b.x) == 0 && a.y.Cmp(b.y) == 0 }

// encode writes a as RFC 8032, 5.1.2 does: y in 32 bytes, little-endian, and the low bit of x
// in the top bit.
func (a point) encode() []byte {
	enc := littleEndianBytes(a.y)
	enc[31] |= byte(a.x.Bit(0)) << 7
	return enc
}

// times is [n]a by doubling and adding.
func (a point) times(n *big.Int) point {
	out := identity
	for i := n.BitLen() - 1; i >= 0; i-- {
		out = out.add(out)
		if n.Bit(i) == 1 {
			out = out.add(a)
		}
	}
	return out
}

// basePoint is B of RFC 8032, 5.1: y = 4/5 and x even.
func basePoint(t *testing.T) point {
	t.Helper()
	b, ok := decodePoint(fromHex(t, "5866666666666666666666666666666666666666666666666666666666666666"))
	if !ok {
		t.Fatal("the base point does not decode")
	}
	return b
}

// The numbers of key.go are those of RFC 8032: d*121666 = -121665 and [L]B is the identity.
func TestCurveNumbers(t *testing.T) {
	check := modP(new(big.Int).Add(new(big.Int).Mul(curveD, big.NewInt(121666)), big.NewInt(121665)))
	if check.Sign() != 0 {
		t.Errorf("d*121666 + 121665 = %v mod p, want 0", check)
	}
	if want := littleEndian(fromHex(t, "edd3f55c1a631258d69cf7a2def9de1400000000000000000000000000000010")); groupL.Cmp(want) != 0 {
		t.Errorf("L = %v, want %v", groupL, want)
	}
	if !basePoint(t).times(groupL).equal(identity) {
		t.Error("[L]B is not the identity")
	}
}

// smallOrderY gives all eight points of small order and nothing else: the points of order
// dividing 8 are a group of eight (the curve's group is Z/8 x Z/L).
func TestSmallOrderPoints(t *testing.T) {
	seen := map[string]bool{}
	for _, y := range smallOrderY {
		for _, sign := range []byte{0, 0x80} {
			enc := y
			enc[31] |= sign
			p, ok := decodePoint(enc[:])
			if !ok {
				continue
			}
			if !p.times(big.NewInt(8)).equal(identity) {
				t.Errorf("%x: [8]P is not the identity", enc)
			}
			if !isSmallOrder(enc[:]) {
				t.Errorf("%x: isSmallOrder says no", enc)
			}
			seen[p.x.String()+","+p.y.String()] = true
		}
	}
	if len(seen) != 8 {
		t.Errorf("%d points of small order, want 8", len(seen))
	}
	b := basePoint(t)
	if isSmallOrder(fromHex(t, "5866666666666666666666666666666666666666666666666666666666666666")) || b.times(big.NewInt(8)).equal(identity) {
		t.Error("the base point is taken for one of small order")
	}
}

func TestCheckPoint(t *testing.T) {
	for name, c := range map[string]struct {
		hex string
		ok  bool
	}{
		"the base point":                    {"5866666666666666666666666666666666666666666666666666666666666666", true},
		"the base point negated":            {"58666666666666666666666666666666666666666666666666666666666666e6", true},
		"y = 0, of order 4":                 {"0000000000000000000000000000000000000000000000000000000000000000", false},
		"the identity":                      {"0100000000000000000000000000000000000000000000000000000000000000", false},
		"the identity with a sign":          {"0100000000000000000000000000000000000000000000000000000000000080", false},
		"y = p, the zero key once more":     {"edffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f", false},
		"y = p + 3, a point of large order": {"f0ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f", false},
		"y = 2, no point":                   {"0200000000000000000000000000000000000000000000000000000000000000", false},
		"31 bytes":                          {"58666666666666666666666666666666666666666666666666666666666666", false},
	} {
		err := checkPoint(fromHex(t, c.hex))
		if (err == nil) != c.ok {
			t.Errorf("%s: %v, want ok %v", name, err, c.ok)
		}
	}
	// y = p + 3 is a point crypto/ed25519 takes: only the encoding is wrong.
	if _, ok := decodePoint(fromHex(t, "0300000000000000000000000000000000000000000000000000000000000000")); !ok {
		t.Error("y = 3 is no point: the case of y = p + 3 proves nothing")
	}
}

// mixedOrderKey is test key A plus a point of order 8. Its order is 8L: it is no point of small
// order, and verify_strict takes it as a key, as checkPoint does.
func mixedOrderKey(t *testing.T) []byte {
	t.Helper()
	a, okA := decodePoint(ed25519.NewKeyFromSeed(fromHex(t, seedA)).Public().(ed25519.PublicKey))
	torsion, okT := decodePoint(fromHex(t, "26e8958fc2b227b045c3f489f2ef98f0d5dfac05d3c63339b13802886d53fc05"))
	if !okA || !okT {
		t.Fatal("test key A or the point of order 8 does not decode")
	}
	return a.add(torsion).encode()
}

func TestMixedOrderKey(t *testing.T) {
	enc := mixedOrderKey(t)
	p, ok := decodePoint(enc)
	if !ok || !bytes.Equal(p.encode(), enc) {
		t.Fatalf("%x does not decode to itself", enc)
	}
	if p.times(groupL).equal(identity) || p.times(big.NewInt(8)).equal(identity) {
		t.Error("of prime or of small order, not of both")
	}
	if !p.times(new(big.Int).Lsh(groupL, 3)).equal(identity) {
		t.Error("[8L]P is not the identity")
	}
	if err := checkPoint(enc); err != nil {
		t.Errorf("checkPoint refuses a key verify_strict takes: %v", err)
	}
	if base := basePoint(t); !bytes.Equal(base.encode(), fromHex(t, "5866666666666666666666666666666666666666666666666666666666666666")) {
		t.Errorf("the base point encodes as %x", base.encode())
	}
}

func TestCanonicalScalar(t *testing.T) {
	lMinus1 := new(big.Int).Sub(groupL, big.NewInt(1))
	for name, c := range map[string]struct {
		n  *big.Int
		ok bool
	}{
		"0":       {big.NewInt(0), true},
		"L - 1":   {lMinus1, true},
		"L":       {groupL, false},
		"L + 1":   {new(big.Int).Add(groupL, big.NewInt(1)), false},
		"2^256-1": {new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1)), false},
	} {
		be := c.n.FillBytes(make([]byte, 32))
		le := make([]byte, 32)
		for i, x := range be {
			le[31-i] = x
		}
		if got := canonicalScalar(le); got != c.ok {
			t.Errorf("%s: %v, want %v", name, got, c.ok)
		}
	}
}
