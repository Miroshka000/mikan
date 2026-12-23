package hello

import (
	"bufio"
	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"golang.org/x/crypto/cryptobyte"

	"mikan/internal/egress"
)

// What crypto/tls sends for the host of the CONNECT goes out byte for byte.
func TestOpenPassesTheHost(t *testing.T) {
	for what, config := range map[string]*tls.Config{
		"default":  {ServerName: host},
		"TLS 1.2":  {ServerName: host, MaxVersion: tls.VersionTLS12},
		"with h2":  {ServerName: host, NextProtos: []string{"h2", "http/1.1"}},
		"no spare": {ServerName: host, CurvePreferences: []tls.CurveID{tls.X25519}},
	} {
		hello := clientHelloOf(t, config)
		sent, err := openAll(t, hello)
		if wantRefusal(t, err, ""); !bytes.Equal(sent, hello) {
			t.Errorf("%s: %d bytes went out, not the %d of the ClientHello", what, len(sent), len(hello))
		}
	}
}

// The name of the ClientHello must be the CONNECT's, given once and in the clear.
func TestOpenJudgesTheName(t *testing.T) {
	name := func(text string) func(*parts) {
		return func(p *parts) { p.set(extServerName, serverName(dns(text))) }
	}
	body := func(b ...byte) func(*parts) { return func(p *parts) { p.set(extServerName, b) } }
	for what, c := range map[string]struct {
		change func(*parts)
		code   egress.Code
	}{
		"as it is":             {func(*parts) {}, ""},
		"capital letters":      {name("API.Acme.DEV"), ""},
		"a final dot":          {name(host + "."), ""},
		"capitals and a dot":   {name("Api.acme.dev."), ""},
		"another name":         {name("evil.example"), egress.CodeSNIMismatch},
		"a name below it":      {name("x." + host), egress.CodeSNIMismatch},
		"the name above it":    {name("acme.dev"), egress.CodeSNIMismatch},
		"a longer ending":      {name(host + "x"), egress.CodeSNIMismatch},
		"two final dots":       {name(host + ".."), egress.CodeSNIMismatch},
		"a NUL after it":       {name(host + "\x00.evil.example"), egress.CodeSNIMismatch},
		"a space before it":    {name(" " + host), egress.CodeSNIMismatch},
		"an address":           {name("203.0.113.9"), egress.CodeSNIMismatch},
		"a mask":               {name("*.acme.dev"), egress.CodeSNIMismatch},
		"no server_name":       {func(p *parts) { p.drop(extServerName) }, egress.CodeSNIMissing},
		"no extensions at all": {func(p *parts) { p.exts = nil }, egress.CodeSNIMissing},
		"an empty list of extensions": {
			func(p *parts) { p.exts = []extension{} }, egress.CodeSNIMissing,
		},
		"two host names": {
			func(p *parts) { p.set(extServerName, serverName(dns(host), dns("evil.example"))) }, egress.CodeHelloInvalid,
		},
		"the same host name twice": {
			func(p *parts) { p.set(extServerName, serverName(dns(host), dns(host))) }, egress.CodeHelloInvalid,
		},
		"two server_name extensions": {
			func(p *parts) { p.add(extServerName, serverName(dns("evil.example"))) }, egress.CodeHelloInvalid,
		},
		"the same server_name extension twice": {
			func(p *parts) { p.add(extServerName, serverName(dns(host))) }, egress.CodeHelloInvalid,
		},
		"a name of another type before it": {
			func(p *parts) { p.set(extServerName, serverName(sniName{1, "evil.example"}, dns(host))) }, egress.CodeHelloInvalid,
		},
		"a name of another type after it": {
			func(p *parts) { p.set(extServerName, serverName(dns(host), sniName{1, "evil.example"})) }, egress.CodeHelloInvalid,
		},
		"a name of another type alone": {
			func(p *parts) { p.set(extServerName, serverName(sniName{1, host})) }, egress.CodeHelloInvalid,
		},
		"an empty name":            {name(""), egress.CodeHelloInvalid},
		"an empty list of names":   {body(0, 0), egress.CodeHelloInvalid},
		"an empty server_name":     {body(), egress.CodeHelloInvalid},
		"a list longer than it is": {body(0, 9, 0, 0, 1, 'a'), egress.CodeHelloInvalid},
		"a name longer than it is": {body(0, 4, 0, 0, 9, 'a'), egress.CodeHelloInvalid},
		"a byte after the list": {
			func(p *parts) { p.set(extServerName, append(serverName(dns(host)), 0)) }, egress.CodeHelloInvalid,
		},
		"any extension twice": {
			func(p *parts) { p.add(0xfafa, nil); p.add(0xfafa, nil) }, egress.CodeHelloInvalid,
		},
		"a byte after the extensions": {func(p *parts) { p.after = []byte{0} }, egress.CodeHelloInvalid},
		"half of a ClientHello":       {func(p *parts) { p.exts, p.head = nil, p.head[:40] }, egress.CodeHelloInvalid},
	} {
		t.Run(what, func(t *testing.T) {
			hello := again(t, c.change).record()
			sent, err := openAll(t, hello)
			if wantRefusal(t, err, c.code); c.code == "" && !bytes.Equal(sent, hello) {
				t.Error("the ClientHello did not go out as it came")
			}
		})
	}
}

