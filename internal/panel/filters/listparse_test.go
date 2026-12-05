package filters

import (
	"crypto/sha256"
	"encoding/hex"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// A list as the plain-text lists of scanners write it: comments after # or ;, a count or a
// name after the network, Windows line ends and a byte-order mark. The widest networks it may
// name are a /8 and an IPv6 /16; wider ones, and lines that are no network, are skipped.
func TestParseList(t *testing.T) {
	body := "\xef\xbb\xbf# scanners, updated daily\r\n" +
		"203.0.113.0/24 ; SBL123\r\n" +
		"198.51.100.7\t12\n" +
		"// another comment\n" +
		"\n" +
		"2001:db8::/32 # documentation\n" +
		"::ffff:192.0.2.0/120\n" +
		"203.0.113.77/24\n" +
		"192.0.2.9,scanner\n" +
		"10.0.0.0/8\n" +
		"2001::/16\n" +
		"0.0.0.0/1\n11.0.0.0/7\n2000::/3\n2001::/15\n" +
		"not-an-address\n<html>\n1.2.3.4-1.2.3.9\nfe80::1%eth0\n"
	nets, skipped := parseList([]byte(body))
	want := []string{"203.0.113.0/24", "198.51.100.7/32", "2001:db8::/32", "192.0.2.0/24", "203.0.113.0/24", "192.0.2.9/32", "10.0.0.0/8", "2001::/16"}
	if got := prefixStrings(nets); !slices.Equal(got, want) || skipped != 8 {
		t.Fatalf("got %v and %d skipped, want %v and 8", got, skipped, want)
	}
}

// What is kept of a download: its networks merged, the protected ones cut out (loopback, the
// private networks, a carrier's NAT, link-local, ULA), one per line in order, with the hash.
func TestDigestList(t *testing.T) {
	d, err := digestList([]byte("203.0.113.0/24\n10.0.0.0/8\n100.0.0.0/9\n172.0.0.0/8\nfd00::/16\n2001:db8::/32\n192.168.1.1\n127.0.0.1\n169.254.0.0/16\n2001:db8:1::/48\n"))
	want := "100.0.0.0/10\n172.0.0.0/12\n172.32.0.0/11\n172.64.0.0/10\n172.128.0.0/9\n203.0.113.0/24\n2001:db8::/32"
	sum := sha256.Sum256([]byte(want))
	if err != nil || d.text != want || d.count != 7 || d.skipped != 0 || d.sum != hex.EncodeToString(sum[:]) {
		t.Fatalf("digest: %+v, %v", d, err)
	}

	// A list of protected networks alone is a good one that adds nothing.
	if d, err := digestList([]byte("192.168.0.0/16\n")); err != nil || d.count != 0 || d.text != "" {
		t.Fatalf("protected only: %+v, %v", d, err)
	}
	// A page with no network at all is not a list: an error page, a login form.
	for _, body := range []string{"", "<html><body>Sign in</body></html>\n", "# nothing yet\n", "0.0.0.0/0\n::/0\n"} {
		if _, err := digestList([]byte(body)); failCode(err) != FailFormat {
			t.Errorf("%q: %v", body, err)
		}
	}
}

// A list may refuse a sixteenth of the IPv4 addresses and of the IPv6 ones the internet's come
// from (2000::/3), counted once merged and with the protected networks out: one of /8s and /16s
// each wide enough on its own, past that, is broken or poisoned, and would shut out whole
// countries and the admin with them.
func TestDigestListCoverage(t *testing.T) {
	lines := func(n int, line func(i int) string) []byte {
		var b strings.Builder
		for i := range n {
			b.WriteString(line(i) + "\n")
		}
		return []byte(b.String())
	}
	v4 := func(i int) string { return strconv.Itoa(11+i) + ".0.0.0/8" } // past 10/8, which is protected
	v6 := func(i int) string { return strconv.FormatInt(0x2000+int64(i), 16) + "::/16" }
	for _, c := range []struct {
		name string
		body []byte
		ok   bool
	}{
		{"16 IPv4 /8s", lines(16, v4), true},
		{"17 IPv4 /8s", lines(17, v4), false},
		{"16 IPv4 /8s and the protected 10/8", append(lines(16, v4), "10.0.0.0/8\n"...), true},
		{"512 IPv6 /16s", lines(512, v6), true},
		{"513 IPv6 /16s", lines(513, v6), false},
	} {
		_, err := digestList(c.body)
		if c.ok && err != nil || !c.ok && failCode(err) != FailTooWide {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

// A list may add MaxListNetworks networks to the nodes' deny list, counted once merged.
func TestDigestListLimit(t *testing.T) {
	apart := func(n int) []byte {
		var b strings.Builder
		for i := range n {
			// Every other address: none of them merges with the next.
			a := netip.AddrFrom4([4]byte{1, byte(i >> 15), byte(i >> 7), byte(i << 1)})
			b.WriteString(a.String() + "\n")
		}
		return []byte(b.String())
	}
	if d, err := digestList(apart(MaxListNetworks)); err != nil || d.count != MaxListNetworks {
		t.Fatalf("at the limit: %d, %v", d.count, err)
	}
	if _, err := digestList(apart(MaxListNetworks + 1)); failCode(err) != FailTooMany {
		t.Fatalf("past the limit: %v", err)
	}
	// Networks that merge count as the ones they make: these are 1.0.0.0/17.
	var b strings.Builder
	for i := range 1 << 15 {
		b.WriteString("1.0." + strconv.Itoa(i>>8) + "." + strconv.Itoa(i&255) + "\n")
	}
	if d, err := digestList([]byte(b.String())); err != nil || d.count != 1 {
		t.Fatalf("addresses that merge: %d, %v", d.count, err)
	}
}
