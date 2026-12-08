package node

import (
	"context"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mikan/internal/nodeapi"
	"mikan/internal/pace"
)

// Registry holds the panel's view of each slot on this node: its policy, its devices, its
// quotas and traffic pools, its speed group, and the traffic the core counted for it and
// the panel has not stored yet. The core (core.go) counts the bytes and turns users away;
// the registry adds them up across the inbounds of a slot and tells the core whom to keep
// out.
//
// Lock order: batchMu → mu → slot.mu → limitMu; relayMu after batchMu, never with mu.
type Registry struct {
	mu       sync.RWMutex
	byKey    map[string]*slot // slot name and uuid → slot
	byName   map[string]*slot
	shared   map[string]*slot  // listeners with one key for everyone, by listener name
	poolOf   map[string]string // listener name → its traffic pool, when it has one
	inbounds map[string]bool   // listeners with users, name → their users are UUIDs (TUIC)
	retired  []*slot           // removed slots whose counters are not cut yet
	now      func() time.Time
	release  time.Duration

	batchMu sync.Mutex
	epoch   string
	seq     int64
	pending *nodeapi.Counters
	// replays are what the counters file held uncut when the node went down, each the batch
	// the next cut would have been then, oldest first: sent before any new one (restore).
	replays []*nodeapi.Counters

	// The relay (the other nodes' cascades), by the source node's relay user: the bytes no
	// batch has taken yet, and the open connections as of the last drain. Taken after
	// batchMu or on its own, never with mu held.
	relayMu    sync.Mutex
	relayBytes map[string]nodeapi.Traffic
	relayConns map[string]int

	torrentCfg atomic.Pointer[nodeapi.TorrentBlock] // nil: the torrent blocker is off
	torrent    torrents

	ingress atomic.Pointer[ingress] // nil: anyone may connect

	detail atomic.Bool // the sites' sums are on (sites.go)

	shaper *shaper // speed caps and the fair share (shaper.go)

	core    core
	limitMu sync.Mutex
	limits  map[userKey]coreLimit // what the core holds users of inbounds to now
}

// coreLimit is what the core holds a user of an inbound to: kept out, and a traffic budget
// (0: none) the core cuts the user at by itself, to the byte. The budget is what was left
// of the quota the inbound counts to when the panel last sent it (gen); the registry, which
// adds the inbounds up once a second, keeps the slot out once their sum runs it out. The
// speed (bytes/s each way, 0: none) is the ceiling of the user's group, shared through the
// core's speed group by all its slots (shaper.go).
type coreLimit struct {
	out      bool
	budget   int64
	gen      int64
	group    string
	up, down int64
}

type userKey struct{ inbound, user string }

type slot struct {
	name, uuid string
	shared     bool // a listener's one key for everyone: no devices, no counters

	up, down  atomic.Int64 // counted but not yet cut into a batch
	quotaOn   atomic.Bool
	remaining atomic.Int64
	// The torrent blocker: the slot is let alone, or kept out until the panel's ban or
	// the node's own short one ends (unix seconds).
	torrentExempt atomic.Bool
	policyBan     atomic.Int64
	localBan      atomic.Int64

	mu          sync.Mutex
	allowed     bool
	expiresAt   int64
	exhausted   bool            // the main quota: inbounds outside every group, and the groups that count to it (mode main)
	budget      int64           // the main quota left when the panel last sent it
	budgetGen   int64           // moves with every quota the panel sends
	inbounds    map[string]bool // nil = all
	deviceLimit int
	otherIPs    map[string]bool // the slot's devices on other nodes of the panel
	// ips are the slot's devices on this node, each until when it holds its place: the
	// core lists an address while it is connected and for the release time after; one
	// just let in holds a short place until the core lists it.
	ips        map[string]time.Time
	online     nodeapi.Online        // as the core saw the slot at the last drain
	seen       map[seenKey]time.Time // last admitted connection per device and inbound
	seenPruned time.Time
	pools      map[string]*bucket   // traffic pools of the slot, made on first use
	mainPools  map[string]bool      // pools that count to the main quota for this slot
	sites      map[string]*[2]int64 // bytes by site since the last batch, while detail is on

	group atomic.Pointer[group] // the user's speed group; nil before the first policy
}

