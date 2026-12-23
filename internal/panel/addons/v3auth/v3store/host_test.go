package v3store

import (
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"testing"
)

var loopbackAddr = netip.MustParseAddr("127.0.0.1")

// hostEntryOf is an installation of a host's report: a build in epoch at addr, with a bootstrap and a
// bot token named after iid and the epoch.
func hostEntryOf(iid string, epoch int64, addr netip.Addr) HostEntry {
	return HostEntry{HostRuntime: HostRuntime{Epoch: epoch, RunningDigest: worldBuild, ManifestSHA256: "m", Addr: addr},
		BootstrapSHA256: fmt.Sprintf("b-%s-%d", iid, epoch), BotTokenSHA256: fmt.Sprintf("t-%s-%d", iid, epoch)}
}

// hostReport is a host's report of iids at addresses of their own on the bridge, all in epoch.
func hostReport(epoch int64, iids ...string) map[string]HostEntry {
	out := map[string]HostEntry{}
	for i, iid := range iids {
		out[iid] = hostEntryOf(iid, epoch, netip.AddrFrom4([4]byte{172, 30, 0, byte(i + 2)}))
	}
	return out
}

// wantCredential fails t unless find gives the credential of hash as iid's of epoch, or none for
// epoch 0.
func wantCredential(t *testing.T, find func(string) (HostCredential, bool), hash, iid string, epoch int64) {
	t.Helper()
	got, ok := find(hash)
	if want := (HostCredential{IID: iid, Epoch: epoch}); ok != (epoch > 0) || ok && got != want {
		t.Errorf("%s: %+v %t, want %+v", hash, got, ok, want)
	}
}

// A report takes the place of the one before whole (§5.1): what the host no longer tells of has no
// address and no credential, those of the epoch before included, and a report of nothing leaves
// nothing.
func TestHostTableTakesTheReportWhole(t *testing.T) {
	host := NewHostTable()
	host.Sync(hostReport(1, "a", "gone"))
	host.Sync(hostReport(2, "a", "gone"))
	if n := len(host.Snapshot()); n != 2 {
		t.Fatalf("%d installations, want 2", n)
	}
	host.Sync(hostReport(2, "a"))
	if _, ok := host.Runtime("gone"); ok {
		t.Error("an installation the host no longer tells of still runs")
	}
	if p, ok := host.ByAddr(netip.MustParseAddr("172.30.0.3")); ok {
		t.Errorf("its address is still %+v's", p)
	}
	for _, hash := range []string{"b-gone-1", "b-gone-2"} {
		wantCredential(t, host.Bootstrap, hash, "", 0)
	}
	wantCredential(t, host.BotToken, "t-gone-2", "", 0)
	if rt, ok := host.Runtime("a"); !ok || rt != hostReport(2, "a")["a"].HostRuntime {
		t.Errorf("the other one is %+v %t", rt, ok)
	}
	host.Sync(nil)
	if n := len(host.Snapshot()); n != 0 || !host.Loaded() {
		t.Errorf("after an empty report: %d installations, loaded %t", n, host.Loaded())
	}
}

// The credentials of the epoch just before stay, so that a late handshake with them answers
// epoch_stale rather than an unknown bootstrap (§12.2), and no older ones do. A report of the same
// epoch keeps them, and takes no credential of its own epoch from the report before.
func TestHostTableSyncKeepsTheEpochBefore(t *testing.T) {
	host := NewHostTable()
	host.Sync(hostReport(1, "a"))
	host.Sync(hostReport(2, "a"))
	for range 2 {
		wantCredential(t, host.Bootstrap, "b-a-1", "a", 1)
		wantCredential(t, host.BotToken, "t-a-1", "a", 1)
		wantCredential(t, host.Bootstrap, "b-a-2", "a", 2)
		again := hostReport(2, "a", "b") // another installation came
		host.Sync(again)
	}
	reissued := hostReport(2, "a")
	e := reissued["a"]
	e.BootstrapSHA256, e.BotTokenSHA256 = "b-other", ""
	reissued["a"] = e
	host.Sync(reissued)
	wantCredential(t, host.Bootstrap, "b-other", "a", 2)
	wantCredential(t, host.Bootstrap, "b-a-2", "", 0)
	wantCredential(t, host.BotToken, "t-a-2", "", 0)
	host.Sync(hostReport(3, "a"))
	wantCredential(t, host.Bootstrap, "b-a-1", "", 0)
	wantCredential(t, host.Bootstrap, "b-other", "a", 2)
}