// An extension that hides the name ends the tunnel whatever the name in the clear is: the real
// thing, an empty one as Chromium sends it (GREASE), and the draft before it.
func TestOpenRefusesAHiddenName(t *testing.T) {
	hello := func(change func(*parts)) []byte { return again(t, change).record() }
	for what, stream := range map[string][]byte{
		"ECH of crypto/tls": clientHelloOf(t, &tls.Config{ServerName: "hidden.example", EncryptedClientHelloConfigList: echConfigList(t, host)}),
		"GREASE":            hello(func(p *parts) { p.add(extECH, bytes.Repeat([]byte{0x5a}, 186)) }),
		"an empty ECH":      hello(func(p *parts) { p.add(extECH, nil) }),
		"ECH before the name": hello(func(p *parts) {
			p.exts = append([]extension{{extECH, []byte{1}}}, p.exts...)
		}),
		"ESNI": hello(func(p *parts) { p.add(extESNI, bytes.Repeat([]byte{1}, 40)) }),
		"ESNI in place of a name": hello(func(p *parts) {
			p.drop(extServerName)
			p.add(extESNI, []byte{1})
		}),
		"ECH with the provider's name in the clear": hello(func(p *parts) {
			p.set(extServerName, serverName(dns("cdn-ech.example")))
			p.add(extECH, []byte{0})
		}),
	} {
		t.Run(what, func(t *testing.T) {
			_, err := openAll(t, stream)
			wantRefusal(t, err, egress.CodeECH)
		})
	}
}

// echConfigList is what crypto/tls hides a name with behind publicName.
func echConfigList(t *testing.T, publicName string) []byte {
	t.Helper()
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var b cryptobyte.Builder
	b.AddUint16LengthPrefixed(func(b *cryptobyte.Builder) {
		b.AddUint16(extECH)
		b.AddUint16LengthPrefixed(func(b *cryptobyte.Builder) {
			b.AddUint8(1)       // the config's id
			b.AddUint16(0x0020) // the key is of X25519
			b.AddUint16LengthPrefixed(func(b *cryptobyte.Builder) { b.AddBytes(key.PublicKey().Bytes()) })
			b.AddUint16LengthPrefixed(func(b *cryptobyte.Builder) {
				b.AddUint16(1) // HKDF-SHA256
				b.AddUint16(1) // AES-128-GCM
			})
			b.AddUint8(32) // the length names are padded to
			b.AddUint8LengthPrefixed(func(b *cryptobyte.Builder) { b.AddBytes([]byte(publicName)) })
			b.AddUint16(0) // no extensions
		})
	})
	return b.BytesOrPanic()
}