type seenKey struct{ ip, inbound string }

// activityKeep bounds how far back Activity reports; the panel looks at the last minutes.
const activityKeep = time.Hour

// admitHold is how long a device just let in holds its place before the core lists it.
const admitHold = 5 * time.Second

func NewRegistry(epoch string, seq int64, release time.Duration, now func() time.Time, c core) *Registry {
	return &Registry{byKey: map[string]*slot{}, byName: map[string]*slot{}, epoch: epoch, seq: seq, release: release, now: now,
		torrent: newTorrents(), shaper: newShaper(now), core: c, limits: map[userKey]coreLimit{}}
}

func newSlot(name, uuid string) *slot {
	return &slot{name: name, uuid: uuid, ips: map[string]time.Time{}, seen: map[seenKey]time.Time{}}
}

func (r *Registry) Epoch() string {
	r.batchMu.Lock()
	defer r.batchMu.Unlock()
	return r.epoch
}

// SetSlots replaces the slot set, keeping counters of slots that stay. A removed slot
// leaves the listeners' users on the next patch, and the core closes its connections.
func (r *Registry) SetSlots(list []nodeapi.Slot) {
	r.mu.Lock()
	byName := make(map[string]*slot, len(list))
	byKey := make(map[string]*slot, 2*len(list))
	for _, sl := range list {
		s := r.byName[sl.Name]
		if s == nil || s.uuid != sl.UUID && !paymentUser(sl.Name) {
			s = newSlot(sl.Name, sl.UUID)
		} else if s.uuid != sl.UUID {
			// Payment traffic belongs to the expiry window even if the subscription key rotates.
			s.uuid = sl.UUID
		}
		byName[sl.Name] = s
		byKey[sl.Name] = s
		byKey[sl.UUID] = s
		// The core gives TUIC users in lower case.
		byKey[strings.ToLower(sl.UUID)] = s
	}
	for name, s := range r.byName {
		if byName[name] != s {
			r.retired = append(r.retired, s)
		}
	}
	r.byName, r.byKey = byName, byKey
	r.mu.Unlock()
	r.reconcile()
}

// SetInbounds names the listeners whose users are slots; byUUID marks those that know
// them by UUID (TUIC).
func (r *Registry) SetInbounds(byUUID map[string]bool) {
	r.mu.Lock()
	r.inbounds = byUUID
	r.mu.Unlock()
	r.reconcile()
}

