package node

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/metacubex/mihomo/component/sniffer"

	"mikan/internal/nodeapi"
	"mikan/internal/pace"
)

// The SNI router: the node's TCP 443 shared by several inbounds (REALITY, VLESS and Trojan
// over TLS, AnyTLS), each listening on loopback with PROXY protocol. It reads the client's
// TLS ClientHello, picks the inbound by the name it asks for and hands the connection over
// with a PROXY v2 header carrying the client's address, so devices, limits and filters see
// the client and not 127.0.0.1. A name no route has goes to the default inbound (a REALITY
// one passes it to its target, as any stranger's). Several REALITY inbounds may share a name
// when the router tells them apart by key (SNIRouter.ByKey, sni_route.go): it reads the
// whole ClientHello and hands it to the inbound whose key made it.

const (
	// helloWait bounds the wait for the ClientHello; helloMax what is read of it (a
	// record is 16 KiB, a ClientHello with post-quantum keys fits).
	helloWait = 5 * time.Second
	helloMax  = 16<<10 + 5
)

// sniRouter is the running router; nil while the node has none.
type sniRouter struct {
	ln     net.Listener
	log    *slog.Logger
	mu     sync.RWMutex
	routes map[string]nameRoute // name (lowercase) → where it goes
	def    string               // backend for any other name; "": closed
	stub   map[string]bool      // names that get the front page instead ("": no name)
	front  *frontPage           // the node's front page; nil: none
	gate   helloGate            // how many connections wait for their ClientHello
	stop   context.CancelFunc   // cuts the accept loop's pause short (close)
	done   chan struct{}        // closed once the accept loop is out
}

// acceptPause is the wait before the next Accept after a failed one (out of descriptors,
// say): it doubles while they keep failing, so the loop takes no core meanwhile.
var acceptPause = pace.Backoff{Base: 5 * time.Millisecond, Max: time.Second}

// How many connections may wait for their ClientHello at once: all of them, and from one
// source (an IPv4 address, an IPv6 /64). A client's hello comes with its first packet, so
// only connections that say nothing pile up here; without a bound each would hold a
// goroutine and a descriptor for helloWait, and enough of them the whole of 443.
const (
	helloSlots  = 4096
	helloPerSrc = 64
)

// helloGate counts the connections waiting for a ClientHello. The zero value is ready.
type helloGate struct {
	mu    sync.Mutex
	total int
	by    map[netip.Addr]int
}

// enter takes a place for a connection from src and says whether there was one.
func (g *helloGate) enter(src netip.Addr) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.total >= helloSlots || g.by[src] >= helloPerSrc {
		return false
	}
	if g.by == nil {
		g.by = map[netip.Addr]int{}
	}
	g.total++
	g.by[src]++
	return true
}

// leave gives the place of a connection from src back.
func (g *helloGate) leave(src netip.Addr) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.total--
	if g.by[src]--; g.by[src] <= 0 {
		delete(g.by, src)
	}
}

// gateKey is the source a connection counts under: an IPv4 address itself, the /64 of an
// IPv6 one, as one subscriber holds the whole of it.
func gateKey(a netip.Addr) netip.Addr {
	a = a.Unmap()
	if a.Is4() {
		return a
	}
	p, err := a.Prefix(64)
	if err != nil {
		return a
	}
	return p.Addr()
}

// route is where a name goes.
func (r *sniRouter) route(name string) nameRoute {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if rt, ok := r.routes[sniName(name)]; ok {
		return rt
	}
	return nameRoute{to: r.def}
}

// stubbed says whether name gets the front page: a name of the stub's that no route has and
// the page's certificate is for (frontPage.serves). Any other name goes where the routes send
// it: to the default inbound or, with none, nowhere, the connection closed without a word of
// TLS. So a ClientHello with no name a panel from before still stubs goes on as a stranger's
// when the certificate names the node's domain. The page must be on.
func (r *sniRouter) stubbed(name string) bool {
	if !r.front.on() {
		return false
	}
	n := sniName(name)
	r.mu.RLock()
	_, routed := r.routes[n]
	stub := r.stub[n]
	r.mu.RUnlock()
	return stub && !routed && r.front.serves(n)
}

