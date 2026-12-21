//go:build linux

package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"mikan/test/addons-net/report"
)

// probe runs a check that must be made and gives the lines it prints.
func probe(t *testing.T, args ...string) []report.Report {
	t.Helper()
	var out bytes.Buffer
	if err := run(t.Context(), args, &out); err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	var reports []report.Report
	for sc := bufio.NewScanner(&out); sc.Scan(); {
		rep, err := report.Parse(sc.Bytes())
		if err != nil {
			t.Fatalf("%v: %q: %v", args, sc.Text(), err)
		}
		if rep.Check != args[0] || time.Since(rep.At).Abs() > time.Minute {
			t.Errorf("%v: a report of %s at %v", args, rep.Check, rep.At)
		}
		reports = append(reports, rep)
	}
	return reports
}

// one is the only line of a check.
func one(t *testing.T, args ...string) report.Report {
	t.Helper()
	reports := probe(t, args...)
	if len(reports) != 1 {
		t.Fatalf("%v: %d lines, want 1", args, len(reports))
	}
	return reports[0]
}

// serve gives every connection to an address of the loopback to handle, and closes it after.
func serve(t *testing.T, handle func(net.Conn)) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				handle(conn)
			}()
		}
	}()
	return ln.Addr().String()
}

// closedPort is an address of the loopback where nobody listens.
func closedPort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

// A target that is not taken for one must stop the run: it would look like one that is out of
// reach.
func TestACommandLineThatIsNotTaken(t *testing.T) {
	for _, args := range [][]string{
		nil,
		{"help"},
		{"tcp"},
		{"tcp", "127.0.0.1"},
		{"tcp", "127.0.0.1:1", "-timeout", "1s"},
		{"tcp", "-timeout", "0s", "127.0.0.1:1"},
		{"tcp", "-conns", "0", "127.0.0.1:1"},
		{"tcp", "-for", "1s", "-conns", "2", "127.0.0.1:1"},
		{"tcp", "-for", "1s", "-hold", "1s", "127.0.0.1:1"},
		{"udp", "localhost:53"},
		{"udp", "127.0.0.1"},
		{"ping", "127.0.0.1:1"},
		{"dns"},
		{"dns", "Name.test"},
		{"dns", "a.*.test"},
		{"dns", "a..test"},
		{"dns", "-server", "localhost:53", "a.test"},
		{"dns", "-timeout", "0s", "a.test"},
		{"connect"},
		{"connect", "allowed.test"},
		{"connect", "allowed.test:443", "other.test:443"},
		{"connect", "-proxy", "172.30.0.1", "allowed.test:443"},
		{"connect", "-hello", "sslv2", "allowed.test:443"},
		{"connect", "-hello", "ech", "-sni", "-", "allowed.test:443"},
		{"connect", "-hello", "ech", "127.0.0.1:443"},
		{"connect", "-hello", "clear", "allowed.test:443"},
		{"connect", "-hello", "none", "-op", "N", "allowed.test:443"},
		{"connect", "-method", "GET", "allowed.test:443"},
		{"connect", "-early", "allowed.test:443"},
		{"connect", "-records", "16385", "allowed.test:443"},
		{"connect", "-op", "D", "allowed.test:443"},
		{"connect", "-op", "D:0", "allowed.test:443"},
		{"connect", "-op", "N:1", "allowed.test:443"},
		{"connect", "-op", "X:1", "allowed.test:443"},
		{"connect", "-op", "N", "-conns", "2", "allowed.test:443"},
		{"connect", "-op", "N", "-hold", "1s", "allowed.test:443"},
		{"connect", "-op", "D:1", "-for", "1s", "allowed.test:443"},
		{"spoof", "more"},
		{"spoof", "-source", "172.30.0.9"},
		{"spoof", "-source", "::1", "-to", "[::1]:53"},
		{"fork", "-max", "0"},
		{"system", "more"},
		{"stat"},
		{"listen", "more"},
		{"listen", "-udp", "127.0.0.1:0", "-group", "127.0.0.1"},
		{"listen", "-tcp", "127.0.0.1:0", "-group", "224.0.0.251"},
	} {
		var out bytes.Buffer
		err := run(t.Context(), args, &out)
		if _, usage := errors.AsType[usageError](err); !usage {
			t.Errorf("%q: %v", args, err)
		}
		if out.Len() > 0 {
			t.Errorf("%q: a report all the same: %s", args, out.Bytes())
		}
	}
}

// journalOf runs listen and gives what it prints, line by line.
func journalOf(t *testing.T, args ...string) (next func() report.Arrival) {
	t.Helper()
	ctx, stop := context.WithCancel(t.Context())
	out, in := io.Pipe()
	ended := make(chan error, 1)
	go func() { ended <- run(ctx, append([]string{"listen"}, args...), in) }()
	arrivals := make(chan report.Arrival, 100)
	go func() {
		for sc := bufio.NewScanner(out); sc.Scan(); {
			arrivals <- parseArrival(t, sc.Bytes())
		}
	}()
	t.Cleanup(func() {
		stop()
		if err := <-ended; err != nil {
			t.Errorf("listen ended with %v", err)
		}
		out.Close()
	})
	return func() report.Arrival {
		t.Helper()
		select {
		case a := <-arrivals:
			return a
		case err := <-ended:
			ended <- err
			t.Fatalf("listen ended: %v", err)
		case <-time.After(5 * time.Second):
			t.Fatal("nothing arrived")
		}
		return report.Arrival{}
	}
}
