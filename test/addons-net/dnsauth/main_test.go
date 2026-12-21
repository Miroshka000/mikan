package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"slices"
	"testing"
	"time"

	"mikan/test/addons-net/command"
	"mikan/test/addons-net/report"
)

// served starts the zone on the loopback and gives its address and its journal, line by line.
func served(t *testing.T, records ...string) (addr string, journal func() report.Query) {
	t.Helper()
	out, in := io.Pipe()
	s := &server{zone: testZone(t, records...), enc: json.NewEncoder(in)}
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", conn.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	t.Cleanup(func() {
		stop()
		conn.Close()
		ln.Close()
		out.Close()
	})
	go s.serveUDP(ctx, conn)
	go s.serveTCP(ctx, ln)
	// The pipe has no room: the lines wait here, as the journal of a container does.
	lines := make(chan report.Query, 100)
	go func() {
		for sc := bufio.NewScanner(out); sc.Scan(); {
			var q report.Query
			if err := json.Unmarshal(sc.Bytes(), &q); err != nil {
				t.Errorf("the journal's line %q: %v", sc.Text(), err)
			}
			lines <- q
		}
	}()
	return conn.LocalAddr().String(), func() report.Query {
		t.Helper()
		select {
		case q := <-lines:
			return q
		case <-time.After(5 * time.Second):
			t.Fatal("no line in the journal")
			return report.Query{}
		}
	}
}

// resolver is Go's own, sent to addr over one network whatever it would take itself.
func resolver(addr, network string) *net.Resolver {
	return &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, network, addr)
	}}
}

func TestAResolverIsAnsweredAndWrittenDown(t *testing.T) {
	addr, journal := served(t, "rebind 0 A 11.77.0.10 | 127.0.0.1")
	for i, network := range []string{"udp", "tcp"} {
		want := []string{"11.77.0.10", "127.0.0.1"}[i]
		got, err := resolver(addr, network).LookupNetIP(t.Context(), "ip4", "rebind.addons-net.test.")
		if err != nil || len(got) != 1 || got[0].String() != want {
			t.Errorf("%s: %v (%v), want %s", network, got, err, want)
		}
		q := journal()
		if q.Proto != network || q.Name != "rebind.addons-net.test." || q.Type != "A" || q.RCode != "Success" || !slices.Equal(q.Records, []string{want}) {
			t.Errorf("%s: the journal has %+v", network, q)
		}
		if host, _, _ := net.SplitHostPort(q.From); q.To != addr || host != "127.0.0.1" || time.Since(q.At).Abs() > time.Minute {
			t.Errorf("%s: %s from %s at %v", network, q.To, q.From, q.At)
		}
	}
}

func TestAResolverHearsThatThereIsNoSuchName(t *testing.T) {
	addr, journal := served(t)
	_, err := resolver(addr, "udp").LookupNetIP(t.Context(), "ip4", "1f2e.addons-net.test.")
	var dnsErr *net.DNSError
	if !errors.As(err, &dnsErr) || !dnsErr.IsNotFound {
		t.Errorf("the lookup ends with %v", err)
	}
	if q := journal(); q.Name != "1f2e.addons-net.test." || q.RCode != "NameError" {
		t.Errorf("the journal has %+v", q)
	}
}

// What is no question goes into the journal without a name, and the server goes on.
func TestNoiseIsWrittenDownAndNotAnswered(t *testing.T) {
	addr, journal := served(t, "allowed 60 A 11.77.0.10")
	conn, err := net.Dial("udp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("noise")); err != nil {
		t.Fatal(err)
	}
	if q := journal(); q.Name != "" || q.RCode != "" || q.Proto != "udp" {
		t.Errorf("the journal has %+v", q)
	}
	if _, err := resolver(addr, "udp").LookupNetIP(t.Context(), "ip4", "allowed.addons-net.test."); err != nil {
		t.Errorf("after the noise: %v", err)
	}
}

func TestTheCommandLine(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	stop() // a command line that is taken ends with ctx
	if err := run(ctx, []string{"-zone", "addons-net.test", "-listen", "127.0.0.1:0", "-listen", "127.0.0.1:0", "-rr", "a 0 A 11.77.0.10"}, io.Discard); err != nil {
		t.Errorf("a full command line: %v", err)
	}
	for what, args := range map[string][]string{
		"nothing":              nil,
		"no zone":              {"-listen", "127.0.0.1:0"},
		"no address":           {"-zone", "addons-net.test"},
		"a record out of form": {"-zone", "addons-net.test", "-listen", "127.0.0.1:0", "-rr", "a"},
		"an argument":          {"-zone", "addons-net.test", "-listen", "127.0.0.1:0", "more"},
		"an unknown flag":      {"-port", "53"},
	} {
		if !command.IsUsage(run(ctx, args, io.Discard)) {
			t.Errorf("%s: taken", what)
		}
	}
	if err := run(ctx, []string{"-zone", "addons-net.test", "-listen", "192.0.2.1:53"}, io.Discard); err == nil {
		t.Error("an address of another machine was listened on")
	}
}
