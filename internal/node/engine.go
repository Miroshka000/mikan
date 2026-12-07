package node

import (
	"cmp"
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/hub/executor"
	"github.com/metacubex/mihomo/listener"
	mlog "github.com/metacubex/mihomo/log"
	"github.com/metacubex/mihomo/tunnel"
	"github.com/metacubex/mihomo/tunnel/statistic"

	"mikan/internal/acmechallenge"
	"mikan/internal/hostchan"
	"mikan/internal/logbuf"
	"mikan/internal/netaddr"
	"mikan/internal/nodeapi"
	"mikan/internal/proto"
	"mikan/internal/scan"
)

const (
	stateFile    = "node-state.json"
	countersFile = "node-counters.json"
)

type Options struct {
	DataDir string
	Version string
	Log     *slog.Logger
	// A device (source IP) keeps its place for this long after its last connection closed.
	DeviceRelease time.Duration
	// AllowPrivate lets VPN users reach private and loopback networks of the server, with the
	// core's egress guard off (guard.go). Test setups: their targets live on such networks.
	AllowPrivate bool
	// ACMEListen is where the panel's HTTP-01 challenges for this node are answered
	// (acmechallenge.ParseListen); "" is port 80.
	ACMEListen string
	// Logs holds the last lines of the node's log for GET /v1/logs; nil: none to show.
	Logs *logbuf.Buffer
}

type Engine struct {
	dataDir      string
	home         string
	log          *slog.Logger
	version      string
	started      time.Time
	allowPrivate bool
	logs         *logbuf.Buffer

	// hostCh is the channel to the units on the node's server (see hostChan).
	hostOnce sync.Once
	hostCh   *hostchan.Channel
	// lock keeps the TCP API for the panel alone (apilock.go); made on first use.
	lockOnce sync.Once
	lock     *apiLock

	Reg *Registry
	tun *Tunnel
	// Challenge answers the ACME challenges the panel orders for the node's address, on
	// port 80 while one is pending.
	Challenge *acmechallenge.Server
	redirect  atomic.Pointer[nodeapi.PortStatus] // the 301 on port 80; nil: off
	// The SNI router on 443 (sni.go) and how its port went; nil: none.
	routerMu     sync.Mutex
	router       *sniRouter
	routerAddr   string
	routerStatus atomic.Pointer[nodeapi.PortStatus]
	// front is the page the router gives strangers on the node's own names (front.go).
	front *frontPage
	// The node's own site on loopback, the REALITY target of its own domain
	// (front_loopback.go), and how its port went; nil: none. selfStealPort and selfStealOn are
	// what the state asked for, kept under selfStealMu for RetrySelfSteal; selfStealNames are
	// the names its REALITY inbounds show the site under (siteNames).
	selfStealMu     sync.Mutex
	selfSteal       *loopbackSite
	selfStealPort   int
	selfStealOn     bool
	selfStealStatus atomic.Pointer[nodeapi.PortStatus]
	selfStealNames  atomic.Pointer[map[string]bool]
	// ipv6 is the node's last look at its IPv6, for Health (ipv6.go).
	ipv6 ipv6Watch

	mu         sync.Mutex // serializes Apply
	savedShape uint64     // nodeapi.PolicyShape of the policies in the state file
	savedAt    time.Time  // when the state file was written
	applied    nodeapi.DesiredState
	// saved is the state from before the restart until Restore takes it; appliedAny says a
	// state was applied since the start (the panel's, or that one).
	saved      *savedState
	appliedAny bool
	cert       proto.Cert // node certificate files written by the last Apply
	listeners  map[string]nodeapi.ListenerStatus
	// shown is what Health reports of the last Apply, published at its end: Health never
	// waits on mu, which a long Apply (or a big SetPolicies) holds, and the panel, which
	// asks every few seconds with a short timeout, does not take the node for down.
	shown atomic.Pointer[shownState]

	sys  *sysSampler
	host hostPortsCache
	mem  memoryLog // only TickMemory touches it

	// The core's egress guard as last published (guard.go): the ports the state leaves open
	// (nil: off), the server's public addresses they are open on, what the log last said, and
	// whether the addresses could not be read at the last look.
	guardMu    sync.Mutex
	guardPorts []int
	guardAddrs []netip.Addr
	guardOn    bool
	guardOpen  []netip.AddrPort
	guardBlind bool
	ownAddrs   func() ([]netip.Addr, error) // interfaceAddrs, unless a test swaps it

	routes  string // rulesKey of the installed tunnel rules
	exitDNS string // exitDNSKey of the sniffer and resolver mihomo holds now
	// The server's routing (routing.go), under mu but for the atomics: where the names of the
	// applied state led when they were looked up (lookupRouting), the outboundKey of the
	// outbounds in the core and the configs of its exits and external proxies by name, and the
	// external proxies and groups Probe may ask about. geo are the geo bases the node holds
	// (geo.go), routeShown how the routing of the last apply went, for Health.
	private    map[string]bool
	proxies    string
	proxyCfg   map[string]string
	routeNames map[string]bool
	geo        atomic.Pointer[geoHeld]
	routeShown atomic.Pointer[nodeapi.RoutingStatus]
	resolve    func(ctx context.Context, host string) ([]netip.Addr, error) // the system's, unless a test swaps it

	probeMu sync.Mutex         // one outbound probe at a time
	warpMu  sync.Mutex         // the kept results below
	warpGen int                // moves when a new config drops the kept results
	warp    nodeapi.WarpStatus // the last check, kept for a minute
	// warpState is what the log last said about WARP: "ok" or the error code; empty
	// before the first check of a config.
	warpState string
	warpCheck func(ctx context.Context, proxy, endpoint string) nodeapi.WarpStatus // probe, unless a test swaps it
	probes    map[string]nodeapi.ProbeResult                                       // the same for the exits to other nodes
}

