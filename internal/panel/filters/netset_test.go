package filters

import (
	"math/rand/v2"
	"net/netip"
	"slices"
	"testing"
)

func prefixes(t *testing.T, ss ...string) []netip.Prefix {
	t.Helper()
	out := make([]netip.Prefix, len(ss))
	for i, s := range ss {
		out[i] = netip.MustParsePrefix(s)
	}
	return out
}

// contains and equal look into a set for the tests.
func (s netSet) contains(a netip.Addr) bool {
	v, spans := toU128(a.Unmap()), s.v6
	if a.Unmap().Is4() {
		spans = s.v4
	}
	return slices.ContainsFunc(spans, func(r span) bool { return r.first.cmp(v) <= 0 && v.cmp(r.last) <= 0 })
}

func (s netSet) equal(o netSet) bool {
	return slices.Equal(s.v4, o.v4) && slices.Equal(s.v6, o.v6)
}

// A set's size: IPv4 in addresses, the whole space too; IPv6 in /32 networks, one narrower
// counted as one, across the middle of the numbers as well; many narrow ones add up.
func TestNetSetSize(t *testing.T) {
	set := func(ps ...string) netSet {
		t.Helper()
		var nets []netip.Prefix
		for _, p := range ps {
			nets = append(nets, netip.MustParsePrefix(p))
		}
		return newNetSet(nets)
	}
	for _, c := range []struct {
		name         string
		s            netSet
		size4, size6 uint64
	}{
		{"one address", set("203.0.113.7/32", "2001:db8::7/128"), 1, 1},
		{"the whole spaces", set("0.0.0.0/0", "::/0"), 1 << 32, 1 << 32},
		{"a /32 and a /31", set("2001:db8::/32", "2001:dba::/31"), 0, 3},
		{"two /112 across 2^64", set("::ffff:ffff:ffff:0/112", "0:0:0:1::/112"), 0, 1},
		{"two /8 and a /24", set("11.0.0.0/8", "13.0.0.0/8", "203.0.113.0/24"), 2<<24 + 256, 0},
	} {
		if got4, got6 := c.s.size4(), c.s.size6(); got4 != c.size4 || got6 != c.size6 {
			t.Errorf("%s: %d and %d, want %d and %d", c.name, got4, got6, c.size4, c.size6)
		}
	}
	// A hundred thousand /64s apart: one /32 each, no more.
	nets := make([]netip.Prefix, 0, 100_000)
	for i := range 100_000 {
		var b [16]byte
		b[0], b[1], b[2], b[3], b[4], b[5] = 0x20, 0x01, byte(i>>16), byte(i>>8), byte(i), 0
		nets = append(nets, netip.PrefixFrom(netip.AddrFrom16(b), 64))
	}
	if got := newNetSet(nets).size6(); got != 100_000 {
		t.Fatalf("a hundred thousand /64s: %d", got)
	}
}

// Networks that overlap, repeat or touch become the fewest that cover the same addresses,
// IPv4 before IPv6; the families never merge into each other.
func TestNetSetMerges(t *testing.T) {
	for _, c := range []struct {
		in, want []string
	}{
		{[]string{"10.0.0.128/25", "10.0.0.0/25"}, []string{"10.0.0.0/24"}},
		{[]string{"10.0.0.0/24", "10.0.1.0/24", "10.0.2.0/24"}, []string{"10.0.0.0/23", "10.0.2.0/24"}},
		{[]string{"10.0.0.0/16", "10.0.5.0/24", "10.0.0.0/16"}, []string{"10.0.0.0/16"}},
		{[]string{"198.51.100.7/32", "198.51.100.6/32", "198.51.100.5/32"}, []string{"198.51.100.5/32", "198.51.100.6/31"}},
		{[]string{"0.0.0.0/8", "1.0.0.0/8"}, []string{"0.0.0.0/7"}},
		{[]string{"255.255.255.0/25", "255.255.255.128/25"}, []string{"255.255.255.0/24"}},
		{[]string{"ffff::/16", "fffe::/16"}, []string{"fffe::/15"}},
		{[]string{"2001:db8::/33", "203.0.113.0/24", "2001:db8:8000::/33"}, []string{"203.0.113.0/24", "2001:db8::/32"}},
		{nil, []string{}},
	} {
		if got := prefixStrings(newNetSet(prefixes(t, c.in...)).prefixes()); !slices.Equal(got, c.want) {
			t.Errorf("%v: got %v, want %v", c.in, got, c.want)
		}
	}
}

