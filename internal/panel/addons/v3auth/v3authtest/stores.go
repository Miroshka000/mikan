// Package v3authtest holds the stores of v3auth in memory for the tests of the token service
// and of the handlers that use it. Each keeps the contract its interface documents, so a test
// over them says what the database stores must do as well.
package v3authtest

import (
	"cmp"
	"context"
	"net/netip"
	"slices"
	"sync"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/store/db"
)

// credential is a bootstrap or a bot token the host keeps by its hash, with its epoch.
type credential struct {
	iid   string
	epoch int64
}

// Installs is v3auth.InstallStore: the installations as the host runs them, with their
// grants, and the host's credentials by hash. It is the handshake's v3auth.Handshake as well.
type Installs struct {
	mu        sync.Mutex
	byIID     map[string]v3auth.Install
	bootstrap map[string]credential
	bot       map[string]credential
}

var (
	_ v3auth.InstallStore = (*Installs)(nil)
	_ v3auth.Handshake    = (*Installs)(nil)
)

// NewInstalls is an empty store.
func NewInstalls() *Installs {
	return &Installs{byIID: map[string]v3auth.Install{}, bootstrap: map[string]credential{}, bot: map[string]credential{}}
}

// Put adds or replaces an installation.
func (s *Installs) Put(inst v3auth.Install) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.byIID[inst.IID] = inst
}

// Update changes an installation in place, as a rotation, a new build or a suspension do.
func (s *Installs) Update(iid string, change func(*v3auth.Install)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	inst := s.byIID[iid]
	change(&inst)
	s.byIID[iid] = inst
}

// Delete removes an installation, as an uninstall does; its credentials find nothing then.
func (s *Installs) Delete(iid string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.byIID, iid)
}

// SetBootstrap and SetBotToken give the installation a credential of epoch, as the host does
// when it creates the container.
func (s *Installs) SetBootstrap(token, iid string, epoch int64) {
	s.setCredential(s.bootstrap, token, iid, epoch)
}

func (s *Installs) SetBotToken(token, iid string, epoch int64) {
	s.setCredential(s.bot, token, iid, epoch)
}

func (s *Installs) setCredential(m map[string]credential, token, iid string, epoch int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m[secure.SHA256Hex(token)] = credential{iid: iid, epoch: epoch}
}

func (s *Installs) InstallByIID(_ context.Context, iid string) (v3auth.Install, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	inst, ok := s.byIID[iid]
	if !ok {
		return v3auth.Install{}, v3auth.ErrNotFound
	}
	return inst, nil
}

// BootstrapOwner finds what InstallByBootstrap would, as the host's state in memory does.
func (s *Installs) BootstrapOwner(sha256Hex string) (string, netip.Addr, bool) {
	inst, err := s.byCredential(s.bootstrap, sha256Hex)
	return inst.IID, inst.Addr, err == nil
}

func (s *Installs) InstallByBootstrap(_ context.Context, sha256Hex string) (v3auth.Install, error) {
	return s.byCredential(s.bootstrap, sha256Hex)
}

func (s *Installs) InstallByBotToken(_ context.Context, sha256Hex string) (v3auth.Install, error) {
	return s.byCredential(s.bot, sha256Hex)
}

// Exchange checks the installation as it is now and makes the update's build current when it is
// the one that runs, with a rev past both slots', as the database's handshake does: by the host's
// part of inst as it was read before the transaction (epoch, running digest, address, the
// credential's epoch), which the token is issued for. A runtime a test moved the installation on
// to meanwhile stays the store's, for the next request to refuse the token by.
func (s *Installs) Exchange(_ context.Context, _ *db.Queries, inst v3auth.Install, now time.Time) (v3auth.Install, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	stored, ok := s.byIID[inst.IID]
	if !ok {
		return v3auth.Install{}, v3auth.ErrNotFound
	}
	fresh := stored.WithHostPart(inst)
	if err := v3auth.CheckHandshake(fresh, now); err != nil {
		return v3auth.Install{}, err
	}
	if fresh.RunsNext() {
		current := *fresh.Next
		if fresh.Grant != nil {
			current.Rev = max(current.Rev, fresh.Grant.Rev)
		}
		current.Slot, current.Rev = v3auth.SlotCurrent, current.Rev+1
		fresh.Grant, fresh.Next, fresh.State = &current, nil, v3auth.InstallRunning
	}
	if fresh.State == v3auth.InstallInstalling {
		fresh.State = v3auth.InstallRunning
	}
	stored.Grant, stored.Next, stored.State = fresh.Grant, fresh.Next, fresh.State
	s.byIID[inst.IID] = stored
	return fresh, nil
}

