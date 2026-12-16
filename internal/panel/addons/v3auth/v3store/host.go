package v3store

import (
	"sync"
)

// HostTable is HostState in the panel's memory: what the host of addons v3 told the panel of
// the containers it runs (§5.1). The credentials are kept by their sha256 only, never in the
// database: a dump lets no one in.
type HostTable struct {
	mu         sync.RWMutex
	runtimes   map[string]HostRuntime
	bootstraps map[string]HostCredential
	botTokens  map[string]HostCredential
}

var _ HostState = (*HostTable)(nil)

func NewHostTable() *HostTable {
	return &HostTable{runtimes: map[string]HostRuntime{}, bootstraps: map[string]HostCredential{}, botTokens: map[string]HostCredential{}}
}

// Run records that the host runs iid as rt with the bootstrap and bot token of rt.Epoch, by
// their hex sha256 ("" when it has none). The credentials of the epoch just before stay, so
// that a late handshake with them answers epoch_stale rather than an unknown bootstrap
// (§12.2); older ones are dropped.
func (h *HostTable) Run(iid string, rt HostRuntime, bootstrapSHA256, botTokenSHA256 string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.runtimes[iid] = rt
	keep := func(c HostCredential) bool { return c.IID != iid || c.Epoch >= rt.Epoch-1 }
	dropCredentials(h.bootstraps, keep)
	dropCredentials(h.botTokens, keep)
	cred := HostCredential{IID: iid, Epoch: rt.Epoch}
	if bootstrapSHA256 != "" {
		h.bootstraps[bootstrapSHA256] = cred
	}
	if botTokenSHA256 != "" {
		h.botTokens[botTokenSHA256] = cred
	}
}

// Stop forgets iid: no address, no credential. Its tokens stop working with the address.
func (h *HostTable) Stop(iid string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.runtimes, iid)
	keep := func(c HostCredential) bool { return c.IID != iid }
	dropCredentials(h.bootstraps, keep)
	dropCredentials(h.botTokens, keep)
}

func dropCredentials(m map[string]HostCredential, keep func(HostCredential) bool) {
	for hash, c := range m {
		if !keep(c) {
			delete(m, hash)
		}
	}
}

func (h *HostTable) Runtime(iid string) (HostRuntime, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	rt, ok := h.runtimes[iid]
	return rt, ok
}

func (h *HostTable) Bootstrap(sha256Hex string) (HostCredential, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	c, ok := h.bootstraps[sha256Hex]
	return c, ok
}

func (h *HostTable) BotToken(sha256Hex string) (HostCredential, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	c, ok := h.botTokens[sha256Hex]
	return c, ok
}
