package hello

import (
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"mikan/internal/egress"
)

// What the server said to the first ClientHello; 0 is nothing yet.
const (
	// retried is a HelloRetryRequest: the client sends one more ClientHello.
	retried int32 = iota + 1
	// agreed is any other ServerHello: no ClientHello comes in the clear any more.
	agreed
)

// tunnel is a tunnel while its handshake is watched. up and second belong to the goroutine that
// reads the client, down and reply to the one that reads the server; answer and heard go from one
// to the other.
type tunnel struct {
	host     string
	up, down flow
	second   message // the ClientHello behind a HelloRetryRequest
	reply    message // the server's first handshake message
	answer   atomic.Int32
	// heard is closed by tell once the server has answered, or will not any more.
	heard chan struct{}
	tell  func()
}

func newTunnel(host string) *tunnel {
	t := &tunnel{host: host, heard: make(chan struct{})}
	t.tell = sync.OnceFunc(func() { close(t.heard) })
	return t
}

// answering is the server's connection as down reads it: its end is told to who waits for an
// answer. A deadline is no end.
type answering struct {
	io.Reader
	ended func()
}

func (a answering) Read(b []byte) (int, error) {
	n, err := a.Reader.Read(b)
	if n > 0 {
		return n, nil // an end that came with bytes, the answer may be, comes again without them
	}
	if err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
		a.ended()
	}
	return n, err
}

// begin reads and judges the client's first message.
func (t *tunnel) begin() error {
	// One byte tells text from TLS: who sent a line and waits for an answer gets it at once.
	first, err := t.up.src.Peek(1)
	if err != nil {
		return err
	}
	if first[0] != handshake {
		return refuse(egress.CodeNotTLS)
	}
	h, err := nextHeader(t.up.src)
	if err != nil {
		return err
	}
	if !h.isTLS() {
		return refuse(egress.CodeNotTLS)
	}
	var hello message
	if err := hello.readClientHello(t.up.src); err != nil {
		return err
	}
	if err := judge(hello.body, t.host); err != nil {
		return err
	}
	t.up.held = hello.raw
	return nil
}

// watchClient looks at the client's next record until the server has agreed. Between its
// ClientHello and the answer a client has nothing to say but early data, a change_cipher_spec
// before it and an alert (RFC 8446, 2.3 and D.4), and none of it goes out before the answer: to a
// server that speaks no TLS it may be text, and one that does answers without waiting for it. A
// second ClientHello may come only once the server asked for it.
func (t *tunnel) watchClient() error {
	if len(t.second.raw) == 0 {
		h, err := nextHeader(t.up.src)
		// The answer is looked at after the record came: what it is a reply to is known by then.
		answer := t.answer.Load()
		switch {
		case answer == agreed: // the bytes that came, and an error too, are read again as they are
			t.up.open = true
			return nil
		case err != nil:
			return err
		case h.content() == handshake && answer == retried: // the second ClientHello
		case !h.isTLS() || h.size() > contentMax ||
			!slices.Contains([]byte{changeCipherSpec, alert, applicationData}, h.content()):
			return refuse(egress.CodeHelloInvalid)
		case answer == 0:
			return t.await() // and then the record is looked at again
		default:
			t.up.passing = headerLen + h.size()
			return nil
		}
	}
	if err := t.second.readClientHello(t.up.src); err != nil {
		return err
	}
	if err := judge(t.second.body, t.host); err != nil {
		return err
	}
	t.up.held, t.up.open = t.second.raw, true
	t.second = message{}
	return nil
}

// await waits for the server's answer. A server that hung up or was refused without one gets
// nothing more: io.EOF. One that keeps silent has as long as it had to take the connection.
func (t *tunnel) await() error {
	late := time.NewTimer(egress.DialTimeout)
	defer late.Stop()
	select {
	case <-t.heard:
	case <-late.C:
		return refuse(egress.CodeTimeout)
	}
	if t.answer.Load() == 0 {
		return io.EOF
	}
	return nil
}

// watchServer looks at the server's next record until its ServerHello came, and tells who waits
// for it that it did or never will.
func (t *tunnel) watchServer() error {
	err := t.readServer()
	var refusal *Refusal
	if t.down.open || errors.As(err, &refusal) {
		t.tell()
	}
	return err
}

// readServer takes the server's next record. A server may send an alert first: a warning of an
// unknown name, or why it hangs up.
func (t *tunnel) readServer() error {
	if len(t.reply.raw) == 0 {
		h, err := nextHeader(t.down.src)
		if err != nil {
			return err
		}
		if h.isTLS() && h.size() <= contentMax && (h.content() == alert || h.content() == changeCipherSpec) {
			t.down.passing = headerLen + h.size()
			return nil
		}
	}
	if err := t.reply.readAnswer(t.down.src); err != nil {
		return err
	}
	answer := agreed
	if [32]byte(t.reply.body[answerHead-32:]) == retryRandom {
		answer = retried
	}
	// Before the client gets the answer, so that its reply finds it.
	t.answer.Store(answer)
	t.down.held, t.down.open = t.reply.raw, true
	t.reply = message{}
	return nil
}

// retryRandom is the random of a ServerHello that is a HelloRetryRequest (RFC 8446, 4.1.3).
var retryRandom = sha256.Sum256([]byte("HelloRetryRequest"))
