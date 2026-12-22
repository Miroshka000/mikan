package v3store

import (
	"maps"
	"net/netip"
	"slices"
	"sync"

	"mikan/internal/panel/events"
)

// HostTable is HostState in the panel's memory: what the host of addons v3 told the panel of
// the installations it keeps (§5.1), the stopped ones too. The credentials are kept by their
// sha256 only, never in the database: a dump lets no one in. v3host.Reader fills the table from
// the host's files (Sync); it is empty until the host has told (Loaded), as after every restart
// of the panel.
type HostTable struct {
	mu sync.RWMutex
	// entries is the host's last report; the maps after it are made of it (replace).
	entries    map[string]HostEntry
	bootstraps map[string]HostCredential
	botTokens  map[string]HostCredential
	byAddr     map[netip.Addr]string
	externals  int
	loaded     bool
	// onMiss looks at the host's files anew; nil without them.
	onMiss  func()
	changes *events.Hub
}

var _ HostState = (*HostTable)(nil)

// HostEntry is an installation of the host's report: how the host runs it, and the bootstrap and
// the bot token of its epoch by their hex sha256, "" for one it has not. The zero entry is of an
// installation the host refused before it gave it an address: it runs nothing of it.
type HostEntry struct {
	HostRuntime
	BootstrapSHA256 string
	BotTokenSHA256  string
}

// HostPeer is the installation at an address of the addons' bridge. Stopped is the host's mark of
// a stop on it (HostRuntime.Stopped).
type HostPeer struct {
	IID     string
	Epoch   int64
	Stopped bool
}

// NewHostTable is an empty table: the host has told nothing yet.
func NewHostTable() *HostTable {
	return &HostTable{changes: events.NewHub()}
}

// Sync puts the host's report, by iid, in the place of the one before, and gives the
// installations it left out: those at one address of the bridge. Whose such an address is nobody
// can tell, so it opens none of them (§10.1). Of the credentials the table held stay those of the
// epoch just before an installation's, so that a late handshake with one answers epoch_stale
// rather than an unknown bootstrap (§12.2).
func (h *HostTable) Sync(report map[string]HostEntry) []string {
	shared := sharedAddrs(report)
	taken, left := make(map[string]HostEntry, len(report)), []string(nil)
	for iid, e := range report {
		if shared[e.Addr] {
			left = append(left, iid)
			continue
		}
		taken[iid] = e
	}
	slices.Sort(left)
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.loaded || !maps.Equal(h.entries, taken) {
		h.loaded = true
		h.replace(taken)
	}
	return left
}

// Run records that the host runs iid as rt with the bootstrap and bot token of rt.Epoch, by
// their hex sha256 ("" when it has none), by the rules of Sync for the epoch before; the other
// installations stay. The host's own report comes whole, by Sync: Run and Stop are the tests'.
func (h *HostTable) Run(iid string, rt HostRuntime, bootstrapSHA256, botTokenSHA256 string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	entries := maps.Clone(h.entries)
	if entries == nil {
		entries = map[string]HostEntry{}
	}
	entries[iid] = HostEntry{HostRuntime: rt, BootstrapSHA256: bootstrapSHA256, BotTokenSHA256: botTokenSHA256}
	h.replace(entries)
}

// Stop forgets iid: no address, no credential. Its tokens stop working with the address.
func (h *HostTable) Stop(iid string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	entries := maps.Clone(h.entries)
	delete(entries, iid)
	h.replace(entries)
}

// replace makes the table of entries, which are its own from now on, and wakes those who wait for
// a change. The caller holds the lock.
func (h *HostTable) replace(entries map[string]HostEntry) {
	h.bootstraps = credentialsOf(entries, h.bootstraps, func(e HostEntry) string { return e.BootstrapSHA256 })
	h.botTokens = credentialsOf(entries, h.botTokens, func(e HostEntry) string { return e.BotTokenSHA256 })
	h.byAddr, h.externals = map[netip.Addr]string{}, 0
	shared := sharedAddrs(entries)
	for iid, e := range entries {
		if onBridge(e.Addr) && !shared[e.Addr] {
			h.byAddr[e.Addr] = iid
		}
		if e.Addr.IsLoopback() {
			h.externals++
		}
	}
	h.entries = entries
	h.changes.Kick()
}

