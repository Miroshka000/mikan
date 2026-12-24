package proxy

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"mikan/internal/egress"
	"mikan/internal/pace"
)

const (
	// rebindEvery is how often the proxy tries for its address: the host makes the bridge after
	// the container has started, and may make it anew.
	rebindEvery = 5 * time.Second
	// acceptPause is the wait for descriptors or memory to come back when there is none for one
	// more connection.
	acceptPause = 100 * time.Millisecond
	// pollEvery is how often the policy's file is looked at: an installation that is gone from it
	// loses its tunnels within a second.
	pollEvery = 500 * time.Millisecond
	// flushEvery is how often the journal goes to the spool, noteEvery how often the bytes of the
	// open tunnels go to the journal. One lives for days, and its traffic is of the hour it went in.
	flushEvery = 5 * time.Second
	noteEvery  = 30 * time.Second
)

// Options are what a Server is built with.
type Options struct {
	// Listen is where the addons find the proxy: the gateway of their bridge and its port.
	Listen netip.AddrPort
	// Subnet is the subnet of the bridge. Nobody from outside it is an installation.
	Subnet netip.Prefix
	// PolicyDir is where the panel puts the policy (egress.PolicyFile), SpoolDir where the proxy
	// puts the journal and its status (StatusFile).
	PolicyDir, SpoolDir string
	// Log takes what goes wrong with the proxy itself; nil: slog's default. Refusals are counted
	// in the journal: an addon may bring about twenty a second.
	Log *slog.Logger
}

// Server is the proxy.
type Server struct {
	o       Options
	health  *health
	local   *egress.Local
	meter   *egress.Meter
	journal *egress.Journal
	names   *egress.Names
	gate    *gate

	policy atomic.Pointer[egress.Policy] // nil: nothing goes out
	read   os.FileInfo                   // the policy's file as it was read last; load alone has it

	mu      sync.Mutex
	tunnels map[*tunnel]struct{}

	// bind is where connections come from. Tests put pipes in its place, and in that of names.
	bind func(context.Context) (net.Listener, error)
	// sendOffTime is the constant of that name. Tests do not wait for so long.
	sendOffTime time.Duration
}

// New makes a proxy. It fails without its spool: what went out would go unseen.
func New(o Options) (*Server, error) {
	o.Log = cmp.Or(o.Log, slog.Default())
	journal, err := egress.NewJournal(o.SpoolDir)
	if err != nil {
		return nil, err
	}
	s := &Server{o: o, health: newHealth(o.SpoolDir, o.Log), meter: egress.NewMeter(), journal: journal,
		names: egress.NewNames(egress.NamesOptions{Closed: journal.Close}), gate: newGate(o.Subnet), tunnels: map[*tunnel]struct{}{}, sendOffTime: sendOffTime}
	s.local = egress.NewLocal(egress.Options{Subnet: o.Subnet, Names: s.panelNames, Log: o.Log})
	s.bind = func(ctx context.Context) (net.Listener, error) {
		return new(net.ListenConfig).Listen(ctx, "tcp", o.Listen.String())
	}
	return s, nil
}

func (s *Server) panelNames() []string { return s.policy.Load().PanelNames() }

// Run serves until ctx ends. Then it closes every connection, and returns once the last of them
// is in the spool.
func (s *Server) Run(ctx context.Context) {
	s.load(s.stat(), time.Now())
	var work, clients sync.WaitGroup
	work.Go(func() { s.local.Run(ctx) })
	work.Go(func() { pace.Tick(ctx, pollEvery, func(context.Context) { s.poll(time.Now()) }) })
	work.Go(func() { s.report(ctx) })
	for ctx.Err() == nil {
		ln, err := s.bind(ctx)
		s.health.listener(err)
		if err != nil {
			pace.Sleep(ctx, rebindEvery)
			continue
		}
		s.o.Log.Info("egress: listening", "addr", ln.Addr().String())
		s.accept(ctx, ln, &clients)
	}
	clients.Wait()
	work.Wait()
	s.flush(time.Now())
}

// report brings the journal to the spool until ctx ends.
func (s *Server) report(ctx context.Context) {
	for tick := 1; pace.Sleep(ctx, flushEvery); tick++ {
		if tick%int(noteEvery/flushEvery) == 0 {
			s.noteOpen(time.Now())
		}
		s.flush(time.Now())
	}
}

func (s *Server) flush(now time.Time) {
	s.health.spool(s.journal.Flush(s.meter.Changed(now), now))
}

