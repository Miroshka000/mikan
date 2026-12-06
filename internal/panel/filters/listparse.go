package filters

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"net/netip"
	"strings"

	"mikan/internal/nodeapi"
)

const (
	// MaxListNetworks bounds the networks one list adds to the nodes' deny list, merged: a
	// node checks every connection against them and keeps them in its state.
	MaxListNetworks = 20_000
	// The widest networks a list may name, in bits: a broken or poisoned list with 0.0.0.0/1
	// in it must not shut every user out. Wider ones are skipped.
	minListBits4 = 8
	minListBits6 = 16
	// The most a list may refuse, merged and with the protected networks out: a sixteenth of
	// the IPv4 addresses, and of the IPv6 ones the internet's come from (2000::/3) in /32
	// networks. Lists of scanners stay far below; one past that, of networks each narrow
	// enough on its own, is broken or poisoned and would shut out whole countries, the admin
	// with them.
	maxListSpan4 = 1 << 28
	maxListSpan6 = 1 << 25
	// The most the enabled lists may refuse together, merged: an eighth of the IPv4 addresses
	// and of 2000::/3's /32 networks, twice what one list may. Each list alone stays within a
	// sixteenth, but MaxLists of them could still shut out the whole internet between them; two
	// at their own limit still fit, and lists of scanners stay far below either.
	maxTotalSpan4 = 1 << 29
	maxTotalSpan6 = 1 << 26
)

// protectedNets are never refused because of a list: loopback, the private networks and ULA,
// a carrier's NAT (where Tailscale puts its peers too), link-local. A list that names them is
// wrong, and refusing them would cut a node off from its own network.
var protectedNets = newNetSet([]netip.Prefix{
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("fe80::/10"),
})

// parseList reads a download: a network ("203.0.113.0/24") or an address per line, as the
// plain-text lists of scanners have them. What follows a "#" or a ";" is a comment, so is a
// line that starts with "//", and a line may go on past a space, a tab or a comma after its
// network (a count, a name). skipped counts the other lines that give no network: no network
// at all, or one wider than a /8 (an IPv6 /16).
func parseList(body []byte) (nets []netip.Prefix, skipped int) {
	body = bytes.TrimPrefix(body, []byte("\xef\xbb\xbf"))
	nets = make([]netip.Prefix, 0, bytes.Count(body, []byte("\n"))+1)
	for raw := range bytes.Lines(body) {
		line := string(raw)
		if i := strings.IndexAny(line, "#;"); i >= 0 {
			line = line[:i]
		}
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "//") {
			continue
		}
		if i := strings.IndexAny(line, " \t,"); i >= 0 {
			line = line[:i]
		}
		p, ok := nodeapi.CanonNetwork(line)
		if !ok || tooWide(p) {
			skipped++
			continue
		}
		nets = append(nets, p)
	}
	return nets, skipped
}

func tooWide(p netip.Prefix) bool {
	if p.Addr().Is4() {
		return p.Bits() < minListBits4
	}
	return p.Bits() < minListBits6
}

// listDigest is a download as it is kept: its networks merged with the protected ones cut
// out, one per line in order, and the hash of that text.
type listDigest struct {
	text    string
	sum     string // SHA-256 of text, in hex
	count   int
	skipped int
	set     netSet // the networks of text, for the total of the enabled lists (fitsSpan)
}

// digestList turns a download into what is kept of it. A download with no network in it is
// no list (an error page, a login form), one of protected networks alone is a list that adds
// nothing.
func digestList(body []byte) (listDigest, error) {
	nets, skipped := parseList(body)
	if len(nets) == 0 {
		return listDigest{}, &listError{code: FailFormat}
	}
	set := newNetSet(nets).minus(protectedNets)
	if set.size4() > maxListSpan4 || set.size6() > maxListSpan6 {
		return listDigest{}, &listError{code: FailTooWide}
	}
	// Each span is one network at least: a list of too many spans is refused before its
	// networks are made, which a 2 MiB list of single addresses would take megabytes for.
	if len(set.v4)+len(set.v6) > MaxListNetworks {
		return listDigest{}, &listError{code: FailTooMany}
	}
	ps := set.prefixes()
	if len(ps) > MaxListNetworks {
		return listDigest{}, &listError{code: FailTooMany}
	}
	text := strings.Join(prefixStrings(ps), "\n")
	sum := sha256.Sum256([]byte(text))
	return listDigest{text: text, sum: hex.EncodeToString(sum[:]), count: len(ps), skipped: skipped, set: set}, nil
}
