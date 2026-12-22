// Package dnstest answers the look-ups of a test in place of a DNS server, for code that dials
// names with the resolver of the process.
package dnstest

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"

	"golang.org/x/net/dns/dnsmessage"
)

// Resolve answers the look-ups for the length of the test: each of names with its IPv4 address,
// and any other as a name there is not. The result counts the queries. The resolver is of the whole
// process, so tests that use it do not run side by side.
func Resolve(t testing.TB, names map[string]string) *atomic.Int32 {
	t.Helper()
	queries := new(atomic.Int32)
	before := net.DefaultResolver
	t.Cleanup(func() { net.DefaultResolver = before })
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		queries.Add(1)
		client, server := net.Pipe()
		go answer(server, names)
		return client, nil
	}}
	return queries
}

// answer answers one query as a DNS server over TCP does, its length before each message.
func answer(conn net.Conn, names map[string]string) {
	defer conn.Close()
	var size uint16
	if binary.Read(conn, binary.BigEndian, &size) != nil {
		return
	}
	query := make([]byte, size)
	if _, err := io.ReadFull(conn, query); err != nil {
		return
	}
	var m dnsmessage.Message
	if m.Unpack(query) != nil || len(m.Questions) != 1 {
		return
	}
	packed, err := reply(m, names).AppendPack(make([]byte, 2))
	if err != nil {
		return
	}
	binary.BigEndian.PutUint16(packed, uint16(len(packed)-2))
	_, _ = conn.Write(packed)
}

func reply(m dnsmessage.Message, names map[string]string) *dnsmessage.Message {
	q := m.Questions[0]
	out := &dnsmessage.Message{Questions: m.Questions,
		Header: dnsmessage.Header{ID: m.ID, Response: true, Authoritative: true, RCode: dnsmessage.RCodeNameError}}
	addr, known := names[strings.TrimSuffix(q.Name.String(), ".")]
	if known {
		out.RCode = dnsmessage.RCodeSuccess
	}
	if known && q.Type == dnsmessage.TypeA {
		out.Answers = []dnsmessage.Resource{{Header: dnsmessage.ResourceHeader{Name: q.Name, Class: q.Class},
			Body: &dnsmessage.AResource{A: netip.MustParseAddr(addr).As4()}}}
	}
	return out
}
