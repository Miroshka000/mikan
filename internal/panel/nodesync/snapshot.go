package nodesync

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
	"sync"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/exitdns"
	"mikan/internal/panel/filters"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/torrent"
)

// snapshot is what the nodes' states and policies are built from: the same tables for
// every node, read once and shared by the syncers, in one REPEATABLE READ transaction. The
// users' counters and the nodes' counters positions come from the same moment: a quota
// "as of BaseSeq" then holds exactly the batches up to BaseSeq, none twice, none missing.
type snapshot struct {
	changes uint64           // Manager.changes when it was read
	batches map[int64]uint64 // each node's stored batches when it was read: it holds at least these

	users       []db.User
	owners      []db.ListSlotUsersRow
	inbounds    []db.Inbound
	addresses   addresses // the inbounds' addresses for clients and the groups' own
	slots       []db.Slot
	grants      domain.GrantsLeft
	pools       []db.UserPool
	effFUP      map[int64]domain.FUPConfig
	boosts      map[int64]db.UserBoost
	servers     domain.ServerBook // what every user stands on: its group's or its tariff's servers
	counters    map[int64]counterPos
	torrent     torrent.Config
	bans        map[int64]int64 // user → when the torrent blocker's ban ends (unix)
	filters     filters.Config  // with the ingress lists in the deny list (Ingress.Merged)
	exitDNS     exitdns.Config
	detail      bool // the nodes sum the bytes by site
	payment     domain.PaymentAccess
	paymentPage string
	paymentUsed map[[2]int64]int64

	// lists keeps the ingress lists' networks from one snapshot to the next: each snapshot
	// hands it on, so a list is read again only when its download changed.
	lists *filters.ListsCache

	audOnce sync.Once
	aud     *audience
}

// audience resolves the clients the nodes' rules name, from this snapshot's users: built
// once, by the first syncer whose rules name any.
func (s *snapshot) audience() *audience {
	s.audOnce.Do(func() { s.aud = newAudience(s.users, s.owners, s.servers) })
	return s.aud
}

type counterPos struct {
	epoch string
	seq   int64
}

// snapshot returns the shared snapshot for node's syncer, reading a new one when anything
// it holds may have changed: a change the API or the upkeep announced, or a batch of this
// node the node may have dropped since, or is to drop (nodeBatches). A batch the node
// still holds needs no new read, as the node counts what came after BaseSeq against the
// quotas itself; the batches of the other nodes reach this node's quotas with the next
// snapshot, as they always did. So the nodes' batches, stored every few seconds, leave the
// snapshot to all.
//
// The snapshot comes pinned for node: until unpin, the node is not told to drop a batch the
// snapshot does not hold, so what is built on it stays exact on its way to the node.
func (m *Manager) snapshot(ctx context.Context, node int64) (*snapshot, error) {
	m.snapMu.Lock()
	defer m.snapMu.Unlock()
	if s := m.snap; s != nil && s.changes == m.changes.Load() && m.pin(node, s.batches[node]) {
		return s, nil
	}
	// Taken before the read, the node pinned at what it stored by then: what moves during
	// the read makes the next caller read again, and the node keeps what the read may miss.
	changes, batches := m.changes.Load(), m.storedPinning(node)
	lists := filters.NewListsCache()
	if m.snap != nil {
		lists = m.snap.lists
	}
	s, err := m.readSnapshot(ctx, lists)
	if err != nil {
		m.unpin(node)
		return nil, err
	}
	if err := m.speed.SyncConfigs(ctx, m.st.Q, s.effFUP, m.now()); err != nil {
		// Never block unrelated node updates on a FUP history refill: keep the previous
		// coherent FUP config map for this snapshot; the next upkeep pass retries it.
		m.log.Warn("sync fup configs", "err", err)
		s.effFUP, _ = m.activeFUPConfigs()
	}
	s.changes, s.batches = changes, batches
	m.snap = s
	return s, nil
}

