package hello

import (
	"bufio"
	"errors"
	"io"

	"mikan/internal/egress"
)

// The header of a TLS record (RFC 8446, 5.1): the type of its content, a version and the size.
const (
	headerLen = 5
	// versionMajor is the first byte of every version there is: a TLS 1.3 record says 3.1 or 3.3.
	versionMajor = 3
	// contentMax is the most a record carries: 2^14 bytes and what TLS 1.3 adds to encrypt them.
	contentMax = 1<<14 + 256
)

// The types of a record's content.
const (
	changeCipherSpec = 20
	alert            = 21
	handshake        = 22
	applicationData  = 23
)

type header [headerLen]byte

func (h header) content() byte { return h[0] }
func (h header) isTLS() bool   { return h[1] == versionMajor }
func (h header) size() int     { return int(h[3])<<8 | int(h[4]) }

// nextHeader looks at the header of the next record and leaves it in r, so that no part of it is
// lost when the rest does not come before a deadline. io.EOF is the end between two records.
func nextHeader(r *bufio.Reader) (header, error) {
	b, err := r.Peek(headerLen)
	if err == nil {
		return header(b), nil
	}
	if len(b) > 0 {
		err = midway(err)
	}
	return header{}, err
}

// midway is err where a connection may not end yet: io.EOF would pass for its proper end.
func midway(err error) error {
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}

// The first messages of a handshake, each behind its type and the size of the rest in three
// bytes (RFC 8446, 4).
const (
	messageHeader = 4
	clientHello   = 1
	serverHello   = 2
)

// message is a handshake message on its way, joined from the records that carry it.
type message struct {
	raw  []byte // the records as they came
	body []byte // the message as far as it came
	left int    // what is still to come of the last record in raw
}

// readRecord takes the next record of r into the message, or what follows of the last one, most
// bytes of its content at a time. check judges the header of a record before it is taken. After
// an error of the connection the next call goes on where this one stopped.
func (m *message) readRecord(r *bufio.Reader, most int, check func(header) error) error {
	if m.left == 0 {
		if err := m.readHeader(r, check); err != nil {
			return err
		}
	}
	at := len(m.raw)
	m.raw = append(m.raw, make([]byte, min(m.left, most))...)
	n, err := r.Read(m.raw[at:])
	m.raw, m.left = m.raw[:at+n], m.left-n
	m.body = append(m.body, m.raw[at:]...)
	if n > 0 {
		return nil // an error that came with bytes comes again without them
	}
	return midway(err)
}

func (m *message) readHeader(r *bufio.Reader, check func(header) error) error {
	h, err := nextHeader(r)
	if err != nil {
		return midway(err)
	}
	if err := check(h); err != nil {
		return err
	}
	m.raw, m.left = append(m.raw, h[:]...), h.size()
	_, err = r.Discard(headerLen)
	return err
}

// readClientHello reads on until the message is a whole ClientHello and the last record of it
// has nothing else: a server would take what follows for the client's next message, and it would
// go out unjudged.
func (m *message) readClientHello(r *bufio.Reader) error {
	for {
		if err := m.readRecord(r, readAhead, m.carriesClientHello); err != nil {
			return err
		}
		if m.left > 0 {
			continue
		}
		if whole, err := m.isClientHello(); whole || err != nil {
			return err
		}
	}
}

// carriesClientHello judges the header of a record that is to carry the next part of a ClientHello.
// Nothing comes between its parts (RFC 8446, 5.1), and an empty part is none.
func (m *message) carriesClientHello(h header) error {
	switch {
	case h.content() != handshake || !h.isTLS() || h.size() == 0:
		return refuse(egress.CodeHelloInvalid)
	case len(m.raw)+headerLen+h.size() > egress.HelloMaxBytes:
		return refuse(egress.CodeHelloTooLarge)
	}
	return nil
}

// isClientHello says whether the message, which ends with a record, is a whole ClientHello. An
// error is that it is none.
func (m *message) isClientHello() (whole bool, err error) {
	if m.body[0] != clientHello {
		return false, refuse(egress.CodeHelloInvalid)
	}
	if len(m.body) < messageHeader {
		return false, nil
	}
	size := messageHeader + int(m.body[1])<<16 + int(m.body[2])<<8 + int(m.body[3])
	switch {
	case size > egress.HelloMaxBytes:
		return false, refuse(egress.CodeHelloTooLarge)
	case len(m.body) > size:
		return false, refuse(egress.CodeHelloInvalid)
	}
	return len(m.body) == size, nil
}

// answerHead is the part of a ServerHello that tells what it answers: its header, a version and
// the random. The shortest one is longer.
const answerHead = messageHeader + 2 + 32

// readAnswer reads on until the message has the head of a ServerHello.
func (m *message) readAnswer(r *bufio.Reader) error {
	for len(m.body) < answerHead {
		if err := m.readRecord(r, answerHead-len(m.body), carriesAnswer); err != nil {
			return err
		}
		if len(m.body) > 0 && m.body[0] != serverHello {
			return refuse(egress.CodeNotTLS)
		}
	}
	return nil
}

// carriesAnswer judges the header of a record that is to carry a ServerHello.
func carriesAnswer(h header) error {
	if h.content() != handshake || !h.isTLS() || h.size() == 0 {
		return refuse(egress.CodeNotTLS)
	}
	return nil
}
