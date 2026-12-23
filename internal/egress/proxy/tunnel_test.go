package proxy

import (
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"maps"
	"net"
	"net/netip"
	"os"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"mikan/internal/egress"
)

// clientHello is what crypto/tls sends first for name, "" for none.
func clientHello(t testing.TB, name string) []byte {
	t.Helper()
	near, far := net.Pipe()
	defer near.Close()
	go func() {
		_ = tls.Client(far, &tls.Config{ServerName: name, InsecureSkipVerify: true}).Handshake()
		far.Close()
	}()
	head := make([]byte, 5)
	if _, err := io.ReadFull(near, head); err != nil {
		t.Fatal(err)
	}
	body := make([]byte, binary.BigEndian.Uint16(head[3:]))
	if _, err := io.ReadFull(near, body); err != nil {
		t.Fatal(err)
	}
	return slices.Concat(head, body)
}

// withExtension adds an extension to a ClientHello in one record, and its size to the three
// lengths it is part of.
func withExtension(record []byte, id uint16, body []byte) []byte {
	ext := binary.BigEndian.AppendUint16(binary.BigEndian.AppendUint16(nil, id), uint16(len(body)))
	ext = append(ext, body...)
	at := 5 + 4 + 2 + 32                                // the headers, the version, the random
	at += 1 + int(record[at])                           // the session's id
	at += 2 + int(binary.BigEndian.Uint16(record[at:])) // the cipher suites
	at += 1 + int(record[at])                           // the compression methods
	out := append(slices.Clone(record), ext...)
	for _, length := range []int{3, 7, at} { // of the record, of the message (its low two bytes), of the extensions
		binary.BigEndian.PutUint16(out[length:], binary.BigEndian.Uint16(out[length:])+uint16(len(ext)))
	}
	return out
}

// The tunnel opens with a ClientHello for the host of the CONNECT. With anything else it is closed,
// the host has not got a byte, the client neither, and the journal knows why.
func TestHandshakeIsJudged(t *testing.T) {
	good := clientHello(t, "api.acme.dev")
	for what, c := range map[string]struct {
		sent []byte
		code egress.Code
	}{
		"another name":       {clientHello(t, "evil.example"), egress.CodeSNIMismatch},
		"no name":            {clientHello(t, ""), egress.CodeSNIMissing},
		"ECH":                {withExtension(good, 0xfe0d, []byte{0, 1, 2}), egress.CodeECH},
		"ESNI":               {withExtension(good, 0xffce, []byte{1}), egress.CodeECH},
		"plain HTTP":         {[]byte("GET /v1 HTTP/1.1\r\nHost: api.acme.dev\r\n\r\n"), egress.CodeNotTLS},
		"half of it, silent": {good[:100], egress.CodeHelloTimeout},
		"silence":            {nil, egress.CodeHelloTimeout},
	} {
		for _, early := range []bool{false, true} { // in one piece with the CONNECT
			synctest.Test(t, func(t *testing.T) {
				w := startWorld(t, testDoc())
				w.hostIs(func(conn net.Conn) {
					go func() { _, _ = conn.Write([]byte("220 smtp.acme.dev ESMTP\r\n")) }()
					_, _ = io.Copy(io.Discard, conn)
				})
				a, start := w.from(addrA), time.Now()
				request := []byte(connectLine)
				if early {
					request = append(request, c.sent...)
				}
				if code := codeOf(a.ask(string(request))); code != egress.CodeOK {
					t.Fatalf("%s: %q", what, code)
				}
				if !early {
					go func() { _, _ = a.Write(c.sent) }()
				}
				if got, err := io.ReadAll(a); err != nil || len(got) != 0 {
					t.Errorf("%s: the client got %q, %v", what, got, err)
				}
				took := time.Since(start)
				if timedOut := c.code == egress.CodeHelloTimeout; timedOut != (took == egress.HelloTimeout) || !timedOut && took != 0 {
					t.Errorf("%s: closed after %s", what, took)
				}
				w.stop()
				if n := w.hosts()[0].got.Load(); n != 0 {
					t.Errorf("%s: the host got %d bytes", what, n)
				}
				batch := w.spooled()
				if got := counts(batch.Rows); !maps.Equal(got, map[string]int64{"crm api.acme.dev:443 " + string(c.code): 1}) || len(batch.Readings) != 0 {
					t.Errorf("%s: the journal has %+v", what, batch)
				}
			})
		}
	}
}

