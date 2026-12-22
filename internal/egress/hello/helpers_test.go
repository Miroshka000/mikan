package hello

import (
	"bytes"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"slices"
	"testing"
	"time"

	"golang.org/x/crypto/cryptobyte"

	"mikan/internal/egress"
)

// host is the host of the CONNECT in these tests.
const host = "api.acme.dev"

// clientHelloOf is the first flight of crypto/tls's client: one record with its ClientHello.
func clientHelloOf(t testing.TB, config *tls.Config) []byte {
	t.Helper()
	config.InsecureSkipVerify = config.ServerName == ""
	conn := &deafConn{}
	_ = tls.Client(conn, config).Handshake() // nobody answers
	if len(conn.sent) == 0 {
		t.Fatal("crypto/tls sent no ClientHello")
	}
	return conn.sent
}

// deafConn keeps what is written to it and answers nothing.
type deafConn struct {
	net.Conn
	sent []byte
}

func (c *deafConn) Write(b []byte) (int, error) {
	c.sent = append(c.sent, b...)
	return len(b), nil
}

func (c *deafConn) Read([]byte) (int, error) { return 0, io.EOF }

// parts is a ClientHello taken apart, to be changed and put together again.
type parts struct {
	head  []byte      // from the version to the compression methods
	exts  []extension // nil when there is not even a list of them
	after []byte      // what follows the extensions, which nothing may
}

type extension struct {
	id   uint16
	body []byte
}

// takeApart reads the ClientHello of record, one record that holds nothing else.
func takeApart(t testing.TB, record []byte) *parts {
	t.Helper()
	p, ok := partsOf(record[headerLen:])
	if !ok {
		t.Fatalf("not a ClientHello: % x", record)
	}
	return p
}

// partsOf reads a ClientHello with its message header.
func partsOf(message []byte) (*parts, bool) {
	s := cryptobyte.String(message)
	var hello, id, suites, methods, exts cryptobyte.String
	if !s.Skip(1) || !s.ReadUint24LengthPrefixed(&hello) || !s.Empty() {
		return nil, false
	}
	rest := hello
	if !rest.Skip(2+32) || !rest.ReadUint8LengthPrefixed(&id) || !rest.ReadUint16LengthPrefixed(&suites) ||
		!rest.ReadUint8LengthPrefixed(&methods) {
		return nil, false
	}
	p := &parts{head: hello[:len(hello)-len(rest)]}
	if rest.Empty() {
		return p, true
	}
	if !rest.ReadUint16LengthPrefixed(&exts) || !rest.Empty() {
		return nil, false
	}
	p.exts = []extension{}
	for !exts.Empty() {
		var e extension
		var body cryptobyte.String
		if !exts.ReadUint16(&e.id) || !exts.ReadUint16LengthPrefixed(&body) {
			return nil, false
		}
		e.body = body
		p.exts = append(p.exts, e)
	}
	return p, true
}

// message is the ClientHello with the header of a handshake message.
func (p *parts) message() []byte {
	var b cryptobyte.Builder
	b.AddUint8(clientHello)
	b.AddUint24LengthPrefixed(func(b *cryptobyte.Builder) {
		b.AddBytes(p.head)
		if p.exts != nil {
			b.AddUint16LengthPrefixed(func(b *cryptobyte.Builder) {
				for _, e := range p.exts {
					b.AddUint16(e.id)
					b.AddUint16LengthPrefixed(func(b *cryptobyte.Builder) { b.AddBytes(e.body) })
				}
			})
		}
		b.AddBytes(p.after)
	})
	return b.BytesOrPanic()
}

// record is the ClientHello in one record.
func (p *parts) record() []byte { return records(p.message(), contentMax) }

func (p *parts) drop(id uint16) {
	p.exts = slices.DeleteFunc(p.exts, func(e extension) bool { return e.id == id })
}

func (p *parts) add(id uint16, body []byte) { p.exts = append(p.exts, extension{id, body}) }

// set gives the extension the body, at its place or at the end.
func (p *parts) set(id uint16, body []byte) {
	if i := slices.IndexFunc(p.exts, func(e extension) bool { return e.id == id }); i >= 0 {
		p.exts[i].body = body
		return
	}
	p.add(id, body)
}

// again is a ClientHello as crypto/tls sends it for host, changed.
func again(t testing.TB, change func(*parts)) *parts {
	t.Helper()
	p := takeApart(t, clientHelloOf(t, &tls.Config{ServerName: host}))
	change(p)
	return p
}

