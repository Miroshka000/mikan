package hello

import (
	"bytes"
	"crypto/tls"
	"errors"
	"io"
	"os"
	"slices"
	"testing"
	"testing/iotest"

	"mikan/internal/egress"
)

// drive runs a tunnel by hand: the client says hello, then the server says all of answer, then
// the client says the rest. sent is what went to the server behind the ClientHello, got what
// went to the client.
func drive(t *testing.T, answer, rest []byte) (sent, got []byte, upErr, downErr error) {
	t.Helper()
	hello := clientHelloOf(t, &tls.Config{ServerName: host})
	up, down, err := Open(source{io.MultiReader(bytes.NewReader(hello), bytes.NewReader(rest))}, bytes.NewReader(answer), host)
	if err != nil {
		t.Fatal(err)
	}
	first := make([]byte, len(hello))
	if _, err := io.ReadFull(up, first); err != nil || !bytes.Equal(first, hello) {
		t.Fatalf("the ClientHello did not go out first: %v", err)
	}
	got, downErr = io.ReadAll(down)
	sent, upErr = io.ReadAll(up)
	return sent, got, upErr, downErr
}

// join puts records one behind the other.
func join(parts ...[]byte) []byte { return slices.Concat(parts...) }

// again is a ClientHello as it comes a second time, changed.
func again(t *testing.T, change func(*parts)) *parts {
	t.Helper()
	p := takeApart(t, clientHelloOf(t, &tls.Config{ServerName: host}))
	change(p)
	return p
}

func same(*parts) {}

func evil(p *parts) { p.set(extServerName, serverName(dns("evil.example"))) }

// What the client sends behind its ClientHello is judged by what the server said to it.
func TestWhatFollowsTheClientHello(t *testing.T) {
	var (
		ccs    = record(changeCipherSpec, []byte{1})
		early  = record(applicationData, bytes.Repeat([]byte("early"), 3000))
		giveUp = record(alert, []byte{1, 90})
		good   = again(t, same)
		bad    = again(t, evil)
		retry  = answerOf(retryRandom, contentMax)
		agree  = answerOf(otherRandom, contentMax)
		large  = again(t, func(p *parts) { p.add(21, make([]byte, egress.HelloMaxBytes)) })
	)
	for what, c := range map[string]struct {
		answer []byte
		rest   []byte
		sent   []byte // the part of rest that went out
		code   egress.Code
	}{
		"early data before the answer": {nil, join(ccs, early, early), join(ccs, early, early), ""},
		"an alert before the answer":   {nil, giveUp, giveUp, ""},
		"another ClientHello before the answer": {
			nil, bad.record(), nil, egress.CodeHelloInvalid,
		},
		"even the same ClientHello before the answer": {
			nil, join(early, good.record()), early, egress.CodeHelloInvalid,
		},
		"plain text before the answer": {
			nil, []byte("GET / HTTP/1.1\r\n\r\n"), nil, egress.CodeHelloInvalid,
		},
		"a record of 64 KiB before the answer": {
			nil, []byte{applicationData, 3, 3, 0xff, 0xff, 1}, nil, egress.CodeHelloInvalid,
		},
		"the second ClientHello": {
			retry, join(ccs, good.record(), early), join(ccs, good.record(), early), "",
		},
		"the second ClientHello a byte a record": {
			retry, join(ccs, records(good.message(), 1)), join(ccs, records(good.message(), 1)), "",
		},
		"the second ClientHello behind early data": {
			retry, join(ccs, early, good.record()), join(ccs, early, good.record()), "",
		},
		"another name in the second ClientHello": {
			retry, join(ccs, early, bad.record()), join(ccs, early), egress.CodeSNIMismatch,
		},
		"another name in small records": {
			retry, records(bad.message(), 7), nil, egress.CodeSNIMismatch,
		},
		"no name in the second ClientHello": {
			retry, again(t, func(p *parts) { p.drop(extServerName) }).record(), nil, egress.CodeSNIMissing,
		},
		"ECH in the second ClientHello": {
			retry, again(t, func(p *parts) { p.add(extECH, []byte{0}) }).record(), nil, egress.CodeECH,
		},
		"two names in the second ClientHello": {
			retry, again(t, func(p *parts) {
				p.set(extServerName, serverName(dns(host), dns("evil.example")))
			}).record(), nil, egress.CodeHelloInvalid,
		},
		"a third ClientHello in the record of the second": {
			retry, records(join(good.message(), bad.message()), contentMax), nil, egress.CodeHelloInvalid,
		},
		"an alert in the middle of the second": {
			retry, join(record(handshake, good.message()[:50]), giveUp, record(handshake, good.message()[50:])), nil, egress.CodeHelloInvalid,
		},
		"another message in place of the second": {
			retry, record(handshake, []byte{serverHello, 0, 0, 0}), nil, egress.CodeHelloInvalid,
		},
		"the second ClientHello over the limit": {
			retry, records(large.message(), 9000), nil, egress.CodeHelloTooLarge,
		},
		// A Finished of TLS 1.2 is encrypted in a handshake record and may begin with any byte.
		"what looks like a ClientHello after the answer": {agree, bad.record(), bad.record(), ""},
		"anything after the answer":                      {agree, []byte("\x16\x03\x03 any"), []byte("\x16\x03\x03 any"), ""},
		"half a header after the answer":                 {agree, []byte{0x17, 3}, []byte{0x17, 3}, ""},
	} {
		t.Run(what, func(t *testing.T) {
			sent, got, upErr, downErr := drive(t, c.answer, c.rest)
			if downErr != nil || !bytes.Equal(got, c.answer) {
				t.Errorf("the client got %d bytes of the server's %d (%v)", len(got), len(c.answer), downErr)
			}
			if wantRefusal(t, upErr, c.code); !bytes.Equal(sent, c.sent) {
				t.Errorf("%d bytes went to the server, want %d", len(sent), len(c.sent))
			}
		})
	}
}

