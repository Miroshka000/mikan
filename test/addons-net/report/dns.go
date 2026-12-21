package report

import (
	"net/netip"
	"strings"

	"golang.org/x/net/dns/dnsmessage"
)

// DNSType is a type of a DNS and a Query: A, AAAA, TXT; one without a name is its number.
func DNSType(t dnsmessage.Type) string { return strings.TrimPrefix(t.String(), "Type") }

// DNSCode is a code of theirs, by its name in dnsmessage: Success, NameError (NXDOMAIN),
// ServerFailure, Refused.
func DNSCode(c dnsmessage.RCode) string { return strings.TrimPrefix(c.String(), "RCode") }

// DNSRecord is a record of theirs: the address, the text, or the type for the rest.
func DNSRecord(r dnsmessage.Resource) string {
	switch body := r.Body.(type) {
	case *dnsmessage.AResource:
		return netip.AddrFrom4(body.A).String()
	case *dnsmessage.AAAAResource:
		return netip.AddrFrom16(body.AAAA).String()
	case *dnsmessage.TXTResource:
		return strings.Join(body.TXT, "")
	}
	return DNSType(r.Header.Type)
}