// accept takes the connections of ln until it is closed, as it is when ctx ends.
func (s *Server) accept(ctx context.Context, ln net.Listener, clients *sync.WaitGroup) {
	defer ln.Close()
	defer context.AfterFunc(ctx, func() { ln.Close() })()
	failing := false
	for {
		conn, err := ln.Accept()
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if failing != (err != nil) {
			failing = !failing
			s.health.listener(err)
		}
		if err != nil {
			pace.Sleep(ctx, acceptPause)
			continue
		}
		boundBuffers(conn, usualBuffer)
		c := &client{conn: conn, addr: addrOf(conn.RemoteAddr())}
		var ok bool
		if c.pass, ok = s.gate.enter(c.addr); !ok {
			conn.Close()
			continue
		}
		clients.Go(func() {
			defer s.gate.leave(c.pass)
			s.serve(ctx, c)
		})
	}
}

// client is a connection to the proxy.
type client struct {
	conn net.Conn
	addr netip.Addr
	pass
}

// addrOf is the address of a TCP connection's end; the zero Addr for an end that has none.
func addrOf(a net.Addr) netip.Addr {
	end, _ := netip.ParseAddrPort(a.String())
	return end.Addr().Unmap()
}

// serve takes a connection from its first byte to its end: one request, and the tunnel it asks
// for or its refusal.
func (s *Server) serve(ctx context.Context, c *client) {
	defer release(c.conn)
	defer context.AfterFunc(ctx, func() { reset(c.conn) })() // the proxy stops
	if c.conn.SetReadDeadline(time.Now().Add(egress.ConnectTimeout)) != nil {
		return
	}
	r, err := readRequest(c.conn)
	if err != nil {
		// Who hung up, or did not come to the end of a request in time, waits for no answer.
		if bad, ok := errors.AsType[badRequest](err); ok {
			hangUp(c.conn, answer(int(bad), http.Header{}))
		}
		return
	}
	life := ctx // the proxy's
	ctx, cut := context.WithCancelCause(ctx)
	defer cut(nil)
	t := &tunnel{addr: c.addr, port: r.port, cut: cut, began: time.Now()}
	finish := func(code egress.Code) egress.Code {
		// The end of the proxy may reset the connections before it comes to ctx, and what that breaks
		// would be written down as the client's fault.
		if life.Err() != nil {
			cut(context.Cause(life))
		}
		return s.finish(ctx, t, code)
	}
	in := &stream{Conn: c.conn, ahead: r.ahead}
	var host net.Conn
	code := s.admit(c, r, t)
	if code == egress.CodeOK {
		host, code = s.reach(ctx, t, in)
	}
	if code != egress.CodeOK {
		hangUp(c.conn, refusal(finish(code), time.Now()))
		return
	}
	defer release(host)
	defer context.AfterFunc(ctx, func() { reset(c.conn); reset(host) })()
	finish(s.carry(ctx, c, in, t, host))
}

// admit judges a request by all that is known before DNS, in the contract's order (Refusals).
// From then on every new policy judges t again, until it is finished.
func (s *Server) admit(c *client, r request, t *tunnel) egress.Code {
	now, p := time.Now(), s.policy.Load()
	in, _ := p.Source(c.addr)
	t.iid = in.IID
	if !r.tunnel {
		return egress.CodeMethod
	}
	t.to, _ = p.Allow(in.IID, r.host, r.port)
	s.add(t)
	code := s.judge(t, now)
	if code != egress.CodeSource && (c.over || !c.peer.connects.TryTake(1, now)) {
		return egress.CodeLimit
	}
	return code
}

// usedUp says that in, which has carried used bytes today, has nothing left of its budget. One with no
// host to go to has a budget of nothing and used none of it up: what stops it is its list.
func usedUp(in egress.Installation, used int64, now time.Time) bool {
	return len(in.Rules) > 0 && in.Budget.Left(used, now) == 0
}

// judge names the first rule t breaks by the policy in force; CodeOK: none.
func (s *Server) judge(t *tunnel, now time.Time) egress.Code {
	p := s.policy.Load()
	in, known := p.Source(t.addr)
	switch {
	case !known || in.IID != t.iid:
		return egress.CodeSource
	case usedUp(in, s.meter.Used(in.IID, now), now):
		return egress.CodeBudget
	}
	if _, code := p.Allow(in.IID, t.to.Host, t.port); code != egress.CodeOK {
		return code
	}
	if t.remote.IsValid() && egress.AddrPolicy(p, s.local)(t.remote) != nil {
		return egress.CodeAddress
	}
	return egress.CodeOK
}