// SetPolicies applies access rules. Slots without a policy are denied.
func (r *Registry) SetPolicies(epoch string, list []nodeapi.Policy) {
	r.batchMu.Lock()
	defer r.batchMu.Unlock()
	// The quotas left are the panel's minus what the node counted since: take in what the
	// core counted until now first.
	r.drain()
	given := make(map[string]nodeapi.Policy, len(list))
	for _, p := range list {
		given[p.Slot] = p
	}
	r.mu.RLock()
	slots := make([]*slot, 0, len(r.byName))
	for _, s := range r.byName {
		slots = append(slots, s)
	}
	r.mu.RUnlock()

	groups := map[string]bool{}
	for _, s := range slots {
		p, ok := given[s.name]
		key := s.name
		if ok && p.Group != "" {
			key = p.Group
		}
		g := r.shaper.group(key)
		groups[key] = true
		var own int64
		if ok && p.SpeedMbps > 0 {
			own = int64(p.SpeedMbps) * mbit
		}
		g.own.Store(own)
		s.group.Store(g)
		s.mu.Lock()
		s.allowed = ok && p.Allowed
		s.expiresAt = p.ExpiresAt
		s.inbounds = nil
		s.deviceLimit = 0
		s.otherIPs = nil
		s.exhausted = false
		s.quotaOn.Store(false)
		s.budget = 0
		s.budgetGen++
		s.torrentExempt.Store(ok && p.TorrentExempt)
		now := r.now().Unix()
		// A ban the panel held and no longer does was lifted there: the node's own short ban
		// for the same catch goes with it.
		if s.policyBan.Load() > now && (!ok || p.BannedUntil <= now) {
			s.localBan.Store(0)
		}
		s.policyBan.Store(0)
		if ok {
			s.policyBan.Store(p.BannedUntil)
			if len(p.Inbounds) > 0 {
				s.inbounds = make(map[string]bool, len(p.Inbounds))
				for _, in := range p.Inbounds {
					s.inbounds[in] = true
				}
			}
			s.deviceLimit = p.DeviceLimit
			if len(p.OtherIPs) > 0 {
				s.otherIPs = make(map[string]bool, len(p.OtherIPs))
				for _, ip := range p.OtherIPs {
					s.otherIPs[ip] = true
				}
			}
			if p.QuotaRemaining >= 0 {
				// Bytes the panel has not seen yet as of BaseSeq still count against the quota.
				after := s.up.Load() + s.down.Load() + r.unseen(epoch, p.BaseSeq, func(c *nodeapi.Counters) nodeapi.Traffic { return c.Slots[s.name] })
				rem := p.QuotaRemaining - after
				s.remaining.Store(rem)
				s.quotaOn.Store(true)
				s.exhausted = rem <= 0
				s.budget = max(rem, 0)
			}
		}
		// Pools: a pool the policy does not name has no limit here, one it names Main counts
		// to the main quota.
		for _, b := range s.pools {
			b.quotaOn.Store(false)
			b.exhausted.Store(false)
		}
		s.mainPools = nil
		if ok {
			for _, pq := range p.Pools {
				if pq.Main {
					if s.mainPools == nil {
						s.mainPools = map[string]bool{}
					}
					s.mainPools[pq.Pool] = true
					continue
				}
				if pq.Remaining < 0 {
					continue
				}
				b := s.poolLocked(pq.Pool)
				after := b.up.Load() + b.down.Load() + r.unseen(epoch, p.BaseSeq, func(c *nodeapi.Counters) nodeapi.Traffic { return c.Pools[s.name][pq.Pool] })
				rem := pq.Remaining - after
				b.remaining.Store(rem)
				b.quotaOn.Store(true)
				b.exhausted.Store(rem <= 0)
				b.budget = max(rem, 0)
			}
		}
		s.mu.Unlock()
	}
	r.shaper.keep(groups)
	r.shaper.share()
	r.reconcile()
}

// ResetSlots closes the open connections of the named slots on every inbound and says how
// many the core closed. Access stays as it is (policy, bans, quotas, devices): the core
// lets the clients in again at once, so they connect anew. A name the node does not know
// closes nothing.
func (r *Registry) ResetSlots(names []string) int {
	var keys []userKey
	r.mu.RLock()
	for _, n := range names {
		s := r.byName[n]
		if s == nil {
			continue
		}
		for in, byUUID := range r.inbounds {
			keys = append(keys, userKey{in, coreUser(s, byUUID)})
		}
	}
	r.mu.RUnlock()
	if len(keys) == 0 {
		return 0
	}
	return r.core.closeConns(keys)
}

// SetShaping turns the node's fair share on or off.
func (r *Registry) SetShaping(s *nodeapi.Shaping) {
	r.shaper.setChannel(s)
	r.reconcile()
}

// Run takes in the core's counters, keeps the core's list of whom to turn away up to date
// (bans run out by themselves) and works the fair share out, every second until ctx ends.
func (r *Registry) Run(ctx context.Context) {
	pace.Tick(ctx, shareEvery, func(context.Context) {
		r.drain()
		r.shaper.share()
		r.reconcile()
	})
}