func same(*parts) {}

func evil(p *parts) { p.set(extServerName, serverName(dns("evil.example"))) }

// sniName is one entry of a server_name extension.
type sniName struct {
	kind uint8
	text string
}

func dns(text string) sniName { return sniName{0, text} }

// serverName is the body of a server_name extension.
func serverName(names ...sniName) []byte {
	var b cryptobyte.Builder
	b.AddUint16LengthPrefixed(func(b *cryptobyte.Builder) {
		for _, n := range names {
			b.AddUint8(n.kind)
			b.AddUint16LengthPrefixed(func(b *cryptobyte.Builder) { b.AddBytes([]byte(n.text)) })
		}
	})
	return b.BytesOrPanic()
}

// records carries a handshake message in records of size bytes at most.
func records(message []byte, size int) []byte {
	var out []byte
	for part := range slices.Chunk(message, size) {
		out = append(out, record(handshake, part)...)
	}
	return out
}

// join puts records one behind the other.
func join(parts ...[]byte) []byte { return slices.Concat(parts...) }

func record(content byte, body []byte) []byte {
	return append([]byte{content, 3, 1, byte(len(body) >> 8), byte(len(body))}, body...)
}

// answerOf is a ServerHello of TLS 1.3 with the random, in records of size bytes at most.
func answerOf(random [32]byte, size int) []byte {
	var b cryptobyte.Builder
	b.AddUint8(serverHello)
	b.AddUint24LengthPrefixed(func(b *cryptobyte.Builder) {
		b.AddUint16(0x0303)
		b.AddBytes(random[:])
		b.AddUint8(0)       // no session ID
		b.AddUint16(0x1301) // TLS_AES_128_GCM_SHA256
		b.AddUint8(0)
		b.AddUint16LengthPrefixed(func(b *cryptobyte.Builder) {
			b.AddUint16(43) // supported_versions
			b.AddUint16(2)
			b.AddUint16(0x0304)
		})
	})
	return records(b.BytesOrPanic(), size)
}

// otherRandom makes a ServerHello that agrees to the ClientHello.
var otherRandom = [32]byte{1, 2, 3}

// source is a client whose bytes are all there: a deadline is nothing to it.
type source struct{ io.Reader }

func (source) SetReadDeadline(time.Time) error { return nil }

// silent is a server nobody may listen to yet.
type silent struct{ t testing.TB }

func (s silent) Read([]byte) (int, error) {
	s.t.Error("the server was read before the ClientHello passed")
	return 0, io.EOF
}

// openAll opens a tunnel for a client that sends stream and then no more. sent is what may go to
// the server while it does not answer.
func openAll(t testing.TB, stream []byte) (sent []byte, err error) {
	t.Helper()
	up, down, err := Open(source{bytes.NewReader(stream)}, silent{t}, host)
	if err != nil {
		if up != nil || down != nil {
			t.Error("a refused tunnel has a way out")
		}
		return nil, err
	}
	return io.ReadAll(up)
}

// begun is a tunnel whose ClientHello went out. Behind it the client says rest and the server
// answer, size bytes at a time.
func begun(t testing.TB, hello, answer, rest []byte, size int) (up, down io.Reader) {
	t.Helper()
	up, down, err := Open(source{inPieces{bytes.NewReader(join(hello, rest)), size}}, inPieces{bytes.NewReader(answer), size}, host)
	if err != nil {
		t.Fatal(err)
	}
	first := make([]byte, len(hello))
	if _, err := io.ReadFull(up, first); err != nil || !bytes.Equal(first, hello) {
		t.Fatalf("the ClientHello did not go out first: %v", err)
	}
	return up, down
}

// inPieces reads size bytes at most at a time.
type inPieces struct {
	r    io.Reader
	size int
}

func (p inPieces) Read(b []byte) (int, error) { return p.r.Read(b[:min(len(b), p.size)]) }

// wantRefusal wants err to be a refusal with the code; the empty code is no error at all.
func wantRefusal(t testing.TB, err error, code egress.Code) {
	t.Helper()
	if code == "" {
		if err != nil {
			t.Errorf("%v, want no error", err)
		}
		return
	}
	var refusal *Refusal
	if !errors.As(err, &refusal) || refusal.Code != code {
		t.Errorf("%v, want %s", err, code)
	}
}
