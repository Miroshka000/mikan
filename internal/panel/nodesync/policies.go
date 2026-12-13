package nodesync

import (
	"cmp"
	"context"
	"slices"
	"sort"
	"strconv"
	"time"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/model"
	"mikan/internal/panel/store/db"
)

// policiesStale says whether it is time to send the policies although nothing in them
// changed. What the node holds goes out of date by itself, as the user's traffic on the
// other nodes counts against the same quota, and a node sums only its own.
//
// The list goes whole, not what changed in it: each push sets every policy the node keeps,
// so one lost or refused is mended by the next, and the node takes policies one way only.
// What changed in the meantime is the quota of everyone with traffic on any node, which a
// list of changes would carry as well.
func (s *Syncer) policiesStale(now time.Time) bool {
	every := 5 * time.Minute
	if len(s.m.Syncers()) > 1 {
		every = time.Minute
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return now.Sub(s.lastPush) >= every
}

// pushPolicies sends the policies now, changed or not: a state applied or a policy changed
// wants them on the node at once.
func (s *Syncer) pushPolicies(ctx context.Context) {
	snap, err := s.m.snapshot(ctx, s.id)
	if err != nil {
		s.log.Error("build policies", "err", err)
		return
	}
	defer s.m.unpin(s.id)
	epoch, ps, _, _ := s.policiesFrom(snap)
	s.sendPolicies(ctx, epoch, ps, true)
}

func (s *Syncer) sendPolicies(ctx context.Context, epoch string, ps []nodeapi.Policy, force bool) {
	key := nodeapi.PolicyShape(ps)
	now := s.m.now()
	s.mu.Lock()
	unchanged := key == s.policyKey && !force
	// A node that does not answer would not take these either.
	down := s.retry.unreachable(now)
	s.mu.Unlock()
	if unchanged || down {
		return
	}
	if err := s.node.SetPolicies(ctx, epoch, ps); err != nil {
		s.mu.Lock()
		log := s.retry.fail(now, err)
		s.mu.Unlock()
		if log {
			s.log.Warn("push policies", "err", err)
		}
		return
	}
	s.mu.Lock()
	s.policyKey = key
	s.lastPush = now
	s.mu.Unlock()
}

// policiesFrom builds the policies from one snapshot: the quotas refer to the counters
// position read with them. They are the same slots on every node; what differs is the
// counter position the quota refers to, the inbounds that exist here and the devices seen
// elsewhere. A user has the own slot and one per bound device: all of them get the user's
// rules, and the device limit counts the user's devices under all of them.
func (s *Syncer) policiesFrom(snap *snapshot) (epoch string, out []nodeapi.Policy, slotUser map[string]int64, payment *nodeapi.PaymentAccess) {
	pos := snap.counters[s.id]
	epoch, seq := pos.epoch, pos.seq
	slotUser, slotsOf := slotUsers(snap)
	here, inPool := s.inboundsHere(snap)
	shut := shutInbounds(snap, inPool)
	others := s.m.otherIPs(s.id, slotUser)
	now := s.m.now()
	grants := snap.grants
	groupsHere := make([]int64, 0, len(inPool))
	for id := range inPool {
		groupsHere = append(groupsHere, id)
	}
	slices.Sort(groupsHere)
	rows := map[int64][]db.UserPool{}
	for _, up := range snap.pools {
		rows[up.UserID] = append(rows[up.UserID], up)
	}
	for _, u := range snap.users {
		names := slotsOf[u.ID]
		sort.Strings(names)
		access := domain.AccessOf(u, snap.servers.Of(u))
		var effFUP *domain.FUPConfig
		if cfg, ok := snap.effFUP[u.ID]; ok {
			effFUP = &cfg
		}
		var boostPtr *db.UserBoost
		if b, ok := snap.boosts[u.ID]; ok {
			boostPtr = &b
		}
		speedMbps := int(s.m.speed.ResolveEffectiveSpeed(u, effFUP, boostPtr, now).EffectiveMbps)
		for _, name := range names {
			p := userPolicy(u, grants.Main(u.ID), name, seq, now, here, access, shut[u.ID], others[name], speedMbps)
			if snap.payment.InboundID != 0 && u.ExpiresAt.Valid {
				p.ExpiresAt = u.ExpiresAt.Int64
			}
			p.Pools = userPoolQuotas(u.ID, rows[u.ID], groupsHere, p.QuotaRemaining, grants)
			p.TorrentExempt = snap.torrent.IsExempt(u.ID)
			if !p.TorrentExempt {
				// A user added to the exemptions after a catch is let in at once.
				p.BannedUntil = snap.bans[u.ID]
			}
			out = append(out, p)
		}
	}
	if in, ok := s.paymentInbound(snap); ok {
		var ps []nodeapi.Policy
		payment, ps = s.paymentAccess(snap, in.Name, now)
		out = append(out, ps...)
	}
	return epoch, out, slotUser, payment
}

// slotUsers are the users of the snapshot's slots, slot → user, and each user's slots.
func slotUsers(snap *snapshot) (map[string]int64, map[int64][]string) {
	slotUser := make(map[string]int64, len(snap.owners))
	slotsOf := map[int64][]string{}
	for _, o := range snap.owners {
		slotUser[o.SlotName] = o.UserID
		slotsOf[o.UserID] = append(slotsOf[o.UserID], o.SlotName)
	}
	return slotUser, slotsOf
}

// inboundsHere are the node's inbounds in the snapshot, by id, and each server group's among
// them.
func (s *Syncer) inboundsHere(snap *snapshot) ([]db.Inbound, map[int64][]int64) {
	here := domain.NodeInbounds(snap.inbounds, s.id)
	inPool := map[int64][]int64{} // pool → its inbounds on this node
	for _, in := range here {
		if in.PoolID.Valid {
			inPool[in.PoolID.Int64] = append(inPool[in.PoolID.Int64], in.ID)
		}
	}
	slices.SortFunc(here, func(a, b db.Inbound) int { return cmp.Compare(a.ID, b.ID) })
	return here, inPool
}

// shutInbounds are the inbounds here each user's tariff leaves out, through the server groups
// they are in (inPool: each group's inbounds here).
func shutInbounds(snap *snapshot, inPool map[int64][]int64) map[int64]map[int64]bool {
	shut := map[int64]map[int64]bool{}
	for _, up := range snap.pools {
		if up.Mode != domain.PoolClosed {
			continue
		}
		for _, id := range inPool[up.PoolID] {
			if shut[up.UserID] == nil {
				shut[up.UserID] = map[int64]bool{}
			}
			shut[up.UserID][id] = true
		}
	}
	return shut
}

// userPolicy is the user's rules for one of the user's slots; grants is what is left of
// the user's main grants, added to the quota, here the node's inbounds by id, access what
// the user may connect to (the card's protocols, its group's or its tariff's servers) and shut the
// inbounds here the user's tariff leaves out (a closed group).
func userPolicy(u db.User, grants int64, name string, seq int64, now time.Time, here []db.Inbound, access domain.Access, shut map[int64]bool, otherIPs []string, speedMbps int) nodeapi.Policy {
	// A user whose main traffic ran out still gets in: the node turns away the inbounds that
	// count to it (outside every group, or in one in the main traffic; QuotaRemaining 0) and
	// keeps the groups with traffic of their own left.
	state := domain.State(u, grants, now)
	p := nodeapi.Policy{Slot: name, Allowed: domain.CanConnect(state) || state == domain.StateLimited, BaseSeq: seq, OtherIPs: otherIPs,
		QuotaRemaining: model.TrafficLeft(u.TrafficLimit, u.UsedUp+u.UsedDown, grants),
		DeviceLimit:    domain.EffectiveIPLimit(u),
		SpeedMbps:      speedMbps}
	// The user's devices are slots of their own: they share the user's speed and the
	// node's fair share as one.
	p.Group = strconv.FormatInt(u.ID, 10)
	// No list is "all": anything less is spelled out.
	if !access.Everything() || len(shut) > 0 {
		for _, in := range here {
			if access.Allows(in) && !shut[in.ID] {
				p.Inbounds = append(p.Inbounds, in.Name)
			}
		}
		// A user limited to other nodes' inbounds gets none here.
		if len(p.Inbounds) == 0 {
			p.Allowed = false
		}
	}
	return p
}

// userPoolQuotas are a user's quotas in the server groups that have inbounds on this node
// (here): a group with a limit of its own gets what is left of it, with the group's
// grants; a group in the main traffic is said to count there (Main), with what is left of
// the main traffic for nodes that do not know Main. A group without a limit or closed is
// not listed: it has no quota (a closed one is out of the slot's inbounds already).
func userPoolQuotas(userID int64, rows []db.UserPool, here []int64, mainLeft int64, grants domain.GrantsLeft) []nodeapi.PoolQuota {
	var out []nodeapi.PoolQuota
	for _, id := range here {
		p, mode := domain.UserPoolOf(rows, id)
		pool := strconv.FormatInt(id, 10)
		switch mode {
		case domain.PoolOwn:
			left := model.TrafficLeft(p.TrafficLimit, p.UsedUp+p.UsedDown, grants.Pool(userID, id))
			out = append(out, nodeapi.PoolQuota{Pool: pool, Remaining: left})
		case domain.PoolMain:
			out = append(out, nodeapi.PoolQuota{Pool: pool, Remaining: mainLeft, Main: true})
		}
	}
	return out
}
