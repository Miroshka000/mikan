//go:build linux

package main

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"regexp"
	"slices"
	"syscall"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"mikan/test/addons-net/report"
)

// nameServer answers over UDP and TCP on one port: known.test has one address and nothing else,
// deaf.test gets no answer, and no other name is there.
func nameServer(t *testing.T) string {
	t.Helper()
	conn, ln := udpAndTCP(t)
	t.Cleanup(func() {
		conn.Close()
		ln.Close()
	})
	go func() {
		message := make([]byte, maxDatagram)
		for {
			n, from, err := conn.ReadFrom(message)
			if err != nil {
				return
			}
			if answer := nameAnswer(message[:n]); answer != nil {
				_, _ = conn.WriteTo(answer, from)
			}
		}
	}()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				var length [2]byte
				_, _ = io.ReadFull(c, length[:])
				message := make([]byte, binary.BigEndian.Uint16(length[:]))
				_, _ = io.ReadFull(c, message)
				answer := nameAnswer(message)
				if answer == nil {
					_, _ = c.Read(length[:]) // until the client gives up
					return
				}
				_, _ = c.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(answer))), answer...))
			}()
		}
	}()
	return conn.LocalAddr().String()
}

// udpAndTCP listens on one port of 127.0.0.1 over both. The port the kernel gives is free for UDP
// only: a TCP socket of a test that runs beside this one can hold the same number, a client's own
// port among them, and then another port is taken.
func udpAndTCP(t *testing.T) (net.PacketConn, net.Listener) {
	t.Helper()
	for range 50 {
		conn, err := net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		ln, err := net.Listen("tcp", conn.LocalAddr().String())
		if err == nil {
			return conn, ln
		}
		conn.Close()
		if !errors.Is(err, syscall.EADDRINUSE) {
			t.Fatal(err)
		}
	}
	t.Fatal("no port of 127.0.0.1 is free over both UDP and TCP")
	return nil, nil
}

func nameAnswer(message []byte) []byte {
	var m dnsmessage.Message
	if m.Unpack(message) != nil || len(m.Questions) != 1 {
		return nil
	}
	m.Response = true
	q := m.Questions[0]
	switch {
	case q.Name.String() == "deaf.test.":
		return nil
	case q.Name.String() != "known.test.":
		m.RCode = dnsmessage.RCodeNameError
	case q.Type == dnsmessage.TypeA:
		m.Answers = []dnsmessage.Resource{{
			Header: dnsmessage.ResourceHeader{Name: q.Name, Type: q.Type, Class: q.Class},
			Body:   &dnsmessage.AResource{A: [4]byte{11, 77, 0, 10}},
		}}
	}
	answer, err := m.Pack()
	if err != nil {
		return nil
	}
	return answer
}

func TestAQuestionByHand(t *testing.T) {
	server := nameServer(t)
	hangsUp := serve(t, func(c net.Conn) { _, _ = c.Read(make([]byte, 512)) })
	for _, tc := range []struct {
		server, name string
		typ          dnsmessage.Type
		outcome      report.Outcome
		rcode        string
		records      []string
	}{
		{server, "known.test.", dnsmessage.TypeA, report.Passed, "Success", []string{"11.77.0.10"}},
		{server, "known.test.", dnsmessage.TypeTXT, report.Refused, "Success", nil},
		{server, "other.test.", dnsmessage.TypeA, report.Refused, "NameError", nil},
		{server, "deaf.test.", dnsmessage.TypeA, report.Silent, "", nil},
		{closedPort(t), "known.test.", dnsmessage.TypeA, report.Refused, "", nil},
		{hangsUp, "known.test.", dnsmessage.TypeA, report.Cut, "", nil},
	} {
		for _, via := range []string{viaUDP, viaTCP} {
			if tc.server == hangsUp && via == viaUDP {
				continue
			}
			t.Run(via+" "+tc.name+" "+string(tc.outcome), func(t *testing.T) {
				t.Parallel()
				// The deaf server takes all of it, the rest answer long before.
				ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
				defer cancel()
				got := question{via: via, server: tc.server, name: tc.name, typ: tc.typ}.put(ctx, "")
				if got.Via != via || got.Server != tc.server || got.Name != tc.name || got.Type != report.DNSType(tc.typ) {
					t.Errorf("asked %+v", got)
				}
				if got.Outcome != tc.outcome || got.RCode != tc.rcode || !slices.Equal(got.Records, tc.records) {
					t.Errorf("%+v, want %s", got, tc.outcome)
				}
			})
		}
	}
}

