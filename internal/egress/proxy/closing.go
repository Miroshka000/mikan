package proxy

import (
	"context"
	"net"
	"slices"
	"time"

	"mikan/internal/pace"
)

// A connection that is closed is the kernel's until the other side has taken what was written to it, and
// a host may take minutes over that, or for ever. Its buffers are the container's memory for as long, and
// nobody counts them: so the proxy closes nothing with bytes in it that are not sent. A tunnel that is
// broken off drops them, and one that came to its end keeps its place at the gate until they are gone.
const (
	// sendOffTime is how long the last bytes of a tunnel have to get to where they go.
	sendOffTime = 10 * time.Second
	// sendOffEvery is how often the kernel is asked whether they did.
	sendOffEvery = 100 * time.Millisecond
)

// lingerer is a connection that can be told what to do with unsent bytes when it is closed, as those of
// TCP can.
type lingerer interface{ SetLinger(sec int) error }

// reset ends conn at once: the other side sees it broken off, and what the kernel had to send is dropped.
func reset(conn net.Conn) {
	if c, ok := conn.(lingerer); ok {
		_ = c.SetLinger(0) // it fails on a closed connection alone
	}
	conn.Close()
}

// release closes a connection nobody writes to any more, and resets it over bytes that are not sent.
func release(conn net.Conn) {
	if unsent(conn) {
		reset(conn)
		return
	}
	conn.Close()
}

// sendOff waits until the kernel has sent all that was written to conns, for s.sendOffTime at most and no
// longer than ctx.
func (s *Server) sendOff(ctx context.Context, conns ...net.Conn) {
	for end := time.Now().Add(s.sendOffTime); slices.ContainsFunc(conns, unsent) && time.Now().Before(end); {
		if !pace.Sleep(ctx, sendOffEvery) {
			return
		}
	}
}