// A client that hangs up in the middle of a record did not end its side of the tunnel properly.
func TestTheClientHangsUp(t *testing.T) {
	retry := answerOf(retryRandom, contentMax)
	second := again(t, same).record()
	for what, c := range map[string]struct {
		answer, rest []byte
		sent         int
		err          error
	}{
		"between records":             {nil, record(alert, []byte{1, 0}), 7, nil},
		"in a header":                 {nil, []byte{applicationData, 3}, 0, io.ErrUnexpectedEOF},
		"in early data":               {nil, record(applicationData, make([]byte, 9))[:8], 8, io.ErrUnexpectedEOF},
		"in the second ClientHello":   {retry, second[:len(second)-1], 0, io.ErrUnexpectedEOF},
		"in the header of the second": {retry, second[:3], 0, io.ErrUnexpectedEOF},
		"before the second":           {retry, nil, 0, nil},
		"between records of the second": {
			retry, records(second[headerLen:], 100)[:105], 0, io.ErrUnexpectedEOF,
		},
	} {
		sent, _, err, _ := drive(t, c.answer, c.rest)
		if len(sent) != c.sent || !errors.Is(err, c.err) || (err == nil) != (c.err == nil) {
			t.Errorf("%s: %d bytes went out (%v), want %d (%v)", what, len(sent), err, c.sent, c.err)
		}
	}
}

