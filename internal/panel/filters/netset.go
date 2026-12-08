package filters

import (
	"cmp"
	"encoding/binary"
	"math/bits"
	"net/netip"
	"slices"
)

// The ingress lists' networks as sets of addresses: a download is merged into one, the
// protected addresses are cut out of it, and the nodes get the fewest networks that cover the
// same addresses. A list may hold twenty thousand networks, so the work is done on sorted
// spans of addresses as numbers, not on networks one against another.

// u128 is an address as a number: an IPv4 one in the low 32 bits, an IPv6 one whole.
type u128 struct{ hi, lo uint64 }

func toU128(a netip.Addr) u128 {
	if a.Is4() {
		b := a.As4()
		return u128{lo: uint64(binary.BigEndian.Uint32(b[:]))}
	}
	b := a.As16()
	return u128{hi: binary.BigEndian.Uint64(b[:8]), lo: binary.BigEndian.Uint64(b[8:])}
}

func (v u128) addr(is4 bool) netip.Addr {
	if is4 {
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], uint32(v.lo))
		return netip.AddrFrom4(b)
	}
	var b [16]byte
	binary.BigEndian.PutUint64(b[:8], v.hi)
	binary.BigEndian.PutUint64(b[8:], v.lo)
	return netip.AddrFrom16(b)
}

func (v u128) cmp(w u128) int {
	if c := cmp.Compare(v.hi, w.hi); c != 0 {
		return c
	}
	return cmp.Compare(v.lo, w.lo)
}

// next and prev wrap around at the ends of the numbers; no caller steps past an end.
func (v u128) next() u128 {
	lo, carry := bits.Add64(v.lo, 1, 0)
	return u128{v.hi + carry, lo}
}

func (v u128) prev() u128 {
	lo, borrow := bits.Sub64(v.lo, 1, 0)
	return u128{v.hi - borrow, lo}
}

func (v u128) minus(w u128) u128 {
	lo, borrow := bits.Sub64(v.lo, w.lo, 0)
	hi, _ := bits.Sub64(v.hi, w.hi, borrow)
	return u128{hi, lo}
}

func (v u128) or(w u128) u128 { return u128{v.hi | w.hi, v.lo | w.lo} }

// trailingZeros is 128 for zero.
func (v u128) trailingZeros() int {
	if v.lo != 0 {
		return bits.TrailingZeros64(v.lo)
	}
	return 64 + bits.TrailingZeros64(v.hi)
}

func (v u128) bitLen() int {
	if v.hi != 0 {
		return 64 + bits.Len64(v.hi)
	}
	return bits.Len64(v.lo)
}

// ones is the number with the n lowest bits set: the host part of a network.
func ones(n int) u128 {
	switch {
	case n <= 0:
		return u128{}
	case n < 64:
		return u128{lo: 1<<n - 1}
	case n < 128:
		return u128{hi: 1<<(n-64) - 1, lo: ^uint64(0)}
	}
	return u128{^uint64(0), ^uint64(0)}
}

// span is the addresses from first to last, both in.
type span struct{ first, last u128 }

// netSet is a set of addresses as spans in order, none overlapping or touching another, the
// IPv4 and the IPv6 ones apart.
type netSet struct{ v4, v6 []span }

func newNetSet(ps []netip.Prefix) netSet {
	// Lists are mostly IPv4.
	s := netSet{v4: make([]span, 0, len(ps))}
	for _, p := range ps {
		if !p.IsValid() {
			continue
		}
		p = p.Masked()
		first := toU128(p.Addr())
		r := span{first, first.or(ones(p.Addr().BitLen() - p.Bits()))}
		if p.Addr().Is4() {
			s.v4 = append(s.v4, r)
		} else {
			s.v6 = append(s.v6, r)
		}
	}
	return netSet{merge(s.v4), merge(s.v6)}
}

// size4 is how many IPv4 addresses the set holds.
func (s netSet) size4() uint64 {
	var n uint64
	for _, r := range s.v4 {
		n += r.last.lo - r.first.lo + 1
	}
	return n
}

