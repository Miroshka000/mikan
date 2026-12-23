package egresspolicy

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"mikan/internal/egress"
	"mikan/internal/pace"
	"mikan/internal/panel/addons/egresslog"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/events"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
)

const (
	// roundEvery is how often the policy is made without a signal.
	roundEvery = 5 * time.Second
	// gatherFor is how long a signal waits for others, so that many make one policy.
	gatherFor = 100 * time.Millisecond
	// roundTimeout bounds the making of one, DNS included (lookupsTimeout).
	roundTimeout = 20 * time.Second
	// awaitMax is how long For waits for the policy to catch up.
	awaitMax = 3 * time.Second
)

// Options are what a Keeper is built with.
type Options struct {
	Store *store.Store
	// Host is what the host runs, and wakes the Keeper when it changes.
	Host     *v3store.HostTable
	Settings *settings.Settings
	// Subnet is the subnet of the addons' bridge; the zero Prefix is none, and no container is then in
	// the policy.
	Subnet netip.Prefix
	// Dir is where the policy's file goes, Spool where the proxy says how it is (config.EgressDirs);
	// without Spool nobody looks.
	Dir, Spool string
	// Lookup resolves a name of a node; nil: the system's resolver.
	Lookup func(ctx context.Context, name string) ([]netip.Addr, error)
	Log    *slog.Logger
	Now    func() time.Time
}

// Keeper keeps the policy of egress: Run makes it, in its file and in memory.
type Keeper struct {
	o     Options
	path  string
	wake  *events.Hub
	build builder
	notes notes
	proxy proxyWatch

	policy atomic.Pointer[egress.Policy] // nil until the first is made
	// asked counts the calls of Wake, seen is the count at the start of the last round, and made is
	// kicked at the end of each.
	asked, seen atomic.Uint64
	made        *events.Hub

	mu sync.Mutex
	// doc is the policy made last; before the first it is the one the panel before this one left in the
	// file, which the proxy still goes by.
	doc egress.Doc
	// unwritten: the file may not hold doc.
	unwritten bool
	// drops counts the calls of Drop, and dropped has the count at the last one of an installation.
	drops   uint64
	dropped map[string]uint64
}

var _ v3auth.EgressPolicy = (*Keeper)(nil)

// New reads the policy a panel before this one left. Nothing is written until Run.
func New(o Options) *Keeper {
	if o.Lookup == nil {
		o.Lookup = lookupRooted
	}
	k := &Keeper{o: o, path: filepath.Join(o.Dir, egress.PolicyFile), wake: events.NewHub(), made: events.NewHub(), dropped: map[string]uint64{},
		notes: notes{log: o.Log}, proxy: proxyWatch{spool: o.Spool},
		build: builder{q: o.Store.Q, usage: egresslog.NewStore(o.Store, o.Now), subnet: o.Subnet, now: o.Now,
			closer: closer{q: o.Store.Q, set: o.Settings, lookup: o.Lookup, now: o.Now}}}
	left, err := egress.Load(k.path, o.Subnet)
	switch {
	case err == nil:
		k.doc = left.Doc()
	case !errors.Is(err, fs.ErrNotExist): // the proxy does not take it either, and lets nothing out
		o.Log.Warn("addons v3: the policy of egress a panel left does not read, a new one takes its place", "err", err)
	}
	return k
}

// Policy is what the installations may reach now: a snapshot, to be asked for anew by every request.
// Until the first is made it is nil, which lets nothing out.
func (k *Keeper) Policy() *egress.Policy { return k.policy.Load() }

// For is the policy for a request of the installation iid, whose session is good. The policy follows a
// start of the panel, an approval and a save of the settings by a moment, and a request within it would
// be told that its host is closed, which an addon takes as final: it waits for the round that sees
// what has changed. One the policy does not get to know in time goes by what there is.
func (k *Keeper) For(ctx context.Context, iid string) *egress.Policy {
	ctx, cancel := context.WithTimeout(ctx, awaitMax)
	defer cancel()
	asked := k.asked.Load()
	for {
		made := k.made.Wait() // before the look, so that none is lost
		policy := k.Policy()
		if k.seen.Load() >= asked && policy.Has(iid) {
			return policy
		}
		select {
		case <-ctx.Done():
			return policy
		case <-made:
		}
	}
}

