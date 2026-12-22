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

// watchAhead is how much of a client that does not wait for its answer is taken meanwhile.
const watchAhead = 4 << 10

// watch looks at the client while nobody reads it, and calls gone when it hangs up. One that sends
// something instead, the beginning of its ClientHello, is there: that is kept, and no more of it
// is read. stop ends the watch, and the stream is the caller's again. It has no time left to read
// then: whoever reads on gives it some first.
func (s *stream) watch(gone func(error)) (stop func()) {
	_ = s.SetReadDeadline(time.Time{}) // the request's is over; on a closed connection the read fails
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
		_ = s.SetReadDeadline(time.Now()) // on a closed connection the read has ended already
		<-ended
	}
}
