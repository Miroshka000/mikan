package proxy

import (
	"net"
	"syscall"

	"golang.org/x/sys/unix"
)

// tcpClosed is TCP_CLOSE of the kernel's tcp_states.h.
const tcpClosed = 7

// unsent says that the other side of conn has not taken all that was written to it, the end of the
// writes included. A connection that is closed or that the other side has reset sends nothing any more,
// though the kernel still tells what it had to; a pipe of the tests never has anything.
func unsent(conn net.Conn) bool {
	c, ok := conn.(syscall.Conn)
	if !ok {
		return false
	}
	raw, err := c.SyscallConn()
	if err != nil {
		return false
	}
	var left bool
	err = raw.Control(func(fd uintptr) {
		info, err := unix.GetsockoptTCPInfo(int(fd), unix.IPPROTO_TCP, unix.TCP_INFO)
		left = err == nil && info.State != tcpClosed && (info.Unacked > 0 || info.Notsent_bytes > 0)
	})
	return err == nil && left
}
