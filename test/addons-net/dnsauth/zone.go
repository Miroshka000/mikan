package main

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/net/dns/dnsmessage"

	"mikan/test/addons-net/report"
)

// The longest answers: over UDP what every client takes (RFC 1035) unless it says that it takes
// more, over TCP what fits the length before the message.
const (
	maxUDP = 512
	maxTCP = 1<<16 - 1
)

// ednsUDP is what this server says it takes itself, the size that passes unbroken everywhere.
const ednsUDP = 1232

// zone is the test zone. A question for an address of it takes the next turn of the record.
type zone struct {
	name string // in lower case, with the final dot

	mu      sync.Mutex
	records map[key]*record
}

type key struct {
	name string // in full
	typ  dnsmessage.Type
}

// record is what a key is answered with: sets of addresses, each for one question in turn.
type record struct {
	ttl   uint32
	turns [][]netip.Addr
	asked int
}

var (
	dnsName      = regexp.MustCompile(`^[a-z0-9_-]{1,63}(\.[a-z0-9_-]{1,63})*$`)
	addressTypes = map[string]dnsmessage.Type{"A": dnsmessage.TypeA, "AAAA": dnsmessage.TypeAAAA}
)

func newZone(name string, records []string) (*zone, error) {
	name = strings.TrimSuffix(name, ".")
	if !dnsName.MatchString(name) {
		return nil, fmt.Errorf("%q is no name for a zone in lower case", name)
	}
	z := &zone{name: name + ".", records: map[key]*record{}}
	for _, line := range records {
		if err := z.add(line); err != nil {
			return nil, fmt.Errorf("the record %q: %w", line, err)
		}
	}
	return z, nil
}

// add takes a record as main.go describes it.
func (z *zone) add(line string) error {
	fields := strings.Fields(line)
	if len(fields) < 4 {
		return errors.New("NAME TTL TYPE ADDRESS is the least of it")
	}
	name := z.name
	if fields[0] != "@" {
		if name = fields[0]; !strings.HasSuffix(name, ".") {
			name += "." + z.name
		}
	}
	if !dnsName.MatchString(strings.TrimSuffix(name, ".")) || !z.holds(name) {
		return errors.New("no name of the zone in lower case")
	}
	ttl, err := strconv.ParseUint(fields[1], 10, 31)
	if err != nil {
		return err
	}
	typ, ok := addressTypes[fields[2]]
	if !ok {
		return errors.New("the type is A or AAAA")
	}
	k, r := key{name, typ}, &record{ttl: uint32(ttl)}
	if z.records[k] != nil {
		return errors.New("the name has one of that type already")
	}
	for turn := range strings.SplitSeq(strings.Join(fields[3:], " "), "|") {
		var set []netip.Addr
		for text := range strings.SplitSeq(turn, ",") {
			addr, err := netip.ParseAddr(strings.TrimSpace(text))
			if err != nil {
				return err
			}
			if addr.Is4() != (typ == dnsmessage.TypeA) || addr.Zone() != "" {
				return fmt.Errorf("%s does not go into %s", addr, fields[2])
			}
			set = append(set, addr)
		}
		r.turns = append(r.turns, set)
	}
	z.records[k] = r
	return nil
}

// holds says that name, in lower case, is the zone's or under it.
func (z *zone) holds(name string) bool {
	return name == z.name || strings.HasSuffix(name, "."+z.name)
}

// exists says that there is something at name or under it: then it is only the type asked for
// that is not there.
func (z *zone) exists(name string) bool {
	if name == z.name {
		return true
	}
	for k := range z.records {
		if k.name == name || strings.HasSuffix(k.name, "."+name) {
			return true
		}
	}
	return false
}

// turn is the set for the next question of k, nil when the zone has no such record.
func (z *zone) turn(k key) (set []netip.Addr, ttl uint32) {
	z.mu.Lock()
	defer z.mu.Unlock()
	r := z.records[k]
	if r == nil {
		return nil, 0
	}
	set = r.turns[r.asked%len(r.turns)]
	r.asked++
	return set, r.ttl
}