// The server must answer in TLS. Its alerts and its ServerHello pass, in whatever records.
func TestWhatTheServerAnswers(t *testing.T) {
	agree := answerOf(otherRandom, contentMax)
	warning := record(alert, []byte{1, 112}) // unrecognized_name
	failure := record(alert, []byte{2, 40})  // handshake_failure
	hello := clientHelloOf(t, &tls.Config{ServerName: host})
	noVersion := bytes.Clone(agree)
	noVersion[1] = 2
	for what, c := range map[string]struct {
		answer []byte
		got    []byte
		code   egress.Code
	}{
		"a ServerHello of no version":    {noVersion, nil, egress.CodeNotTLS},
		"a ServerHello":                  {join(agree, []byte("and the rest")), join(agree, []byte("and the rest")), ""},
		"a warning before it":            {join(warning, agree), join(warning, agree), ""},
		"a change of ciphers before it":  {join(record(changeCipherSpec, []byte{1}), agree), join(record(changeCipherSpec, []byte{1}), agree), ""},
		"a failure":                      {failure, failure, ""},
		"nothing":                        {nil, nil, ""},
		"the greeting of a mail server":  {[]byte("220 mx.acme.dev ESMTP\r\n"), nil, egress.CodeNotTLS},
		"an answer to a line of nothing": {[]byte("-ERR unknown command\r\n"), nil, egress.CodeNotTLS},
		"HTTP without TLS":               {[]byte("HTTP/1.1 400 Bad Request\r\n\r\n"), nil, egress.CodeNotTLS},
		"a greeting of MySQL":            {append([]byte{handshake, 0, 0, 0, 10}, "8.0.36\x00"...), nil, egress.CodeNotTLS},
		"an echo":                        {hello, nil, egress.CodeNotTLS},
		"application data":               {record(applicationData, []byte("data")), nil, egress.CodeNotTLS},
		"an empty record":                {record(handshake, nil), nil, egress.CodeNotTLS},
		"text behind an alert":           {join(warning, []byte("220 mx.acme.dev\r\n")), warning, egress.CodeNotTLS},
		"an alert of 64 KiB":             {[]byte{alert, 3, 3, 0xff, 0xff, 1, 1}, nil, egress.CodeNotTLS},
		"an alert inside a ServerHello": {
			join(record(handshake, agree[headerLen:headerLen+9]), warning, record(handshake, agree[headerLen+9:])), nil, egress.CodeNotTLS,
		},
	} {
		t.Run(what, func(t *testing.T) {
			_, got, _, err := drive(t, c.answer, nil)
			if wantRefusal(t, err, c.code); !bytes.Equal(got, c.got) {
				t.Errorf("the client got %q, want %q", got, c.got)
			}
		})
	}
	if _, got, _, err := drive(t, agree[:20], nil); !errors.Is(err, io.ErrUnexpectedEOF) || len(got) != 0 {
		t.Errorf("half of a ServerHello: the client got %d bytes (%v)", len(got), err)
	}
}

// A HelloRetryRequest is one in any records: the client's second ClientHello is held for it.
func TestTheAnswerInPieces(t *testing.T) {
	bad := again(t, evil).record()
	for _, size := range []int{1, 2, 3, 4, 5, 37, 38, 39, contentMax} {
		answer := answerOf(retryRandom, size)
		sent, got, upErr, downErr := drive(t, answer, bad)
		if downErr != nil || !bytes.Equal(got, answer) {
			t.Errorf("records of %d: the client got %d bytes of %d (%v)", size, len(got), len(answer), downErr)
		}
		if wantRefusal(t, upErr, egress.CodeSNIMismatch); len(sent) != 0 {
			t.Errorf("records of %d: %d bytes of the second ClientHello went out", size, len(sent))
		}
		answer = answerOf(otherRandom, size)
		if sent, got, upErr, downErr = drive(t, answer, bad); upErr != nil || downErr != nil || !bytes.Equal(got, answer) || !bytes.Equal(sent, bad) {
			t.Errorf("records of %d: after a ServerHello %v and %v", size, upErr, downErr)
		}
	}
}

// halting gives a byte at a time and runs into a deadline before every one of them.
type halting struct {
	rest []byte
	late bool
}

func (h *halting) Read(b []byte) (int, error) {
	if h.late = !h.late; h.late {
		return 0, os.ErrDeadlineExceeded
	}
	if len(h.rest) == 0 {
		return 0, io.EOF
	}
	b[0], h.rest = h.rest[0], h.rest[1:]
	return 1, nil
}

// patient reads r to its end over every deadline on the way.
type patient struct{ r io.Reader }

func (p patient) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if errors.Is(err, os.ErrDeadlineExceeded) {
		err = nil
	}
	return n, err
}