// The host may number the epochs of an installation anew, its state lost or moved to another
// server. A credential of the old numbering is nobody's then, and does not come back to life when
// the new numbering reaches its epoch.
func TestHostTableForgetsTheOldNumbering(t *testing.T) {
	host := NewHostTable()
	host.Sync(hostReport(2, "a"))
	host.Sync(hostReport(3, "a"))
	fresh := func(epoch int64) map[string]HostEntry {
		e := hostEntryOf("new", epoch, bridgeAddr)
		return map[string]HostEntry{"a": e}
	}
	for epoch := int64(1); epoch <= 4; epoch++ {
		host.Sync(fresh(epoch))
		for _, old := range []string{"b-a-2", "b-a-3"} {
			wantCredential(t, host.Bootstrap, old, "", 0)
		}
		wantCredential(t, host.BotToken, "t-a-3", "", 0)
		wantCredential(t, host.Bootstrap, fmt.Sprintf("b-new-%d", epoch), "a", epoch)
	}
}

// An address of the bridge is one installation's (§10.1): the table tells whose, before anything is
// read from the database (§16.12), and that the host holds it stopped, which leaves the address its.
// Processes of the admin's are all at 127.0.0.1, so their address tells nothing.
func TestHostTableByAddr(t *testing.T) {
	host := NewHostTable()
	reports := hostReport(4, "a", "b")
	stopped := reports["b"]
	stopped.Stopped = true
	reports["b"] = stopped
	reports["own-bot"], reports["own-crm"] = hostEntryOf("own-bot", 2, loopbackAddr), hostEntryOf("own-crm", 5, loopbackAddr)
	reports["refused"] = HostEntry{} // the host gave it no address
	if left := host.Sync(reports); len(left) != 0 {
		t.Fatalf("left out: %q", left)
	}
	for addr, want := range map[string]HostPeer{
		"172.30.0.2":        {IID: "a", Epoch: 4},
		"::ffff:172.30.0.2": {IID: "a", Epoch: 4}, // on a dual-stack socket
		"172.30.0.3":        {IID: "b", Epoch: 4, Stopped: true},
		"172.30.0.4":        {},
		"127.0.0.1":         {},
		"::1":               {},
	} {
		if got, ok := host.ByAddr(netip.MustParseAddr(addr)); got != want || ok != (want.IID != "") {
			t.Errorf("%s: %+v %t, want %+v", addr, got, ok, want)
		}
	}
	if _, ok := host.ByAddr(netip.Addr{}); ok {
		t.Error("the zero address is somebody's")
	}
	if rt, ok := host.Runtime("own-crm"); !ok || rt.Addr != loopbackAddr || rt.Epoch != 5 {
		t.Errorf("a process of the admin's: %+v %t", rt, ok)
	}
	if n := host.Externals(); n != 2 {
		t.Errorf("%d processes of the admin's, want 2", n)
	}
	// The host knows of it and runs nothing of it: known, with no epoch and no address.
	if rt, ok := host.Runtime("refused"); !ok || rt != (HostRuntime{}) {
		t.Errorf("an installation the host refused: %+v %t", rt, ok)
	}
}

// One address of the bridge at two installations opens neither (§10.1): whose it is nobody can
// tell, so a token of one would do at the other's. Both are left out whole, and told of.
func TestHostTableSharedAddressOpensNobody(t *testing.T) {
	host := NewHostTable()
	host.Sync(hostReport(1, "a", "b", "c"))
	shared := hostReport(2, "a", "b", "c")
	for _, iid := range []string{"b", "c"} {
		shared[iid] = hostEntryOf(iid, 2, bridgeAddr)
	}
	given := maps.Clone(shared)
	if left := host.Sync(shared); !slices.Equal(left, []string{"b", "c"}) {
		t.Fatalf("left out %q, want b and c", left)
	}
	if !maps.Equal(shared, given) {
		t.Error("the caller's report changed")
	}
	if p, ok := host.ByAddr(bridgeAddr); ok {
		t.Errorf("the address is %+v's", p)
	}
	for _, iid := range []string{"b", "c"} {
		if rt, ok := host.Runtime(iid); ok {
			t.Errorf("%s runs as %+v", iid, rt)
		}
		for _, epoch := range []int64{1, 2} {
			wantCredential(t, host.Bootstrap, fmt.Sprintf("b-%s-%d", iid, epoch), "", 0)
		}
	}
	if _, ok := host.ByAddr(netip.MustParseAddr("172.30.0.2")); !ok || len(host.Snapshot()) != 1 {
		t.Errorf("the third one is gone with them: %+v", host.Snapshot())
	}
}