// size6 is how many IPv6 /32 networks the set's IPv6 addresses take, a span narrower than one
// counted as one: a list's IPv6 is weighed in those (maxListSpan6).
func (s netSet) size6() uint64 {
	var n uint64
	for _, r := range s.v6 {
		n += r.last.minus(r.first).hi>>32 + 1
	}
	return n
}

func (s netSet) union(o netSet) netSet { return unionAll(s, o) }

// unionAll is the sets merged at once: their spans sorted together a single time, not once
// for each set taken in.
func unionAll(sets ...netSet) netSet {
	var all netSet
	for _, s := range sets {
		all.v4 = append(all.v4, s.v4...)
		all.v6 = append(all.v6, s.v6...)
	}
	return netSet{merge(all.v4), merge(all.v6)}
}

func (s netSet) minus(o netSet) netSet {
	return netSet{cut(s.v4, o.v4), cut(s.v6, o.v6)}
}

// prefixes are the fewest networks that hold the set's addresses: IPv4 first, each family in
// the order of its addresses.
func (s netSet) prefixes() []netip.Prefix {
	out := make([]netip.Prefix, 0, len(s.v4)+len(s.v6))
	for _, r := range s.v4 {
		out = r.prefixes(out, true)
	}
	for _, r := range s.v6 {
		out = r.prefixes(out, false)
	}
	return out
}

func prefixStrings(ps []netip.Prefix) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = p.String()
	}
	return out
}

// merge sorts rs in place and joins the spans that overlap or touch.
func merge(rs []span) []span {
	slices.SortFunc(rs, func(a, b span) int { return a.first.cmp(b.first) })
	out := rs[:0]
	for _, r := range rs {
		if n := len(out); n > 0 && touches(out[n-1], r) {
			if r.last.cmp(out[n-1].last) > 0 {
				out[n-1].last = r.last
			}
			continue
		}
		out = append(out, r)
	}
	return out
}

// touches says whether r, which starts no earlier than prev, overlaps prev or starts right
// after it. Only a span that starts at zero has no address before it, and prev starts there too.
func touches(prev, r span) bool {
	return r.first == (u128{}) || r.first.prev().cmp(prev.last) <= 0
}

// cut is what is left of the spans once the holes are cut out; both are in order and merged.
func cut(rs, holes []span) []span {
	// A hole splits a span in two at most.
	out := make([]span, 0, len(rs)+len(holes))
	j := 0
	for _, r := range rs {
		// A hole that ends before this span ends before every span after it too.
		for j < len(holes) && holes[j].last.cmp(r.first) < 0 {
			j++
		}
		out = cutSpan(out, r, holes[j:])
	}
	return out
}

// cutSpan appends what is left of r once the holes are cut out of it; the first hole is the
// first one that does not end before r.
func cutSpan(out []span, r span, holes []span) []span {
	for _, h := range holes {
		if h.first.cmp(r.last) > 0 {
			break
		}
		if h.first.cmp(r.first) > 0 {
			out = append(out, span{r.first, h.first.prev()})
		}
		if h.last.cmp(r.last) >= 0 {
			return out
		}
		r.first = h.last.next()
	}
	return append(out, r)
}

// prefixes appends the fewest networks that hold the span: from its first address on, each
// the widest network that starts there and does not pass the last.
func (r span) prefixes(out []netip.Prefix, is4 bool) []netip.Prefix {
	width := 128
	if is4 {
		width = 32
	}
	for {
		// The widest block of addresses that still fits: 2^fits - 1 addresses after first at most.
		left := r.last.minus(r.first)
		fits := left.bitLen()
		if left != ones(fits) {
			fits--
		}
		host := min(r.first.trailingZeros(), fits, width)
		out = append(out, netip.PrefixFrom(r.first.addr(is4), width-host))
		end := r.first.or(ones(host))
		if end == r.last {
			return out
		}
		r.first = end.next()
	}
}