// The proxy may put deadlines on a tunnel to see whether it is idle: no byte is lost to one.
func TestADeadlineLosesNothing(t *testing.T) {
	hello := clientHelloOf(t, &tls.Config{ServerName: host})
	rest := join(record(applicationData, []byte("early")), record(changeCipherSpec, []byte{1}),
		records(again(t, same).message(), 500), record(applicationData, []byte("late")))
	answer := join(record(alert, []byte{1, 112}), answerOf(retryRandom, 7), record(changeCipherSpec, []byte{1}))
	up, down, err := Open(source{io.MultiReader(bytes.NewReader(hello), &halting{rest: rest})}, &halting{rest: answer}, host)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(up, make([]byte, len(hello))); err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(patient{down}); err != nil || !bytes.Equal(got, answer) {
		t.Errorf("the client got %d bytes (%v), want %d", len(got), err, len(answer))
	}
	if sent, err := io.ReadAll(patient{up}); err != nil || !bytes.Equal(sent, rest) {
		t.Errorf("%d bytes went out (%v), want %d", len(sent), err, len(rest))
	}
}

// lastWords gives its last bytes and its end in one.
type lastWords struct{ rest []byte }

func (r *lastWords) Read(b []byte) (int, error) {
	n := copy(b, r.rest)
	if r.rest = r.rest[n:]; len(r.rest) == 0 {
		return n, io.EOF
	}
	return n, nil
}

// An end that comes with bytes takes none of them away, and is no end in the middle.
func TestTheEndWithTheLastBytes(t *testing.T) {
	// Whole pieces of what is read ahead: the last one goes past it, straight from the source.
	hello := again(t, same)
	hello.add(21, nil)
	hello.set(21, make([]byte, 3*readAhead-len(hello.record())))
	early := record(applicationData, make([]byte, 2*readAhead-headerLen))
	answer := answerOf(retryRandom, 3)
	for what, stream := range map[string][]byte{
		"a ClientHello":        hello.record(),
		"early data":           join(hello.record(), early),
		"a second ClientHello": join(hello.record(), early, hello.record()),
	} {
		up, down, err := Open(source{&lastWords{stream}}, &lastWords{answer}, host)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		var sent, got bytes.Buffer
		if _, err := io.Copy(&got, down); err != nil || !bytes.Equal(got.Bytes(), answer) {
			t.Errorf("%s: the client got %d bytes (%v)", what, got.Len(), err)
		}
		if _, err := io.CopyBuffer(struct{ io.Writer }{&sent}, up, make([]byte, 1<<16)); err != nil || !bytes.Equal(sent.Bytes(), stream) {
			t.Errorf("%s: %d bytes went out (%v), want %d", what, sent.Len(), err, len(stream))
		}
	}
}

// After a refusal nothing more of the stream comes, whoever reads on.
func TestARefusalIsFinal(t *testing.T) {
	hello := clientHelloOf(t, &tls.Config{ServerName: host})
	stream := join(hello, again(t, evil).record(), record(applicationData, []byte("more")))
	up, down, err := Open(source{bytes.NewReader(stream)}, bytes.NewReader([]byte("220 mx.acme.dev\r\n220 ready\r\n")), host)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(up, make([]byte, len(hello))); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if n, err := up.Read(make([]byte, 100)); n != 0 {
			t.Errorf("%d bytes went out after the refusal", n)
		} else {
			wantRefusal(t, err, egress.CodeHelloInvalid)
		}
		if n, err := down.Read(make([]byte, 100)); n != 0 {
			t.Errorf("the client got %d bytes after the refusal", n)
		} else {
			wantRefusal(t, err, egress.CodeNotTLS)
		}
	}
}

// Read may be asked for a byte at a time, and for none.
func TestReadsOfAnySize(t *testing.T) {
	hello := clientHelloOf(t, &tls.Config{ServerName: host})
	rest := join(record(applicationData, []byte("early")), again(t, same).record())
	up, down, err := Open(source{bytes.NewReader(join(hello, rest))}, bytes.NewReader(answerOf(retryRandom, 9)), host)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(up, make([]byte, len(hello))); err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(iotest.OneByteReader(down)); err != nil || !bytes.Equal(got, answerOf(retryRandom, 9)) {
		t.Errorf("the client got %d bytes (%v)", len(got), err)
	}
	if n, err := up.Read(nil); n != 0 || err != nil {
		t.Errorf("a read of nothing: %d, %v", n, err)
	}
	if sent, err := io.ReadAll(iotest.OneByteReader(up)); err != nil || !bytes.Equal(sent, rest) {
		t.Errorf("%d bytes went out (%v), want %d", len(sent), err, len(rest))
	}
}
