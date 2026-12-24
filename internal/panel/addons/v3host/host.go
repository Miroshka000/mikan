package v3host

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"mikan/internal/pace"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
)

// featureV3 is the capability of a host that runs addons v3 at all (host_features.yaml): it comes
// with all it takes, the emergency stop included.
const featureV3 = "addons-v3"

const (
	// wantEvery is how often the panel looks at the grants by itself: another process of its own, mikan
	// on the server's console, may have changed them.
	wantEvery = 10 * time.Minute
	// wantTimeout bounds a write of want.json, and how long Apply and Retract wait for one.
	wantTimeout = 5 * time.Second
)

// wantAgain is the pause before another try at a want.json that was not written.
var wantAgain = pace.Backoff{Base: time.Second, Max: time.Minute}

// Grants is what the database says the host is to run (v3store.Installs).
type Grants interface {
	// Wanted is what the host is to make of every installation, of one moment.
	Wanted(ctx context.Context) ([]v3store.Wanted, error)
	// Manifests are the bytes of the manifests of sha256s, by the hex sha256.
	Manifests(ctx context.Context, sha256s []string) (map[string][]byte, error)
}

// HostOptions are what a Host works with.
type HostOptions struct {
	// Dir is addons/ of the panel's data directory.
	Dir    string
	Grants Grants
	// Chains has the documents the host checks a build by that is not the admin's own; nil has none.
	Chains Chains
	// Reader tells what the host says, and holds the table of what it runs.
	Reader *Reader
	// Wake has the host look at want.json (hostchan.Channel.WakeAddons).
	Wake func() error
	// Held: no want.json is written before Release. The database may lack installations the host runs, as
	// after a restore of the database alone, and by such a want.json it would stop them (v3migrate).
	Held bool
	Log  *slog.Logger
	Now  func() time.Time
}

// Host is the host of addons v3 as the panel asks it to act (v3auth.Host), through the files the host
// reads (host.yaml): want.json, what it is to run, and the requests of stops. It also tells the host
// of the handshakes (v3auth.HandshakeObserver). Run is the one that writes want.json; the methods may
// be called at once from many goroutines.
type Host struct {
	dir    string
	grants Grants
	chains Chains
	reader *Reader
	wake   func() error
	log    *slog.Logger
	now    func() time.Time

	// free is closed once want.json may be written, and release closes it.
	free    chan struct{}
	release func()
	// asks has a word in it while Run has callers' writes to look for.
	asks chan struct{}
	mu   sync.Mutex
	// next is the write of want.json the callers wait for, nil while nobody does.
	next *writing
	// stamped is the last stamp.
	stamped int64

	// requests is what the ids of this process's requests to stop begin with (newStopID), and found is
	// the want.json that was there as it started: by them it tells which stop its states are later than
	// (startedSince).
	requests string
	found    Want

	// signals lets one handshake at a time be written.
	signals sync.Mutex

	// The rest is Run's alone. marks are the marks of stops want.json was made by last, and unused says
	// since when nothing needs a file, by its path.
	marks  map[string]Stop
	unused map[string]time.Time
}

var (
	_ v3auth.Host              = (*Host)(nil)
	_ v3auth.HandshakeObserver = (*Host)(nil)
)

// writing is a write of want.json somebody waits for: over is closed once gen, that of the file, or
// err tells how it went.
type writing struct {
	over chan struct{}
	gen  int64
	err  error
}

// NewHost asks the host by the files in o.Dir. The want.json there, of the panel before a restart,
// tells how far its gens have come.
func NewHost(o HostOptions) *Host {
	h := &Host{dir: o.Dir, grants: o.Grants, chains: o.Chains, reader: o.Reader, wake: o.Wake, log: o.Log, now: o.Now,
		asks: make(chan struct{}, 1), requests: randomHex(stopIDHalf)}
	h.found = h.written()
	h.stamped = h.found.Gen
	h.free = make(chan struct{})
	h.release = sync.OnceFunc(func() { close(h.free) })
	if !o.Held {
		h.release()
	}
	return h
}

// Release lets want.json be written (HostOptions.Held): the database has every installation the host is
// to run. Who asked for a write before waits for it until then.
func (h *Host) Release() { h.release() }

// at is the path of a file of host.yaml, or of one in a directory of it.
func (h *Host) at(file string, name ...string) string {
	return filepath.Join(append([]string{h.dir, filepath.FromSlash(file)}, name...)...)
}

// stamp is a moment of the panel's in unix milliseconds, later than any it gave before and than the
// want.json the host has applied, whatever the clock does. The gen of a want.json and the time of a
// request to stop are stamps both, so the host can tell which came first: a start takes off no stop
// that was asked for after its want.json was made (§4.9).
func (h *Host) stamp() int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.stamped = max(h.stamped+1, h.reader.WantGen()+1, h.now().UnixMilli())
	return h.stamped
}