const (
	warpCacheTTL   = time.Minute
	warpForceEvery = 5 * time.Second // a forced check is let through this often
)

// WarpStatus checks the internet through WARP, at most once a minute. force asks for a
// new check at once, but not more often than every few seconds: the admin's button must
// not turn the node into a way to hammer Cloudflare.
func (e *Engine) WarpStatus(ctx context.Context, force bool) nodeapi.WarpStatus {
	e.mu.Lock()
	configured := e.applied.Warp != nil
	endpoint := ""
	if configured {
		endpoint = e.applied.Warp.Endpoint
	}
	e.mu.Unlock()
	if !configured {
		return nodeapi.WarpStatus{}
	}
	// One probe at a time; warpMu guards only the kept result, so an Apply that resets it
	// (under mu) never waits out a probe of up to 16 seconds.
	e.probeMu.Lock()
	defer e.probeMu.Unlock()
	e.warpMu.Lock()
	if !e.warp.CheckedAt.IsZero() {
		age := time.Since(e.warp.CheckedAt)
		if age < warpCacheTTL && (!force || age < warpForceEvery) {
			defer e.warpMu.Unlock()
			return e.warp
		}
	}
	gen := e.warpGen
	e.warpMu.Unlock()
	check := e.warpCheck
	if check == nil {
		check = probe
	}
	st := check(ctx, warpProxy, endpoint)
	e.warpMu.Lock()
	defer e.warpMu.Unlock()
	if gen == e.warpGen { // not of a config replaced meanwhile
		e.warp = st
		e.logWarp(st, endpoint)
	}
	return st
}

// logWarp writes a failed WARP check to the log once per change (ok to failed, failed
// to ok, another reason), not once per probe: the panel polls every cycle.
func (e *Engine) logWarp(s nodeapi.WarpStatus, endpoint string) {
	state := "ok"
	if !s.OK {
		state = s.Error
		if state == "" {
			state = "failed"
		}
	}
	prev := e.warpState
	e.warpState = state
	switch {
	case state == prev:
	case state != "ok":
		e.log.Warn("WARP check failed", "reason", state, "detail", s.Detail, "endpoint", endpoint)
	case prev != "":
		e.log.Info("WARP works again", "ip", s.IP, "colo", s.Colo)
	}
}

func Start(o Options) (*Engine, error) {
	dataDir, version, log := o.DataDir, o.Version, o.Log
	if o.DeviceRelease <= 0 {
		o.DeviceRelease = 60 * time.Second
	}
	home := filepath.Join(dataDir, "mihomo")
	if err := os.MkdirAll(filepath.Join(home, "tls"), 0o700); err != nil {
		return nil, err
	}
	// Certificates must live under mihomo's home, otherwise its safe-path check rejects them.
	C.SetHomeDir(home)

	e := &Engine{
		dataDir: dataDir, home: home, log: log, version: version, started: time.Now(), allowPrivate: o.AllowPrivate, logs: o.Logs,
		listeners: map[string]nodeapi.ListenerStatus{},
		sys:       newSysSampler(),
		Challenge: acmechallenge.New(cmp.Or(o.ACMEListen, acmechallenge.DefaultListen)),
	}
	go e.pumpLogs()

	cs, err := loadCounters(filepath.Join(dataDir, countersFile), log)
	if err != nil {
		return nil, err
	}
	// The core lists an address of a user this long after its last connection closed: a
	// device keeps its place as long.
	statistic.DefaultManager.Users().IPRelease = o.DeviceRelease
	e.Reg = NewRegistry(cs.Epoch, cs.Seq, o.DeviceRelease, time.Now, citrus{})
	// The counters come back before the API answers: a batch the panel took before them
	// would get a seq it may have stored already, and they would then overwrite the batch
	// and the seq. Quotas set later take the restored bytes in (Registry.unseen).
	e.Reg.restore(cs)
	e.tun = &Tunnel{inner: tunnel.Tunnel, reg: e.Reg}
	reg := e.Reg
	statistic.DefaultManager.SetOnLeave(func(c statistic.Tracker) {
		i := c.Info()
		reg.left(i.Metadata, i.UploadTotal.Load(), i.DownloadTotal.Load())
	})

	if err := applyBase(); err != nil {
		return nil, err
	}
	e.exitDNS = exitDNSKey(nil, false)
	e.geo.Store(loadGeo(home))

	st, ok, err := loadState(filepath.Join(dataDir, stateFile), log)
	if err != nil {
		return nil, err
	}
	e.saved = &savedState{state: st, ok: ok}
	go e.sys.run()
	go e.Reg.Run(context.Background())
	return e, nil
}