// A ClientHello may come in any records and in any pieces of them; only its bytes count.
func TestOpenJoinsRecords(t *testing.T) {
	message := clientHelloOf(t, &tls.Config{ServerName: host})[headerLen:]
	other := clientHelloOf(t, &tls.Config{ServerName: "evil.example"})[headerLen:]
	for _, size := range []int{1, 2, 3, 4, 5, 64, 511, len(message) - 1, len(message)} {
		stream := records(message, size)
		sent, err := openAll(t, stream)
		if wantRefusal(t, err, ""); !bytes.Equal(sent, stream) {
			t.Errorf("records of %d: the ClientHello did not go out as it came", size)
		}
		_, err = openAll(t, records(other, size))
		wantRefusal(t, err, egress.CodeSNIMismatch)
	}
	stream := records(message, 100)
	up, _, err := Open(source{iotest.OneByteReader(bytes.NewReader(stream))}, silent{t}, host)
	if wantRefusal(t, err, ""); err == nil {
		if sent, err := io.ReadAll(up); err != nil || !bytes.Equal(sent, stream) {
			t.Errorf("a byte at a time: %d bytes went out (%v), want %d", len(sent), err, len(stream))
		}
	}
}

// The bytes the proxy read along with the CONNECT are the first of the tunnel.
func TestOpenInTheSegmentOfTheConnect(t *testing.T) {
	hello := clientHelloOf(t, &tls.Config{ServerName: host})
	early := record(applicationData, []byte("early data"))
	segment := append([]byte("CONNECT "+host+":443 HTTP/1.1\r\nHost: "+host+":443\r\n\r\n"), append(bytes.Clone(hello), early...)...)
	r := bufio.NewReader(bytes.NewReader(segment))
	if _, err := http.ReadRequest(r); err != nil {
		t.Fatal(err)
	}
	up, down, err := Open(source{r}, bytes.NewReader(answerOf(otherRandom, contentMax)), host)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(io.Discard, down); err != nil {
		t.Fatal(err)
	}
	if sent, err := io.ReadAll(up); err != nil || !bytes.Equal(sent, append(hello, early...)) {
		t.Errorf("%d bytes went out (%v)", len(sent), err)
	}
}