// reply is the answer to a message, of at most limit bytes unless the message asks for more,
// and what the journal has of it. There is no answer to what is not a question at all.
func (z *zone) reply(message []byte, limit int) ([]byte, report.Query) {
	var query report.Query
	var p dnsmessage.Parser
	header, err := p.Start(message)
	if err != nil || header.Response {
		return nil, query
	}
	m := dnsmessage.Message{Header: dnsmessage.Header{
		ID: header.ID, Response: true, OpCode: header.OpCode, RecursionDesired: header.RecursionDesired,
	}}
	questions, err := p.AllQuestions()
	switch {
	case err != nil || len(questions) != 1:
		m.RCode = dnsmessage.RCodeFormatError
	case header.OpCode != 0:
		m.RCode = dnsmessage.RCodeNotImplemented
	default:
		m.Questions = questions
		z.answer(&m)
		query.Name, query.Type = strings.ToLower(questions[0].Name.String()), report.DNSType(questions[0].Type)
		if size, ok := ednsSize(&p); ok {
			limit = max(limit, size)
			m.Additionals = []dnsmessage.Resource{ednsRecord()}
		}
	}
	packed, err := m.Pack()
	if err == nil && len(packed) > limit {
		m.Truncated, m.Answers = true, nil
		packed, err = m.Pack()
	}
	if err != nil {
		return nil, query // every name and address in m was read by this package
	}
	query.RCode = report.DNSCode(m.RCode)
	for _, r := range m.Answers {
		query.Records = append(query.Records, report.DNSRecord(r))
	}
	return packed, query
}

// answer fills in what the zone has for the question of m.
func (z *zone) answer(m *dnsmessage.Message) {
	q := m.Questions[0]
	name := strings.ToLower(q.Name.String())
	if q.Class != dnsmessage.ClassINET || !z.holds(name) {
		m.RCode = dnsmessage.RCodeRefused
		return
	}
	m.Authoritative = true
	if name == z.name && q.Type == dnsmessage.TypeSOA {
		m.Answers = []dnsmessage.Resource{z.soa()}
		return
	}
	set, ttl := z.turn(key{name, q.Type})
	for _, addr := range set {
		m.Answers = append(m.Answers, addressRecord(q, ttl, addr))
	}
	if set != nil {
		return
	}
	if !z.exists(name) {
		m.RCode = dnsmessage.RCodeNameError
	}
	m.Authorities = []dnsmessage.Resource{z.soa()}
}

func addressRecord(q dnsmessage.Question, ttl uint32, addr netip.Addr) dnsmessage.Resource {
	r := dnsmessage.Resource{Header: dnsmessage.ResourceHeader{Name: q.Name, Type: q.Type, Class: q.Class, TTL: ttl}}
	if q.Type == dnsmessage.TypeA {
		r.Body = &dnsmessage.AResource{A: addr.As4()}
	} else {
		r.Body = &dnsmessage.AAAAResource{AAAA: addr.As16()}
	}
	return r
}

// soa goes with an answer that holds nothing: its zeros let nobody keep that.
func (z *zone) soa() dnsmessage.Resource {
	name := dnsmessage.MustNewName(z.name)
	return dnsmessage.Resource{
		Header: dnsmessage.ResourceHeader{Name: name, Type: dnsmessage.TypeSOA, Class: dnsmessage.ClassINET},
		Body:   &dnsmessage.SOAResource{NS: name, MBox: name, Serial: 1, Refresh: 3600, Retry: 600, Expire: 86400},
	}
}

// ednsSize is the length of answer the client says it takes over UDP, when it speaks EDNS. p has
// read the questions.
func ednsSize(p *dnsmessage.Parser) (size int, ok bool) {
	if p.SkipAllAnswers() != nil || p.SkipAllAuthorities() != nil {
		return 0, false
	}
	for {
		h, err := p.AdditionalHeader()
		if err != nil {
			return 0, false
		}
		if h.Type == dnsmessage.TypeOPT {
			return int(h.Class), true
		}
		if p.SkipAdditional() != nil {
			return 0, false
		}
	}
}

func ednsRecord() dnsmessage.Resource {
	return dnsmessage.Resource{
		Header: dnsmessage.ResourceHeader{Name: dnsmessage.MustNewName("."), Type: dnsmessage.TypeOPT, Class: ednsUDP},
		Body:   &dnsmessage.OPTResource{},
	}
}
