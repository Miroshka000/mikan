package hello

import (
	"bytes"
	"crypto/tls"
	"errors"
	"io"
	"testing"

	"golang.org/x/crypto/cryptobyte"

	"mikan/internal/egress"
)

// FuzzAgainstCryptoTLS holds the proxy's reading of a client's first flight to crypto/tls's, for
// any bytes: a ClientHello that passes for a host asks a server for that host.
func FuzzAgainstCryptoTLS(f *testing.F) {
	for _, config := range []*tls.Config{
		{ServerName: host},
		{ServerName: host, MaxVersion: tls.VersionTLS12},
		{ServerName: host, CurvePreferences: []tls.CurveID{tls.X25519}, NextProtos: []string{"h2", "http/1.1"}},
	} {
		hello := clientHelloOf(f, config)
		f.Add(hello)
		f.Add(records(hello[headerLen:], 90))
		for _, change := range changes {
			p := takeApart(f, hello)
			change(p)
			f.Add(p.record())
			f.Add(join(record(alert, []byte{1, 90}), records(p.message(), 200), record(applicationData, []byte("early"))))
		}
	}
	f.Add([]byte("GET / HTTP/1.1\r\n\r\n"))
	f.Fuzz(func(t *testing.T, flight []byte) { agree(t, flight) })
}

// changes are ways to write a ClientHello that a reader may trip over.
var changes = []func(*parts){
	evil,
	func(p *parts) { p.drop(extServerName) },
	func(p *parts) { p.set(extServerName, serverName(dns(host), dns("evil.example"))) },
	func(p *parts) { p.set(extServerName, serverName(sniName{7, "evil.example"}, dns(host))) },
	func(p *parts) { p.add(extServerName, serverName(dns("evil.example"))) },
	func(p *parts) { p.set(extServerName, serverName(dns("API.acme.dev."))) },
	func(p *parts) { p.add(extECH, greaseECH) },
	func(p *parts) { p.add(extESNI, []byte{1}) },
	func(p *parts) { p.exts = nil },
	func(p *parts) { p.after = []byte{0, 0} },
}

// FuzzExtensions goes deeper into the extensions than any bytes do: the lengths around them are
// right, and so are those of the records unless behind follows the ClientHello in the last one.
func FuzzExtensions(f *testing.F) {
	hello := takeApart(f, clientHelloOf(f, &tls.Config{ServerName: host, CurvePreferences: []tls.CurveID{tls.X25519}}))
	list := func(p *parts) []byte { return partsList(p.exts) }
	names := func(all ...sniName) []byte { return serverName(all...)[2:] }
	f.Add(names(dns(host)), []byte{}, uint16(1<<14), []byte{})
	f.Add(names(dns(host)), list(hello), uint16(100), []byte{}) // two of them
	hello.drop(extServerName)
	f.Add(names(dns(host)), list(hello), uint16(100), []byte{})
	f.Add(names(dns(host), dns("evil.example")), list(hello), uint16(1), []byte{})
	f.Add(names(sniName{7, "evil.example"}, dns(host)), list(hello), uint16(9), []byte{})
	f.Add(names(dns(host)), partsList([]extension{{extECH, greaseECH}, {extESNI, nil}}), uint16(50), []byte{})
	f.Add(names(dns(host)), list(hello), uint16(1<<14), []byte{clientHello, 0, 0, 0})
	f.Fuzz(func(t *testing.T, names, list []byte, size uint16, behind []byte) {
		var b cryptobyte.Builder
		b.AddUint8(clientHello)
		b.AddUint24LengthPrefixed(func(b *cryptobyte.Builder) {
			b.AddBytes(hello.head)
			b.AddUint16LengthPrefixed(func(b *cryptobyte.Builder) {
				b.AddUint16(extServerName)
				b.AddUint16LengthPrefixed(func(b *cryptobyte.Builder) {
					b.AddUint16LengthPrefixed(func(b *cryptobyte.Builder) { b.AddBytes(names) })
				})
				b.AddBytes(list)
			})
		})
		message, err := b.Bytes()
		if err != nil || size == 0 || size > 1<<14 {
			return // more than the lengths can say
		}
		agree(t, records(append(message, behind...), int(size)))
	})
}

// partsList is the extensions one behind the other, without the length before them.
func partsList(exts []extension) []byte {
	var b cryptobyte.Builder
	for _, e := range exts {
		b.AddUint16(e.id)
		b.AddUint16LengthPrefixed(func(b *cryptobyte.Builder) { b.AddBytes(e.body) })
	}
	return b.BytesOrPanic()
}