// What is no TLS is told by its first bytes, before the client has to wait out the time limit.
func TestOpenRefusesWhatIsNoTLS(t *testing.T) {
	hello := clientHelloOf(t, &tls.Config{ServerName: host})
	bare := takeApart(t, hello)
	named := bare.exts
	bare.exts = nil
	other := func(at int, b byte) []byte {
		changed := bytes.Clone(hello)
		changed[at] = b
		return changed
	}
	for what, c := range map[string]struct {
		first []byte
		code  egress.Code
	}{
		"plain HTTP":             {[]byte("GET / HTTP/1.1\r\nHost: " + host + "\r\n\r\n"), egress.CodeNotTLS},
		"HTTP/2 in the clear":    {[]byte("PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n"), egress.CodeNotTLS},
		"SMTP before STARTTLS":   {[]byte("EHLO addon\r\n"), egress.CodeNotTLS},
		"SSH":                    {[]byte("SSH-2.0-Go\r\n"), egress.CodeNotTLS},
		"one letter":             {[]byte("G"), egress.CodeNotTLS},
		"SSLv2":                  {[]byte{0x80, 0x2e, 0x01, 0x03, 0x01, 0x00, 0x15, 0x00, 0x00, 0x00, 0x10}, egress.CodeNotTLS},
		"an alert first":         {append(record(alert, []byte{1, 0}), hello...), egress.CodeNotTLS},
		"a change of ciphers":    {append(record(changeCipherSpec, []byte{1}), hello...), egress.CodeNotTLS},
		"application data":       {other(0, applicationData), egress.CodeNotTLS},
		"a version that is none": {other(1, 2), egress.CodeNotTLS},
		"SSH after a 22":         {[]byte("\x16SH-2.0-Go\r\n"), egress.CodeNotTLS},
		// TLS so far, and no ClientHello.
		"another message":     {other(headerLen, 2), egress.CodeHelloInvalid},
		"an empty record":     {append(record(handshake, nil), hello...), egress.CodeHelloInvalid},
		"a record of 64 KiB":  {[]byte{handshake, 3, 1, 0xff, 0xff}, egress.CodeHelloTooLarge},
		"a message of 16 MiB": {record(handshake, []byte{clientHello, 0xff, 0xff, 0xff, 3, 3}), egress.CodeHelloTooLarge},
		"a second one behind it": {
			record(handshake, append(bytes.Clone(hello[headerLen:]), hello[headerLen:]...)), egress.CodeHelloInvalid,
		},
		"a byte behind it": {record(handshake, append(bytes.Clone(hello[headerLen:]), 0)), egress.CodeHelloInvalid},
		// Its length ends before them, so a server that reads by it sees no name.
		"extensions behind its end": {
			record(handshake, append(bare.message(), (&parts{exts: named}).message()[messageHeader:]...)), egress.CodeHelloInvalid,
		},
	} {
		t.Run(what, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				client, far := net.Pipe()
				defer client.Close()
				defer far.Close()
				go func() { _, _ = far.Write(c.first) }() // and then it waits for an answer
				start := time.Now()
				_, _, err := Open(client, silent{t}, host)
				wantRefusal(t, err, c.code)
				if waited := time.Since(start); waited > 0 {
					t.Errorf("refused after %v, want at once", waited)
				}
			})
		})
	}
}

// Another record between the parts of a ClientHello is none of its own.
func TestOpenRefusesRecordsMixedIn(t *testing.T) {
	message := clientHelloOf(t, &tls.Config{ServerName: host})[headerLen:]
	for what, between := range map[string][]byte{
		"a warning":          record(alert, []byte{1, 90}),
		"a change of cipher": record(changeCipherSpec, []byte{1}),
		"application data":   record(applicationData, []byte{1}),
		"an empty record":    record(handshake, nil),
		"plain text":         []byte("GET / HTTP/1.1\r\n\r\n"),
	} {
		_, err := openAll(t, join(record(handshake, message[:100]), between, record(handshake, message[100:])))
		if wantRefusal(t, err, egress.CodeHelloInvalid); t.Failed() {
			t.Fatal(what)
		}
	}
	// Nor is a part of it that comes as something else.
	_, err := openAll(t, join(record(handshake, message[:100]), record(applicationData, message[100:200]), record(handshake, message[200:])))
	wantRefusal(t, err, egress.CodeHelloInvalid)
}

// The limit is on the ClientHello as it comes, the headers of its records included.
func TestOpenLimitsTheSize(t *testing.T) {
	const padding = 21
	padded := func(size int) *parts {
		p := again(t, func(p *parts) { p.add(padding, nil) })
		p.set(padding, make([]byte, size-len(p.record())))
		return p
	}
	largest := padded(egress.HelloMaxBytes)
	if n := len(largest.record()); n != egress.HelloMaxBytes {
		t.Fatalf("a ClientHello of %d bytes", n)
	}
	_, err := openAll(t, largest.record())
	wantRefusal(t, err, "")
	_, err = openAll(t, records(largest.message(), 8000)) // two headers more
	wantRefusal(t, err, egress.CodeHelloTooLarge)
	_, err = openAll(t, padded(egress.HelloMaxBytes+1).record())
	wantRefusal(t, err, egress.CodeHelloTooLarge)
	_, err = openAll(t, records(padded(4000).message(), 1))
	wantRefusal(t, err, egress.CodeHelloTooLarge)
}

