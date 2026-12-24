package main

import (
	"bufio"
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"testing"

	"mikan/test/addons-net/report"
)

// The stand of the addons' network (test/addons-net) reads from the journal that a connection
// was refused before it was made, or cut before a byte of it: neither is to be seen from the
// client's side.
func TestTheJournalOfConnections(t *testing.T) {
	out, in := io.Pipe()
	arrivals = &arrivalLog{enc: json.NewEncoder(in)}
	t.Cleanup(func() {
		out.Close()
		arrivals = nil
	})
	lines := json.NewDecoder(bufio.NewReader(out))
	next := func(event, from string) report.Arrival {
		t.Helper()
		var a report.Arrival
		if err := lines.Decode(&a); err != nil {
			t.Fatal(err)
		}
		if a.Event != event || a.Proto != "tcp" || a.From != from || a.At.IsZero() {
			t.Errorf("%+v, want %s from %s", a, event, from)
		}
		return a
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	cfg := ownCertificate([]string{"allowed.test"}, t.TempDir())
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go handle(c, func(c net.Conn) net.Conn { return sniffed(c, cfg) })
		}
	}()
	dial := func() net.Conn {
		t.Helper()
		c, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		if a := next(report.EventOpen, c.LocalAddr().String()); a.To != ln.Addr().String() || a.In != 0 {
			t.Errorf("%+v", a)
		}
		return c
	}
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	name := []byte{'N', 0, 0, 0, 0, 0, 0, 0, 0}

	wordless := dial()
	wordless.Close()
	if a := next(report.EventClose, wordless.LocalAddr().String()); a.In != 0 || a.Out != 0 || a.TLS {
		t.Errorf("a connection without a byte: %+v", a)
	}

	clear := dial()
	if _, err := clear.Write(name); err != nil {
		t.Fatal(err)
	}
	if said, err := io.ReadAll(clear); err != nil || string(said) != host {
		t.Errorf("it says %q (%v)", said, err)
	}
	clear.Close()
	if a := next(report.EventClose, clear.LocalAddr().String()); a.In != 9 || a.Out != int64(len(host)) || a.TLS || a.SNI != "" {
		t.Errorf("in the clear: %+v", a)
	}

	// Handshakes a client leaves in the middle count as well: that is how a hello ends which the
	// stand bent on purpose.
	over := tls.Client(dial(), &tls.Config{ServerName: "allowed.test", VerifyConnection: func(tls.ConnectionState) error { return io.EOF }, InsecureSkipVerify: true})
	if err := over.HandshakeContext(t.Context()); err == nil {
		t.Error("the handshake went to its end")
	}
	over.Close()
	if a := next(report.EventClose, over.LocalAddr().String()); !a.TLS || a.SNI != "allowed.test" || a.In < 100 || a.Out < 100 {
		t.Errorf("over TLS: %+v", a)
	}
}

func TestWithoutTheFlagNothingIsWritten(t *testing.T) {
	arrivals.add(report.Arrival{Event: report.EventOpen}) // as main leaves it
}

// The stands have clients that open a page and know nothing of the ops above.
func TestARequestOfHTTPGetsAPage(t *testing.T) {
	client, far := net.Pipe()
	defer client.Close()
	go serve(far)
	go func() { _, _ = io.WriteString(client, "GET / HTTP/1.1\r\nHost: allowed.test\r\nAccept: */*\r\n\r\n") }()
	answer, err := http.ReadResponse(bufio.NewReader(client), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer answer.Body.Close()
	if body, err := io.ReadAll(answer.Body); err != nil || answer.StatusCode != http.StatusOK || len(body) != 0 {
		t.Errorf("%d %q (%v)", answer.StatusCode, body, err)
	}
}