// FuzzTunnel holds what goes to the server to what was judged, whatever the client sends behind
// its ClientHello and in whatever pieces.
func FuzzTunnel(f *testing.F) {
	ccs, early := record(changeCipherSpec, []byte{1}), record(applicationData, []byte("early"))
	hello := clientHelloOf(f, &tls.Config{ServerName: host, CurvePreferences: []tls.CurveID{tls.X25519}})
	message := hello[headerLen:]
	for answer := range uint8(3) {
		f.Add(answer, uint8(0), join(ccs, early))
		f.Add(answer, uint8(3), join(ccs, early, hello, early))
		f.Add(answer, uint8(60), records(message, 50))
		f.Add(answer, uint8(1), join(record(handshake, message[:90]), record(alert, []byte{1, 0}), record(handshake, message[90:])))
		for _, change := range changes {
			p := takeApart(f, hello)
			change(p)
			f.Add(answer, uint8(200), join(ccs, records(p.message(), 120)))
		}
	}
	f.Fuzz(func(t *testing.T, answer, piece uint8, rest []byte) {
		said := [][]byte{nil, answerOf(retryRandom, 1+int(piece)), answerOf(otherRandom, 1+int(piece))}[answer%3]
		sent, err := through(t, hello, said, rest, 1<<16)
		pieces, piecesErr := through(t, hello, said, rest, 1+int(piece))
		if !bytes.Equal(sent, pieces) || (err == nil) != (piecesErr == nil) || err != nil && err.Error() != piecesErr.Error() {
			t.Fatalf("%x: %d bytes (%v) at once, %d (%v) in pieces", rest, len(sent), err, len(pieces), piecesErr)
		}
		if !bytes.HasPrefix(rest, sent) {
			t.Fatalf("%x became %x", rest, sent)
		}
		switch unwatched, second := secondHello(sent); {
		case answer%3 == 2:
			if err != nil || len(sent) != len(rest) {
				t.Fatalf("%x: %d bytes went out after the answer (%v)", rest, len(sent), err)
			}
		case answer%3 == 0:
			if len(sent) != 0 {
				t.Fatalf("%x: %d bytes went out before the answer", rest, len(sent))
			}
		case second == nil:
		default:
			if code := codeOf(t, sent[unwatched:], host); code != "" {
				t.Fatalf("%x: a second ClientHello went out that is %s", rest, code)
			}
			agree(t, sent[unwatched:])
		}
	})
}

// FuzzAnswer holds the reading of a server's first bytes to the same end in whatever pieces they
// come, and to what a plain look at all of them says.
func FuzzAnswer(f *testing.F) {
	hello := clientHelloOf(f, &tls.Config{ServerName: host, CurvePreferences: []tls.CurveID{tls.X25519}})
	evil := takeApart(f, hello)
	evil.set(extServerName, serverName(dns("evil.example")))
	warning := record(alert, []byte{1, 112})
	for _, random := range [][32]byte{retryRandom, otherRandom} {
		f.Add(uint8(0), answerOf(random, contentMax))
		f.Add(uint8(4), join(warning, answerOf(random, 11), record(changeCipherSpec, []byte{1})))
	}
	f.Add(uint8(9), []byte("220 mx.acme.dev ESMTP\r\n"))
	f.Add(uint8(9), join(warning, hello))
	f.Fuzz(func(t *testing.T, piece uint8, answer []byte) {
		got, code, state := answered(t, hello, answer, evil.record(), 1<<16)
		pieces, piecesCode, piecesState := answered(t, hello, answer, evil.record(), 1+int(piece))
		if !bytes.Equal(got, pieces) || code != piecesCode || state != piecesState {
			t.Fatalf("%x: %d bytes, %q, %d at once; %d, %q, %d in pieces", answer, len(got), code, state, len(pieces), piecesCode, piecesState)
		}
		if !bytes.HasPrefix(answer, got) || code != "" && code != egress.CodeNotTLS {
			t.Fatalf("%x became %x, %q", answer, got, code)
		}
		if want := plainAnswer(got); state != want {
			t.Fatalf("%x: the server's answer is taken for %d, want %d", answer, state, want)
		}
	})
}

// answered lets a server say answer. state is what it was taken for, by what becomes of a second
// ClientHello for another name.
func answered(t *testing.T, hello, answer, second []byte, size int) (got []byte, code egress.Code, state int32) {
	t.Helper()
	up, down := begun(t, hello, answer, second, size)
	got, err := io.ReadAll(inPieces{down, size})
	var refusal *Refusal
	if errors.As(err, &refusal) {
		code = refusal.Code
	}
	switch _, err := io.ReadAll(up); {
	case err == nil:
		return got, code, agreed
	case errors.As(err, &refusal) && refusal.Code == egress.CodeSNIMismatch:
		return got, code, retried
	}
	return got, code, 0
}

// plainAnswer is what the server's whole records that reached the client say.
func plainAnswer(got []byte) int32 {
	var message []byte
	for len(got) >= headerLen && len(message) < answerHead {
		h := header(got)
		if h.content() == handshake {
			message = append(message, got[headerLen:min(headerLen+h.size(), len(got))]...)
		}
		got = got[min(headerLen+h.size(), len(got)):]
	}
	switch {
	case len(message) < answerHead:
		return 0
	case bytes.Equal(message[6:38], retryRandom[:]):
		return retried
	}
	return agreed
}

// through runs a tunnel by hand as drive does, its bytes read size at a time on both sides.
func through(t *testing.T, hello, answer, rest []byte, size int) ([]byte, error) {
	t.Helper()
	up, down := begun(t, hello, answer, rest, size)
	if got, err := io.ReadAll(inPieces{down, size}); err != nil || !bytes.Equal(got, answer) {
		t.Fatalf("the client got %x of %x (%v)", got, answer, err)
	}
	return io.ReadAll(inPieces{up, size})
}

// secondHello finds the first handshake record among the whole records of sent, and where it is.
func secondHello(sent []byte) (at int, record []byte) {
	for at < len(sent) {
		if sent[at] == handshake {
			return at, sent[at:]
		}
		if len(sent)-at < headerLen {
			break
		}
		at += headerLen + header(sent[at:]).size()
	}
	return 0, nil
}
