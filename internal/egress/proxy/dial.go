package proxy

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"sync/atomic"
	"time"

	"mikan/internal/egress"
	"mikan/internal/panel/safefetch"
)

// reach connects t to its host, for as long as the client is there. Only here is the name asked
// for in DNS, and each address it leads to is judged as it is dialled.
func (s *Server) reach(ctx context.Context, t *tunnel, in *stream) (net.Conn, egress.Code) {
	defer in.watch(t.cut)()
	judge := egress.AddrPolicy(s.policy.Load(), s.local)
	var closed atomic.Bool // net dials the addresses of both families at once
	host, err := s.dial(ctx, func(a netip.Addr) error {
		err := judge(a)
		if err != nil {
			closed.Store(true)
		}
		return err
	}, net.JoinHostPort(t.to.Host+".", strconv.Itoa(t.port))) // the dot: no search domain of resolv.conf is tried
	if err != nil {
		code := dialCode(err, closed.Load())
		s.o.Log.Debug("egress: no way to a host", "iid", t.iid, "host", t.to.Host, "port", t.port, "code", string(code), "err", err)
		return nil, code
	}
	boundBuffers(host, hostReadBuffer, hostWriteBuffer)
	s.mu.Lock()
	t.remote = addrOf(host.RemoteAddr())
	s.mu.Unlock()
	// By the policy of now: the one the addresses were judged by may be gone.
	if code := s.judge(t, time.Now()); code != egress.CodeOK {
		host.Close()
		return nil, code
	}
	return host, egress.CodeOK
}

// dialCode is the contract's word for a connection that was not made. A name with a closed
// address among others that are down is closed, as it is to net/fetch.
func dialCode(err error, closed bool) egress.Code {
	if closed {
		return egress.CodeAddress
	}
	if _, ok := errors.AsType[*net.DNSError](err); ok {
		return egress.CodeDNS
	}
	if safefetch.Timeout(err) {
		return egress.CodeTimeout
	}
	return egress.CodeConnect
}