var (
	baseOnce sync.Once
	baseErr  error
)

// applyBase gives the core its general settings, once per process: ApplyConfig patches
// listeners with the stock tunnel and drops any others, so it runs with no listeners and
// ours are patched separately in Apply; the way out, the DNS and the egress guard come with
// every Apply. Until then the guard is as the core has it: on, with nothing open.
func applyBase() error {
	baseOnce.Do(func() {
		base, _, err := buildConfig(nodeapi.DesiredState{}, proto.Cert{}, false, "")
		if err != nil {
			baseErr = err
			return
		}
		cfg, err := executor.ParseWithBytes(base)
		if err != nil {
			baseErr = fmt.Errorf("base config: %w", err)
			return
		}
		cfg.Listeners = map[string]C.InboundListener{}
		executor.ApplyConfig(cfg, true)
	})
	return baseErr
}

// Validate parses one inbound with mihomo's own parser without applying it, so the
// panel can refuse a template before it replaces a working listener.
func (e *Engine) Validate(req nodeapi.ValidateRequest) error {
	e.mu.Lock()
	cert := e.cert
	e.mu.Unlock()
	in := req.Inbound
	in.Name = "mikan-validate"
	if in.TLSCertPEM != "" || in.TLSKeyPEM != "" {
		if _, err := tls.X509KeyPair([]byte(in.TLSCertPEM), []byte(in.TLSKeyPEM)); err != nil {
			return err
		}
		cert = proto.Cert{CertPath: filepath.Join(e.home, "tls", "validate.crt"), KeyPath: filepath.Join(e.home, "tls", "validate.key")}
	}
	probe := []nodeapi.Slot{{Name: "validate", UUID: "00000000-0000-4000-8000-000000000000", Secret: "validate"}}
	l, err := listenerFor(in, probe, cert, proto.Options{SelfStealPort: req.SelfStealPort})
	if err != nil {
		return err
	}
	_, err = listener.ParseListener(l)
	return err
}

// TargetAllowed says whether the node may test dest as a REALITY target for the panel:
// public sites, its own site on loopback (self-steal: the panel's port on the panel's node),
// anything in test setups.
func (e *Engine) TargetAllowed(dest string) bool {
	host, port, err := net.SplitHostPort(dest)
	if err != nil || host == "" {
		return false
	}
	if e.allowPrivate || netaddr.PublicHost(host) {
		return true
	}
	e.mu.Lock()
	self := e.applied.SelfStealPort
	e.mu.Unlock()
	return self > 0 && (host == "127.0.0.1" || host == "localhost") && port == strconv.Itoa(self)
}

// quotaSaveEvery is how often a push that changed only the quotas left reaches the disk:
// the panel sends those every half minute and a node that restarts gets fresh ones from
// it at once, so there is little to lose and a fsync of the whole state to save.
const quotaSaveEvery = time.Minute

// TargetOptions is where the node connects when it tests a target: the internet, and its
// own site on loopback. A name that leads anywhere else is refused after it is resolved
// (TargetAllowed only reads the text).
func (e *Engine) TargetOptions() scan.Options {
	e.mu.Lock()
	defer e.mu.Unlock()
	return scan.Options{Any: e.allowPrivate, LoopbackPort: e.applied.SelfStealPort}
}

func (e *Engine) SetPolicies(req nodeapi.PoliciesRequest) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.Reg.SetPolicies(req.Epoch, req.Policies)
	shape := nodeapi.PolicyShape(req.Policies)
	changed := shape != e.savedShape || req.Epoch != e.applied.Epoch
	e.applied.Policies = req.Policies
	e.applied.Epoch = req.Epoch
	if !changed && time.Since(e.savedAt) < quotaSaveEvery {
		return
	}
	if err := e.saveState(e.applied); err != nil {
		e.log.Error("save state", "err", err)
	}
}