func (r *Registry) lookup(key string) *slot {
	if key == "" {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.byKey[key]
}

// SetShared names the listeners whose clients carry no user: one key for everyone
// (Shadowsocks-2022, Sudoku, Snell). Their connections go through without a policy or
// limits, and are not counted: no user owns the traffic and the panel has no use for a
// listener's total.
func (r *Registry) SetShared(names []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	next := make(map[string]*slot, len(names))
	for _, n := range names {
		s := r.shared[n]
		if s == nil {
			s = newSlot("~"+n, "")
			s.shared = true
			s.allowed = true
		}
		next[n] = s
	}
	r.shared = next
}

func (r *Registry) sharedSlot(inName string) *slot {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.shared[inName]
}

// admitIn lets a connection of a user in, or says no (nil): the slot is kept out of the
// inbound, or the device would be one over the limit. A device already counted on
// another node is not a new one.
func (r *Registry) admitIn(user, inName, ip string) *slot {
	s := r.lookup(user)
	if user == "" {
		s = r.sharedSlot(inName)
	}
	if s == nil {
		return nil
	}
	if s.shared {
		return s
	}
	now := r.now()
	pool := r.poolOfListener(inName)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.deniedLocked(inName, pool, now) {
		return nil
	}
	if until, ok := s.ips[ip]; !ok || !until.After(now) {
		if s.deviceLimit > 0 && !s.otherIPs[ip] && s.devicesLocked(now) >= s.deviceLimit {
			return nil
		}
	}
	if until := now.Add(admitHold); until.After(s.ips[ip]) {
		s.ips[ip] = until
	}
	s.seen[seenKey{ip, inName}] = now
	if len(s.seen) > 256 && now.Sub(s.seenPruned) >= time.Minute {
		// Activity prunes too, but a panel that never asks must not grow it forever.
		for k, t := range s.seen {
			if now.Sub(t) > activityKeep {
				delete(s.seen, k)
			}
		}
		s.seenPruned = now
	}
	return s
}

// deniedLocked says whether the slot is kept out of an inbound (in traffic pool pool, ""
// for none): not allowed, banned, not one of its inbounds, or the quota the inbound
// counts to has run out. An exhausted pool keeps the slot out of its own inbounds only,
// and so does the main quota.
func (s *slot) deniedLocked(inName, pool string, now time.Time) bool {
	pool = s.quotaOfLocked(pool)
	switch {
	case !s.allowed, s.expiresAt != 0 && now.Unix() >= s.expiresAt, s.banned(now), s.inbounds != nil && !s.inbounds[inName]:
		return true
	case pool != "":
		b := s.pools[pool]
		return b != nil && b.exhausted.Load()
	}
	return s.exhausted
}

// reconcile tells the core what to hold each slot to on each inbound: kept out where it is
// denied (the core closes its open connections and turns new ones away), the budget of the
// quota the inbound counts to, and the speed of the user's group.
func (r *Registry) reconcile() {
	now := r.now()
	want := map[userKey]coreLimit{}
	r.mu.RLock()
	for _, s := range r.byName {
		var group string
		var up, down int64
		if g := s.group.Load(); g != nil && !s.shared {
			group, up, down = g.speedGroup(), g.up.Load(), g.down.Load()
		}
		s.mu.Lock()
		for in, byUUID := range r.inbounds {
			pool := s.quotaOfLocked(r.poolOf[in])
			l := coreLimit{out: s.deniedLocked(in, pool, now), gen: s.budgetGen, group: group, up: up, down: down}
			switch {
			case pool == "" && s.quotaOn.Load():
				l.budget = s.budget
			case pool != "":
				if b := s.pools[pool]; b != nil && b.quotaOn.Load() {
					l.budget = b.budget
				}
			}
			if l.out || l.budget > 0 || l.up > 0 || l.down > 0 {
				want[userKey{in, coreUser(s, byUUID)}] = l
			}
		}
		s.mu.Unlock()
	}
	r.mu.RUnlock()
	r.limitMu.Lock()
	defer r.limitMu.Unlock()
	var remove, fresh []userKey
	set := map[userKey]coreLimit{}
	for k := range r.limits {
		if _, ok := want[k]; !ok {
			remove = append(remove, k)
		}
	}
	for k, l := range want {
		old, had := r.limits[k]
		// A budget taken off (0 after one) is a change too: the core drops the quota it holds.
		sameBudget := old.budget == l.budget && (l.budget == 0 || old.gen == l.gen)
		if had && old.group == l.group && sameSpeed(old.up, l.up) && sameSpeed(old.down, l.down) {
			// A speed a little off what the core holds stays as it is.
			l.up, l.down = old.up, old.down
			if old.out == l.out && sameBudget {
				want[k] = l
				continue
			}
		}
		want[k] = l
		set[k] = l
		// A budget the panel sent anew counts from now; one kept counts on.
		if l.budget > 0 && (!had || old.gen != l.gen || old.budget != l.budget) {
			fresh = append(fresh, k)
		}
	}
	if len(set) > 0 || len(remove) > 0 {
		r.core.limits(set, remove, fresh)
	}
	r.limits = want
}

// drain adds what the core counted since the last drain to the slots and their pools,
// and takes in who is online. A quota that runs out is kept out by the next reconcile.
func (r *Registry) drain() {
	stats := r.core.drain()
	now := r.now()
	type seen struct {
		ips   map[string]time.Time
		conns int
	}
	online := map[*slot]*seen{}
	relay, relayConns := map[string]nodeapi.Traffic{}, map[string]int{}
	r.mu.RLock()
	for _, st := range stats {
		if st.Inbound == nodeapi.RelayListener {
			// The other nodes' cascades: this node's load, not its users', whom the source
			// node counts and holds to their limits.
			t := relay[st.User]
			relay[st.User] = nodeapi.Traffic{Up: t.Up + st.Up, Down: t.Down + st.Down}
			if st.Conns > 0 {
				relayConns[st.User] += int(st.Conns)
			}
			continue
		}
		if _, ok := r.inbounds[st.Inbound]; !ok {
			continue // a listener with no users of the state's
		}
		s := r.byKey[st.User]
		if s == nil {
			s = r.retiredLocked(st.User)
		}
		if s == nil || s.shared {
			continue
		}
		if st.Up != 0 || st.Down != 0 {
			s.countIn(r.poolOf[st.Inbound], st.Up, st.Down)
		}
		o := online[s]
		if o == nil {
			o = &seen{ips: map[string]time.Time{}}
			online[s] = o
		}
		o.conns += int(st.Conns)
		for _, ip := range st.IPs {
			// Connected: holds its place until the next drain at least. Gone: for what is
			// left of the release time.
			until := now.Add(2 * shareEvery)
			if ip.Conns == 0 {
				until = ip.LastSeen.Add(r.release)
			}
			if until.After(o.ips[ip.IP]) {
				o.ips[ip.IP] = until
			}
		}
	}
	slots := values(r.byName)
	r.mu.RUnlock()
	r.relayMu.Lock()
	for user, t := range relay {
		if t.Up == 0 && t.Down == 0 {
			continue
		}
		if r.relayBytes == nil {
			r.relayBytes = map[string]nodeapi.Traffic{}
		}
		cur := r.relayBytes[user]
		r.relayBytes[user] = nodeapi.Traffic{Up: cur.Up + t.Up, Down: cur.Down + t.Down}
	}
	r.relayConns = relayConns
	r.relayMu.Unlock()
	for _, s := range slots {
		o := online[s]
		s.mu.Lock()
		for ip, until := range s.ips {
			if !until.After(now) {
				delete(s.ips, ip)
			}
		}
		s.online = nodeapi.Online{}
		if o != nil {
			for ip, until := range o.ips {
				if !until.After(now) {
					continue
				}
				if until.After(s.ips[ip]) {
					s.ips[ip] = until
				}
				s.online.IPs = append(s.online.IPs, ip)
			}
			sort.Strings(s.online.IPs)
			s.online.Conns = o.conns
		}
		s.mu.Unlock()
	}
}

// retiredLocked is a removed slot by its name or UUID, still owed its last traffic; r.mu
// is held.
func (r *Registry) retiredLocked(user string) *slot {
	for _, s := range r.retired {
		if s.name == user || strings.EqualFold(s.uuid, user) {
			return s
		}
	}
	return nil
}

// Activity reports, per device, when each inbound last let it in. The panel compares
// inbounds: a device that keeps reaching the node's other inbounds but not one of them is
// cut off from that one on the way (a port blocked by DPI), not idle.
func (r *Registry) Activity() nodeapi.Activity {
	r.mu.RLock()
	slots := values(r.byName)
	r.mu.RUnlock()
	cutoff := r.now().Add(-activityKeep)
	type device struct{ slot, ip string }
	byDevice := map[device]*nodeapi.ClientActivity{}
	for _, s := range slots {
		s.mu.Lock()
		for k, t := range s.seen {
			if t.Before(cutoff) {
				delete(s.seen, k)
				continue
			}
			dk := device{s.name, k.ip}
			c := byDevice[dk]
			if c == nil {
				c = &nodeapi.ClientActivity{Slot: s.name, IP: k.ip, Seen: map[string]int64{}}
				byDevice[dk] = c
			}
			c.Seen[k.inbound] = t.Unix()
		}
		s.mu.Unlock()
	}
	out := nodeapi.Activity{Clients: make([]nodeapi.ClientActivity, 0, len(byDevice))}
	for _, c := range byDevice {
		out.Clients = append(out.Clients, *c)
	}
	sort.Slice(out.Clients, func(i, j int) bool {
		a, b := out.Clients[i], out.Clients[j]
		return a.Slot < b.Slot || a.Slot == b.Slot && a.IP < b.IP
	})
	return out
}

func (s *slot) count(up, down int64) {
	if s.shared {
		return
	}
	if up != 0 {
		s.up.Add(up)
	}
	if down != 0 {
		s.down.Add(down)
	}
	if s.quotaOn.Load() && s.remaining.Add(-(up+down)) <= 0 {
		s.exhaust()
	}
}

// exhaust marks the main quota run out; the next reconcile keeps the slot out of the
// inbounds that count to it, while connections to a pool keep going.
func (s *slot) exhaust() {
	s.mu.Lock()
	s.exhausted = true
	s.mu.Unlock()
}

// ConnCount is the users' open connections and UDP sessions as of the last drain.
func (r *Registry) ConnCount() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	n := 0
	for _, s := range r.byName {
		s.mu.Lock()
		n += s.online.Conns
		s.mu.Unlock()
	}
	return n
}

