// Package hello checks how a tunnel of the egress proxy begins (spec §10.4). The CONNECT named a
// host; the ClientHello behind it must ask for the same one, once and in the clear, or the
// tunnel ends before a byte of it went out: a server at the allowed address may answer for
// other names too.
//
// Nothing is decrypted, so what the two sides say once their handshake is through is theirs.
// Until then there are two ways around the check, and both are closed. A server may answer with a
// HelloRetryRequest and go by the name in the second ClientHello: that one is held and judged as
// the first was. And a server that speaks no TLS would take a ClientHello for one bad line and go
// on to the next, in plain text: its answer must be a ServerHello, and until that has come the
// server gets nothing but the ClientHello. What is left is text inside the ClientHello itself, in
// an extension the proxy does not know: the ports where servers read such text are closed to every
// addon (hosts.closed_ports of egress.yaml).
//
// The limits are the contract's, generated from egress.yaml into package egress. A refusal has
// one of its codes and nothing of what the client sent.
package hello

import (
	"bufio"
	"io"
	"time"

	"mikan/internal/egress"
)

// readAhead is what is read of a connection at once while its records are watched. A longer
// read of an open tunnel goes past it straight to the connection.
const readAhead = 4 << 10

// Source is the client's connection from the first byte behind the CONNECT on. What the proxy
// read along with the request comes first.
type Source interface {
	io.Reader
	SetReadDeadline(time.Time) error
}

// Open reads the client's ClientHello within egress.HelloTimeout, so it is called right after the
// 200, and judges it by host: the host of the CONNECT as manifest.NormalizeHost gives it. An
// error is always a *Refusal, the connection's own error behind it when that came first. The
// server is not read until the ClientHello passed; whatever it said before stays unread.
//
// Then up is what may go to the server, the ClientHello first, and down what may go to the
// client. The proxy reads both at the same time, each in one goroutine, for as long as the tunnel
// lives. They end with io.EOF as their connections do. Any other error of a connection comes as it
// is and loses nothing: after a deadline the next Read goes on. A *Refusal is final, and the proxy
// closes both connections. While up holds what the client said ahead of the server's answer, it
// does not look at the client's connection: the answer, the end of the server's or
// egress.DialTimeout ends that, the last with CodeTimeout.
//
// The time limit is the first ClientHello's alone. Open leaves client without a deadline: how long
// a tunnel may be silent is for the proxy to say.
func Open(client Source, server io.Reader, host string) (up, down io.Reader, err error) {
	t := newTunnel(host)
	t.up = flow{src: bufio.NewReaderSize(client, readAhead), step: t.watchClient}
	t.down = flow{src: bufio.NewReaderSize(answering{server, t.tell}, readAhead), step: t.watchServer}
	if err := client.SetReadDeadline(time.Now().Add(egress.HelloTimeout)); err != nil {
		return nil, nil, cutOff(err)
	}
	if err := t.begin(); err != nil {
		return nil, nil, cutOff(err)
	}
	if err := client.SetReadDeadline(time.Time{}); err != nil {
		return nil, nil, cutOff(err)
	}
	return &t.up, &t.down, nil
}
