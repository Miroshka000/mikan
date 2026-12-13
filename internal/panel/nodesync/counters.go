package nodesync

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strconv"
	"time"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/db"
)

// storeEvery is how often a node's traffic goes to PostgreSQL. The counters are pulled
// every two seconds for the live view; storing each batch then was a transaction a second
// with two nodes, and the users' rows rewritten with it.
const storeEvery = 10 * time.Second

// failedPullsBlank is how many pulls in a row may fail before the node's live view is
// forgotten: devices a node last reported are not still there once it has gone quiet, and
// would hold places in the device limit on the other nodes.
const failedPullsBlank = 3

type pendingSpeedOutcome struct {
	epoch   string
	seq     int64
	outcome domain.TrafficOutcome
	at      time.Time
}

func (s *Syncer) pullCounters(ctx context.Context) {
	c, err := s.node.Counters(ctx)
	if !s.liveView(c, err) {
		return
	}
	epoch, seq, err := s.countersPos(ctx)
	if err != nil {
		s.log.Error("counters position", "err", err)
		return
	}
	if p := s.pendingSpeed; p != nil {
		s.pendingSpeed = nil
		if p.epoch == epoch && p.seq <= seq {
			s.m.recordSpeedOutcome(p.outcome, p.at)
		}
	}
	if c.Idle && c.Epoch == epoch {
		return // no traffic, nothing cut: only the live view above was of use
	}
	now := s.m.now()
	if !s.batchDue(ctx, c, epoch, seq, now) {
		return
	}
	cfgs, ready := s.m.activeFUPConfigs()
	if !ready {
		// Wait until startup warmup or the first snapshot publishes FUP eligibility so a
		// post-restart batch does not drop fup_traffic_minute rows and advance counters_seq.
		return
	}
	c = s.vet(c, now)
	// See domain.CountTraffic for why READ COMMITTED is enough: batches of different nodes
	// take turns on the users' rows instead of aborting each other.
	var outcome domain.TrafficOutcome
	err = s.m.st.TxRC(ctx, func(q *db.Queries) error {
		var err error
		outcome, err = s.storeBatch(ctx, q, c, epoch, cfgs, now)
		return err
	})
	if err != nil {
		s.posKnown = false // read it again: the transaction may have committed after all
		if len(outcome.UserTraffic) > 0 || outcome.BoostChanged {
			s.pendingSpeed = &pendingSpeedOutcome{epoch: c.Epoch, seq: c.Seq, outcome: outcome, at: now}
		}
		s.log.Error("store counters", "err", err)
		return
	}
	s.pendingSpeed = nil
	s.stored(ctx, c, epoch, now)
	s.m.recordSpeedOutcome(outcome, now)
}

// liveView keeps who the node's counters c say is online, for the live view; false when the
// node did not answer (err). A node that has not answered failedPullsBlank times in a row
// shows nobody.
func (s *Syncer) liveView(c nodeapi.Counters, err error) bool {
	if err != nil {
		if s.counterFails++; s.counterFails >= failedPullsBlank {
			none := map[string]nodeapi.Online{}
			s.online.Store(&none)
			noRelay := map[string]int{}
			s.relayOnline.Store(&noRelay)
		}
		return false
	}
	s.counterFails = 0
	online := c.Online
	if online == nil {
		online = map[string]nodeapi.Online{}
	}
	s.online.Store(&online)
	relayOnline := c.RelayOnline
	if relayOnline == nil {
		relayOnline = map[string]int{}
	}
	s.relayOnline.Store(&relayOnline)
	return true
}

// batchDue says whether the batch c goes to PostgreSQL now, epoch and seq being the position
// of the one stored last; one stored already is acknowledged when its time comes.
func (s *Syncer) batchDue(ctx context.Context, c nodeapi.Counters, epoch string, seq int64, now time.Time) bool {
	// A stored batch is acknowledged once storeInterval has passed since it was stored.
	// Until then the node keeps offering it and cuts nothing new, so what comes meanwhile
	// adds up on the node and goes to PostgreSQL in one batch as soon as it is cut: at most
	// about one interval late, nothing lost or counted twice. The node enforces the quotas
	// itself, the batch it holds included; it is not told to drop it while a state or
	// policies built without it are on their way to it (Manager.mayAck).
	ackDue := now.Sub(s.lastStored) >= s.m.storeInterval
	if c.Epoch == epoch && c.Seq <= seq {
		if (ackDue || s.lastStored.IsZero()) && s.m.mayAck(s.id) {
			_ = s.node.Ack(ctx, c.Epoch, c.Seq)
		}
		return false
	}
	// A node that cut a batch anyway (an older one) keeps it until then.
	return c.Epoch != epoch || s.lastStored.IsZero() || ackDue
}