// The whole ClientHello has its time from the 200 on, however many bytes of it came.
func TestOpenLimitsTheTime(t *testing.T) {
	hello := clientHelloOf(t, &tls.Config{ServerName: host})
	for what, came := range map[string][]byte{
		"silence": nil, "a drop a second": hello[:20], "half of it": hello[:len(hello)/2],
	} {
		t.Run(what, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				client, far := net.Pipe()
				var sender sync.WaitGroup
				sender.Go(func() {
					for i := range came {
						if what == "a drop a second" {
							time.Sleep(time.Second)
						}
						if _, err := far.Write(came[i : i+1]); err != nil {
							return
						}
					}
				})
				start := time.Now()
				_, _, err := Open(client, silent{t}, host)
				wantRefusal(t, err, egress.CodeHelloTimeout)
				if waited := time.Since(start); waited != egress.HelloTimeout || !errors.Is(err, os.ErrDeadlineExceeded) {
					t.Errorf("%v after %v, want a timeout after %v", err, waited, egress.HelloTimeout)
				}
				client.Close()
				far.Close()
				sender.Wait()
			})
		})
	}
}

// The limit is the ClientHello's: the tunnel after it may be silent for longer.
func TestOpenLeavesNoDeadline(t *testing.T) {
	hello := clientHelloOf(t, &tls.Config{ServerName: host})
	synctest.Test(t, func(t *testing.T) {
		client, far := net.Pipe()
		go func() {
			_, _ = far.Write(hello)
			time.Sleep(2 * egress.HelloTimeout)
			_, _ = far.Write(record(applicationData, []byte("late")))
			far.Close()
		}()
		up, down, err := Open(client, bytes.NewReader(answerOf(otherRandom, contentMax)), host)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(io.Discard, down); err != nil {
			t.Fatal(err)
		}
		if sent, err := io.ReadAll(up); err != nil || !strings.HasSuffix(string(sent), "late") {
			t.Errorf("%d bytes (%v), want what came after the time limit too", len(sent), err)
		}
	})
}

// A client that hangs up before its ClientHello is whole sent none, and what broke the
// connection stays to be read.
func TestOpenWithoutTheRest(t *testing.T) {
	hello := clientHelloOf(t, &tls.Config{ServerName: host})
	for _, n := range []int{1, 4, 5, 6, 40, len(hello) - 1} {
		_, err := openAll(t, hello[:n])
		if wantRefusal(t, err, egress.CodeHelloInvalid); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("%d bytes: %v, want io.ErrUnexpectedEOF in it", n, err)
		}
	}
	if _, err := openAll(t, nil); !errors.Is(err, io.EOF) {
		t.Errorf("not a word: %v, want io.EOF in it", err)
	} else {
		wantRefusal(t, err, egress.CodeHelloInvalid)
	}
	broken := errors.New("connection reset by peer")
	_, _, err := Open(source{io.MultiReader(bytes.NewReader(hello[:50]), iotest.ErrReader(broken))}, silent{t}, host)
	if wantRefusal(t, err, egress.CodeHelloInvalid); !errors.Is(err, broken) {
		t.Errorf("%v, want %v in it", err, broken)
	}
	closed, far := net.Pipe()
	defer far.Close()
	closed.Close()
	if _, _, err := Open(closed, silent{t}, host); err == nil {
		t.Error("a closed connection opened")
	}
}

// A host that is not normalized is the proxy's mistake and matches nothing.
func TestOpenTakesANormalizedHost(t *testing.T) {
	hello := clientHelloOf(t, &tls.Config{ServerName: host})
	for _, h := range []string{"API.acme.dev", host + ".", "", "*.acme.dev"} {
		_, _, err := Open(source{bytes.NewReader(hello)}, silent{t}, h)
		wantRefusal(t, err, egress.CodeSNIMismatch)
	}
}
