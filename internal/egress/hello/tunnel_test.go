package hello

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"math/big"
	"net"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"mikan/internal/egress"
)

// relay runs a tunnel as the proxy does: Open, then both ways at once until one of them ends,
// and then both connections are closed. It gives the refusal, if there was one.
func relay(client, server net.Conn) error {
	defer client.Close()
	defer server.Close()
	up, down, err := Open(client, server, host)
	if err != nil {
		return err
	}
	ended := make(chan error, 2)
	go func() { _, err := io.Copy(server, up); ended <- err }()
	go func() { _, err := io.Copy(client, down); ended <- err }()
	first := <-ended
	client.Close()
	server.Close()
	for _, err := range []error{first, <-ended} {
		if refusal := (*Refusal)(nil); errors.As(err, &refusal) {
			return refusal
		}
	}
	return nil
}

// tap is a connection to the server that keeps what was sent over it.
type tap struct {
	net.Conn
	mu   sync.Mutex
	sent bytes.Buffer
}

func (c *tap) Write(b []byte) (int, error) {
	c.mu.Lock()
	c.sent.Write(b)
	c.mu.Unlock()
	return c.Conn.Write(b)
}

func (c *tap) bytes() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return bytes.Clone(c.sent.Bytes())
}

// identity is a server's certificate for host, and what a client needs to trust it.
func identity(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{host}, NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pool
}

// Both ends are crypto/tls's, and the tunnel between them changes nothing for either: the versions
// there are, with a second ClientHello and without.
func TestTunnelOfCryptoTLS(t *testing.T) {
	cert, pool := identity(t)
	for what, c := range map[string]struct {
		set   func(client, server *tls.Config)
		retry bool
	}{
		"TLS 1.3":              {func(_, _ *tls.Config) {}, false},
		"a client of TLS 1.2":  {func(client, _ *tls.Config) { client.MaxVersion = tls.VersionTLS12 }, false},
		"a server of TLS 1.2":  {func(_, server *tls.Config) { server.MaxVersion = tls.VersionTLS12 }, false},
		"a second ClientHello": {func(_, server *tls.Config) { server.CurvePreferences = []tls.CurveID{tls.CurveP256} }, true},
		"a second ClientHello of TLS 1.3 alone": {func(client, server *tls.Config) {
			client.MinVersion, client.NextProtos = tls.VersionTLS13, []string{"h2"}
			server.CurvePreferences, server.NextProtos = []tls.CurveID{tls.CurveP521}, []string{"h2"}
		}, true},
	} {
		t.Run(what, func(t *testing.T) {
			clientConfig := &tls.Config{ServerName: host, RootCAs: pool}
			serverConfig := &tls.Config{Certificates: []tls.Certificate{cert}}
			c.set(clientConfig, serverConfig)
			clientEnd, proxyClient := net.Pipe()
			proxyServer, serverEnd := net.Pipe()
			var both sync.WaitGroup
			both.Go(func() {
				if err := relay(proxyClient, proxyServer); err != nil {
					t.Errorf("the tunnel ended with %v", err)
				}
			})
			server := tls.Server(serverEnd, serverConfig)
			both.Go(func() { _, _ = io.Copy(server, server) })
			client := tls.Client(clientEnd, clientConfig)
			line := bytes.Repeat([]byte("over the tunnel and back "), 2000)
			both.Go(func() {
				if _, err := client.Write(line); err != nil {
					t.Errorf("client: %v", err)
				}
			})
			back := make([]byte, len(line))
			if _, err := io.ReadFull(client, back); err != nil || !bytes.Equal(back, line) {
				t.Errorf("the echo did not come back: %v", err)
			}
			if state := server.ConnectionState(); state.ServerName != host || state.HelloRetryRequest != c.retry {
				t.Errorf("the server was asked for %q, a second time %v; want %v", state.ServerName, state.HelloRetryRequest, c.retry)
			}
			clientEnd.Close()
			both.Wait()
			serverEnd.Close()
		})
	}
}

// forger is the client's connection with its second ClientHello changed on the way.
type forger struct {
	net.Conn
	hellos int
	change func([]byte) []byte
}

