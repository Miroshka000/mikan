package proxy

import (
	"crypto/tls"
	"io"
	"net"
	"net/http/httptest"
	"net/netip"
	"os"
	"strconv"
	"syscall"
	"testing"

	"mikan/internal/dnstest"
	"mikan/internal/egress"
)

// Both connections of a tunnel have buffers of a fixed size, by the kernel's own word: how much it holds
// for one nobody bounded depends on how fast its client read before it stopped, and is little at times.
func TestBuffersOfATunnel(t *testing.T) {
	host := httptest.NewTLSServer(nil)
	defer host.Close()
	port := portOf(t, host.Listener.Addr().String())
	dnstest.Resolve(t, map[string]string{"api.acme.dev": "127.0.0.1"})
	proxy, _, _ := startOnSockets(t, egress.Rule{Host: "api.acme.dev", Ports: []int{port}})
	conn := dialProxy(t, proxy)
	if _, err := io.WriteString(conn, "CONNECT api.acme.dev:"+strconv.Itoa(port)+" HTTP/1.1\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(conn, make([]byte, len(established))); err != nil {
		t.Fatal(err)
	}
	if err := tls.Client(conn, &tls.Config{ServerName: "api.acme.dev", InsecureSkipVerify: true}).Handshake(); err != nil {
		t.Fatal(err)
	}
	for _, end := range []struct {
		name        string
		peer        net.Addr
		read, write int
	}{
		{"the client", conn.LocalAddr(), clientBuffer, clientBuffer},
		{"the host", host.Listener.Addr(), hostReadBuffer, hostWriteBuffer},
	} {
		fd := socketTo(t, end.peer)
		for option, asked := range map[int]int{syscall.SO_RCVBUF: end.read, syscall.SO_SNDBUF: end.write} {
			// The kernel takes twice of what it is asked for, and tells that.
			if has, err := syscall.GetsockoptInt(fd, syscall.SOL_SOCKET, option); err != nil || has != 2*asked {
				t.Errorf("the connection to %s: option %d is %d (%v), want %d", end.name, option, has, err, 2*asked)
			}
		}
	}
}

// socketTo is the descriptor of this process's connection to peer. The proxy's are asked for this way as
// what it keeps of them is its own.
func socketTo(t *testing.T, peer net.Addr) int {
	t.Helper()
	want := netip.MustParseAddrPort(peer.String())
	open, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range open {
		fd, err := strconv.Atoi(f.Name())
		if err != nil {
			t.Fatal(err)
		}
		if at, err := syscall.Getpeername(fd); err == nil && addrPort(at) == want {
			return fd
		}
	}
	t.Fatalf("nothing is connected to %s", peer)
	return 0
}

// addrPort is a TCP address of the kernel's; the zero AddrPort for one of another kind.
func addrPort(at syscall.Sockaddr) netip.AddrPort {
	switch at := at.(type) {
	case *syscall.SockaddrInet4:
		return netip.AddrPortFrom(netip.AddrFrom4(at.Addr), uint16(at.Port))
	case *syscall.SockaddrInet6:
		return netip.AddrPortFrom(netip.AddrFrom16(at.Addr).Unmap(), uint16(at.Port))
	}
	return netip.AddrPort{}
}
