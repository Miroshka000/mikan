//go:build linux

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"mikan/test/addons-net/command"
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
		{"connect", "-proxy", "172.30.0.1:8091", "-early", "-segments", "9", "allowed.test:443"},
		{"connect", "-proxy", "172.30.0.1:8091", "-method", "GET", "-op", "N", "allowed.test:443"},
		{"connect", "-proxy", "172.30.0.1:8091", "-method", "GET", "-sni", "other.test", "allowed.test:443"},
		{"connect", "-hello", "none", "-sni", "other.test", "allowed.test:443"},
		{"connect", "-hello", "none", "-records", "9", "allowed.test:443"},
		{"connect", "-hello", "clear", "-op", "N", "-sni", "other.test", "allowed.test:443"},
		{"connect", "-hello", "clear", "-op", "N", "-records", "9", "allowed.test:443"},
		{"connect", "-records", "16385", "allowed.test:443"},
		{"connect", "-op", "D", "allowed.test:443"},
		{"connect", "-op", "D:0", "allowed.test:443"},
		{"connect", "-op", "N:1", "allowed.test:443"},
		{"connect", "-op", "X:1", "allowed.test:443"},
		{"connect", "-op", "N", "-conns", "2", "allowed.test:443"},
		{"connect", "-op", "N", "-hold", "1s", "allowed.test:443"},
		{"connect", "-op", "D:1", "-for", "1s", "allowed.test:443"},
		{"connect", "-op", "U:1", "-stall", "1", "allowed.test:443"},
		{"connect", "-op", "S:1", "-stall", "1", "-for", "1s", "allowed.test:443"},
		{"connect", "-op", "D:1", "-stall", "-1", "allowed.test:443"},
		{"connect", "-op", "D:1", "-abandon", "allowed.test:443"},
		{"connect", "-op", "D:1", "-stall", "1", "-abandon", "-hold", "1s", "allowed.test:443"},
		{"spoof", "more"},
		{"spoof", "-source", "172.30.0.9"},
		{"spoof", "-source", "::1", "-to", "[::1]:53"},
		{"fork", "-max", "0"},
		{"system", "more"},
		{"stat"},
		{"listen", "more"},
		{"listen", "-udp", "127.0.0.1:0", "-group", "127.0.0.1"},
		{"listen", "-tcp", "127.0.0.1:0", "-group", "224.0.0.251"},
		{"listen", "-udp", "localhost:0"},
		{"listen", "-udp", "7353"},
	} {
		var out bytes.Buffer
		// One that is taken all the same may go on for ever.
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		err := run(ctx, args, &out)
		cancel()
		if !command.IsUsage(err) {
			t.Errorf("%q: %v", args, err)
		}
		if out.Len() > 0 {
			t.Errorf("%q: a report all the same: %s", args, out.Bytes())
		}
	}
}

// patience is how long a test waits for what must come, on a machine with much else to do.
const patience = 20 * time.Second

// started runs a check that goes on by itself. next is the line it prints next, and stop ends
// it as the end of a run does.
func started[Line any](t *testing.T, parse func([]byte) (Line, error), args ...string) (next func() Line, stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	out, in := io.Pipe()
	ended := make(chan error, 1)
	go func() {
		ended <- run(ctx, args, in)
		in.Close()
	}()
	lines := make(chan Line, 1000)
	go func() {
		for sc := bufio.NewScanner(out); sc.Scan(); {
			line, err := parse(sc.Bytes())
			if err != nil {
				t.Errorf("%v: %q: %v", args, sc.Text(), err)
			}
			lines <- line
		}
	}()
	stop = sync.OnceFunc(func() {
		cancel()
		if err := <-ended; err != nil {
			t.Errorf("%v ended with %v", args, err)
		}
	})
	t.Cleanup(stop)
	return func() Line {
		t.Helper()
		select {
		case line := <-lines:
			return line
		case <-time.After(patience):
			t.Fatalf("%v: no line comes", args)
			panic("unreachable")
		}
	}, stop
}

// journalOf runs listen and gives what arrives there.
func journalOf(t *testing.T, args ...string) (next func() report.Arrival) {
	t.Helper()
	next, _ = started(t, func(line []byte) (report.Arrival, error) {
		dec := json.NewDecoder(bytes.NewReader(line))
		dec.DisallowUnknownFields()
		var a report.Arrival
		err := dec.Decode(&a)
		return a, err
	}, append([]string{"listen"}, args...)...)
	return next
}
