package node

import (
	"maps"
	"slices"

	"mikan/internal/nodeapi"
)

// seqAfterCrash is how far restore moves the batch counter on: far more batches than the
// counters file can be behind (one is cut at most every couple of seconds, the file is
// written every ten).
const seqAfterCrash = 100_000

// unseen is the bytes of the batches the panel has not stored as of baseSeq (of the epoch
// the policies came with): the outstanding one and the replay of a restart. get picks the
// traffic of one slot or pool from a batch. The caller holds batchMu.
func (r *Registry) unseen(epoch string, baseSeq int64, get func(*nodeapi.Counters) nodeapi.Traffic) int64 {
	var n int64
	for _, b := range append([]*nodeapi.Counters{r.pending}, r.replays...) {
		if b != nil && (epoch != r.epoch || b.Seq > baseSeq) {
			t := get(b)
			n += t.Up + t.Down
		}
	}
	return n
}

// Counters returns the outstanding batch, cutting a new one if the previous was acked.
func (r *Registry) Counters() nodeapi.Counters {
	r.batchMu.Lock()
	defer r.batchMu.Unlock()
	r.drain()
	r.reconcile()
	// What the file held when the node went down goes out first, as the batch it would have
	// been (restore).
	if r.pending == nil && len(r.replays) > 0 {
		r.pending, r.replays = r.replays[0], r.replays[1:]
	}
	r.mu.Lock()
	current := values(r.byName)
	var retired []*slot
	if r.pending == nil {
		retired, r.retired = r.retired, nil
	}
	r.mu.Unlock()

	batch := r.pending
	if batch == nil {
		batch = r.cut(slices.Concat(current, retired))
	}
	return r.withLiveView(*batch, current)
}

// cut takes the bytes no batch has taken yet, of the slots in all and of the relay, into a
// new batch, outstanding from now on, or into the idle reply when there are none. The
// caller holds batchMu.
func (r *Registry) cut(all []*slot) *nodeapi.Counters {
	b := &nodeapi.Counters{Epoch: r.epoch, Seq: r.seq + 1, Slots: map[string]nodeapi.Traffic{}}
	for _, s := range all {
		s.cutInto(b)
	}
	r.relayMu.Lock()
	b.Relay, r.relayBytes = r.relayBytes, nil
	r.relayMu.Unlock()
	// A batch without traffic is not cut: it would cost the panel a transaction every
	// couple of seconds to learn nothing. The reply says Idle, so the panel keeps to
	// the live view; an older panel takes it for the last batch again and drops it.
	if len(b.Slots) > 0 || len(b.Pools) > 0 || len(b.Sites) > 0 || len(b.Relay) > 0 {
		r.seq = b.Seq
		r.pending = b
	} else {
		b.Seq, b.Idle = r.seq, true
	}
	return b
}

// cutInto moves what the slot counted since the last batch into b, its bytes by site and by
// traffic pool too.
func (s *slot) cutInto(b *nodeapi.Counters) {
	up, down := s.up.Swap(0), s.down.Swap(0)
	if up != 0 || down != 0 {
		t := b.Slots[s.name]
		b.Slots[s.name] = nodeapi.Traffic{Up: t.Up + up, Down: t.Down + down}
	}
	s.mu.Lock()
	for site, t := range s.sites {
		if b.Sites == nil {
			b.Sites = map[string]map[string]nodeapi.Traffic{}
		}
		if b.Sites[s.name] == nil {
			b.Sites[s.name] = map[string]nodeapi.Traffic{}
		}
		cur := b.Sites[s.name][site]
		b.Sites[s.name][site] = nodeapi.Traffic{Up: cur.Up + t[0], Down: cur.Down + t[1]}
	}
	s.sites = nil
	for pool, pb := range s.pools {
		up, down := pb.up.Swap(0), pb.down.Swap(0)
		if up == 0 && down == 0 {
			continue
		}
		if b.Pools == nil {
			b.Pools = map[string]map[string]nodeapi.Traffic{}
		}
		if b.Pools[s.name] == nil {
			b.Pools[s.name] = map[string]nodeapi.Traffic{}
		}
		t := b.Pools[s.name][pool]
		b.Pools[s.name][pool] = nodeapi.Traffic{Up: t.Up + up, Down: t.Down + down}
	}
	s.mu.Unlock()
}