func (e *Engine) Health() nodeapi.Health {
	ls, rev := []nodeapi.ListenerStatus{}, int64(0)
	if sh := e.shown.Load(); sh != nil {
		ls, rev = append(ls, sh.listeners...), sh.revision
	}
	return nodeapi.Health{
		Version: e.version, Core: coreVersion(), Revision: rev, StartedAt: e.started, PaymentAccess: true,
		Listeners: ls, Conns: e.Reg.ConnCount(), System: e.sys.last(), Update: e.UpdateStatus(), Host: e.host.get(), Time: time.Now(),
		Redirect: e.redirect.Load(), Router: e.routerStatus.Load(), APILock: e.apiLock().status(), SelfSteal: e.selfStealStatus.Load(),
		IPv6: e.ipv6.status(), Routing: e.routingStatus(),
	}
}

// routingStatus is how the routing of the last state went, with the geo bases the node holds
// now: never nil, so the panel tells a node that knows the routing from one before it.
func (e *Engine) routingStatus() *nodeapi.RoutingStatus {
	s := nodeapi.RoutingStatus{}
	if shown := e.routeShown.Load(); shown != nil {
		s = *shown
	}
	s.Geo = e.geo.Load().hashes()
	return &s
}

// setRedirect turns the 301 on port 80 on or off and keeps how it went for Health. A port
// another program holds is tried again at the next Apply.
func (e *Engine) setRedirect(on bool) {
	if !on {
		_ = e.Challenge.SetRedirect(false)
		e.redirect.Store(nil)
		return
	}
	st := &nodeapi.PortStatus{OK: true}
	if err := e.Challenge.SetRedirect(true); err != nil {
		st = &nodeapi.PortStatus{Error: err.Error()}
		e.log.Warn("http redirect", "err", err)
	}
	e.redirect.Store(st)
}

// shownState is the last Apply as Health reports it: the listeners sorted by name.
type shownState struct {
	listeners []nodeapi.ListenerStatus
	revision  int64
}

// pumpLogs forwards the core's warnings and errors to our logger.
func (e *Engine) pumpLogs() {
	sub := mlog.Subscribe()
	for ev := range sub {
		msg := ev.Payload
		if ev.LogLevel < mlog.WARNING || connLine(msg) {
			continue
		}
		if ev.LogLevel >= mlog.ERROR {
			e.log.Error("core", "msg", msg)
		} else {
			e.log.Warn("core", "msg", msg)
		}
	}
}

// connLine reports per-connection lines ("[TCP] 1.2.3.4:5 --> host:443 error: ..."). They
// carry user IPs and destinations, so they never reach our logs, even as warnings.
func connLine(msg string) bool {
	return strings.HasPrefix(msg, "[TCP] ") || strings.HasPrefix(msg, "[UDP] ")
}

// coreVersion names the network core the node is built with: Citrus, which go.mod puts in
// place of mihomo, by its release tag or, for a commit of its dev branch, the commit.
func coreVersion() string {
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, m := range bi.Deps {
			if m.Path == "github.com/metacubex/mihomo" {
				return coreName(m)
			}
		}
	}
	return "unknown"
}

func coreName(m *debug.Module) string {
	if m.Replace == nil {
		return "mihomo " + m.Version
	}
	v := m.Replace.Version
	// A pseudo-version (v1.19.33-0.20261018104129-2cae038ea2a8) says nothing but its commit.
	if parts := strings.Split(v, "-"); len(parts) >= 3 && len(parts[len(parts)-1]) == 12 {
		v = parts[len(parts)-1][:7]
	}
	return "citrus " + v
}

// Probe checks the internet through one outbound of the running config, at most once a
// minute per outbound: only WARP, the exits to other nodes and the routing's external
// proxies and groups may be asked about.
func (e *Engine) Probe(ctx context.Context, proxy string) (nodeapi.ProbeResult, bool) {
	if proxy == warpProxy {
		return e.WarpStatus(ctx, false), true
	}
	e.mu.Lock()
	known := hasExit(e.applied, proxy) || e.routeNames[proxy]
	e.mu.Unlock()
	if !known {
		return nodeapi.ProbeResult{}, false
	}
	e.probeMu.Lock()
	defer e.probeMu.Unlock()
	e.warpMu.Lock()
	if r, ok := e.probes[proxy]; ok && time.Since(r.CheckedAt) < time.Minute {
		defer e.warpMu.Unlock()
		return r, true
	}
	gen := e.warpGen
	e.warpMu.Unlock()
	r := probe(ctx, proxy, "")
	e.warpMu.Lock()
	defer e.warpMu.Unlock()
	if gen == e.warpGen {
		if e.probes == nil {
			e.probes = map[string]nodeapi.ProbeResult{}
		}
		e.probes[proxy] = r
	}
	return r, true
}
