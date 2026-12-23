package proxy

import (
	"bufio"
	"context"
	"crypto/tls"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"mikan/internal/dnstest"
	"mikan/internal/egress"
)

// deafWindow is the buffer of a host that does not read: little gets past it.
const deafWindow = 4 << 10

// listenDeaf is a listener whose connections take little that nobody reads.
func listenDeaf(t *testing.T) net.Listener {
	t.Helper()
	lc := net.ListenConfig{Control: func(_, _ string, raw syscall.RawConn) error {
		var set error
		err := raw.Control(func(fd uintptr) {
			set = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_RCVBUF, deafWindow)
		})
		if err != nil {
			return err
		}
		return set
	}}
	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	return ln
}

// A host that takes nothing gets the kernel to keep nothing for it once its tunnel is over, however that
// ended: what is closed with bytes in it would hold them for as long as the host likes, counted by
// nobody, and there would be twenty more of them every second.
func TestNothingIsLeftOfATunnel(t *testing.T) {
	for _, c := range []struct {
		name string
		// addon and host are what the two do once the handshake is over; the host reads nothing.
		addon func(t *testing.T, tunnel *tls.Conn, conn *net.TCPConn)
		host  func(tunnel *tls.Conn, conn *net.TCPConn) error
		waits bool // the tunnel keeps its place while its last bytes have not arrived
	}{
		{"the addon breaks it off", func(t *testing.T, tunnel *tls.Conn, conn *net.TCPConn) {
			for err := error(nil); err == nil; { // until the way is full
				_ = conn.SetWriteDeadline(time.Now().Add(300 * time.Millisecond))
				_, err = tunnel.Write(make([]byte, chunk))
			}
			_ = conn.SetLinger(0)
			conn.Close()
		}, func(tunnel *tls.Conn, _ *net.TCPConn) error {
			_, err := io.WriteString(tunnel, "are you there?")
			return err
		}, false},
		{"both come to their end", func(t *testing.T, tunnel *tls.Conn, conn *net.TCPConn) {
			if _, err := tunnel.Write(make([]byte, 3*deafWindow)); err != nil {
				t.Error(err)
			}
			if err := conn.CloseWrite(); err != nil {
				t.Error(err)
			}
			if _, err := io.Copy(io.Discard, conn); err != nil {
				t.Error(err)
			}
		}, func(_ *tls.Conn, conn *net.TCPConn) error { return conn.CloseWrite() }, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			ln, cert := listenDeaf(t), identity(t)
			said, over := make(chan struct{}), make(chan struct{})
			defer close(over)
			go func() {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				defer conn.Close()
				far := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{cert}})
				if err := far.Handshake(); err != nil {
					t.Error(err)
				}
				<-said
				if err := c.host(far, conn.(*net.TCPConn)); err != nil {
					t.Error(err)
				}
				<-over
			}()
			port := portOf(t, ln.Addr().String())
			dnstest.Resolve(t, map[string]string{"api.acme.dev": "127.0.0.1"})
			s, proxy, _ := serverOnSockets(t, egress.Rule{Host: "api.acme.dev", Ports: []int{port}})
			conn := dialProxy(t, proxy)
			if _, err := io.WriteString(conn, "CONNECT api.acme.dev:"+strconv.Itoa(port)+" HTTP/1.1\r\n\r\n"); err != nil {
				t.Fatal(err)
			}
			if _, err := io.ReadFull(conn, make([]byte, len(established))); err != nil {
				t.Fatal(err)
			}
			tunnel := tls.Client(conn, &tls.Config{ServerName: "api.acme.dev", InsecureSkipVerify: true})
			if err := tunnel.Handshake(); err != nil {
				t.Fatal(err)
			}
			if c.waits {
				close(said) // the addon waits for the host's end
				c.addon(t, tunnel, conn)
				time.Sleep(sendOffEvery)
				if s.places() != 1 {
					t.Error("the tunnel has given its place away with bytes to send")
				}
			} else {
				c.addon(t, tunnel, conn)
				close(said)
			}
			for deadline := time.Now().Add(10 * time.Second); s.places() != 0; time.Sleep(10 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("the tunnel does not end")
				}
			}
			if left := connectionsTo(t, port); len(left) > 0 {
				t.Errorf("the kernel still has %q", left)
			}
		})
	}
}

// places is how many connections are at the gate.
func (s *Server) places() int {
	s.gate.mu.Lock()
	defer s.gate.mu.Unlock()
	return s.gate.total
}

// connectionsTo are the lines of /proc/net/tcp of what is connected to a port of this machine, those in
// TIME_WAIT aside: they hold no buffers.
func connectionsTo(t *testing.T, port int) []string {
	t.Helper()
	const remote, state, timeWait = 2, 3, "06"
	f, err := os.Open("/proc/net/tcp")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []string
	for lines := bufio.NewScanner(f); lines.Scan(); {
		fields := strings.Fields(lines.Text())
		_, at, _ := strings.Cut(fields[remote], ":")
		if n, err := strconv.ParseInt(at, 16, 32); err == nil && int(n) == port && fields[state] != timeWait {
			out = append(out, lines.Text())
		}
	}
	return out
}

// A tunnel does not wait for the bytes of a side that has reset its connection: the kernel goes on telling
// of them, and will never send them.
func TestUnsent(t *testing.T) {
	ln := listenDeaf(t)
	near, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer near.Close()
	far, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer far.Close()
	if unsent(near) {
		t.Error("nothing was written")
	}
	if _, err := near.Write(make([]byte, 4*deafWindow)); err != nil {
		t.Fatal(err)
	}
	if !unsent(near) {
		t.Error("nobody reads, and all was sent")
	}
	reset(far)
	if _, err := near.Read(make([]byte, 1)); err == nil {
		t.Error("the connection is not reset")
	}
	if unsent(near) {
		t.Error("a connection that was reset has something to send")
	}
}
