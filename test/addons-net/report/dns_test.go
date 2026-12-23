package report

import (
	"testing"

	"golang.org/x/net/dns/dnsmessage"
)

// The driver compares with these words, which come from the names of another module.
func TestTheWordsOfDNS(t *testing.T) {
	for typ, want := range map[dnsmessage.Type]string{
		dnsmessage.TypeA: "A", dnsmessage.TypeAAAA: "AAAA", dnsmessage.TypeTXT: "TXT", dnsmessage.TypeSOA: "SOA", 9999: "9999",
	} {
		if got := DNSType(typ); got != want {
			t.Errorf("type %d is %q, want %q", typ, got, want)
		}
	}
	for code, want := range map[dnsmessage.RCode]string{
		dnsmessage.RCodeSuccess: "Success", dnsmessage.RCodeFormatError: "FormatError", dnsmessage.RCodeServerFailure: "ServerFailure",
		dnsmessage.RCodeNameError: "NameError", dnsmessage.RCodeNotImplemented: "NotImplemented", dnsmessage.RCodeRefused: "Refused",
	} {
		if got := DNSCode(code); got != want {
			t.Errorf("code %d is %q, want %q", code, got, want)
		}
	}
	for want, body := range map[string]dnsmessage.ResourceBody{
		"11.77.0.10":       &dnsmessage.AResource{A: [4]byte{11, 77, 0, 10}},
		"::1":              &dnsmessage.AAAAResource{AAAA: [16]byte{15: 1}},
		"::ffff:127.0.0.1": &dnsmessage.AAAAResource{AAAA: [16]byte{10: 0xff, 11: 0xff, 12: 127, 15: 1}},
		"one two":          &dnsmessage.TXTResource{TXT: []string{"one ", "two"}},
		"CNAME":            &dnsmessage.CNAMEResource{},
	} {
		r := dnsmessage.Resource{Header: dnsmessage.ResourceHeader{Type: dnsmessage.TypeCNAME}, Body: body}
		if got := DNSRecord(r); got != want {
			t.Errorf("record %q, want %q", got, want)
		}
	}
}