func values(m map[string]*slot) []*slot {
	out := make([]*slot, 0, len(m))
	for _, s := range m {
		out = append(out, s)
	}
	return out
}

// devicesLocked counts the slot's devices on this node and on the panel's other nodes.
func (s *slot) devicesLocked(now time.Time) int {
	n := 0
	for _, until := range s.ips {
		if until.After(now) {
			n++
		}
	}
	for ip := range s.otherIPs {
		if until, ok := s.ips[ip]; !ok || !until.After(now) {
			n++
		}
	}
	return n
}

// bucket counts one traffic pool of a slot: its own bytes and its own quota.
type bucket struct {
	up, down  atomic.Int64
	quotaOn   atomic.Bool
	remaining atomic.Int64
	exhausted atomic.Bool
	budget    int64 // what was left when the panel last sent the quota; slot.mu
}

// poolLocked is the slot's bucket of pool, made on first use; s.mu is held.
func (s *slot) poolLocked(pool string) *bucket {
	if s.pools == nil {
		s.pools = map[string]*bucket{}
	}
	b := s.pools[pool]
	if b == nil {
		b = &bucket{}
		s.pools[pool] = b
	}
	return b
}

// SetPools says which listeners count to which traffic pool; the rest count to the
// main quota.
func (r *Registry) SetPools(poolOf map[string]string) {
	r.mu.Lock()
	r.poolOf = poolOf
	r.mu.Unlock()
}

func (r *Registry) poolOfListener(inName string) string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.poolOf[inName]
}

// quotaOfLocked is the quota a listener of traffic pool pool counts to for the slot: the
// pool's own, or the main quota ("") when the pool is in the slot's main traffic; s.mu is
// held.
func (s *slot) quotaOfLocked(pool string) string {
	if pool != "" && s.mainPools[pool] {
		return ""
	}
	return pool
}

// countIn counts bytes to the slot's traffic pool ("": the main quota) and marks the
// quota run out when it does. A pool in the slot's main traffic counts to the main quota.
func (s *slot) countIn(pool string, up, down int64) {
	if s.shared {
		return
	}
	if g := s.group.Load(); g != nil {
		g.moved(up, down)
	}
	var b *bucket
	if pool != "" {
		s.mu.Lock()
		if pool = s.quotaOfLocked(pool); pool != "" {
			b = s.poolLocked(pool)
		}
		s.mu.Unlock()
	}
	if b == nil {
		s.count(up, down)
		return
	}
	if up != 0 {
		b.up.Add(up)
	}
	if down != 0 {
		b.down.Add(down)
	}
	if b.quotaOn.Load() && b.remaining.Add(-(up+down)) <= 0 {
		b.exhausted.Store(true)
	}
}
