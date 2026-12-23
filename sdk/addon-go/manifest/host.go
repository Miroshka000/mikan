package manifest

import (
	"errors"
	"strings"
)

// hostRule is the definition of the schema a host keeps, without a mask.
const hostRule = "hostname"

// errHost carries no part of the host: what an admin typed for one may be anything.
var errHost = errors.New("manifest: not a DNS name of two labels or more in ASCII letters, digits and hyphens: no address, port, path or mask, an international name in its xn-- form")

// NormalizeHost gives a host as mikan compares hosts: in small letters and without the dot a
// full name may end with. It refuses what is no DNS name by the schema's hostname: an IP address
// in any form a resolver reads, a name of one label, of letters outside ASCII or longer than 253.
// The egress proxy, net/fetch and the panel all read a host with it, so a name approved in one
// of them is the same name in the others.
//
// It speaks of the form alone: a name such as x.localhost passes, and where a name leads is
// checked at the connection.
func NormalizeHost(s string) (string, error) {
	host := strings.TrimSuffix(lowerASCII(s), ".")
	if defs[hostRule].check(host, "") != nil {
		return "", errHost
	}
	return host, nil
}

// lowerASCII turns the ASCII capitals of s into small letters and leaves the rest. Unicode's
// lower case of the Kelvin sign is k: strings.ToLower would make a name of another one.
func lowerASCII(s string) string {
	return strings.Map(func(r rune) rune {
		if 'A' <= r && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, s)
}