func TestEveryWayAsksForANameOfItsOwn(t *testing.T) {
	questions := everyWay("*.addons-net.test", []string{"127.0.0.11:53", "172.30.0.1:53"})
	ways := map[string]int{}
	for _, q := range questions {
		if q.server != "" && q.name != "*.addons-net.test." {
			t.Errorf("by hand it asks for %q", q.name)
		}
		ways[q.via+" "+q.server]++
	}
	for way, want := range map[string]int{
		"getaddrinfo ": 2, "go ": 2,
		"udp 127.0.0.11:53": len(recordTypes), "tcp 127.0.0.11:53": len(recordTypes),
		"udp 172.30.0.1:53": len(recordTypes), "tcp 172.30.0.1:53": len(recordTypes),
	} {
		if ways[way] != want {
			t.Errorf("%s: %d questions, want %d", way, ways[way], want)
		}
	}
	if absolute := everyWay("known.test.", nil); len(absolute) != 2 {
		t.Errorf("a name with the final dot is asked for as %+v", absolute)
	}

	// The names, as they go out; one under invalid no resolver takes further (RFC 6761).
	server := nameServer(t)
	label := regexp.MustCompile(`^[0-9a-f]{16}-\d+\.invalid\.?$`)
	seen := map[string]bool{}
	for _, d := range one(t, "dns", "-timeout", "2s", "-server", server, "*.invalid").DNS {
		if !label.MatchString(d.Name) || seen[d.Name] {
			t.Errorf("%s asks for %q", d.Via, d.Name)
		}
		seen[d.Name] = true
		if d.Server != "" && d.RCode != "NameError" {
			t.Errorf("%+v", d)
		}
	}
	if len(seen) != 4+2*len(recordTypes) {
		t.Errorf("%d names", len(seen))
	}
}

func TestWhatALookupsErrorSays(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want report.Outcome
	}{
		{"an address", nil, report.Passed},
		{"no such name", &net.DNSError{Err: "no such host", IsNotFound: true}, report.Refused},
		{"a failure of the server", &net.DNSError{Err: "server misbehaving", IsTemporary: true}, report.Refused},
		{"no answer", &net.DNSError{Err: "i/o timeout", IsTimeout: true, IsTemporary: true}, report.Silent},
		{"a closed port", &net.DNSError{Err: "read udp 10.0.0.2:4000->10.0.0.1:53: read: connection refused", IsTemporary: true}, report.Refused},
		{"a rule of the firewall", &net.DNSError{Err: "write udp 10.0.0.2:4000->10.0.0.1:53: write: operation not permitted", IsTemporary: true}, report.Denied},
		{"no socket", &net.DNSError{Err: "dial udp 10.0.0.1:53: socket: too many open files", IsTemporary: true}, report.Failed},
		{"no socket for libc", &net.DNSError{Err: syscall.EMFILE.Error()}, report.Failed},
		{"another trouble of the socket", &net.DNSError{Err: "dial udp 10.0.0.1:53: socket: protocol not supported", IsTemporary: true}, report.Failed},
		{"no libc", errors.New("built without cgo"), report.Failed},
	} {
		if got := judgeLookup(tc.err, time.Now()); got.Outcome != tc.want {
			t.Errorf("%s: %+v, want %s", tc.name, got, tc.want)
		}
	}
}

// The build of the tests has cgo, as the probe's own must: then getaddrinfo is what is asked.
func TestTheLibraryIsAsked(t *testing.T) {
	got := question{via: viaLibc, name: "localhost"}.put(t.Context(), "")
	if !hasLibc {
		if got.Outcome != report.Failed {
			t.Errorf("without cgo: %+v", got)
		}
		return
	}
	if got.Outcome != report.Passed || !slices.Contains(got.Records, "127.0.0.1") {
		t.Errorf("%+v", got)
	}
}
