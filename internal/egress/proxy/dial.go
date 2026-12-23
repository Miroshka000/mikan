package proxy

import (
	"context"
	"errors"
	"net"
	"time"

	"mikan/internal/egress"
	"mikan/internal/panel/safefetch"
)

// reach connects t to its host, for as long as the client is there. Only here is the name asked
// for in DNS, and each address it leads to is judged as it is dialled (egress.Names).
func (s *Server) reach(ctx context.Context, t *tunnel, in *stream) (net.Conn, egress.Code) {
	defer in.watch(t.cut)()
	host, err := s.names.Dial(ctx, t.iid, t.to, t.port, egress.AddrPolicy(s.policy.Load(), s.local))
	if err != nil {
		code := dialCode(err)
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
func dialCode(err error) egress.Code {
	if errors.Is(err, egress.ErrAddress) {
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