// What is cut out of a network leaves the rest of it whole: an address out of a /16 leaves
// the other 65535 in sixteen networks, a hole at either end or over the whole leaves the rest.
func TestNetSetMinus(t *testing.T) {
	got := newNetSet(prefixes(t, "203.0.0.0/16")).minus(newNetSet(prefixes(t, "203.0.113.7/32")))
	if n := len(got.prefixes()); n != 16 {
		t.Fatalf("an address out of a /16: %d networks %v", n, prefixStrings(got.prefixes()))
	}
	for addr, in := range map[string]bool{"203.0.113.7": false, "203.0.113.6": true, "203.0.113.8": true, "203.0.0.0": true, "203.0.255.255": true, "203.1.0.0": false} {
		if got.contains(netip.MustParseAddr(addr)) != in {
			t.Errorf("%s inside: %v", addr, !in)
		}
	}
	if size := got.size4(); size != 65535 {
		t.Fatalf("addresses left: %d", size)
	}

	for _, c := range []struct {
		from, holes, want []string
	}{
		{[]string{"10.0.0.0/24"}, []string{"10.0.0.0/25"}, []string{"10.0.0.128/25"}},
		{[]string{"10.0.0.0/24"}, []string{"10.0.0.128/25"}, []string{"10.0.0.0/25"}},
		{[]string{"10.0.0.0/24"}, []string{"10.0.0.0/8"}, []string{}},
		{[]string{"10.0.0.0/24", "10.0.2.0/24"}, []string{"10.0.0.128/25", "10.0.1.0/24", "10.0.2.0/25"}, []string{"10.0.0.0/25", "10.0.2.128/25"}},
		{[]string{"172.0.0.0/8"}, []string{"172.16.0.0/12"}, []string{"172.0.0.0/12", "172.32.0.0/11", "172.64.0.0/10", "172.128.0.0/9"}},
		{[]string{"ffff::/16"}, []string{"ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff/128"}, nil},
		{[]string{"203.0.113.0/24", "2001:db8::/32"}, []string{"2001:db8::/32"}, []string{"203.0.113.0/24"}},
	} {
		got := prefixStrings(newNetSet(prefixes(t, c.from...)).minus(newNetSet(prefixes(t, c.holes...))).prefixes())
		if c.want != nil && !slices.Equal(got, c.want) {
			t.Errorf("%v minus %v: got %v, want %v", c.from, c.holes, got, c.want)
		}
	}
	// The last address of IPv6 out of its last /16: 112 networks, none of them that address.
	last := newNetSet(prefixes(t, "ffff::/16")).minus(newNetSet(prefixes(t, "ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff/128")))
	if n := len(last.prefixes()); n != 112 || last.contains(netip.MustParseAddr("ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff")) || !last.contains(netip.MustParseAddr("ffff::1")) {
		t.Fatalf("the last address of IPv6: %d networks", n)
	}
}

// Random networks inside a /20, checked address by address: the merged and the cut sets hold
// exactly the addresses they should, and their networks give the same set back.
func TestNetSetAgreesWithAddresses(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	base := netip.MustParseAddr("10.0.0.0").As4()
	random := func(n int) ([]netip.Prefix, [4096]bool) {
		var ps []netip.Prefix
		var in [4096]bool
		for range n {
			bits := 20 + rng.IntN(13)
			off := rng.IntN(4096) &^ (1<<(32-bits) - 1)
			b := base
			b[2], b[3] = byte(off>>8), byte(off)
			ps = append(ps, netip.PrefixFrom(netip.AddrFrom4(b), bits))
			for i := range 1 << (32 - bits) {
				in[off+i] = true
			}
		}
		return ps, in
	}
	for round := range 200 {
		ps, want := random(1 + rng.IntN(12))
		hs, holes := random(rng.IntN(6))
		set := newNetSet(ps).minus(newNetSet(hs))
		for i := range 4096 {
			b := base
			b[2], b[3] = byte(i>>8), byte(i)
			if got := set.contains(netip.AddrFrom4(b)); got != (want[i] && !holes[i]) {
				t.Fatalf("round %d, address %d: %v, want %v (%v minus %v)", round, i, got, want[i] && !holes[i], ps, hs)
			}
		}
		if again := newNetSet(set.prefixes()); !again.equal(set) {
			t.Fatalf("round %d: the networks %v are another set", round, set.prefixes())
		}
	}
}

func TestNetSetUnion(t *testing.T) {
	a := newNetSet(prefixes(t, "10.0.0.0/25", "2001:db8::/33"))
	b := newNetSet(prefixes(t, "10.0.0.128/25", "198.51.100.0/24", "2001:db8:8000::/33"))
	if got := prefixStrings(a.union(b).prefixes()); !slices.Equal(got, []string{"10.0.0.0/24", "198.51.100.0/24", "2001:db8::/32"}) {
		t.Fatalf("union: %v", got)
	}
	if !a.union(netSet{}).equal(a) || !(netSet{}).union(a).equal(a) {
		t.Fatal("a union with nothing is the set itself")
	}
}

// Merged at once, any number of sets are what taking them in one at a time made: the lists'
// total (fitsSpan) and the deny list (ListsCache.read) weigh the same addresses as before.
func TestUnionAllIsTheUnionsOneByOne(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	random := func() netSet {
		var ps []netip.Prefix
		for range rng.IntN(40) {
			if rng.IntN(4) == 0 {
				b := [16]byte{0x20, 0x01, 0x0d, 0xb8, byte(rng.IntN(4)), byte(rng.IntN(256))}
				ps = append(ps, netip.PrefixFrom(netip.AddrFrom16(b), 24+rng.IntN(40)).Masked())
				continue
			}
			b := [4]byte{10, byte(rng.IntN(4)), byte(rng.IntN(256)), byte(rng.IntN(256))}
			ps = append(ps, netip.PrefixFrom(netip.AddrFrom4(b), 14+rng.IntN(19)).Masked())
		}
		return newNetSet(ps)
	}
	for round := range 300 {
		sets := make([]netSet, rng.IntN(8))
		kept := make([][]string, len(sets))
		var one netSet
		for i := range sets {
			sets[i] = random()
			kept[i] = prefixStrings(sets[i].prefixes())
			one = one.union(sets[i])
		}
		all := unionAll(sets...)
		if !all.equal(one) || all.size4() != one.size4() || all.size6() != one.size6() {
			t.Fatalf("round %d: at once %v, one by one %v", round, all.prefixes(), one.prefixes())
		}
		for i, s := range sets {
			if !slices.Equal(prefixStrings(s.prefixes()), kept[i]) {
				t.Fatalf("round %d: set %d was changed by the merge", round, i)
			}
		}
	}
}