func (c *forger) Write(b []byte) (int, error) {
	if b[0] == handshake && b[headerLen] == clientHello {
		if c.hellos++; c.hellos == 2 {
			if _, err := c.Conn.Write(c.change(b)); err != nil {
				return 0, err
			}
			return len(b), nil
		}
	}
	return c.Conn.Write(b)
}

// A server that takes P-256 alone asks crypto/tls for a second ClientHello. When it asks for
// another name, or hides one, the server gets none of it.
func TestTheSecondClientHelloIsJudged(t *testing.T) {
	cert, pool := identity(t)
	for what, c := range map[string]struct {
		change func(*parts)
		code   egress.Code
	}{
		"another name": {evil, egress.CodeSNIMismatch},
		"no name":      {func(p *parts) { p.drop(extServerName) }, egress.CodeSNIMissing},
		"ECH":          {func(p *parts) { p.add(extECH, []byte{0}) }, egress.CodeECH},
	} {
		t.Run(what, func(t *testing.T) {
			clientEnd, proxyClient := net.Pipe()
			proxyServer, serverEnd := net.Pipe()
			toServer := &tap{Conn: proxyServer}
			ended := make(chan error, 1)
			go func() { ended <- relay(proxyClient, toServer) }()
			server := tls.Server(serverEnd, &tls.Config{Certificates: []tls.Certificate{cert}, CurvePreferences: []tls.CurveID{tls.CurveP256}})
			served := make(chan error, 1)
			go func() { served <- server.Handshake() }()

			var first, second []byte
			client := &forger{Conn: clientEnd, change: func(record []byte) []byte {
				first = toServer.bytes()
				p := takeApart(t, record)
				c.change(p)
				second = p.record()
				return second
			}}
			if err := tls.Client(client, &tls.Config{ServerName: host, RootCAs: pool}).Handshake(); err == nil {
				t.Error("the handshake went through")
			}
			wantRefusal(t, <-ended, c.code)
			if err := <-served; err == nil {
				t.Error("the server's handshake went through")
			}
			if second == nil {
				t.Fatal("the server asked for no second ClientHello")
			}
			// The change_cipher_spec before it may have gone out after the look at first.
			sent := bytes.TrimPrefix(toServer.bytes(), first)
			if ccs := record(changeCipherSpec, []byte{1}); len(sent) > len(ccs) {
				t.Errorf("%d bytes went to the server after its answer", len(sent))
			}
		})
	}
}

