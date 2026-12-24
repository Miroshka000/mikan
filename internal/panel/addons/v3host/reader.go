package v3host

import (
	"log/slog"
	"maps"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/events"
)

// looksApart is the shortest time from one look at the host's files to the next.
const looksApart = time.Second

// Reader is what the host of addons v3 says through its files, as of the last look at them (Refresh).
// It fills the table of what the host runs, and tells the rest itself. Its methods may be called at
// once from many goroutines.
type Reader struct {
	table *v3store.HostTable
	log   *slog.Logger
	built string // the directory of the manifests of builds

	// The turns of looks: next is closed once the look that callers wait for is over, nil while none
	// is due, and looked is when the last one began.
	turn   sync.Mutex
	next   chan struct{}
	looked time.Time

	// The files, of one look at a time.
	files  sync.Mutex
	state  hostFile[hostState]
	stops  hostFile[map[string]Stop]
	health hostFile[*HealthReport]
	off    hostFile[V3OffCode] // the state again, for a panel whose addons v3 are off

	// said is what the files said at the last look, whole: nothing changes it once it is there.
	said    atomic.Pointer[hostSaid]
	changes *events.Hub
}

// hostSaid is what the files said together at one look.
type hostSaid struct {
	state  hostState
	stops  map[string]Stop
	health *HealthReport
}

// NewReader reads the files the host writes in dir, addons/ of the panel's data directory, and fills
// table with what it runs. It has read nothing before the first Refresh.
func NewReader(dir string, table *v3store.HostTable, log *slog.Logger) *Reader {
	at := func(file string) string { return filepath.Join(dir, filepath.FromSlash(file)) }
	r := &Reader{table: table, log: log, built: at(BuiltDir), changes: events.NewHub(),
		state:  hostFile[hostState]{path: at(StateFile), limit: StateMaxBytes, parse: parseState},
		stops:  hostFile[map[string]Stop]{path: at(StopsFile), limit: StopsMaxBytes, parse: parseStops},
		health: hostFile[*HealthReport]{path: at(HealthFile), limit: HealthMaxBytes, parse: parseHealth},
		off:    hostFile[V3OffCode]{path: at(StateFile), limit: StateMaxBytes, parse: parseOff},
	}
	r.said.Store(&hostSaid{})
	return r
}

// Refresh looks at the host's files, and returns once the table and the reader hold what they say.
// Two looks are looksApart apart at least, whoever asks, so guesses at bootstraps cost no more: a
// call that comes sooner waits for the next look, which serves every caller that waits. So what the
// host wrote before the call is there when it returns.
func (r *Reader) Refresh() {
	r.turn.Lock()
	if next := r.next; next != nil {
		r.turn.Unlock()
		<-next
		return
	}
	next := make(chan struct{})
	r.next = next
	wait := looksApart - time.Since(r.looked)
	r.turn.Unlock()
	defer close(next)
	time.Sleep(wait) // none when the last look is old enough
	r.turn.Lock()
	r.next, r.looked = nil, time.Now()
	r.turn.Unlock()
	r.look()
}

// look reads the files that changed and passes on what they say now. The marks of stops are read
// after the state: the host takes one off before it writes the epoch it starts the installation in,
// so whoever sees the epoch sees the mark gone.
func (r *Reader) look() {
	r.files.Lock()
	defer r.files.Unlock()
	state := r.state.read(r.log)
	stops := r.stops.read(r.log)
	health := r.health.read(r.log)
	if !state && !stops && !health {
		return
	}
	r.said.Store(&hostSaid{state: r.state.value, stops: r.stops.value, health: r.health.value})
	if state || stops {
		r.fillTable()
	}
	r.changes.Kick()
}

// fillTable puts how the host runs its installations into the table, once both the state and the
// marks are known: an installation whose mark is not would pass for one that runs. A state without a
// key of v3 is no report before the host's first one, and leaves the table as it is; after one it
// says that the host runs nothing of v3 any more.
func (r *Reader) fillTable() {
	if !r.state.known || !r.stops.known || !r.state.value.reported && !r.table.Loaded() {
		return
	}
	report := make(map[string]v3store.HostEntry, len(r.state.value.installs))
	for iid, entry := range r.state.value.installs {
		_, entry.Stopped = r.stops.value[iid]
		report[iid] = entry
	}
	if left := r.table.Sync(report); len(left) > 0 {
		r.log.Warn("addons v3: the host gave one address to several installations, none of them is let in", "installs", left)
	}
}

// HostFeatures are the names of host_features.yaml the host found to hold on this server; none
// until it has reported.
func (r *Reader) HostFeatures() []string { return slices.Clone(r.said.Load().state.features) }

// RunsV3: the host runs addons v3. False until it has told of itself.
func (r *Reader) RunsV3() bool { return slices.Contains(r.said.Load().state.features, featureV3) }

// Off is what the server lacks for addons v3 by the file as it is now, "" when the host names nothing.
// It is for a panel without them, which never looks at the rest (Refresh): so nothing is let in by it.
func (r *Reader) Off() V3OffCode {
	r.files.Lock()
	defer r.files.Unlock()
	r.off.read(r.log)
	return r.off.value
}

// Bridge is the addons' bridge on this server; false until the host has told of it, and when it is
// not the bridge the panel was started for.
func (r *Reader) Bridge() (Bridge, bool) {
	b := r.said.Load().state.bridge
	if b == nil {
		return Bridge{}, false
	}
	return *b, true
}

// Stops are the marks of the installations the host holds stopped (§4.9), by iid. A mark that did
// not read is among them with no id.
func (r *Reader) Stops() map[string]Stop { return maps.Clone(r.said.Load().stops) }

// Health is the health of the containers as the host took it last, false while it has not. The
// caller tells by At whether it still counts (HealthStale).
func (r *Reader) Health() (HealthReport, bool) {
	h := r.said.Load().health
	if h == nil {
		return HealthReport{}, false
	}
	return h.clone(), true
}

// Last is how the last build the panel asked the host to run of iid went (§11.5); false when the
// host tells of none.
func (r *Reader) Last(iid string) (Last, bool) {
	last, ok := r.said.Load().state.last[iid]
	return last, ok
}

// WantGen is the gen of the last want.json the host has applied, 0 while it has told of none.
func (r *Reader) WantGen() int64 { return r.said.Load().state.wantGen }

// Changed is closed once a look finds that one of the files says something new, after the table has
// it. Who follows the host takes Changed first and what it says after.
func (r *Reader) Changed() <-chan struct{} { return r.changes.Wait() }
