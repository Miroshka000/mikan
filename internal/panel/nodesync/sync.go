// Package nodesync keeps the panel's nodes in line with the database: desired state,
// access policies and traffic counters per node (Syncer), and the panel-wide upkeep of
// period resets, the slot pool and devices (Manager).
package nodesync

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mikan/internal/nodeapi"
	"mikan/internal/pace"
)

// Node is the subset of the node API the syncer needs.
type Node interface {
	Apply(ctx context.Context, s nodeapi.DesiredState) (nodeapi.ApplyResult, error)
	SetPolicies(ctx context.Context, epoch string, p []nodeapi.Policy) error
	Counters(ctx context.Context) (nodeapi.Counters, error)
	Ack(ctx context.Context, epoch string, seq int64) error
	Health(ctx context.Context) (nodeapi.Health, error)
}

// TLSSource returns the certificate the node uses for its protocols on TLS (Hysteria2,
// TUIC, AnyTLS, TrustTunnel, VLESS TLS) and the pin links carry for it: the leaf's SHA-256
// when clients cannot trust it, "" when they can.
type TLSSource func() (*nodeapi.TLSFiles, string, error)

// Syncer drives one node.
type Syncer struct {
	id      int64
	m       *Manager
	node    Node
	tls     TLSSource
	local   bool
	address string
	log     *slog.Logger

	policiesDirty chan struct{}
	stateDirty    chan struct{}

	mu sync.Mutex
	// The keys of what the node last took (stateKey, nodeapi.PolicyShape, audienceKey): the
	// state, the policies and whom the rules name; 0 none.
	stateKey    uint64
	policyKey   uint64
	filterKey   uint64
	lastApplied nodeapi.ApplyResult
	// ports are the inbounds' ports in the state of lastApplied, by name; replaced, never
	// changed in place: health views share it.
	ports       map[string]string
	lastPush    time.Time // when the policies last reached the node
	failedKey   uint64    // the state key the last failed Apply was for; 0 none
	retry       retry     // the pace of attempts at a node that does not answer
	badInbounds string    // the inbounds left out of the state, as last logged
	nodeVersion string    // the version the node last reported; "" until it did
	nodeStarted time.Time // when the node last said it started; zero until it did
	// relisten paces new applies of a state the node runs with listeners that did not start
	// (a port another program held): the same state goes again, so one whose port is free by
	// then starts without waiting for a change of the state.
	relisten retry
	// routeAudiences are the clients the routing's rules of the last state built name
	// (routing.go), for applyPolicyChange.
	routeAudiences []routeAudience

	// Only the state loop touches this: how the last send of each geo base went (geopush.go).
	geoSent map[string]geoSend

	// Only the counters loop touches these.
	counterFails int       // consecutive failed pulls
	lastStored   time.Time // when a batch was last stored
	epochPush    time.Time // when a new counter epoch last made the policies go out again
	vetLogged    time.Time
	pos          counterPos // the stored counters position, once read: only this loop writes it
	posKnown     bool
	pendingSpeed *pendingSpeedOutcome

	// Only the torrent loop touches this: the blocker's state last recorded for the node
	// ("0", "1"; "" until read).
	torrentOn string
	// The stored torrent position, once read or written: only the torrent loop writes it,
	// so it is not asked of PostgreSQL every five seconds.
	torrentAt    counterPos
	torrentKnown bool

	health atomic.Pointer[HealthView]
	alive  liveness // what the addons were told of the node's health (liveness.go)
	online atomic.Pointer[map[string]nodeapi.Online]
	// relayOnline is the relay's open connections by source (the other nodes' cascades),
	// a live view like online.
	relayOnline atomic.Pointer[map[string]int]
	// served is the pin of the certificate in the state the node last took ("" for a public
	// one); nil until it took one from this panel process. Links follow it, not the
	// certificate picked now: a node that has not got the new one yet keeps being pinned.
	served atomic.Pointer[string]
}

