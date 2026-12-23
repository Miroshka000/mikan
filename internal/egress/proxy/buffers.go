package proxy

import (
	"net"

	"mikan/internal/egress"
)

// The kernel's buffers of a connection, one each way. They are memory of the proxy's container that Go
// neither counts nor frees: left to itself the kernel lets them grow to megabytes, and tunnels nobody
// reads would fill them until it kills the proxy. The kernel takes twice of what is asked for here, so
// egress.TotalConns tunnels with all of them full hold tunnelMemory each, 160 MiB together, and the
// mem_limit of the container has room for that beside Go's own (addons_compose of the installer). No
// connection outlives its place among those tunnels with anything in its buffers (release).
//
// The way from a host is the widest: it has the longest round trip and carries the downloads.
const (
	clientBuffer    = 16 << 10
	hostReadBuffer  = 32 << 10
	hostWriteBuffer = 16 << 10
)

// tunnelMemory is the most the kernel holds for one tunnel.
const tunnelMemory = 2 * (2*clientBuffer + hostReadBuffer + hostWriteBuffer)

// allTunnelsMemory is what is left for the sockets of the container's 256 MiB beside Go's 96.
const allTunnelsMemory = 160 << 20

// The buffers have to fit: this does not compile when they do not.
const _ = uint(allTunnelsMemory - egress.TotalConns*tunnelMemory)

// buffered is a connection of the kernel's; the pipes of the tests have no buffers.
type buffered interface {
	SetReadBuffer(bytes int) error
	SetWriteBuffer(bytes int) error
}

// boundBuffers holds conn's buffers to read and write bytes, from its first ones on: what is set does
// not grow any more. It fails on a closed connection alone, which has none.
func boundBuffers(conn net.Conn, read, write int) {
	if c, ok := conn.(buffered); ok {
		_ = c.SetReadBuffer(read)
		_ = c.SetWriteBuffer(write)
	}
}