// set replaces the routes: names to inbound ports on loopback, by the ports and configs the
// inbounds run.
func (r *sniRouter) set(rt *nodeapi.SNIRouter, inbounds []nodeapi.Inbound) {
	routes := routesOf(rt, inbounds)
	stub := map[string]bool{}
	for _, n := range rt.Stub {
		stub[sniName(n)] = true
	}
	def := ""
	for _, in := range inbounds {
		if in.Name == rt.Default {
			def = net.JoinHostPort("127.0.0.1", in.Port)
		}
	}
	r.mu.Lock()
	r.routes, r.def = routes, def
	r.stub = stub
	r.mu.Unlock()
}

// start serves ln until close; admit, when set, says which sources may connect.
func (r *sniRouter) start(admit func(netip.Addr) bool) {
	ctx, stop := context.WithCancel(context.Background())
	r.stop, r.done = stop, make(chan struct{})
	go func() {
		defer close(r.done)
		r.serve(ctx, admit)
	}()
}

func (r *sniRouter) serve(ctx context.Context, admit func(netip.Addr) bool) {
	failed := 0
	for {
		c, err := r.ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) || ctx.Err() != nil {
				return
			}
			if failed == 0 {
				r.log.Warn("sni router: accept", "err", err)
			}
			if !pace.Sleep(ctx, acceptPause.Next(failed)) {
				return
			}
			failed++
			continue
		}
		failed = 0
		go r.handle(c, admit)
	}
}

func (r *sniRouter) handle(c net.Conn, admit func(netip.Addr) bool) {
	defer c.Close()
	src, ok := addrPort(c.RemoteAddr())
	if !ok || admit != nil && !admit(src.Addr()) {
		return
	}
	// A stranger is held for its ClientHello only while there is room: a flood of opened
	// and silent connections is turned away at once, and the clients' hellos keep theirs.
	key := gateKey(src.Addr())
	if !r.gate.enter(key) {
		return
	}
	hello, name := readHello(c)
	stub := r.stubbed(name)
	var rt nameRoute
	if !stub {
		// A name REALITY inbounds share needs the whole ClientHello for the key check: what
		// came with the name may be a part of it.
		if rt = r.route(name); len(rt.keyed) > 0 {
			hello = moreHello(c, hello)
		}
	}
	r.gate.leave(key)
	if stub {
		r.front.take(c, hello)
		return
	}
	to := rt.pick(hello)
	if to == "" {
		return
	}
	up, err := net.DialTimeout("tcp", to, 5*time.Second)
	if err != nil {
		return
	}
	defer up.Close()
	dst, _ := addrPort(c.LocalAddr())
	if _, err := up.Write(append(proxyV2(src, dst), hello...)); err != nil {
		return
	}
	relay(c, up)
}

// readHello reads the ClientHello (all that came of it) and the name it asks for; "" when
// it is no TLS or has no SNI.
func readHello(c net.Conn) ([]byte, string) {
	_ = c.SetReadDeadline(time.Now().Add(helloWait))
	defer c.SetReadDeadline(time.Time{})
	buf := make([]byte, 0, 2048)
	tmp := make([]byte, 4096)
	for len(buf) < helloMax {
		n, err := c.Read(tmp)
		buf = append(buf, tmp[:n]...)
		// A TLS record starts with a handshake: anything else is no ClientHello at all.
		if len(buf) > 0 && buf[0] != 0x16 {
			return buf, ""
		}
		if name, serr := sniffer.SniffTLS(buf); serr == nil && name != nil {
			return buf, *name
		}
		// A ClientHello split over several records has its name read once it is whole; a
		// whole one with no name in it is done with at once, not waited on for the rest of
		// helloWait.
		switch msg, st := joinHello(buf); st {
		case helloDone:
			if h, ok := parseHello(msg); ok {
				return buf, h.serverName
			}
			return buf, ""
		case helloBad:
			return buf, ""
		}
		if err != nil {
			return buf, ""
		}
	}
	return buf, ""
}

