package app

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"mikan/internal/egress"
	"mikan/internal/pace"
	"mikan/internal/panel/addons/v3auth"
)

// addonAPIPrefix is what the addon listener serves of the admin's side: the panel's /api/v1 and nothing
// else (spec §6.1). Beside it is the Bot API of the bot's holder (botPath).
const addonAPIPrefix = "/api/v1/"

const (
	// addonListenerShutdown is how long the requests in flight get when the panel stops.
	addonListenerShutdown = 5 * time.Second
	// addonListenAgain is how long an address that could not be taken waits for the next try: the
	// gateway is there only once the host has made the addons' bridge.
	addonListenAgain = 5 * time.Second
)

// addonServer is the addon listener (spec §5.3, §6.1): one http.Server at every address of addrs.
type addonServer struct {
	addrs []netip.AddrPort
	api   http.Handler
	// externals is how many addons share 127.0.0.1 (v3store.HostTable.Externals).
	externals func() int
	// closePolls ends the polls of the addons (Panel.closeAddonPolls).
	closePolls func()
	// over is called once the last request is over.
	over       func()
	log        *slog.Logger
	listen     func(ctx context.Context, addr netip.AddrPort) (net.Listener, error)
	again      time.Duration
}

// addonServer is the panel's addon listener at addrs (config.Config.AddonListeners).
func (p *Panel) addonServer(addrs []netip.AddrPort) *addonServer {
	return &addonServer{addrs: addrs, api: p.addonRoutes(), externals: p.AddonHost.Externals, closePolls: p.closeAddonPolls, over: p.addonActivity.Flush, log: p.log,
		listen: listenTCP, again: addonListenAgain}
}

func listenTCP(ctx context.Context, addr netip.AddrPort) (net.Listener, error) {
	return (&net.ListenConfig{}).Listen(ctx, "tcp", addr.String())
}

// run serves until ctx ends, and then waits for the requests in flight.
func (s *addonServer) run(ctx context.Context) error {
	srv := httpServer(addonListener(s.addrs, s.api, s.log))
	conns := &addonConns{externals: s.externals, open: map[netip.Addr]int{}}
	var serving sync.WaitGroup
	for _, addr := range s.addrs {
		serving.Go(func() { s.serveAt(ctx, srv, conns, addr) })
	}
	<-ctx.Done()
	s.closePolls()
	// ctx is done: the requests in flight get their time from a context that outlives it.
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), addonListenerShutdown)
	defer cancel()
	err := srv.Shutdown(sctx)
	serving.Wait()
	s.over()
	return err
}

// serveAt has srv serve addr until ctx ends, taking the address anew whenever it is not there. The
// log says once why it is not, and once that it is there after all.
func (s *addonServer) serveAt(ctx context.Context, srv *http.Server, conns *addonConns, addr netip.AddrPort) {
	missing := false
	for {
		ln, err := s.listen(ctx, addr)
		if err == nil {
			if missing {
				s.log.Info("addon listener: the address is taken now", "listen", addr)
			}
			missing = false
			err = srv.Serve(limitedListener{Listener: ln, conns: conns})
		}
		if ctx.Err() != nil || errors.Is(err, http.ErrServerClosed) {
			return
		}
		if !missing {
			s.log.Error("addon listener: the address is not served, trying again", "listen", addr, "every", s.again, "err", err)
		}
		missing = true
		if !pace.Sleep(ctx, s.again) {
			return
		}
	}
}

// addonListener serves the handler of addonRoutes to addons at addrs: the very handlers of /api/v1,
// with the request marked so that the API's middleware takes the addon's branch, and the Bot API. A browser's
// request (Origin) is refused, and a Host other than the listener's own answers 421, so a page
// that rebinds a name to the bridge reaches nothing (as the listener of Panel API v2 does). A panic of
// the API is answered 500 (answerPanics).
func addonListener(addrs []netip.AddrPort, api http.Handler, log *slog.Logger) http.Handler {
	api = answerPanics(api, log)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != "" {
			http.Error(w, "browser requests are refused", http.StatusForbidden)
			return
		}
		if !ownEndpoint(r.Host, addrs) {
			http.Error(w, "misdirected request", http.StatusMisdirectedRequest)
			return
		}
		if !strings.HasPrefix(r.URL.Path, addonAPIPrefix) && !botPath(r.URL.Path) {
			http.NotFound(w, r)
			return
		}
		api.ServeHTTP(w, r.WithContext(v3auth.WithAddonListener(r.Context())))
	})
}

// ownEndpoint: host is an address of the listener with its port, whichever of addrs the request came
// in at and whichever spelling the client kept (::ffff:127.0.0.1 for 127.0.0.1). A name never is, so
// DNS rebinding reaches nothing.
func ownEndpoint(host string, addrs []netip.AddrPort) bool {
	got, err := netip.ParseAddrPort(host)
	return err == nil && slices.Contains(addrs, netip.AddrPortFrom(got.Addr().Unmap(), got.Port()))
}

// addonConns counts the connections open now by the client's address, at every address of the
// listener together. One address gets egress.GatewayConnsPerAddress of them, as the host's firewall
// has it for the bridge (§10.2), and 127.0.0.1 as many for each addon there.
type addonConns struct {
	externals func() int

	mu   sync.Mutex
	open map[netip.Addr]int
}

func (c *addonConns) take(addr netip.Addr) bool {
	most := egress.GatewayConnsPerAddress
	if addr.IsLoopback() {
		most *= max(1, c.externals())
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.open[addr] >= most {
		return false
	}
	c.open[addr]++
	return true
}

func (c *addonConns) release(addr netip.Addr) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.open[addr]--; c.open[addr] <= 0 {
		delete(c.open, addr)
	}
}

// limitedListener closes a connection past its address's share as it comes, before a byte of it is
// read.
type limitedListener struct {
	net.Listener
	conns *addonConns
}

func (l limitedListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		var addr netip.Addr
		if tcp, ok := conn.RemoteAddr().(*net.TCPAddr); ok {
			addr = tcp.AddrPort().Addr().Unmap()
		}
		if l.conns.take(addr) {
			return &countedConn{Conn: conn, release: sync.OnceFunc(func() { l.conns.release(addr) })}, nil
		}
		_ = conn.Close() // the client is told nothing more
	}
}

// countedConn gives its place back when it closes.
type countedConn struct {
	net.Conn
	release func()
}

func (c *countedConn) Close() error {
	defer c.release()
	return c.Conn.Close()
}