// storeBatch writes the batch c, which follows the position at epoch, in q.
func (s *Syncer) storeBatch(ctx context.Context, q *db.Queries, c nodeapi.Counters, epoch string, cfgs map[int64]domain.FUPConfig, now time.Time) (domain.TrafficOutcome, error) {
	rows, err := q.SlotOwners(ctx, slotNames(c))
	if err != nil {
		return domain.TrafficOutcome{}, err
	}
	owner := make(map[string]int64, len(rows))
	for _, r := range rows {
		owner[r.SlotName] = r.UserID
	}
	b, renewal := s.trafficBatch(c, owner)
	b.FUPUsers = fupUserSet(cfgs)
	outcome, err := domain.CountTraffic(ctx, q, b, now)
	if err != nil {
		return domain.TrafficOutcome{}, err
	}
	if err := addPaymentTraffic(ctx, q, renewal); err != nil {
		return domain.TrafficOutcome{}, err
	}
	// Each slot's own total, main and pools: what every bound device used.
	if err := countSlots(ctx, q, c, owner); err != nil {
		return domain.TrafficOutcome{}, err
	}
	if err := countSites(ctx, q, c, owner, now); err != nil {
		return domain.TrafficOutcome{}, err
	}
	if err := s.countRelay(ctx, q, c, now); err != nil {
		return domain.TrafficOutcome{}, err
	}
	if c.Epoch != epoch {
		if err := q.SetNodeState(ctx, db.SetNodeStateParams{Key: stateKeyOf("counters_epoch", s.id), Value: c.Epoch}); err != nil {
			return domain.TrafficOutcome{}, err
		}
	}
	return outcome, q.SetNodeState(ctx, db.SetNodeStateParams{Key: stateKeyOf("counters_seq", s.id), Value: strconv.FormatInt(c.Seq, 10)})
}

// slotNames are the slots of the batch c: of the main traffic and of the pools.
func slotNames(c nodeapi.Counters) []string {
	names := make([]string, 0, len(c.Slots)+len(c.Pools))
	for slot := range c.Slots {
		names = append(names, slot)
	}
	for slot := range c.Pools {
		if _, ok := c.Slots[slot]; !ok {
			names = append(names, slot)
		}
	}
	return names
}

// trafficBatch adds the batch c up by user (owner: slot → user), and the renewal keys' by
// user and expiry. Slots of the same user add up. Traffic past the base quota is taken from
// the grants on the batch's transaction: a batch delivered again is skipped before it,
// grants included.
func (s *Syncer) trafficBatch(c nodeapi.Counters, owner map[string]int64) (domain.TrafficBatch, map[[2]int64]int64) {
	b := domain.TrafficBatch{Main: map[int64]domain.Bytes{}, Pools: map[[2]int64]domain.Bytes{}, Node: s.id}
	renewal := map[[2]int64]int64{} // user, expiry → bytes of the renewal keys
	for slot, t := range c.Slots {
		if id, expired, ok := domain.ParsePaymentSlot(slot); ok {
			renewal[[2]int64{id, expired}] += t.Up + t.Down
			continue
		}
		if uid, ok := owner[slot]; ok {
			cur := b.Main[uid]
			b.Main[uid] = domain.Bytes{Up: cur.Up + t.Up, Down: cur.Down + t.Down}
		}
	}
	// Pool traffic counts to the pool, not to the main quota; the statistics take all.
	for slot, pools := range c.Pools {
		uid, ok := owner[slot]
		if !ok {
			continue
		}
		for pool, t := range pools {
			id, err := strconv.ParseInt(pool, 10, 64)
			if err != nil {
				continue
			}
			k := [2]int64{uid, id}
			cur := b.Pools[k]
			b.Pools[k] = domain.Bytes{Up: cur.Up + t.Up, Down: cur.Down + t.Down}
		}
	}
	return b, renewal
}

