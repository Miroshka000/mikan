package hello

import (
	"crypto/sha256"
	"slices"
	"sync/atomic"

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
// reads the client, down and reply to the one that reads the server; answer goes from one to
// the other.
type tunnel struct {
	host     string
	up, down flow
	second   message // the ClientHello behind a HelloRetryRequest
	reply    message // the server's first handshake message
	answer   atomic.Int32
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
// before it and an alert (RFC 8446, 2.3 and D.4). A second ClientHello may come only once the
// server asked for it: one sent earlier would already be with the server when its answer tells
// that it reads it.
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
		case h.isTLS() && h.size() <= contentMax &&
			slices.Contains([]byte{changeCipherSpec, alert, applicationData}, h.content()):
			t.up.passing = headerLen + h.size()
			return nil
		default:
			return refuse(egress.CodeHelloInvalid)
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

// watchServer looks at the server's next record until its ServerHello came. A server may send an
// alert first: a warning of an unknown name, or why it hangs up.
func (t *tunnel) watchServer() error {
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