// A host that takes the ClientHello for a line of another protocol gets no more of the client, and
// the client none of its words, however late they come. The journal has the tunnel once.
func TestHostWithoutTLS(t *testing.T) {
	hello := clientHello(t, "api.acme.dev")
	for _, thinks := range []time.Duration{0, 2 * noteEvery} {
		synctest.Test(t, func(t *testing.T) {
			w := startWorld(t, testDoc())
			w.hostIs(func(conn net.Conn) {
				_, _ = io.ReadFull(conn, make([]byte, len(hello)))
				time.Sleep(thinks)
				_, _ = conn.Write([]byte("500 unknown command\r\n"))
				_, _ = io.Copy(io.Discard, conn)
			})
			a, start := w.from(addrA), time.Now()
			if code := codeOf(a.ask(connectLine + string(hello))); code != egress.CodeOK {
				t.Fatal(code)
			}
			if got, err := io.ReadAll(a); err != nil || len(got) != 0 {
				t.Errorf("the client got %q, %v", got, err)
			}
			if took := time.Since(start); took != thinks {
				t.Errorf("closed after %s, and the host answered after %s", took, thinks)
			}
			if _, err := a.Write([]byte("MAIL FROM:<a@acme.dev>\r\n")); err == nil {
				t.Error("the tunnel is still there")
			}
			w.stop()
			rows := w.spooled().Rows
			if len(rows) != 1 || rows[0].Result != egress.CodeNotTLS || rows[0].Conns != 1 || rows[0].Up != int64(len(hello)) || rows[0].Down != 0 {
				t.Errorf("after %s the journal has %+v, want %d bytes up", thinks, rows, len(hello))
			}
		})
	}
}

// A tunnel nobody says a word in ends after ten minutes. A word either way keeps it.
func TestIdleTunnel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := startWorld(t, testDoc())
		silent, talking := w.open(addrA), w.open(addrA)
		for range 4 {
			w.wait(egress.IdleTimeout * 2 / 3)
			go func() { _, _ = talking.Write([]byte{1}) }()
			if _, err := io.ReadFull(talking, make([]byte, 1)); err != nil {
				t.Fatalf("a tunnel in use: %v", err)
			}
		}
		if _, err := silent.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
			t.Errorf("a silent tunnel: %v", err)
		}
		w.wait(flushEvery)
		if got := counts(w.spooled().Rows); !maps.Equal(got, map[string]int64{"crm api.acme.dev:443 ok": 2}) {
			t.Errorf("the journal has %v", got)
		}
		start := time.Now()
		_, err := talking.Read(make([]byte, 1))
		if took := time.Since(start); err == nil || took < egress.IdleTimeout-flushEvery-pollEvery || took > egress.IdleTimeout {
			t.Errorf("silent in its turn, it ended after %s: %v", took, err)
		}
	})
}

// source is a host that sends as fast as it can.
func source(t *testing.T) func(net.Conn) {
	cert := identity(t)
	return func(conn net.Conn) {
		far := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{cert}})
		if far.Handshake() != nil { // before two want it: one would wait for a lock, and the clock for it
			return
		}
		go func() { _, _ = io.Copy(io.Discard, far) }()
		for block := make([]byte, 64<<10); ; {
			if _, err := far.Write(block); err != nil {
				return
			}
		}
	}
}

// All tunnels of an installation have one rate each way, and its neighbour one of its own.
func TestRate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		doc := testDoc()
		doc.Installs[1].Rules, doc.Installs[1].Budget = doc.Installs[0].Rules, budget(1<<30)
		w := startWorld(t, doc)
		w.hostIs(source(t))
		start := time.Now()
		for _, addr := range []netip.Addr{addrA, addrA, addrA, addrB} {
			conn := w.open(addr)
			go func() { _, _ = io.Copy(io.Discard, conn) }()
			go func() {
				for block := make([]byte, 64<<10); ; {
					if _, err := conn.Write(block); err != nil {
						return
					}
				}
			}()
		}
		w.wait(20 * time.Second)
		full := int64(time.Since(start).Seconds() * egress.BytesPerSecond)
		w.stop()
		carried := map[string]int64{}
		for _, r := range w.spooled().Rows {
			carried[r.IID+" up"] += r.Up
			carried[r.IID+" down"] += r.Down
		}
		// A second's worth may go at once at the beginning, and each way of a tunnel holds a chunk.
		for _, way := range []string{"crm up", "crm down", "idle up", "idle down"} {
			if n := carried[way]; n > full+egress.BytesPerSecond+3*chunk || n < full {
				t.Errorf("%s: %d bytes, want %d and a second's more", way, n, full)
			}
		}
	})
}

// A tunnel that lives for long is in the journal while it does: once, in the hour it opened, and
// its bytes in the hours they went.
func TestLongTunnel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := startWorld(t, testDoc())
		start := time.Now()
		conn := w.open(addrA)
		w.wait(noteEvery + flushEvery)
		if got := w.spooled(); len(got.Rows) != 1 || got.Rows[0].Conns != 1 || got.Rows[0].Up == 0 || got.Rows[0].Down == 0 {
			t.Errorf("after the handshake: %+v", got)
		}
		w.wait(noteEvery)
		if got := w.spooled(); len(got.Rows) != 0 || len(got.Readings) != 0 {
			t.Errorf("silent: %+v", got)
		}
		for time.Since(start) < time.Hour {
			w.wait(5 * time.Minute)
			go func() { _, _ = conn.Write(make([]byte, 1000)) }()
			if _, err := io.ReadFull(conn, make([]byte, 1000)); err != nil {
				t.Fatal(err)
			}
		}
		conn.Close()
		w.wait(flushEvery)
		hours := map[int64]int64{}
		for _, r := range w.spooled().Rows {
			if r.Conns != 0 || r.Result != egress.CodeOK || r.Up < 1000 || r.Down < 1000 {
				t.Errorf("%+v", r)
			}
			hours[r.Hour] += r.Down
		}
		if len(hours) != 2 {
			t.Errorf("bytes by the hour: %v", hours)
		}
	})
}