// moreHello reads on until buf holds the whole ClientHello, over as many records as the
// client split it into, within helloWait and helloMax.
func moreHello(c net.Conn, buf []byte) []byte {
	_ = c.SetReadDeadline(time.Now().Add(helloWait))
	defer c.SetReadDeadline(time.Time{})
	tmp := make([]byte, 4096)
	for len(buf) < helloMax {
		if _, st := joinHello(buf); st != helloPart {
			return buf
		}
		n, err := c.Read(tmp[:min(len(tmp), helloMax-len(buf))])
		buf = append(buf, tmp[:n]...)
		if err != nil {
			return buf
		}
	}
	return buf
}

// proxyV2 is a PROXY protocol v2 header for a TCP connection from src to dst.
func proxyV2(src, dst netip.AddrPort) []byte {
	sig := []byte("\r\n\r\n\x00\r\nQUIT\n")
	var b bytes.Buffer
	b.Write(sig)
	b.WriteByte(0x21) // version 2, PROXY
	s, d := src.Addr().Unmap(), dst.Addr().Unmap()
	if s.Is4() && d.Is4() {
		b.WriteByte(0x11) // TCP over IPv4
		_ = binary.Write(&b, binary.BigEndian, uint16(12))
		b.Write(s.AsSlice())
		b.Write(d.AsSlice())
	} else {
		b.WriteByte(0x21) // TCP over IPv6
		_ = binary.Write(&b, binary.BigEndian, uint16(36))
		s16, d16 := s.As16(), d.As16()
		b.Write(s16[:])
		b.Write(d16[:])
	}
	_ = binary.Write(&b, binary.BigEndian, src.Port())
	_ = binary.Write(&b, binary.BigEndian, dst.Port())
	return b.Bytes()
}

func addrPort(a net.Addr) (netip.AddrPort, bool) {
	if t, ok := a.(*net.TCPAddr); ok {
		return t.AddrPort(), true
	}
	ap, err := netip.ParseAddrPort(a.String())
	return ap, err == nil
}

// relay copies both ways until one side is done, then closes the other's write side.
func relay(a, b net.Conn) {
	done := make(chan struct{}, 2)
	cp := func(dst, src net.Conn) {
		_, _ = io.Copy(dst, src)
		if cw, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		} else {
			_ = dst.Close()
		}
		done <- struct{}{}
	}
	go cp(a, b)
	go cp(b, a)
	<-done
	<-done
}

// close stops accepting and returns once the accept loop is out. The connections it handed
// on end with their clients: waiting for them would hold the Apply that closes the router
// for as long as a client stays connected.
func (r *sniRouter) close() {
	r.stop()
	if err := r.ln.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		r.log.Warn("sni router: close", "err", err)
	}
	<-r.done
}

// setRouter starts, changes or stops the router as the state says, by the inbounds' ports
// and configs as rendered. An error to bind is kept for Health and tried again at the next
// Apply.
func (e *Engine) setRouter(rt *nodeapi.SNIRouter, inbounds []nodeapi.Inbound) {
	e.routerMu.Lock()
	defer e.routerMu.Unlock()
	if rt == nil {
		if e.router != nil {
			e.router.close()
			e.router = nil
		}
		e.routerStatus.Store(nil)
		return
	}
	listen := rt.Listen
	if listen == "" {
		listen = ":443"
	}
	if e.router != nil && e.router.ln.Addr().String() != "" && e.routerAddr == listen {
		e.router.set(rt, inbounds)
		return
	}
	if e.router != nil {
		e.router.close()
		e.router = nil
	}
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", listen)
	if err != nil {
		e.routerStatus.Store(&nodeapi.PortStatus{Error: err.Error()})
		e.log.Warn("sni router", "listen", listen, "err", err)
		return
	}
	r := &sniRouter{ln: ln, log: e.log, front: e.front}
	r.set(rt, inbounds)
	e.router, e.routerAddr = r, listen
	e.routerStatus.Store(&nodeapi.PortStatus{OK: true})
	r.start(e.Reg.admitFrom)
}