// Changed is closed by a report that changes the table, for every one who waits, and the first
// report changes it whatever it tells: the table is loaded then. A report of the same leaves it.
func TestHostTableChanged(t *testing.T) {
	host := NewHostTable()
	closed := func(c <-chan struct{}) bool {
		select {
		case <-c:
			return true
		default:
			return false
		}
	}
	first, second := host.Changed(), host.Changed()
	if host.Loaded() || closed(first) {
		t.Fatalf("before a report: loaded %t, changed %t", host.Loaded(), closed(first))
	}
	host.Sync(nil)
	if !host.Loaded() || !closed(first) || !closed(second) {
		t.Fatalf("after the first report: loaded %t, changed %t %t", host.Loaded(), closed(first), closed(second))
	}
	for name, next := range map[string]func(map[string]HostEntry){
		"an installation": func(r map[string]HostEntry) { r["b"] = hostEntryOf("b", 1, loopbackAddr) },
		"an epoch":        func(r map[string]HostEntry) { r["a"] = hostEntryOf("a", 2, bridgeAddr) },
		"the mark of a stop": func(r map[string]HostEntry) {
			e := r["a"]
			e.Stopped = true
			r["a"] = e
		},
	} {
		host.Sync(hostReport(1, "a"))
		waiting := host.Changed()
		host.Sync(hostReport(1, "a"))
		if closed(waiting) {
			t.Fatalf("%s: the same report changed the table", name)
		}
		changed := hostReport(1, "a")
		next(changed)
		host.Sync(changed)
		if !closed(waiting) {
			t.Errorf("%s: nobody was told", name)
		}
	}
}

// The host writes an installation down before it starts it, and the first request may come before
// the panel's next look at the host's files (§5.1): what the table does not find it finds after a
// look anew. What it finds costs no look.
func TestHostTableMissLooksAgain(t *testing.T) {
	host := NewHostTable()
	host.Sync(hostReport(1, "a"))
	looks := 0
	host.OnMiss(func() {
		looks++
		host.Sync(hostReport(2, "a", "b"))
	})
	wantCredential(t, host.Bootstrap, "b-a-1", "a", 1)
	if _, ok := host.ByAddr(netip.MustParseAddr("172.30.0.2")); !ok || looks != 0 {
		t.Fatalf("a hit: %t, %d looks", ok, looks)
	}
	wantCredential(t, host.Bootstrap, "b-b-2", "b", 2)
	if looks != 1 {
		t.Fatalf("%d looks, want 1", looks)
	}
	host.Sync(hostReport(1, "a"))
	wantCredential(t, host.BotToken, "t-a-2", "a", 2)
	host.Sync(hostReport(1, "a"))
	if p, ok := host.ByAddr(netip.MustParseAddr("172.30.0.3")); !ok || p.IID != "b" || looks != 3 {
		t.Fatalf("the address: %+v %t, %d looks", p, ok, looks)
	}
	// An address no installation can have for its own, and the runtime of an iid, ask for none: an
	// approval reads the runtime in its transaction.
	host.ByAddr(loopbackAddr)
	host.Runtime("nobody")
	if looks != 3 {
		t.Fatalf("%d looks, want 3", looks)
	}
	wantCredential(t, host.Bootstrap, "nobody's", "", 0)
	if looks != 4 {
		t.Fatalf("%d looks, want 4", looks)
	}
}

// Snapshot is the caller's to keep: neither changes the other.
func TestHostTableSnapshotIsACopy(t *testing.T) {
	host := NewHostTable()
	host.Sync(hostReport(1, "a"))
	snapshot := host.Snapshot()
	delete(snapshot, "a")
	snapshot["b"] = HostRuntime{Epoch: 1}
	if _, ok := host.Runtime("b"); ok || len(host.Snapshot()) != 1 {
		t.Fatalf("the table took the caller's change: %+v", host.Snapshot())
	}
}