func (s *Installs) byCredential(m map[string]credential, hash string) (v3auth.Install, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := m[hash]
	if !ok {
		return v3auth.Install{}, v3auth.ErrNotFound
	}
	inst, ok := s.byIID[c.iid]
	if !ok {
		return v3auth.Install{}, v3auth.ErrNotFound
	}
	inst.CredentialEpoch = c.epoch
	return inst, nil
}

// Tokens is v3auth.TokenStore. Tokens issued in the same instant are told apart by the order
// they came in, as the database store must do with tokens of the same second.
type Tokens struct {
	mu   sync.Mutex
	seq  int64
	rows map[string]issued
}

type issued struct {
	rec v3auth.AccessRecord
	seq int64
}

var _ v3auth.TokenStore = (*Tokens)(nil)

// NewTokens is an empty store.
func NewTokens() *Tokens {
	return &Tokens{rows: map[string]issued{}}
}

// IssueAccess runs within with no transaction: the in-memory stores need none.
func (s *Tokens) IssueAccess(_ context.Context, rec v3auth.AccessRecord, keep int, within func(q *db.Queries) error) error {
	if err := within(nil); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	s.rows[rec.Hash] = issued{rec: rec, seq: s.seq}
	var same []issued
	for _, r := range s.rows {
		if r.rec.IID == rec.IID && r.rec.Epoch == rec.Epoch {
			same = append(same, r)
		}
	}
	// Newest first; whatever is past keep goes.
	slices.SortFunc(same, func(a, b issued) int {
		return cmp.Or(b.rec.CreatedAt.Compare(a.rec.CreatedAt), cmp.Compare(b.seq, a.seq))
	})
	for _, r := range same[min(keep, len(same)):] {
		delete(s.rows, r.rec.Hash)
	}
	return nil
}

func (s *Tokens) AccessByHash(_ context.Context, hash string) (v3auth.AccessRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.rows[hash]
	if !ok {
		return v3auth.AccessRecord{}, v3auth.ErrNotFound
	}
	return r.rec, nil
}

// Interactions is v3auth.InteractionStore.
type Interactions struct {
	mu   sync.Mutex
	rows map[string]v3auth.Interaction
}

var _ v3auth.InteractionStore = (*Interactions)(nil)

// NewInteractions is an empty store.
func NewInteractions() *Interactions {
	return &Interactions{rows: map[string]v3auth.Interaction{}}
}

// Put stores an interaction under the hash of token.
func (s *Interactions) Put(token string, it v3auth.Interaction) {
	s.mu.Lock()
	defer s.mu.Unlock()
	it.Hash = secure.SHA256Hex(token)
	s.rows[it.Hash] = it
}

func (s *Interactions) InteractionByHash(_ context.Context, iid, hash string) (v3auth.Interaction, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	it, ok := s.rows[hash]
	if !ok || it.IID != iid {
		return v3auth.Interaction{}, v3auth.ErrNotFound
	}
	return it, nil
}

// Limiter is v3auth.RateLimiter that lets everything through until Deny is set.
type Limiter struct {
	mu   sync.Mutex
	deny time.Duration
}

var _ v3auth.RateLimiter = (*Limiter)(nil)

// Deny makes every later call wait; 0 lets them through again.
func (l *Limiter) Deny(wait time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.deny = wait
}

func (l *Limiter) Allow(string, int64, bool, time.Time) (string, time.Duration) {
	return l.answer("rps")
}

func (l *Limiter) AllowHolder(string, int64, time.Time) (string, time.Duration) {
	return l.answer("rps")
}

func (l *Limiter) AllowUngiven(string, int64, time.Time) (string, time.Duration) {
	return l.answer("rps")
}

func (l *Limiter) AllowLocal(int, bool, time.Time) (string, time.Duration) {
	return l.answer("rps")
}

func (l *Limiter) AllowSession(string, time.Time) (string, time.Duration) {
	return l.answer(v3auth.SessionsLimit)
}

// answer refuses past limit while Deny holds a wait.
func (l *Limiter) answer(limit string) (string, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.deny == 0 {
		return "", 0
	}
	return limit, l.deny
}