// withLiveView is out, a copy of the batch, with the live view on it as of the last drain:
// who is online on the current slots, and the relay's open connections by source. The live
// view is no part of the batch. A removed slot is left out even while its last bytes are
// cut: drain no longer takes in who is online on it, and what it saw last would stand in for
// the live view of a new slot of the same name.
func (r *Registry) withLiveView(out nodeapi.Counters, current []*slot) nodeapi.Counters {
	out.Online = map[string]nodeapi.Online{}
	for _, s := range current {
		s.mu.Lock()
		o := s.online
		s.mu.Unlock()
		if o.Conns > 0 || len(o.IPs) > 0 {
			out.Online[s.name] = o
		}
	}
	r.relayMu.Lock()
	if len(r.relayConns) > 0 {
		out.RelayOnline = maps.Clone(r.relayConns)
	}
	r.relayMu.Unlock()
	return out
}

// Ack drops the outstanding batch once the panel has stored it.
func (r *Registry) Ack(epoch string, seq int64) bool {
	r.batchMu.Lock()
	defer r.batchMu.Unlock()
	if epoch != r.epoch || r.pending == nil || r.pending.Seq != seq {
		return false
	}
	r.pending = nil
	return true
}

// counterState is what survives a node restart.
type counterState struct {
	Epoch   string                     `json:"epoch"`
	Seq     int64                      `json:"seq"`
	Pending *nodeapi.Counters          `json:"pending,omitempty"`
	Current map[string]nodeapi.Traffic `json:"current"`
	// CurrentPools: the same for traffic pools, slot → pool.
	CurrentPools map[string]map[string]nodeapi.Traffic `json:"current_pools,omitempty"`
	// CurrentRelay: the same for the relay, by source (Registry.relayBytes).
	CurrentRelay map[string]nodeapi.Traffic `json:"current_relay,omitempty"`
	// Replays are the batches of an earlier restart not sent yet (Registry.replays).
	Replays []*nodeapi.Counters `json:"replays,omitempty"`
}

func (r *Registry) snapshot() counterState {
	r.batchMu.Lock()
	defer r.batchMu.Unlock()
	st := counterState{Epoch: r.epoch, Seq: r.seq, Pending: r.pending, Current: map[string]nodeapi.Traffic{}, Replays: r.replays}
	r.mu.RLock()
	for _, s := range append(r.retired[:len(r.retired):len(r.retired)], values(r.byName)...) {
		if up, down := s.up.Load(), s.down.Load(); up != 0 || down != 0 {
			t := st.Current[s.name]
			st.Current[s.name] = nodeapi.Traffic{Up: t.Up + up, Down: t.Down + down}
		}
		s.mu.Lock()
		for pool, b := range s.pools {
			if up, down := b.up.Load(), b.down.Load(); up != 0 || down != 0 {
				if st.CurrentPools == nil {
					st.CurrentPools = map[string]map[string]nodeapi.Traffic{}
				}
				if st.CurrentPools[s.name] == nil {
					st.CurrentPools[s.name] = map[string]nodeapi.Traffic{}
				}
				t := st.CurrentPools[s.name][pool]
				st.CurrentPools[s.name][pool] = nodeapi.Traffic{Up: t.Up + up, Down: t.Down + down}
			}
		}
		s.mu.Unlock()
	}
	r.mu.RUnlock()
	r.relayMu.Lock()
	if len(r.relayBytes) > 0 {
		st.CurrentRelay = maps.Clone(r.relayBytes)
	}
	r.relayMu.Unlock()
	return st
}

// restore takes the persisted counters back: the batch that was outstanding, and the bytes
// no batch had taken yet as a batch of their own (replay).
func (r *Registry) restore(st counterState) {
	r.batchMu.Lock()
	defer r.batchMu.Unlock()
	// The file is written every few seconds, so after a crash it is behind the batches the
	// panel has stored since. The panel drops a batch whose seq it has seen already: skip
	// ahead of anything the node could have cut, or the first traffic after a crash would
	// be thrown away as a duplicate. A pending batch keeps its own seq: the panel treats
	// it as the duplicate or the news it is.
	r.epoch, r.seq, r.pending = st.Epoch, st.Seq+seqAfterCrash, st.Pending
	// The bytes the file counted that no batch had taken go out as the batch the next cut would
	// have been, seq+1: the node may have cut and the panel stored that one before the node
	// went down, and then the panel drops this as the duplicate it is; else it counts them
	// once. Put back on the slots, they would come again in a batch the panel takes, after the
	// one that held them already, and be counted twice.
	// A restart before an earlier one's replays went out keeps them, in order.
	r.replays = st.Replays
	if len(st.Current) > 0 || len(st.CurrentPools) > 0 || len(st.CurrentRelay) > 0 {
		slots := st.Current
		if slots == nil {
			slots = map[string]nodeapi.Traffic{}
		}
		r.replays = append(r.replays, &nodeapi.Counters{Epoch: st.Epoch, Seq: st.Seq + 1, Slots: slots, Pools: st.CurrentPools, Relay: st.CurrentRelay})
	}
}
