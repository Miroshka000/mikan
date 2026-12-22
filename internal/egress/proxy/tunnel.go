package proxy

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync/atomic"
	"time"

	"mikan/internal/egress"
	"mikan/internal/egress/hello"
	"mikan/internal/pace"
)

// chunk is how much of a tunnel is on its way through the proxy at once, each way. By as much
// may each way of a tunnel that is open pass the end of the budget: it comes in, and stops here.
const chunk = 16 << 10

// tunnel is a request for a host from the moment it is judged to its end.
type tunnel struct {
	addr netip.Addr // where it comes from
	iid  string     // whose it is; "" is nobody's
	to   egress.Verdict
	port int
	cut  context.CancelCauseFunc // closes both its connections

	// open: its ClientHello passed. serve alone looks at it.
	open     bool
	began    time.Time
	heard    atomic.Int64 // when the last byte came, as a Duration from began on: no step of the clock changes it
	up, down atomic.Int64 // the bytes the journal does not have yet

	// Guarded by Server.mu.
	remote  netip.Addr // the address of the host; the zero Addr until it is connected
	counted bool       // the journal has it among those that went through
}

// silent is how long nobody has said a word in t.
func (t *tunnel) silent(now time.Time) time.Duration {
	return now.Sub(t.began) - time.Duration(t.heard.Load())
}

// cutOff is why the proxy itself ends a tunnel: the rule that it breaks by now.
type cutOff egress.Code

func (c cutOff) Error() string { return "proxy: cut off: " + string(c) }

// carry is the tunnel itself. The ClientHello is judged before a byte goes either way; then both
// ways run until each has come to its end, or one of them breaks. The code is why the proxy did
// not go along with the handshake; CodeOK: it did.
func (s *Server) carry(ctx context.Context, c *client, ahead []byte, t *tunnel, host net.Conn) egress.Code {
	if _, err := io.WriteString(c.conn, established); err != nil {
		return egress.CodeOK // nobody is there any more
	}
	up, down, err := hello.Open(&stream{Conn: c.conn, ahead: ahead}, host, t.to.Host)
	if err != nil {
		return helloCode(err)
	}
	t.open = true
	ended := make(chan error, 2)
	go func() { ended <- s.pump(ctx, t, way{&t.up, c.peer.up}, host, up) }()
	go func() { ended <- s.pump(ctx, t, way{&t.down, c.peer.down}, c.conn, down) }()
	code := egress.CodeOK
	for range cap(ended) {
		err := <-ended
		if err == nil {
			continue
		}
		t.cut(err) // the other way ends with this one
		if code == egress.CodeOK {
			code = helloCode(err)
		}
	}
	return code
}

// helloCode is why package hello ended a tunnel; CodeOK for an end that broke no rule: one of the
// connections broke, or the client hung up before it had said a word.
func helloCode(err error) egress.Code {
	refusal, refused := errors.AsType[*hello.Refusal](err)
	if !refused || errors.Is(err, io.EOF) {
		return egress.CodeOK
	}
	return refusal.Code
}

// stream is the client's connection from the first byte behind its request on.
type stream struct {
	net.Conn
	ahead []byte // came along with the request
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

// way is one direction of a tunnel: where its bytes are counted, and the rate it shares with the
// other tunnels of the installation.
type way struct {
	bytes *atomic.Int64
	rate  *egress.Bucket
}

// pump carries one way of t, from src to dst, until src ends; the end goes on to dst, and what
// comes the other way still does.
func (s *Server) pump(ctx context.Context, t *tunnel, w way, dst net.Conn, src io.Reader) error {
	buf := make([]byte, chunk)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			if err := s.spend(ctx, t, w, n); err != nil {
				return err
			}
			if _, err := dst.Write(buf[:n]); err != nil {
				return err
			}
		}
		if errors.Is(err, io.EOF) {
			return endWrites(dst)
		}
		if err != nil {
			return err
		}
	}
}

// endWrites tells conn's other side that nothing more comes.
func endWrites(conn net.Conn) error {
	if half, ok := conn.(halfCloser); ok {
		return half.CloseWrite()
	}
	return conn.Close()
}

// spend counts n bytes of t that have come, and holds them back for as long as the rate of its
// installation asks. When they are the last of its budget, all its tunnels end, and these bytes go
// no further.
func (s *Server) spend(ctx context.Context, t *tunnel, w way, n int) error {
	now := time.Now()
	t.heard.Store(int64(now.Sub(t.began)))
	w.bytes.Add(int64(n))
	used := s.meter.Add(t.iid, int64(n), now)
	if in, known := s.policy.Load().Source(t.addr); known && in.Budget.Left(used, now) == 0 {
		s.cutAll(t.iid, egress.CodeBudget)
	}
	if wait := w.rate.Take(n, now); wait > 0 {
		pace.Sleep(ctx, wait)
	}
	return context.Cause(ctx)
}

// row is t in the journal.
func (t *tunnel) row(result egress.Code) egress.Row {
	return egress.Row{IID: t.iid, Host: t.to.Host, Mask: t.to.Mask, Port: t.port, Result: result}
}