type HealthView struct {
	OK    bool
	Error string
	// Code says why the node did not answer (nodeapi.Link*), Params the facts its text
	// names; empty while it answers.
	Code   string
	Params map[string]string
	// LastOK is when the node last answered; zero when it has not since the panel started.
	// Since is when the current failure began.
	LastOK time.Time
	Since  time.Time
	// Skew is the node's clock minus the panel's, the round trip taken into account; nil
	// when the node does not say its time (older nodes) or did not answer.
	Skew      *time.Duration
	Health    nodeapi.Health
	Listeners []nodeapi.ListenerStatus
	// Ports are the listeners' ports in the state the node runs, by name (the relay's too,
	// as nodeapi.RelayListener), when that is the state this panel last applied; nil
	// otherwise. A listener's failure is about this port, not about the row's, which may
	// have moved since.
	Ports     map[string]string
	CheckedAt time.Time
	// Relay is the relay's open connections by the source node's relay user, as of the
	// last counters (the other nodes' cascades through this one); none from older nodes.
	Relay map[string]int
}

// HostPorts is what the node reported as listening on its server in this check; nil when
// the node did not answer or does not say.
func (v HealthView) HostPorts() *nodeapi.HostPorts {
	if !v.OK {
		return nil
	}
	return v.Health.Host
}

func newSyncer(m *Manager, id int64, t Target) *Syncer {
	s := &Syncer{id: id, m: m, node: t.Node, tls: t.TLS, local: t.Local, address: t.Address, log: m.log.With("node", id),
		policiesDirty: make(chan struct{}, 1), stateDirty: make(chan struct{}, 1)}
	empty := map[string]nodeapi.Online{}
	s.online.Store(&empty)
	noRelay := map[string]int{}
	s.relayOnline.Store(&noRelay)
	s.health.Store(&HealthView{Error: "not checked yet"})
	return s
}

func (s *Syncer) PoliciesChanged() { signal(s.policiesDirty) }
func (s *Syncer) SlotsChanged()    { signal(s.stateDirty) }

func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (s *Syncer) Health() HealthView {
	h := *s.health.Load()
	h.Relay = *s.relayOnline.Load()
	return h
}

// version is what the node last reported of its version; "" until it did.
func (s *Syncer) version() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.nodeVersion
}

// Online returns the node's live connection view keyed by slot name.
func (s *Syncer) Online() map[string]nodeapi.Online { return *s.online.Load() }

// run keeps the node in line until ctx ends. State and policies go in one loop, one at a
// time; the counters and the health check have their own, so a node that is slow to
// apply a state does not freeze the traffic accounting or the health the admin sees.
func (s *Syncer) run(ctx context.Context) {
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Add(3)
	go func() {
		defer wg.Done()
		pace.Tick(ctx, 2*time.Second, s.pullCounters)
	}()
	go func() {
		defer wg.Done()
		pace.Tick(ctx, torrentPullEvery, s.pullTorrents)
	}()
	go func() {
		defer wg.Done()
		s.refreshHealth(ctx)
		pace.Tick(ctx, 5*time.Second, s.refreshHealth)
	}()
	s.applyState(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.stateDirty:
			s.applyState(ctx)
		case <-s.policiesDirty:
			// Coalesce bursts (bulk actions) into one push.
			if !pace.Sleep(ctx, 150*time.Millisecond) {
				return
			}
			s.applyPolicyChange(ctx)
		}
	}
}

// ServedPin is the pin of the certificate the node serves, as of the last state it took;
// ok is false before it took one from this panel process.
func (s *Syncer) ServedPin() (pin string, ok bool) {
	if p := s.served.Load(); p != nil {
		return *p, true
	}
	return "", false
}

func (s *Syncer) refreshHealth(ctx context.Context) {
	sent := s.m.now()
	h, err := s.node.Health(ctx)
	view := &HealthView{CheckedAt: s.m.now()}
	prev := s.health.Load()
	view.LastOK = prev.LastOK
	if err != nil {
		s.healthFailed(ctx, view, prev, err)
		return
	}
	view.OK, view.Health, view.Listeners, view.LastOK = true, h, h.Listeners, view.CheckedAt
	if !h.Time.IsZero() {
		// The node read its clock about halfway through the round trip.
		d := h.Time.Sub(sent.Add(view.CheckedAt.Sub(sent) / 2))
		view.Skew = &d
	}
	a := s.answered(view, h)
	if a.relog {
		s.logListeners(h.Listeners, true, false)
	}
	s.observe(ctx, view)
	s.noteStart(h.StartedAt)
	if a.back {
		signal(s.stateDirty)
		signal(s.policiesDirty)
	}
	// A node that lost its state (new volume, crash before saving) reports an older revision.
	// One that was updated holds the state as its old version saved it, without the fields
	// that version did not know, at the same revision.
	if a.updated || h.Revision < a.applied || (a.applied == 0 && h.Revision == 0) {
		s.mu.Lock()
		s.stateKey = 0
		s.mu.Unlock()
		signal(s.stateDirty)
	}
}