// Wake has the policy made anew soon: something it is made of has changed.
func (k *Keeper) Wake() {
	k.asked.Add(1)
	k.wake.Kick()
}

// Run makes the policy until ctx ends. It is run once.
func (k *Keeper) Run(ctx context.Context) {
	for {
		changed, woken := k.o.Host.Changed(), k.wake.Wait() // before the look, so that none is lost
		if k.o.Host.Loaded() {
			k.round(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(roundEvery):
			continue
		case <-changed:
		case <-woken:
		}
		if !pace.Sleep(ctx, gatherFor) {
			return
		}
	}
}

// round makes the policy once. While the database does not answer, the one there is holds.
func (k *Keeper) round(ctx context.Context) {
	bounded, cancel := context.WithTimeout(ctx, roundTimeout)
	defer cancel()
	defer func(asked uint64) {
		k.seen.Store(asked)
		k.made.Kick()
	}(k.asked.Load())
	f, since := faults{}, k.dropCount()
	doc, err := k.build.build(bounded, k.o.Host.Snapshot(), f)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		for about, why := range k.notes.told { // nobody looked whether they are gone
			f[about] = why
		}
		delete(f, aboutProxy)
		f["the policy"] = "it is not made anew: " + err.Error()
	} else if err := k.publish(doc, since); err != nil {
		f["the file of the policy"] = err.Error()
	}
	if err := k.proxy.look(k.seq(), k.o.Now()); err != nil {
		f[aboutProxy] = err.Error()
	}
	k.notes.tell(f)
}

func (k *Keeper) dropCount() uint64 {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.drops
}

func (k *Keeper) seq() int64 {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.doc.Seq
}

// publish puts doc in force when it says something new, without the installations dropped after since:
// doc may be of the database as it was before they were suspended.
func (k *Keeper) publish(doc egress.Doc, since uint64) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	doc.Installs = slices.DeleteFunc(doc.Installs, func(in egress.Installation) bool { return k.dropped[in.IID] > since })
	for iid, at := range k.dropped {
		if at <= since {
			delete(k.dropped, iid) // no policy still in the making is older
		}
	}
	doc.Seq = k.doc.Seq
	if _, err := os.Stat(k.path); err != nil {
		k.unwritten = true // the volume is on tmpfs, and was made anew
	}
	if k.policy.Load() != nil && !k.unwritten && reflect.DeepEqual(doc, k.doc) {
		return nil
	}
	return k.put(doc, true)
}

// put makes doc the policy with a seq of its own and writes its file; k.mu is held. ready: it is for
// net/fetch as well.
func (k *Keeper) put(doc egress.Doc, ready bool) error {
	// The clock keeps the seq growing after a reboot, which leaves no file.
	doc.Seq = max(k.doc.Seq+1, k.o.Now().UnixMilli())
	policy, err := egress.NewPolicy(doc, k.o.Subnet)
	if err != nil {
		return err
	}
	k.doc = doc
	if ready {
		k.policy.Store(policy)
	}
	err = policy.Write(k.path)
	k.unwritten = err != nil
	return err
}

// Drop implements v3auth.EgressPolicy: the file and the policy in memory are without iid once it
// returns. When the file cannot be written it is removed instead: then the proxy lets nobody out until
// the next policy, rather than an installation the admin has stopped.
func (k *Keeper) Drop(iid string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.drops++
	k.dropped[iid] = k.drops
	doc, made := k.doc, k.policy.Load() != nil
	doc.Installs = slices.DeleteFunc(slices.Clone(doc.Installs), func(in egress.Installation) bool { return in.IID == iid })
	if len(doc.Installs) == len(k.doc.Installs) && !(made && k.unwritten) {
		return nil
	}
	err := k.put(doc, made)
	if err == nil {
		return nil
	}
	if gone := os.Remove(k.path); gone != nil && !errors.Is(gone, fs.ErrNotExist) {
		err = errors.Join(err, gone)
	}
	return err
}