// credentialsOf are the credentials of entries by their hash, which hashOf gives, with those of
// held of the epoch just before an entry's. A credential of any other epoch goes: when the host
// numbers the epochs anew, one of the old numbering would come back to life at its epoch.
func credentialsOf(entries map[string]HostEntry, held map[string]HostCredential, hashOf func(HostEntry) string) map[string]HostCredential {
	out := make(map[string]HostCredential, 2*len(entries))
	for hash, c := range held {
		if e, ok := entries[c.IID]; ok && c.Epoch == e.Epoch-1 {
			out[hash] = c
		}
	}
	for iid, e := range entries {
		if hash := hashOf(e); hash != "" {
			out[hash] = HostCredential{IID: iid, Epoch: e.Epoch}
		}
	}
	return out
}

// sharedAddrs says which addresses of the bridge more than one of entries has.
func sharedAddrs(entries map[string]HostEntry) map[netip.Addr]bool {
	shared := make(map[netip.Addr]bool, len(entries))
	for _, e := range entries {
		if onBridge(e.Addr) {
			_, seen := shared[e.Addr]
			shared[e.Addr] = seen
		}
	}
	return shared
}

// onBridge: addr is a container's own address, which tells whose a request is. Processes of the
// admin's are all at 127.0.0.1 (§11.3), and an installation the host refused has none.
func onBridge(addr netip.Addr) bool { return addr.IsValid() && !addr.IsLoopback() }

// OnMiss has the table call look when it does not find a bootstrap, a bot token or an address of
// the bridge, and search once more after it: the host writes an installation down before it starts
// it, and its first request may come before the panel's next look at the host's files.
func (h *HostTable) OnMiss(look func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.onMiss = look
}

// find is what in gives under the table's lock, and what it gives after a look at the host's files
// when it finds nothing.
func find[T any](h *HostTable, in func() (T, bool)) (T, bool) {
	search := func() (T, bool, func()) {
		h.mu.RLock()
		defer h.mu.RUnlock()
		found, ok := in()
		return found, ok, h.onMiss
	}
	found, ok, look := search()
	if ok || look == nil {
		return found, ok
	}
	look()
	found, ok, _ = search()
	return found, ok
}

// Runtime is how the host runs iid; false while it has not told of it. It never looks at the
// host's files: an approval reads it in its transaction.
func (h *HostTable) Runtime(iid string) (HostRuntime, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	e, ok := h.entries[iid]
	return e.HostRuntime, ok
}

func (h *HostTable) Bootstrap(sha256Hex string) (HostCredential, bool) {
	return find(h, func() (HostCredential, bool) { c, ok := h.bootstraps[sha256Hex]; return c, ok })
}

func (h *HostTable) BotToken(sha256Hex string) (HostCredential, bool) {
	return find(h, func() (HostCredential, bool) { c, ok := h.botTokens[sha256Hex]; return c, ok })
}

// ByAddr is the installation at addr, an address of the addons' bridge (§10.1), with no read of the
// database; false for 127.0.0.1, where every process of the admin's is: its credential tells which.
func (h *HostTable) ByAddr(addr netip.Addr) (HostPeer, bool) {
	addr = addr.Unmap()
	if !onBridge(addr) {
		return HostPeer{}, false
	}
	return find(h, func() (HostPeer, bool) {
		iid, ok := h.byAddr[addr]
		if !ok {
			return HostPeer{}, false
		}
		e := h.entries[iid]
		return HostPeer{IID: iid, Epoch: e.Epoch, Stopped: e.Stopped}, true
	})
}

// Externals is how many processes of the admin's the host tells of: they share 127.0.0.1, and what
// an address is allowed they are allowed each.
func (h *HostTable) Externals() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.externals
}

// Snapshot is how the host runs its installations, by iid: a copy. Who follows the table takes
// Changed first and the snapshot after it, so no change between the two is lost.
func (h *HostTable) Snapshot() map[string]HostRuntime {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make(map[string]HostRuntime, len(h.entries))
	for iid, e := range h.entries {
		out[iid] = e.HostRuntime
	}
	return out
}

// Loaded: the host has reported since the panel started. Until then an empty table says nothing
// of what runs.
func (h *HostTable) Loaded() bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.loaded
}

// Changed is closed by the next change of the table, the first report whatever it tells among them.
func (h *HostTable) Changed() <-chan struct{} { return h.changes.Wait() }