// Apply implements v3auth.Host: the host is told of the build once want.json says what the grants do.
// It outlives ctx, the admin's request, as the approval committed.
func (h *Host) Apply(ctx context.Context, a v3auth.HostApply) error {
	if !slices.Contains(h.reader.HostFeatures(), featureV3) {
		return fmt.Errorf("v3host: run %s: %w", a.IID, v3auth.ErrHostOutdated)
	}
	return h.tell(ctx, a.IID)
}

// Retract implements v3auth.Host. It is told whatever the host can do: one that runs nothing has
// nothing to give up. As Apply it outlives ctx.
func (h *Host) Retract(ctx context.Context, iid string) error { return h.tell(ctx, iid) }

// GrantsChanged implements v3auth.Host. Run writes want.json, and tries again by itself when it cannot.
func (h *Host) GrantsChanged() { h.ask() }

// tell has the host told what the grants say after a change of iid's.
func (h *Host) tell(ctx context.Context, iid string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), wantTimeout)
	defer cancel()
	if _, err := h.WriteWant(ctx); err != nil {
		return fmt.Errorf("v3host: the host is not told of %s: %w", iid, err)
	}
	return nil
}

// WriteWant has want.json written, whatever the host can do or has told of itself, and gives the gen
// of the file: it says all that was committed before the call. An error leaves the file before, or
// none; Run tries again by itself.
func (h *Host) WriteWant(ctx context.Context) (int64, error) {
	w := h.ask()
	select {
	case <-w.over:
		return w.gen, w.err
	case <-ctx.Done():
		return 0, fmt.Errorf("v3host: want.json is not written yet: %w", ctx.Err())
	}
}

// ask gives the next write of want.json, which begins after the call: it looks at the grants then. One
// under way may have looked before, so it is nobody's who asks now.
func (h *Host) ask() *writing {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.next == nil {
		h.next = &writing{over: make(chan struct{})}
		select {
		case h.asks <- struct{}{}:
		default: // Run has a word it has not come to yet
		}
	}
	return h.next
}

// asked takes the write the callers wait for, nil without any: who asks from now on gets another.
func (h *Host) asked() *writing {
	h.mu.Lock()
	defer h.mu.Unlock()
	w := h.next
	h.next = nil
	return w
}

// due is what Run has to do by itself.
type due int

const (
	dueNothing due = iota
	// dueLook: the grants or the host may say something new, and want.json is written if they do.
	dueLook
	// dueWrite: want.json is written whatever it says.
	dueWrite
)

// Run writes want.json until ctx ends, one write at a time: when a caller asks (WriteWant), and by
// itself once the host has told of itself, when a write failed, when the host marks a stop the file
// does not know of, and every wantEvery. A server whose host runs no addons v3 gets no file, nor does any
// before Release.
func (h *Host) Run(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-h.free:
	}
	every := time.NewTicker(wantEvery)
	defer every.Stop()
	var again <-chan time.Time
	toDo, failures := dueWrite, 0
	for {
		said := h.reader.Changed() // taken before what the host says is looked at, so no change is lost
		if h.newMark() {
			toDo = max(toDo, dueLook)
		}
		if w := h.asked(); w != nil || toDo != dueNothing && h.reader.table.Loaded() {
			err := h.serve(ctx, w, toDo)
			if ctx.Err() != nil {
				return
			}
			toDo, again = dueNothing, nil
			if err != nil {
				h.log.Error("addons v3: want.json does not say what the host is to run", "err", err)
				again = time.After(wantAgain.Next(failures))
				failures++
			} else {
				failures = 0
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-said:
		case <-h.asks:
		case <-every.C:
			toDo = max(toDo, dueLook)
		case <-again:
			toDo, again = dueWrite, nil
		}
	}
}

// serve writes want.json, for those who wait for w or, without it, as it is due, and tells them how it
// went.
func (h *Host) serve(ctx context.Context, w *writing, toDo due) error {
	gen, err := h.write(ctx, w != nil || toDo == dueWrite)
	if w != nil {
		w.gen, w.err = gen, err
		close(w.over)
	}
	return err
}

// newMark: the host holds an installation stopped by a mark that want.json was not made by. If the states
// tell of the mark, the next file alone takes it off.
func (h *Host) newMark() bool {
	for iid, mark := range h.reader.Stops() {
		if known, ok := h.marks[iid]; !ok || known.ID != mark.ID {
			return true
		}
	}
	return false
}