// countRelay adds what the relay of the batch c carried for the other nodes' cascades: this
// node's load alone, as the source nodes counted it for their users.
func (s *Syncer) countRelay(ctx context.Context, q *db.Queries, c nodeapi.Counters, now time.Time) error {
	var relayUp, relayDown int64
	for _, t := range c.Relay {
		relayUp, relayDown = relayUp+t.Up, relayDown+t.Down
	}
	if relayUp == 0 && relayDown == 0 {
		return nil
	}
	return q.AddNodeRelayTraffic(ctx, db.AddNodeRelayTrafficParams{NodeID: s.id, Hour: now.Unix() / 3600, Day: now.Unix() / 86400, Up: relayUp, Down: relayDown})
}

// stored records that the batch c, which followed the position at epoch, is stored: it is
// acknowledged at once when nothing holds it, and a new counter epoch re-bases the quotas.
func (s *Syncer) stored(ctx context.Context, c nodeapi.Counters, epoch string, now time.Time) {
	s.pos, s.posKnown = counterPos{epoch: c.Epoch, seq: c.Seq}, true
	s.lastStored = now
	s.m.noteBatch(s.id)
	// An idle reply has no batch behind it: there is nothing for the node to drop, and it
	// would answer the acknowledgement with stale_ack. A stored batch otherwise waits for
	// its acknowledgement until storeInterval is over (batchDue); with none, it goes at once.
	if !c.Idle && s.m.storeInterval <= 0 && s.m.mayAck(s.id) {
		if err := s.node.Ack(ctx, c.Epoch, c.Seq); err != nil {
			s.log.Warn("ack counters", "err", err)
		}
	}
	if c.Epoch != epoch && now.Sub(s.epochPush) >= 30*time.Second {
		// The node started a new counter epoch (fresh volume): re-base its quotas. The
		// policy loop does it, so no two pushes run at once; a node that keeps changing
		// its epoch gets one push in half a minute, not one per batch.
		s.epochPush = now
		signal(s.policiesDirty)
	}
}

// What a node can have carried for one slot between two stored batches: 2.5 GB/s, 20
// Gbit/s, for as long as it has been (and at least ten minutes). Nothing a node reports
// is trusted beyond that: a node is a server somebody else may run.
const maxBytesPerSecond = 2_500_000_000

// vet drops what a node cannot have carried: negative amounts, which would take usage
// from a user and give it to another, and amounts beyond what the link allows. The batch
// itself is still stored and acknowledged, or the node would offer it again for ever.
func (s *Syncer) vet(c nodeapi.Counters, now time.Time) nodeapi.Counters {
	window := 10 * time.Minute
	if !s.lastStored.IsZero() {
		window = max(window, now.Sub(s.lastStored))
	} else {
		window = 7 * 24 * time.Hour // the panel was not running for who knows how long
	}
	limit := int64(window.Seconds()) * maxBytesPerSecond
	sane := func(t nodeapi.Traffic) bool {
		return t.Up >= 0 && t.Down >= 0 && t.Up <= limit && t.Down <= limit
	}
	var dropped []string
	c.Slots, dropped = vetTraffic(c.Slots, sane, "", dropped)
	if len(c.Pools) > 0 {
		c.Pools, dropped = vetPools(c.Pools, sane, dropped)
	}
	if len(c.Relay) > 0 {
		c.Relay, dropped = vetTraffic(c.Relay, sane, nodeapi.RelayListener+"/", dropped)
	}
	if len(dropped) > 0 && now.Sub(s.vetLogged) >= time.Minute {
		s.vetLogged = now
		sort.Strings(dropped)
		s.log.Warn("the node reported traffic it cannot have carried: ignored", "slots", len(dropped), "first", dropped[0])
	}
	return c
}

// vetTraffic keeps of traffic, by slot, by one slot's pool or by the relay's source, what sane
// lets through; the rest goes to dropped by its key, after prefix.
func vetTraffic(traffic map[string]nodeapi.Traffic, sane func(nodeapi.Traffic) bool, prefix string, dropped []string) (map[string]nodeapi.Traffic, []string) {
	kept := make(map[string]nodeapi.Traffic, len(traffic))
	for key, t := range traffic {
		if sane(t) {
			kept[key] = t
		} else {
			dropped = append(dropped, prefix+key)
		}
	}
	return kept, dropped
}