// healthFailed records a health check the node did not answer in view.
func (s *Syncer) healthFailed(ctx context.Context, view, prev *HealthView, err error) {
	view.Error, view.Code = err.Error(), nodeapi.Classify(err)
	view.Params = nodeapi.LinkParams(view.Code, s.address, err)
	// A failure that goes on keeps its start; a new one, or another kind, starts now.
	view.Since = view.CheckedAt
	if !prev.OK && prev.Code == view.Code && !prev.Since.IsZero() {
		view.Since = prev.Since
	}
	s.health.Store(view)
	s.observe(ctx, view)
}

// healthAnswer is what a health check the node answered comes to (Syncer.answered).
type healthAnswer struct {
	applied int64 // the revision of the last state the node took from this process
	updated bool  // the node runs another version than at the check before
	back    bool  // the node answers again after it did not
	// relog: listeners its own restart could not start are worth a log line, which the run of
	// tries counts as said (retry.fail).
	relog bool
}

// answered records the health h the node answered with, in view.
func (s *Syncer) answered(view *HealthView, h nodeapi.Health) healthAnswer {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := healthAnswer{applied: s.lastApplied.Revision}
	if a.applied != 0 && h.Revision == a.applied {
		view.Ports = s.ports
		// A listener the node's own restart could not start (it applied its saved state)
		// is tried again as one an apply could not start.
		if down := downListeners(h.Listeners); down != nil && s.relisten.n == 0 {
			a.relog = s.relisten.fail(view.CheckedAt, down)
		}
	}
	a.updated = s.nodeVersion != "" && h.Version != s.nodeVersion
	s.nodeVersion = h.Version
	s.health.Store(view)
	// The node is back: what was held off for it goes out now.
	if a.back = s.retry.down; a.back {
		s.retry.ok()
	}
	return a
}

// noteStart records when the node says it started. A node that restarted may have lost the
// batch it held (a crash before its counters file was written): its next quotas come from
// a snapshot that holds every batch stored, and go out at once.
func (s *Syncer) noteStart(at time.Time) {
	if at.IsZero() {
		return
	}
	s.mu.Lock()
	restarted := !s.nodeStarted.IsZero() && !at.Equal(s.nodeStarted)
	s.nodeStarted = at
	s.mu.Unlock()
	if restarted {
		s.m.mayHaveLost(s.id)
		signal(s.policiesDirty)
	}
}

// downListeners is the listeners of a state the node runs that did not start and may on
// another try (a port another program held), as one error for the pace of the tries
// (Syncer.relisten); nil when there is none. One the node refused by its config is not
// among them: the same state is refused the same way.
func downListeners(ls []nodeapi.ListenerStatus) error {
	var down []string
	for _, l := range ls {
		if !l.OK && l.Code != nodeapi.ListenerRejected {
			down = append(down, l.Name+": "+l.Error)
		}
	}
	if down == nil {
		return nil
	}
	return errors.New(strings.Join(down, "; "))
}

// Warp asks the node how it reaches the internet through WARP; force skips the node's
// minute-old answer.
func (m *Manager) Warp(ctx context.Context, id int64, force bool) (nodeapi.WarpStatus, error) {
	c, err := clientOf[interface {
		Warp(ctx context.Context, force bool) (nodeapi.WarpStatus, error)
	}](m, id)
	if err != nil {
		return nodeapi.WarpStatus{}, err
	}
	return c.Warp(ctx, force)
}

// Probe asks the node how it reaches the internet through one of its outbounds.
func (m *Manager) Probe(ctx context.Context, id int64, proxy string) (nodeapi.ProbeResult, error) {
	c, err := clientOf[interface {
		Probe(ctx context.Context, proxy string) (nodeapi.ProbeResult, error)
	}](m, id)
	if err != nil {
		return nodeapi.ProbeResult{}, err
	}
	return c.Probe(ctx, proxy)
}

// Tunnel opens a stream to addr through node id: the bot reaches Telegram this way when
// the panel's own server cannot. The node lets through only nodeapi.TunnelHosts.
func (m *Manager) Tunnel(ctx context.Context, id int64, addr string) (net.Conn, error) {
	c, err := clientOf[interface {
		Tunnel(ctx context.Context, addr string) (net.Conn, error)
	}](m, id)
	if err != nil {
		return nil, err
	}
	return c.Tunnel(ctx, addr)
}