func (m *Manager) readSnapshot(ctx context.Context, lists *filters.ListsCache) (s *snapshot, err error) {
	tx, err := m.st.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	q := m.st.Q.WithTx(tx)
	s = &snapshot{counters: map[int64]counterPos{}, bans: map[int64]int64{}, boosts: map[int64]db.UserBoost{}, lists: lists}
	if s.users, err = q.ListUsers(ctx); err != nil {
		return nil, err
	}
	spRows, err := q.ListTariffSpeedPolicies(ctx)
	if err != nil {
		return nil, err
	}
	tariffFUP := make(map[int64]*domain.FUPConfig, len(spRows))
	for _, r := range spRows {
		if cfg := domain.DecodeFUP(r.Fup); cfg != nil {
			tariffFUP[r.ID] = cfg
		}
	}
	s.effFUP = effectiveFUPMap(s.users, tariffFUP)
	bRows, err := q.ListUserBoosts(ctx)
	if err != nil {
		return nil, err
	}
	for _, b := range bRows {
		s.boosts[b.UserID] = b
	}
	if s.owners, err = q.ListSlotUsers(ctx); err != nil {
		return nil, err
	}
	if s.inbounds, err = q.ListInbounds(ctx); err != nil {
		return nil, err
	}
	if s.addresses, err = loadAddresses(ctx, q, s.inbounds); err != nil {
		return nil, err
	}
	if s.slots, err = q.ListSlots(ctx); err != nil {
		return nil, err
	}
	if s.grants, err = domain.LoadGrantsLeft(ctx, q, m.now()); err != nil {
		return nil, err
	}
	if s.pools, err = q.ListAllUserPools(ctx); err != nil {
		return nil, err
	}
	if s.servers, err = domain.LoadServerBook(ctx, q); err != nil {
		return nil, err
	}
	if s.torrent, err = torrent.Load(ctx, settings.New(q)); err != nil {
		return nil, err
	}
	if s.filters, err = filters.Load(ctx, settings.New(q)); err != nil {
		return nil, err
	}
	if err := s.lists.Merge(ctx, q, &s.filters); err != nil {
		return nil, err
	}
	if s.exitDNS, err = exitdns.Load(ctx, settings.New(q)); err != nil {
		return nil, err
	}
	if s.detail, err = settings.New(q).On(ctx, settings.TrafficDetail); err != nil {
		return nil, err
	}
	set := settings.New(q)
	if s.payment, err = domain.LoadPaymentAccess(ctx, set); err != nil {
		return nil, err
	}
	if s.payment.InboundID != 0 {
		ep, err := set.SubEndpoint(ctx)
		if err != nil {
			return nil, err
		}
		s.paymentPage = ep.URL()
		// The traffic of every expiry a window may still be open for.
		rows, err := q.ListPaymentAccessTraffic(ctx, m.now().Unix()-domain.PaymentAccessMaxDays*86400)
		if err != nil {
			return nil, err
		}
		s.paymentUsed = make(map[[2]int64]int64, len(rows))
		for _, row := range rows {
			s.paymentUsed[[2]int64{row.UserID, row.ExpiredAt}] = row.Bytes
		}
	}
	if s.torrent.Enabled {
		bans, err := q.ActiveTorrentBans(ctx, m.now().Unix())
		if err != nil {
			return nil, err
		}
		for _, b := range bans {
			s.bans[b.UserID] = b.BannedUntil
		}
	}
	rows, err := q.CountersPositions(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		name, rawID, _ := strings.Cut(r.Key, "/")
		id, err := strconv.ParseInt(rawID, 10, 64)
		if err != nil {
			continue
		}
		pos := s.counters[id]
		switch name {
		case "counters_epoch":
			pos.epoch = r.Value
		case "counters_seq":
			pos.seq, _ = strconv.ParseInt(r.Value, 10, 64)
		}
		s.counters[id] = pos
	}
	return s, tx.Commit()
}

// nodeBatches is what the panel knows of one node's traffic batches, as counts of the
// batches stored since the panel started, the measure of what a snapshot holds
// (snapshot.batches).
//
// The node counts a batch against the quotas until it is told to drop it (Ack): a quota as
// of an older BaseSeq is still exact while the node holds every batch after it. So a
// snapshot stays good for the node as long as it holds the batches the node may have
// dropped, and while a state or policies built on one are on their way (pinned), the node
// is not told to drop a batch the snapshot does not hold.
type nodeBatches struct {
	stored uint64 // batches stored
	acked  uint64 // stored when the node was last told to drop its batch: it may hold none of these
	// waiting is stored when the pin kept an acknowledgement back: the node's next snapshot
	// holds that batch, so its next turn lets the acknowledgement go.
	waiting uint64
	pin     uint64 // what the pinned snapshot holds
	pinned  bool
}

// batchesLocked is node's entry; the caller holds batchMu.
func (m *Manager) batchesLocked(node int64) *nodeBatches {
	b := m.batches[node]
	if b == nil {
		b = &nodeBatches{}
		m.batches[node] = b
	}
	return b
}

// noteBatch records that a traffic batch of node was stored.
func (m *Manager) noteBatch(node int64) {
	m.batchMu.Lock()
	m.batchesLocked(node).stored++
	m.batchMu.Unlock()
}

// storedPinning is every node's stored batches, node pinned at its own: a snapshot read
// from now holds them.
func (m *Manager) storedPinning(node int64) map[int64]uint64 {
	m.batchMu.Lock()
	defer m.batchMu.Unlock()
	out := make(map[int64]uint64, len(m.batches))
	for id, b := range m.batches {
		out[id] = b.stored
	}
	b := m.batchesLocked(node)
	b.pin, b.pinned = b.stored, true
	return out
}

// pin pins a snapshot that holds n of node's batches for node, if it holds every batch the
// node may have dropped or is waiting to drop; false if it does not.
func (m *Manager) pin(node int64, n uint64) bool {
	m.batchMu.Lock()
	defer m.batchMu.Unlock()
	b := m.batchesLocked(node)
	if max(b.acked, b.waiting) > n {
		return false
	}
	b.pin, b.pinned = n, true
	return true
}

// unpin ends the pin of the snapshot node's state or policies were built on, once they
// went to the node or will not.
func (m *Manager) unpin(node int64) {
	m.batchMu.Lock()
	m.batchesLocked(node).pinned = false
	m.batchMu.Unlock()
}

// mayAck says whether node may be told to drop its stored batch now: not while the
// snapshot pinned for it does not hold the batch. When it may, the batch counts as dropped
// from here on, whether the node gets the word or not.
func (m *Manager) mayAck(node int64) bool {
	m.batchMu.Lock()
	defer m.batchMu.Unlock()
	b := m.batchesLocked(node)
	if b.pinned && b.stored > b.pin {
		b.waiting = b.stored
		return false
	}
	b.acked = b.stored
	return true
}

// mayHaveLost records that node restarted and may have lost the batches it held: its next
// state and policies come from a snapshot that holds every batch stored.
func (m *Manager) mayHaveLost(node int64) {
	m.batchMu.Lock()
	b := m.batchesLocked(node)
	b.acked = b.stored
	m.batchMu.Unlock()
}