// vetPools keeps of pools, by slot and pool, what sane lets through, and a slot left with
// none goes; the rest goes to dropped as slot/pool.
func vetPools(pools map[string]map[string]nodeapi.Traffic, sane func(nodeapi.Traffic) bool, dropped []string) (map[string]map[string]nodeapi.Traffic, []string) {
	kept := make(map[string]map[string]nodeapi.Traffic, len(pools))
	for slot, byPool := range pools {
		var inSlot map[string]nodeapi.Traffic
		inSlot, dropped = vetTraffic(byPool, sane, slot+"/", dropped)
		if len(inSlot) > 0 {
			kept[slot] = inSlot
		}
	}
	return kept, dropped
}

// countersPos is the stored counters position. Only this loop writes it (a removed node's
// rows go with its syncer), so it is read from PostgreSQL once and then kept, instead of
// two reads every two seconds per node.
func (s *Syncer) countersPos(ctx context.Context) (string, int64, error) {
	if s.posKnown {
		return s.pos.epoch, s.pos.seq, nil
	}
	epoch, seq, err := s.readCountersPos(ctx)
	if err != nil {
		return "", 0, err
	}
	s.pos, s.posKnown = counterPos{epoch: epoch, seq: seq}, true
	return epoch, seq, nil
}

func (s *Syncer) readCountersPos(ctx context.Context) (string, int64, error) {
	epoch, err := s.m.st.Q.GetNodeState(ctx, stateKeyOf("counters_epoch", s.id))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", 0, err
	}
	raw, err := s.m.st.Q.GetNodeState(ctx, stateKeyOf("counters_seq", s.id))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", 0, err
	}
	seq, _ := strconv.ParseInt(raw, 10, 64)
	return epoch, seq, nil
}

// countSlots adds a batch to the slots' own totals (slot_traffic): a bound device's slot
// is the device, so the card can say what each one used. Slots of nobody are left out,
// as the users' counters leave them out.
func countSlots(ctx context.Context, q *db.Queries, c nodeapi.Counters, owner map[string]int64) error {
	sum := map[string]nodeapi.Traffic{}
	for slot, t := range c.Slots {
		sum[slot] = nodeapi.Traffic{Up: t.Up, Down: t.Down}
	}
	for slot, pools := range c.Pools {
		cur := sum[slot]
		for _, t := range pools {
			cur.Up, cur.Down = cur.Up+t.Up, cur.Down+t.Down
		}
		sum[slot] = cur
	}
	var p db.AddSlotsTrafficParams
	for slot, t := range sum {
		if _, ok := owner[slot]; !ok || t.Up == 0 && t.Down == 0 {
			continue
		}
		p.Names, p.Up, p.Down = append(p.Names, slot), append(p.Up, t.Up), append(p.Down, t.Down)
	}
	if len(p.Names) == 0 {
		return nil
	}
	return q.AddSlotsTraffic(ctx, p)
}

// countSites keeps a batch's bytes by site, by subscription and day, in one statement. What
// a node could not have sent (too many sites, a name past the DNS bound, a negative or
// absurd amount) is dropped; the rest of the batch counts as ever.
func countSites(ctx context.Context, q *db.Queries, c nodeapi.Counters, owner map[string]int64, now time.Time) error {
	type userSite struct {
		user int64
		site string
	}
	sum := map[userSite]nodeapi.Traffic{}
	for slot, sites := range c.Sites {
		uid, ok := owner[slot]
		if !ok || len(sites) > domain.MaxSitesPerSlot {
			continue
		}
		for site, t := range sites {
			if !siteCountable(site, t) {
				continue
			}
			k := userSite{uid, site}
			s := sum[k]
			s.Up, s.Down = s.Up+t.Up, s.Down+t.Down
			sum[k] = s
		}
	}
	if len(sum) == 0 {
		return nil
	}
	p := db.AddUserSitesParams{Day: domain.SiteDay(now)}
	for k, t := range sum {
		p.UserIds, p.Sites = append(p.UserIds, k.user), append(p.Sites, k.site)
		p.Up, p.Down = append(p.Up, t.Up), append(p.Down, t.Down)
	}
	return q.AddUserSites(ctx, p)
}

// siteCountable says whether a node could have sent this site's count: a name within the DNS
// bound and amounts a day of the fastest link could carry.
func siteCountable(site string, t nodeapi.Traffic) bool {
	const maxDay = maxBytesPerSecond * 86400
	return site != "" && len(site) <= 253 && t.Up >= 0 && t.Down >= 0 && t.Up <= maxDay && t.Down <= maxDay
}
