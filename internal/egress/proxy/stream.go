package proxy

import (
	"errors"
	"net"
	"os"
	"slices"
	"time"
)

// stream is the client's connection from the first byte behind its request on.
type stream struct {
	net.Conn
	ahead []byte // what came before anybody asked for it
}

func (s *stream) Read(b []byte) (int, error) {
	if len(s.ahead) == 0 {
		return s.Conn.Read(b)
	}
	n := copy(b, s.ahead)
	if s.ahead = s.ahead[n:]; len(s.ahead) == 0 {
		s.ahead = nil // the tunnel may live for long
	}
	return n, nil
}

// watch looks at the client while nobody reads it, and calls gone when it hangs up. Whoever sends
// something instead, the beginning of its ClientHello, is there: that is kept, and no more is
// read. stop ends the watch, and the stream is the caller's again; it has no time left to read
// until it is given some.
func (s *stream) watch(gone func(error)) (stop func()) {
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		buf := make([]byte, watchAhead)
		n, err := s.Conn.Read(buf)
		s.ahead = slices.Concat(s.ahead, buf[:n])
		if err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
			gone(err)
		}
	}()
	return func() {
		if err := s.SetReadDeadline(time.Now()); err != nil {
			gone(err) // the connection is closed, and the read ends with it
		}
		<-ended
	}
}

// watchAhead is how much of a client that does not wait for its answer is taken meanwhile.
const watchAhead = 4 << 10