// Not a byte goes either way until the ClientHello is whole and passed, and what the client says
// behind it waits for the server's answer: the server may speak no TLS and take text for its own.
func TestNothingGoesBeforeTheVerdict(t *testing.T) {
	hello := clientHelloOf(t, &tls.Config{ServerName: host})
	early := join(record(changeCipherSpec, []byte{1}), record(applicationData, []byte("GET /early")))
	synctest.Test(t, func(t *testing.T) {
		clientEnd, serverEnd, toServer, ended := tunnelled()
		if _, err := clientEnd.Write(hello[:len(hello)-1]); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if sent := toServer.bytes(); len(sent) != 0 {
			t.Errorf("%d bytes went out before the verdict", len(sent))
		}
		go func() { _, _ = clientEnd.Write(join(hello[len(hello)-1:], early)) }()
		synctest.Wait()
		if sent := toServer.bytes(); !bytes.Equal(sent, hello) {
			t.Errorf("%d bytes went out before the server's answer, want the %d of the ClientHello", len(sent), len(hello))
		}
		go func() { _, _ = io.Copy(io.Discard, clientEnd) }()
		if _, err := serverEnd.Write(answerOf(otherRandom, contentMax)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if sent := toServer.bytes(); !bytes.Equal(sent, join(hello, early)) {
			t.Errorf("%d bytes went out after the answer, want %d", len(sent), len(hello)+len(early))
		}
		clientEnd.Close()
		wantRefusal(t, <-ended, "")
		serverEnd.Close()
	})
	// A ClientHello that is refused takes its early data with it.
	synctest.Test(t, func(t *testing.T) {
		clientEnd, serverEnd, toServer, ended := tunnelled()
		defer serverEnd.Close()
		defer clientEnd.Close()
		go func() { _, _ = clientEnd.Write(join(again(t, evil).record(), early)) }()
		if wantRefusal(t, <-ended, egress.CodeSNIMismatch); len(toServer.bytes()) != 0 {
			t.Error("the server got something of a refused ClientHello")
		}
	})
}

// tunnelled is a relay between two pipes whose server reads all it is sent.
func tunnelled() (clientEnd, serverEnd net.Conn, toServer *tap, ended <-chan error) {
	clientEnd, proxyClient := net.Pipe()
	proxyServer, serverEnd := net.Pipe()
	toServer = &tap{Conn: proxyServer}
	done := make(chan error, 1)
	go func() { done <- relay(proxyClient, toServer) }()
	go func() { _, _ = io.Copy(io.Discard, serverEnd) }()
	return clientEnd, serverEnd, toServer, done
}

// A server that speaks no TLS gets the ClientHello and nothing of the text behind it, whether it
// says something else, hangs up or keeps silent; and the tunnel does not wait for it for ever.
func TestTextForAServerWithoutTLS(t *testing.T) {
	hello := clientHelloOf(t, &tls.Config{ServerName: host})
	mail := record(applicationData, []byte("\r\nHELO x\r\nMAIL FROM:<a@acme.dev>\r\nRCPT TO:<b@example.com>\r\nDATA\r\nhi\r\n.\r\n"))
	for what, c := range map[string]struct {
		server func(net.Conn)
		code   egress.Code
	}{
		"a mail server":       {func(s net.Conn) { _, _ = s.Write([]byte("500 unknown command\r\n")) }, egress.CodeNotTLS},
		"one that hangs up":   {func(s net.Conn) { s.Close() }, ""},
		"one that is silent":  {func(net.Conn) {}, egress.CodeTimeout},
		"an alert and no end": {func(s net.Conn) { _, _ = s.Write(record(alert, []byte{1, 112})) }, egress.CodeTimeout},
	} {
		t.Run(what, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				clientEnd, serverEnd, toServer, ended := tunnelled()
				defer serverEnd.Close()
				defer clientEnd.Close()
				go func() { _, _ = clientEnd.Write(join(hello, mail, mail)) }()
				go func() { _, _ = io.Copy(io.Discard, clientEnd) }()
				synctest.Wait()
				c.server(serverEnd)
				select {
				case err := <-ended:
					wantRefusal(t, err, c.code)
				case <-time.After(time.Hour):
					t.Error("the tunnel is still open")
				}
				if sent := toServer.bytes(); !bytes.Equal(sent, hello) {
					t.Errorf("the server got %q behind the ClientHello", bytes.TrimPrefix(sent, hello))
				}
			})
		})
	}
}

// Where the server speaks first the client hears nothing of it: the one that waits for it runs
// into the time limit, and the one that sends a ClientHello learns that there is no TLS.
func TestAServerThatSpeaksFirst(t *testing.T) {
	hello := clientHelloOf(t, &tls.Config{ServerName: host})
	for what, c := range map[string]struct {
		first []byte
		code  egress.Code
	}{
		"the client waits":  {nil, egress.CodeHelloTimeout},
		"the client begins": {hello, egress.CodeNotTLS},
	} {
		t.Run(what, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				clientEnd, proxyClient := net.Pipe()
				proxyServer, serverEnd := net.Pipe()
				go func() { _, _ = serverEnd.Write([]byte("220 mx.acme.dev ESMTP\r\n")) }()
				go func() { _, _ = io.Copy(io.Discard, serverEnd) }()
				go func() { _, _ = clientEnd.Write(c.first) }()
				ended := make(chan error, 1)
				go func() { ended <- relay(proxyClient, proxyServer) }()
				if heard, _ := io.ReadAll(clientEnd); len(heard) != 0 {
					t.Errorf("the client heard %q", heard)
				}
				wantRefusal(t, <-ended, c.code)
				clientEnd.Close()
				serverEnd.Close()
			})
		})
	}
}
