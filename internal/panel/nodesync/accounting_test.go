package nodesync

import (
	"context"
	"crypto/x509"
	"database/sql"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"mikan/internal/nodeapi"
	"mikan/internal/nodetls"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/db"
)

// The background accounting writers (traffic batches of every node, the online marks and
// devices, period resets) touch the same user rows every few seconds. They lock the rows
// in id order and take turns on them: no retried conflicts or deadlocks, and every byte
// is counted once.
func TestBackgroundAccountingWritersDoNotConflict(t *testing.T) {
	s1, node1, st, users, now := setup(t)
	s1.m.storeInterval = 0 // batch after batch, each stored
	ctx := context.Background()
	tariffs, _ := st.Q.ListTariffs(ctx)
	var slots []string
	var ids []int64
	for i := range 5 {
		u, err := users.Create(ctx, domain.CreateInput{Name: fmt.Sprint("u", i), TariffID: tariffs[1].ID})
		if err != nil {
			t.Fatal(err)
		}
		slot, _ := st.Q.GetSlot(ctx, u.SlotID.Int64)
		slots = append(slots, slot.Name)
		ids = append(ids, u.ID)
	}
	panel, _ := nodetls.Generate("mikan-panel", x509.ExtKeyUsageClientAuth, time.Now())
	n2, _, err := domain.AddNode(ctx, st, panel, domain.NodeInput{Name: "B", Host: "198.51.100.20", APIPort: 40000}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	node2 := &fakeNode{}
	s2 := s1.m.attach(t, n2.ID, Target{Node: node2, TLS: fakeTLS})

	const batches = 30
	const bytes = 1000
	online := map[string]nodeapi.Online{}
	for _, slot := range slots {
		online[slot] = nodeapi.Online{IPs: []string{"203.0.113.7"}, Conns: 1}
	}
	// The users are online from the start: the online marks are not left to whether the
	// first batch is pulled before the devices goroutine is done.
	s1.online.Store(&online)
	s2.online.Store(&online)
	before := st.Conflicts()
	feed := func(s *Syncer, node *fakeNode, epoch string) {
		for seq := int64(1); seq <= batches; seq++ {
			traffic := map[string]nodeapi.Traffic{}
			for _, slot := range slots {
				traffic[slot] = nodeapi.Traffic{Up: bytes, Down: bytes}
			}
			node.batch = nodeapi.Counters{Epoch: epoch, Seq: seq, Slots: traffic, Online: online}
			s.pullCounters(ctx)
		}
	}
	var wg sync.WaitGroup
	wg.Add(3)
	go func() { defer wg.Done(); feed(s1, node1, "e1") }()
	go func() { defer wg.Done(); feed(s2, node2, "e2") }()
	go func() {
		defer wg.Done()
		for range batches {
			if err := s1.m.recordDevices(ctx, *now); err != nil {
				t.Error(err)
			}
			if err := s1.m.resetPeriods(ctx, *now); err != nil {
				t.Error(err)
			}
		}
	}()
	wg.Wait()

	if got := st.Conflicts() - before; got != 0 {
		t.Errorf("%d serialization conflicts between background writers", got)
	}
	for _, id := range ids {
		u, err := st.Q.GetUser(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if want := int64(2 * batches * bytes); u.UsedUp != want || u.UsedDown != want {
			t.Fatalf("user %d counted %d/%d, want %d each", id, u.UsedUp, u.UsedDown, want)
		}
		if !u.OnlineAt.Valid {
			t.Fatalf("user %d not marked online", id)
		}
	}
}

// twoNodes is setup with a second node and a user on both: the syncers, their fake nodes
// and the user's slot.
func twoNodes(t *testing.T) (s1, s2 *Syncer, node1, node2 *fakeNode, users *domain.Users, slot string, now *time.Time) {
	t.Helper()
	s1, node1, st, users, now := setup(t)
	ctx := context.Background()
	tariffs, _ := st.Q.ListTariffs(ctx)
	u, err := users.Create(ctx, domain.CreateInput{Name: "a", TariffID: tariffs[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	sl, _ := st.Q.GetSlot(ctx, u.SlotID.Int64)
	panel, _ := nodetls.Generate("mikan-panel", x509.ExtKeyUsageClientAuth, time.Now())
	n2, _, err := domain.AddNode(ctx, st, panel, domain.NodeInput{Name: "B", Host: "198.51.100.20", APIPort: 40000}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	node2 = &fakeNode{}
	s2 = s1.m.attach(t, n2.ID, Target{Node: node2, TLS: fakeTLS})
	return s1, s2, node1, node2, users, sl.Name, now
}

// quotaOf is the quota left and its BaseSeq in s's policy for slot.
func quotaOf(t *testing.T, s *Syncer, slot string) (left, seq int64) {
	t.Helper()
	_, ps, _, err := s.policies(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		if p.Slot == slot {
			return p.QuotaRemaining, p.BaseSeq
		}
	}
	t.Fatal("no policy")
	return 0, 0
}

// The syncers share one snapshot until something it holds may have changed. The batches
// the nodes store every few seconds leave it alone while the nodes hold them: a node counts
// what came after BaseSeq against the quotas itself. Once a node may have dropped its batch,
// its next policies come from a new read, quota and BaseSeq from the same read: the quota
// holds exactly the batches up to BaseSeq.
func TestSnapshotSharedAndConsistent(t *testing.T) {
	s1, s2, node1, node2, users, slot, now := twoNodes(t)
	ctx := context.Background()
	m := s1.m
	a := shared(t, s1)
	if b := shared(t, s2); a != b {
		t.Fatal("two nodes read the same tables twice")
	}
	before, _ := quotaOf(t, s1, slot)
	node1.batch = nodeapi.Counters{Epoch: "e1", Seq: 1, Slots: map[string]nodeapi.Traffic{slot: {Down: 1000}}}
	node2.batch = nodeapi.Counters{Epoch: "e2", Seq: 1, Slots: map[string]nodeapi.Traffic{slot: {Down: 500}}}
	s1.pullCounters(ctx)
	s2.pullCounters(ctx)
	for _, s := range []*Syncer{s1, s2} {
		if c := shared(t, s); c != a {
			t.Fatalf("node %d: a batch the nodes still hold made the tables read again", s.id)
		}
	}
	if left, seq := quotaOf(t, s1, slot); left != before || seq != 0 {
		t.Fatalf("while the node holds its batch: quota %d at seq %d, want %d at 0", left, seq, before)
	}

	*now = now.Add(storeEvery)
	s1.pullCounters(ctx) // offered again: acknowledged, the node may drop it
	if len(node1.acked) != 1 || len(node2.acked) != 0 {
		t.Fatalf("acks %v and %v, want node 1's batch alone", node1.acked, node2.acked)
	}
	if left, seq := quotaOf(t, s1, slot); left != before-1500 || seq != 1 {
		t.Fatalf("after the node dropped its batch: quota %d at seq %d, want %d at 1", left, seq, before-1500)
	}
	if shared(t, s2) == a {
		t.Fatal("the other node is still given the snapshot from before the newer read")
	}
	if left, seq := quotaOf(t, s2, slot); left != before-1500 || seq != 1 {
		t.Fatalf("the other node: quota %d at seq %d, want %d at 1", left, seq, before-1500)
	}
	users.Changed() // what the API says after a change
	if c := shared(t, s2); c.changes != m.changes.Load() {
		t.Fatal("a change makes the snapshot read again")
	}
}

// pushGate is a node whose pushes wait for the test: what the counters loop does while a
// push is on its way.
type pushGate struct {
	*fakeNode
	entered, release chan struct{}
}

func (g pushGate) SetPolicies(ctx context.Context, epoch string, p []nodeapi.Policy) error {
	g.entered <- struct{}{}
	<-g.release
	return g.fakeNode.SetPolicies(ctx, epoch, p)
}

// While policies built on a snapshot are on their way to the node, the node is not told to
// drop a batch the snapshot does not hold: it would no longer count it, and the quota
// would not either. The batch is acknowledged once the push is over.
func TestAckWaitsForThePushOnItsWay(t *testing.T) {
	s1, _, node1, _, _, slot, _ := twoNodes(t)
	s1.m.storeInterval = 0 // a stored batch is acknowledged at once
	ctx := context.Background()
	gate := pushGate{fakeNode: node1, entered: make(chan struct{}), release: make(chan struct{})}
	s1.node = gate
	pushed := make(chan struct{})
	go func() {
		defer close(pushed)
		s1.pushPolicies(ctx, true)
	}()
	<-gate.entered
	node1.batch = nodeapi.Counters{Epoch: "e1", Seq: 1, Slots: map[string]nodeapi.Traffic{slot: {Down: 1000}}}
	s1.pullCounters(ctx)
	if len(node1.acked) != 0 {
		t.Fatalf("acks %v during a push built without the batch", node1.acked)
	}
	close(gate.release)
	<-pushed
	if got := node1.policies[0]; len(got) == 0 || got[0].BaseSeq != 0 {
		t.Fatalf("pushed %+v, want the policies as of seq 0", got)
	}
	s1.pullCounters(ctx)
	if !slices.Equal(node1.acked, []int64{1}) {
		t.Fatalf("acks %v after the push, want 1", node1.acked)
	}
}

// An acknowledgement a push held back goes with the node's next turn at the latest: that
// turn's snapshot holds the batch, though nothing else would have it read again.
func TestHeldBackAckGoesWithTheNextTurn(t *testing.T) {
	s1, _, node1, _, _, slot, _ := twoNodes(t)
	s1.m.storeInterval = 0
	ctx := context.Background()
	gate := pushGate{fakeNode: node1, entered: make(chan struct{}), release: make(chan struct{})}
	s1.node = gate
	push := func() chan struct{} {
		done := make(chan struct{})
		go func() {
			defer close(done)
			s1.pushPolicies(ctx, true)
		}()
		<-gate.entered
		return done
	}
	first := push()
	node1.batch = nodeapi.Counters{Epoch: "e1", Seq: 1, Slots: map[string]nodeapi.Traffic{slot: {Down: 1000}}}
	s1.pullCounters(ctx) // stored, its acknowledgement held back
	gate.release <- struct{}{}
	<-first
	second := push()
	s1.pullCounters(ctx)
	gate.release <- struct{}{}
	<-second
	if !slices.Equal(node1.acked, []int64{1}) {
		t.Fatalf("acks %v during the next turn, want 1", node1.acked)
	}
	if got := node1.policies[1]; len(got) == 0 || got[0].BaseSeq != 1 {
		t.Fatalf("the next turn pushed %+v, want the policies as of seq 1", got)
	}
}

// A snapshot that could not be read keeps nothing pinned: the node's batches are
// acknowledged as before.
func TestFailedSnapshotReadPinsNothing(t *testing.T) {
	s1, _, node1, _, _, slot, _ := twoNodes(t)
	s1.m.storeInterval = 0
	ctx := context.Background()
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s1.m.snapshot(gone, s1.id); err == nil {
		t.Fatal("a snapshot read with the context gone")
	}
	node1.batch = nodeapi.Counters{Epoch: "e1", Seq: 1, Slots: map[string]nodeapi.Traffic{slot: {Down: 1000}}}
	s1.pullCounters(ctx)
	if !slices.Equal(node1.acked, []int64{1}) {
		t.Fatalf("acks %v after a failed read, want 1", node1.acked)
	}
}

// batchingNode cuts a batch of traffic of slot each time the last one is acknowledged, and
// records every push whose quota misses a batch it was told to drop already.
type batchingNode struct {
	fakeNode
	slot string

	mu      sync.Mutex
	epoch   string
	seq     int64 // the batch it holds
	dropped int64 // the last batch it was told to drop
	pushes  int
	wrong   []string
}

func (n *batchingNode) Counters(context.Context) (nodeapi.Counters, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return nodeapi.Counters{Epoch: n.epoch, Seq: n.seq, Slots: map[string]nodeapi.Traffic{n.slot: {Down: 10}}}, nil
}

func (n *batchingNode) Ack(_ context.Context, _ string, seq int64) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if seq == n.seq {
		n.dropped, n.seq = seq, seq+1
	}
	return nil
}

func (n *batchingNode) SetPolicies(_ context.Context, epoch string, ps []nodeapi.Policy) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.pushes++
	for _, p := range ps {
		if p.Slot == n.slot && (epoch == n.epoch && p.BaseSeq < n.dropped || epoch != n.epoch && n.dropped > 0) {
			n.wrong = append(n.wrong, fmt.Sprintf("quota as of %q/%d after batch %d was dropped", epoch, p.BaseSeq, n.dropped))
		}
	}
	return nil
}

func (n *batchingNode) droppedSoFar() int64 {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.dropped
}

// Two nodes cut batch after batch while their policies go out again and again, as the
// counters loops and the state loops do at once: no push carries a quota that misses a
// batch its node has dropped already.
func TestPushesKeepUpWithTheBatchesOfTwoNodes(t *testing.T) {
	s1, s2, _, _, _, slot, _ := twoNodes(t)
	s1.m.storeInterval = 0 // a stored batch is acknowledged at once, unless a push holds it
	ctx := context.Background()
	const batches = 20
	nodes := []*batchingNode{{slot: slot, epoch: "e1", seq: 1}, {slot: slot, epoch: "e2", seq: 1}}
	deadline := time.Now().Add(time.Minute)
	var wg sync.WaitGroup
	for i, s := range []*Syncer{s1, s2} {
		s.node = nodes[i]
		pulled := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			defer close(pulled)
			for nodes[i].droppedSoFar() < batches {
				if time.Now().After(deadline) {
					t.Errorf("node %d: %d batches dropped in a minute", s.id, nodes[i].droppedSoFar())
					return
				}
				s.pullCounters(ctx)
				time.Sleep(time.Millisecond)
			}
		}()
		go func() {
			defer wg.Done()
			for {
				select {
				case <-pulled:
					return
				default:
				}
				s.pushPolicies(ctx, true)
				time.Sleep(time.Millisecond)
			}
		}()
	}
	wg.Wait()
	for i, n := range nodes {
		if len(n.wrong) > 0 {
			t.Errorf("node %d: %d pushes missed a dropped batch, the first %s", i+1, len(n.wrong), n.wrong[0])
		}
		if n.pushes == 0 {
			t.Errorf("node %d got no push", i+1)
		}
	}
}

// A node that restarted may have lost the batch it held: its next policies come from a
// snapshot with every batch stored, and go out at once.
func TestRestartedNodeGetsQuotasOfEveryBatch(t *testing.T) {
	s1, _, node1, _, _, slot, _ := twoNodes(t)
	ctx := context.Background()
	start := time.Unix(1_700_000_000, 0)
	node1.health = nodeapi.Health{StartedAt: start}
	s1.refreshHealth(ctx)
	before, _ := quotaOf(t, s1, slot)
	node1.batch = nodeapi.Counters{Epoch: "e1", Seq: 1, Slots: map[string]nodeapi.Traffic{slot: {Down: 1000}}}
	s1.pullCounters(ctx)    // stored, held by the node until it is acknowledged
	drain(s1.policiesDirty) // the new epoch's push
	if left, seq := quotaOf(t, s1, slot); left != before || seq != 0 {
		t.Fatalf("held: quota %d at seq %d", left, seq)
	}
	s1.refreshHealth(ctx) // the same start: nothing changes
	select {
	case <-s1.policiesDirty:
		t.Fatal("policies pushed again for a node that did not restart")
	default:
	}
	node1.health.StartedAt = start.Add(time.Minute)
	s1.refreshHealth(ctx)
	select {
	case <-s1.policiesDirty:
	default:
		t.Fatal("no push for the restarted node")
	}
	if left, seq := quotaOf(t, s1, slot); left != before-1000 || seq != 1 {
		t.Fatalf("restarted: quota %d at seq %d, want %d at 1", left, seq, before-1000)
	}
}

// Many users on two nodes at once, past their base quotas in the main traffic and in a
// pool: every byte counts once, and the grants pay exactly what went past each base, the
// soonest to expire first, whatever order the batches of the two nodes come in.
func TestConcurrentBatchesSpendGrantsExactly(t *testing.T) {
	s1, node1, st, users, now := setup(t)
	s1.m.storeInterval = 0 // batch after batch, each stored
	ctx := context.Background()
	q := st.Q
	pool, err := q.CreateTrafficPool(ctx, db.CreateTrafficPoolParams{Name: "WL", CreatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	const (
		usersN    = 40
		batches   = 15
		mainBytes = 1000 // per user, node and batch
		poolBytes = 200
		limit     = 10_000 // the base: 2 nodes × 15 batches × 1000 = 30 000 go 20 000 past it
		poolLimit = 2_000  // 6 000 in the pool go 4 000 past it
		soon      = 15_000 // the main grant that ends first: used up
		later     = 10_000 // the endless one: 5 000 of it are left
		poolGrant = 5_000  // 1 000 left
	)
	tariffs, _ := q.ListTariffs(ctx)
	type acct struct {
		id                     int64
		slot                   string
		soon, later, poolGrant int64
	}
	var all []acct
	for i := range usersN {
		u, err := users.Create(ctx, domain.CreateInput{Name: fmt.Sprint("u", i), TariffID: tariffs[1].ID})
		if err != nil {
			t.Fatal(err)
		}
		l := int64(limit)
		if u, err = users.Update(ctx, u.ID, domain.Patch{TrafficLimit: &l}); err != nil {
			t.Fatal(err)
		}
		if err := q.SetUserPool(ctx, db.SetUserPoolParams{UserID: u.ID, PoolID: pool.ID, Mode: domain.PoolOwn, TrafficLimit: sql.NullInt64{Int64: poolLimit, Valid: true}}); err != nil {
			t.Fatal(err)
		}
		grant := func(pool, bytes int64, lifetime string, days int64) int64 {
			g, err := domain.GrantTx(ctx, q, u, domain.GrantSpec{PoolID: pool, Bytes: bytes, Lifetime: lifetime, Days: days, Source: domain.SourceAdmin}, *now)
			if err != nil {
				t.Fatal(err)
			}
			return g.ID
		}
		slot, _ := q.GetSlot(ctx, u.SlotID.Int64)
		all = append(all, acct{id: u.ID, slot: slot.Name,
			later: grant(0, later, domain.LifetimeUsed, 0), soon: grant(0, soon, domain.LifetimeDays, 7), poolGrant: grant(pool.ID, poolGrant, domain.LifetimeUsed, 0)})
	}
	panel, _ := nodetls.Generate("mikan-panel", x509.ExtKeyUsageClientAuth, time.Now())
	n2, _, err := domain.AddNode(ctx, st, panel, domain.NodeInput{Name: "B", Host: "198.51.100.20", APIPort: 40000}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	node2 := &fakeNode{}
	s2 := s1.m.attach(t, n2.ID, Target{Node: node2, TLS: fakeTLS})

	key := strconv.FormatInt(pool.ID, 10)
	before := st.Conflicts()
	feed := func(s *Syncer, node *fakeNode, epoch string) {
		for seq := int64(1); seq <= batches; seq++ {
			traffic := map[string]nodeapi.Traffic{}
			pools := map[string]map[string]nodeapi.Traffic{}
			for _, a := range all {
				traffic[a.slot] = nodeapi.Traffic{Up: mainBytes / 2, Down: mainBytes / 2}
				pools[a.slot] = map[string]nodeapi.Traffic{key: {Down: poolBytes}}
			}
			node.batch = nodeapi.Counters{Epoch: epoch, Seq: seq, Slots: traffic, Pools: pools}
			s.pullCounters(ctx)
			s.pullCounters(ctx) // delivered again: skipped
		}
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); feed(s1, node1, "e1") }()
	go func() { defer wg.Done(); feed(s2, node2, "e2") }()
	wg.Wait()

	if got := st.Conflicts() - before; got != 0 {
		t.Errorf("%d conflicts between the batches", got)
	}
	left := map[int64]int64{}
	for _, a := range all {
		gs, err := q.ListUserGrants(ctx, a.id)
		if err != nil {
			t.Fatal(err)
		}
		for _, g := range gs {
			left[g.ID] = g.Remaining
		}
	}
	for _, a := range all {
		u, _ := q.GetUser(ctx, a.id)
		up, _ := q.GetUserPool(ctx, db.GetUserPoolParams{UserID: a.id, PoolID: pool.ID})
		if u.UsedUp+u.UsedDown != 2*batches*mainBytes || u.TotalDown != 2*batches*(mainBytes/2+poolBytes) || up.UsedDown != 2*batches*poolBytes {
			t.Fatalf("user %d: used %d/%d total down %d pool %d", a.id, u.UsedUp, u.UsedDown, u.TotalDown, up.UsedDown)
		}
		if left[a.soon] != 0 || left[a.later] != 5_000 || left[a.poolGrant] != 1_000 {
			t.Fatalf("user %d grants left: soonest %d, endless %d, pool %d", a.id, left[a.soon], left[a.later], left[a.poolGrant])
		}
	}
	day, _ := q.UserTrafficHourly(ctx, db.UserTrafficHourlyParams{UserID: all[0].id, Hour: 0})
	var sum int64
	for _, h := range day {
		sum += h.Up + h.Down
	}
	if sum != 2*batches*(mainBytes+poolBytes) {
		t.Fatalf("hourly statistics %d", sum)
	}
}
