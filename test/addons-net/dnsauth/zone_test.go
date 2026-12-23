package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/dns/dnsmessage"

	"mikan/test/addons-net/report"
)

func testZone(t *testing.T, records ...string) *zone {
	t.Helper()
	z, err := newZone("addons-net.test", records)
	if err != nil {
		t.Fatal(err)
	}
	return z
}

// asked is a question the way a resolver sends it.
func asked(t *testing.T, name string, typ dnsmessage.Type, change ...func(*dnsmessage.Message)) []byte {
	t.Helper()
	m := dnsmessage.Message{
		Header:    dnsmessage.Header{ID: 77, RecursionDesired: true},
		Questions: []dnsmessage.Question{{Name: dnsmessage.MustNewName(name), Type: typ, Class: dnsmessage.ClassINET}},
	}
	for _, c := range change {
		c(&m)
	}
	b, err := m.Pack()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func withEDNS(size uint16) func(*dnsmessage.Message) {
	return func(m *dnsmessage.Message) {
		var h dnsmessage.ResourceHeader
		if err := h.SetEDNS0(int(size), dnsmessage.RCodeSuccess, false); err != nil {
			panic(err)
		}
		m.Additionals = append(m.Additionals, dnsmessage.Resource{Header: h, Body: &dnsmessage.OPTResource{}})
	}
}

func unpacked(t *testing.T, b []byte) dnsmessage.Message {
	t.Helper()
	var m dnsmessage.Message
	if err := m.Unpack(b); err != nil {
		t.Fatalf("the answer does not unpack: %v", err)
	}
	return m
}

func TestTheZoneAnswersForItself(t *testing.T) {
	z := testZone(t, "allowed 60 A 11.77.0.10", "allowed 30 AAAA 2001:db8::10,::ffff:127.0.0.1", "@ 5 A 11.77.0.1", "deep.under 60 A 11.77.0.11")
	for _, tc := range []struct {
		name    string
		typ     dnsmessage.Type
		rcode   dnsmessage.RCode
		ttl     uint32
		records []string
	}{
		{"allowed.addons-net.test.", dnsmessage.TypeA, dnsmessage.RCodeSuccess, 60, []string{"11.77.0.10"}},
		{"ALLowed.Addons-Net.test.", dnsmessage.TypeA, dnsmessage.RCodeSuccess, 60, []string{"11.77.0.10"}},
		{"allowed.addons-net.test.", dnsmessage.TypeAAAA, dnsmessage.RCodeSuccess, 30, []string{"2001:db8::10", "::ffff:127.0.0.1"}},
		{"allowed.addons-net.test.", dnsmessage.TypeTXT, dnsmessage.RCodeSuccess, 0, nil},
		{"addons-net.test.", dnsmessage.TypeA, dnsmessage.RCodeSuccess, 5, []string{"11.77.0.1"}},
		{"addons-net.test.", dnsmessage.TypeSOA, dnsmessage.RCodeSuccess, 0, []string{"SOA"}},
		{"under.addons-net.test.", dnsmessage.TypeA, dnsmessage.RCodeSuccess, 0, nil}, // a name with names under it is there
		{"1f2e.addons-net.test.", dnsmessage.TypeA, dnsmessage.RCodeNameError, 0, nil},
		{"under.allowed.addons-net.test.", dnsmessage.TypeA, dnsmessage.RCodeNameError, 0, nil},
		{"allowed.other.test.", dnsmessage.TypeA, dnsmessage.RCodeRefused, 0, nil},
		{"xaddons-net.test.", dnsmessage.TypeA, dnsmessage.RCodeRefused, 0, nil},
		{"test.", dnsmessage.TypeA, dnsmessage.RCodeRefused, 0, nil},
		{".", dnsmessage.TypeNS, dnsmessage.RCodeRefused, 0, nil},
	} {
		t.Run(tc.name+" "+tc.typ.String(), func(t *testing.T) {
			raw, query := z.reply(asked(t, tc.name, tc.typ), maxTCP)
			m := unpacked(t, raw)
			if m.ID != 77 || !m.Response || !m.RecursionDesired || m.RecursionAvailable || m.Truncated {
				t.Errorf("header %+v", m.Header)
			}
			if inZone := tc.rcode != dnsmessage.RCodeRefused; m.Authoritative != inZone {
				t.Errorf("authoritative: %v", m.Authoritative)
			}
			if m.RCode != tc.rcode {
				t.Errorf("rcode %v, want %v", m.RCode, tc.rcode)
			}
			if len(m.Questions) != 1 || m.Questions[0].Name.String() != tc.name {
				t.Errorf("the question comes back as %v", m.Questions)
			}
			var got []string
			for _, r := range m.Answers {
				if r.Header.Name.String() != tc.name || r.Header.TTL != tc.ttl {
					t.Errorf("record %+v, want the name asked for and TTL %d", r.Header, tc.ttl)
				}
				got = append(got, report.DNSRecord(r))
			}
			if !slices.Equal(got, tc.records) {
				t.Errorf("records %v, want %v", got, tc.records)
			}
			// A name the zone has nothing for comes with the SOA, by which a resolver may keep
			// the answer: for no time at all.
			if wantSOA := m.Authoritative && len(tc.records) == 0; wantSOA != (len(m.Authorities) == 1) {
				t.Errorf("authorities %+v", m.Authorities)
			}
			for _, r := range m.Authorities {
				if soa, ok := r.Body.(*dnsmessage.SOAResource); !ok || soa.MinTTL != 0 || r.Header.TTL != 0 || r.Header.Name.String() != "addons-net.test." {
					t.Errorf("the SOA lets the answer be kept: %+v", r)
				}
			}
			lower := strings.ToLower(tc.name)
			if query.Name != lower || query.Type != strings.TrimPrefix(tc.typ.String(), "Type") ||
				"RCode"+query.RCode != tc.rcode.String() || !slices.Equal(query.Records, tc.records) {
				t.Errorf("journal %+v", query)
			}
		})
	}
}

// Rebinding: the check of a name and the connection to it ask one after the other, and each
// gets another address.
func TestAnswersTakeTurns(t *testing.T) {
	z := testZone(t, "rebind 0 A 11.77.0.10 | 127.0.0.1,172.30.0.1 | 169.254.169.254", "rebind 0 AAAA ::1", "other 0 A 11.77.0.10 | 127.0.0.1")
	turn := func(name string, typ dnsmessage.Type) string {
		raw, _ := z.reply(asked(t, name+".addons-net.test.", typ), maxTCP)
		var got []string
		for _, r := range unpacked(t, raw).Answers {
			if r.Header.TTL != 0 {
				t.Errorf("TTL %d", r.Header.TTL)
			}
			got = append(got, report.DNSRecord(r))
		}
		return strings.Join(got, ",")
	}
	for i, want := range []string{"11.77.0.10", "127.0.0.1,172.30.0.1", "169.254.169.254", "11.77.0.10"} {
		// A question of the other type, or for the other name, takes no turn of this one's.
		if got := turn("rebind", dnsmessage.TypeAAAA); got != "::1" {
			t.Errorf("AAAA: %s", got)
		}
		if got := turn("rebind", dnsmessage.TypeA); got != want {
			t.Errorf("turn %d: %s, want %s", i+1, got, want)
		}
	}
	if got := turn("other", dnsmessage.TypeA); got != "11.77.0.10" {
		t.Errorf("the other name begins with %s", got)
	}
}

func TestEDNSIsAnsweredInKind(t *testing.T) {
	z := testZone(t, "allowed 60 A 11.77.0.10")
	raw, _ := z.reply(asked(t, "allowed.addons-net.test.", dnsmessage.TypeA), maxUDP)
	if m := unpacked(t, raw); len(m.Additionals) != 0 {
		t.Errorf("a question without EDNS got %+v", m.Additionals)
	}
	raw, _ = z.reply(asked(t, "allowed.addons-net.test.", dnsmessage.TypeA, withEDNS(1232)), maxUDP)
	m := unpacked(t, raw)
	if len(m.Additionals) != 1 || m.Additionals[0].Header.Type != dnsmessage.TypeOPT {
		t.Errorf("a question with EDNS got %+v", m.Additionals)
	}
	if len(m.Answers) != 1 {
		t.Errorf("answers %+v", m.Answers)
	}
}

func TestAnAnswerTooLongForUDPIsCut(t *testing.T) {
	addrs := make([]string, 60) // 16 bytes each
	for i := range addrs {
		addrs[i] = fmt.Sprintf("11.77.1.%d", i)
	}
	z := testZone(t, "many 60 A "+strings.Join(addrs, ","))
	for _, tc := range []struct {
		question []byte
		limit    int
		cut      bool
	}{
		{asked(t, "many.addons-net.test.", dnsmessage.TypeA), maxUDP, true},
		{asked(t, "many.addons-net.test.", dnsmessage.TypeA, withEDNS(100)), maxUDP, true}, // less than 512 is 512
		{asked(t, "many.addons-net.test.", dnsmessage.TypeA, withEDNS(4096)), maxUDP, false},
		{asked(t, "many.addons-net.test.", dnsmessage.TypeA), maxTCP, false},
	} {
		raw, _ := z.reply(tc.question, tc.limit)
		m := unpacked(t, raw)
		if m.Truncated != tc.cut || (len(m.Answers) == 0) != tc.cut {
			t.Errorf("limit %d: cut %v with %d records, want %v", tc.limit, m.Truncated, len(m.Answers), tc.cut)
		}
		if tc.cut && len(raw) > maxUDP {
			t.Errorf("%d bytes", len(raw))
		}
	}
}

func TestWhatIsNoQuestion(t *testing.T) {
	z := testZone(t, "allowed 60 A 11.77.0.10")
	const name = "allowed.addons-net.test."
	for _, tc := range []struct {
		what    string
		message []byte
		rcode   string // empty: no answer at all
	}{
		{"nothing", nil, ""},
		{"half a header", []byte{0, 77, 1}, ""},
		// Somebody's answer: to answer it would let two servers talk for ever.
		{"an answer", asked(t, name, dnsmessage.TypeA, func(m *dnsmessage.Message) { m.Response = true }), ""},
		{"a question cut short", asked(t, name, dnsmessage.TypeA)[:20], "FormatError"},
		{"no question", asked(t, name, dnsmessage.TypeA, func(m *dnsmessage.Message) { m.Questions = nil }), "FormatError"},
		{"two questions", asked(t, name, dnsmessage.TypeA, func(m *dnsmessage.Message) { m.Questions = append(m.Questions, m.Questions[0]) }), "FormatError"},
		{"a notification", asked(t, name, dnsmessage.TypeA, func(m *dnsmessage.Message) { m.OpCode = 4 }), "NotImplemented"},
		{"another class", asked(t, name, dnsmessage.TypeA, func(m *dnsmessage.Message) { m.Questions[0].Class = dnsmessage.ClassCHAOS }), "Refused"},
	} {
		raw, query := z.reply(tc.message, maxUDP)
		if (raw == nil) != (tc.rcode == "") || query.RCode != tc.rcode {
			t.Errorf("%s: %d bytes with %q, want %q", tc.what, len(raw), query.RCode, tc.rcode)
			continue
		}
		if raw == nil {
			continue
		}
		if m := unpacked(t, raw); m.ID != 77 || !m.Response || "RCode"+tc.rcode != m.RCode.String() || len(m.Answers) != 0 {
			t.Errorf("%s: %+v", tc.what, m)
		}
	}
}

func TestRecordsThatDoNotRead(t *testing.T) {
	for what, records := range map[string][]string{
		"too few words":            {"allowed 60 A"},
		"no TTL":                   {"allowed A 11.77.0.10"},
		"a TTL below zero":         {"allowed -1 A 11.77.0.10"},
		"another type":             {"allowed 60 CNAME other"},
		"no address":               {"allowed 60 A example"},
		"an IPv6 address for an A": {"allowed 60 A ::1"},
		"an IPv4 address for AAAA": {"allowed 60 AAAA 127.0.0.1"},
		"an empty turn":            {"allowed 60 A 11.77.0.10 | "},
		"a zone in the address":    {"allowed 60 AAAA fe80::1%eth0"},
		"the same twice":           {"allowed 60 A 11.77.0.10", "allowed.addons-net.test. 60 A 11.77.0.11"},
		"a name of another zone":   {"allowed.other.test. 60 A 11.77.0.10"},
		"a name in capitals":       {"Allowed 60 A 11.77.0.10"},
		"an empty label":           {"a..b 60 A 11.77.0.10"},
	} {
		if z, err := newZone("addons-net.test", records); err == nil {
			t.Errorf("%s: read as %+v", what, z.records)
		}
	}
	for _, name := range []string{"", ".", "Addons.test", "a..test", strings.Repeat("a", 64) + ".test"} {
		if _, err := newZone(name, nil); err == nil {
			t.Errorf("a zone named %q", name)
		}
	}
	if z := testZone(t, "allowed.addons-net.test. 60 A 11.77.0.10"); len(z.records) != 1 {
		t.Errorf("a name in full: %+v", z.records)
	}
}
