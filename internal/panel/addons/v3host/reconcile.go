package v3host

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"mikan/internal/pace"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/store/db"
)

const (
	// settleTimeout bounds one round of a Reconciler's in the database.
	settleTimeout = 10 * time.Second
	// The most letters of an outcome the panel keeps: of its code and of the line beside it.
	outcomeCodeMax, outcomeErrorMax = 64, 500
)

// settleAgain is the pause before another try at what the database did not take.
var settleAgain = pace.Backoff{Base: time.Second, Max: time.Minute}

// ReconcilerOptions are what a Reconciler works with.
type ReconcilerOptions struct {
	// Host tells what it says, and what the panel has asked it.
	Host   *Host
	Grants *v3store.Grants
	// Tx is one transaction of the panel's database (store.Store.Tx).
	Tx func(ctx context.Context, fn func(q *db.Queries) error) error
	// Notify tells the admin of what the host did by itself. It does not wait for the message to go.
	Notify func(ctx context.Context, n Notice)
	Log    *slog.Logger
}

// Reconciler takes what the host has done by itself into the grants and the states (§4.9, §11.4,
// §11.5), which the panel lets addons in by and want.json is made of: the builds it did not bring up
// (Last) and the marks it holds installations stopped by (Stop). Each is taken in once: the state tells
// of a mark by its id (addon_runtime.host_stop_seen), and a failed build leaves its slot no rev the host
// tried it under. First, Settle and Run are one goroutine's at a time.
type Reconciler struct {
	host   *Host
	grants *v3store.Grants
	tx     func(ctx context.Context, fn func(q *db.Queries) error) error
	notify func(ctx context.Context, n Notice)
	log    *slog.Logger
	// first are the changes of First that Run has yet to follow.
	first []change
	// cutOff: the admin was told that the containers are stopped for want of the bridge's isolation, and
	// not yet that it is back.
	cutOff bool
}

// change is what one word of the host's changed of an installation: nothing, when done says so.
type change struct {
	iid string
	// done goes to AfterHalt: what follows it outside the database.
	done v3auth.Suspension
	// what is said in the log with attrs, "" for nothing.
	what   string
	attrs  []any
	notice *Notice
}

// NewReconciler takes in what o.Host says.
func NewReconciler(o ReconcilerOptions) *Reconciler {
	return &Reconciler{host: o.Host, grants: o.Grants, tx: o.Tx, notify: o.Notify, log: o.Log}
}

// First takes in what the host says as the panel starts, before an addon is let in: whoever was stopped
// while the panel was down learns the reason from its first handshake. What follows outside the
// database waits for Run, as the parts of the panel it is told to do not run yet.
func (r *Reconciler) First(ctx context.Context) error {
	changes, err := r.takeIn(ctx)
	r.first = append(r.first, changes...)
	return err
}

// Settle takes in what the host says now and tells of it outside the database. An error is of what the
// database did not take, which the next Settle takes in.
func (r *Reconciler) Settle(ctx context.Context) error {
	r.tellIsolation(ctx)
	changes, err := r.takeIn(ctx)
	r.follow(ctx, changes)
	return err
}

// Run takes in what the host says now and each time it says something new, until ctx ends. What the
// database did not take it tries again, after a pause.
func (r *Reconciler) Run(ctx context.Context) {
	r.follow(ctx, r.first)
	r.first = nil
	for failures := 0; ; {
		said := r.host.reader.Changed() // taken before what the host says is looked at, so no change is lost
		err := r.Settle(ctx)
		if ctx.Err() != nil {
			return
		}
		var again <-chan time.Time
		if err != nil {
			r.log.Error("addons v3: what the host has done is not taken in", "err", err)
			again = time.After(settleAgain.Next(failures))
			failures++
		} else {
			failures = 0
		}
		select {
		case <-ctx.Done():
			return
		case <-said:
		case <-again:
		}
	}
}

// tellIsolation tells the admin that the host has stopped every container, as it cannot put the tables of
// the bridge back, and once more when they are. No state changes for it: the installations are to run,
// and the host starts them again by itself. A panel that starts over in between tells it anew.
func (r *Reconciler) tellIsolation(ctx context.Context) {
	said := r.host.reader.said.Load()
	h := said.freshHealth()
	if h == nil {
		return
	}
	lost, known := h.isolationLost(said.state)
	if !known || lost == r.cutOff {
		return
	}
	r.cutOff = lost
	notice := Notice{Kind: NoticeIsolationBack, Of: strconv.FormatInt(h.At.UnixMilli(), 10)}
	if lost {
		notice.Kind, notice.Failure.Error = NoticeIsolationLost, spec.CleanLine(h.Net.Error, outcomeErrorMax)
		r.log.Error("addons v3: the bridge of the addons is not isolated, and the host has stopped them all", "why", notice.Failure.Error)
	} else {
		r.log.Info("addons v3: the bridge of the addons is isolated again")
	}
	r.notify(ctx, notice)
}

// takeIn takes in what the host says now and gives the changes made, those before an error too: each is
// a transaction of its own. With nothing to take in it does not ask the database, and otherwise once for
// all installations. It asks after the host has spoken: the panel changes a state before it asks for a
// stop, so by then the state of an installation tells of every stop whose mark is there.
func (r *Reconciler) takeIn(ctx context.Context) ([]change, error) {
	said := r.host.reader.said.Load()
	if !said.ofItself() {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, settleTimeout)
	defer cancel()
	wanted, err := r.host.grants.Wanted(ctx)
	if err != nil {
		return nil, err
	}
	var changes []change
	var errs []error
	take := func(c change, err error) {
		if err != nil {
			errs = append(errs, fmt.Errorf("v3host: %s: %w", c.iid, err))
		} else if c.done.Changed {
			changes = append(changes, c)
		}
	}
	for _, w := range wanted {
		if w.Removed {
			continue
		}
		// The mark first: it says more of an installation than a start that failed, by it maybe.
		take(r.takeMark(ctx, said, w))
		take(r.takeFailure(ctx, said, w))
	}
	return changes, errors.Join(errs...)
}

// ofItself: the host tells of something it may have done without the panel's word.
func (s *hostSaid) ofItself() bool {
	if len(s.stops) > 0 {
		return true
	}
	for _, last := range s.state.last {
		if last.failed() {
			return true
		}
	}
	return false
}

// failed: the build did not come up.
func (l Last) failed() bool { return l.State == OutcomeFailed || l.State == OutcomeRefused }

// takeMark takes in the mark the host holds w by, unless it has none or the state tells of it already. A
// mark of the panel's own word, and any of an installation that is not to run, changes no state: the next
// start takes it off. One the panel knows nothing of says that the host has stopped w.
func (r *Reconciler) takeMark(ctx context.Context, said *hostSaid, w v3store.Wanted) (change, error) {
	c := change{iid: w.IID}
	mark, marked := said.stops[w.IID]
	switch {
	case !marked, mark.ID != "" && mark.ID == w.StopSeen, mark.ID == "" && !w.Run:
		return c, nil
	case mark.By == StoppedByCLI:
		c.what, c.notice = "an addon was stopped on the server", &Notice{Kind: NoticeStop, IID: w.IID, Of: mark.ID}
		return r.commit(ctx, c, func(q *db.Queries) (v3auth.Suspension, error) {
			return r.grants.HostStopped(ctx, q, w.IID, mark.ID)
		})
	case !w.Run, mark.By == StoppedByPanel && r.host.startedSince(w.IID, mark):
		return r.commit(ctx, c, func(q *db.Queries) (v3auth.Suspension, error) {
			runs, err := r.grants.HostStopSeen(ctx, q, w.IID, mark.ID)
			return v3auth.Suspension{Changed: runs}, err // want.json is to take the mark off now
		})
	case mark.By == StoppedByHealth:
		return r.takeCrashloop(ctx, w, mark, said.state.installs[w.IID].ManifestSHA256)
	}
	c.what = "the host holds an addon stopped, and the panel knows of no stop"
	return r.commit(ctx, c, func(q *db.Queries) (v3auth.Suspension, error) {
		return r.grants.HostHalted(ctx, q, w.IID, v3auth.HostHalt{State: v3auth.InstallStopped, Reason: v3auth.StopHost, Mark: mark.ID})
	})
}

// takeCrashloop takes in that the host stopped w by mark for the crashes of its container, which ran the
// build of the manifest ran. An approved update that crashed before its handshake did not come up, and is
// given up as one: a start would only run it into the same crashes again, where it now runs the build in
// force.
func (r *Reconciler) takeCrashloop(ctx context.Context, w v3store.Wanted, mark Stop, ran string) (change, error) {
	update := w.Update && ran == w.Build.ManifestSHA256
	failed := v3auth.FailedStart{Rev: w.Build.Rev, ManifestSHA256: w.Build.ManifestSHA256,
		StartFailure: v3auth.StartFailure{Version: w.Build.Version, Code: CodeNoHandshake, Error: "its container kept crashing"}}
	notice := &Notice{Kind: NoticeCrashloop, IID: w.IID, Version: w.Build.Version, Of: mark.ID}
	switch {
	case update && w.Fallback == nil: // the build in force is suspended, so there is none to start
		notice.Kind, notice.Failure = NoticeUpdateFailed, failed.StartFailure
	case update:
		notice.Back = w.Fallback.Version
	case w.Fallback != nil:
		notice.Version = w.Fallback.Version
	}
	c := change{iid: w.IID, what: "an addon keeps crashing, and the host has stopped it", attrs: []any{"version", notice.Version}, notice: notice}
	return r.commit(ctx, c, func(q *db.Queries) (v3auth.Suspension, error) {
		var given v3auth.Suspension
		if update {
			var err error
			if given, err = r.grants.StartFailed(ctx, q, w.IID, failed); err != nil {
				return v3auth.Suspension{}, err
			}
		}
		halted, err := r.grants.HostHalted(ctx, q, w.IID, v3auth.HostHalt{State: v3auth.InstallCrashloop, Mark: mark.ID})
		return v3auth.Suspension{Changed: given.Changed || halted.Changed, InForce: given.InForce || halted.InForce,
			Tokens: given.Tokens + halted.Tokens}, err
	})
}

// takeFailure takes in that the host did not bring up the build of w, if it says so.
func (r *Reconciler) takeFailure(ctx context.Context, said *hostSaid, w v3store.Wanted) (change, error) {
	c := change{iid: w.IID}
	failed, told := said.state.failedStart(w)
	if !told {
		return c, nil
	}
	c.what, c.attrs = "the host did not bring up a build", []any{"version", failed.Version, "code", failed.Code, "why", failed.Error}
	notice := &Notice{Kind: NoticeStartFailed, IID: w.IID, Version: failed.Version, Failure: failed.StartFailure, Of: failed.ManifestSHA256}
	switch {
	case w.Update:
		notice.Kind, c.notice = NoticeUpdateFailed, notice
		if w.Fallback != nil {
			notice.Back = w.Fallback.Version
		}
	case w.State == v3auth.InstallRunning:
		c.notice = notice
	}
	return r.commit(ctx, c, func(q *db.Queries) (v3auth.Suspension, error) {
		return r.grants.StartFailed(ctx, q, w.IID, failed)
	})
}

// commit makes c by take, in a transaction of its own. An installation removed since changes no more.
func (r *Reconciler) commit(ctx context.Context, c change, take func(q *db.Queries) (v3auth.Suspension, error)) (change, error) {
	err := r.tx(ctx, func(q *db.Queries) (err error) {
		c.done, err = take(q)
		return err
	})
	if err != nil {
		c.done = v3auth.Suspension{}
	}
	if errors.Is(err, v3auth.ErrNotFound) {
		err = nil
	}
	return c, err
}

// follow tells of changes outside the database, all at once: the admin, and then the parts of the panel
// and the host, by want.json. What the host is not told of it finds in the next want.json, which is
// written again by itself, and as the panel starts.
func (r *Reconciler) follow(ctx context.Context, changes []change) {
	var all sync.WaitGroup
	for _, c := range changes {
		if c.what != "" {
			r.log.Warn("addons v3: "+c.what, append([]any{"addon", c.iid}, c.attrs...)...)
		}
		if c.notice != nil {
			r.notify(ctx, *c.notice)
		}
		if ctx.Err() != nil {
			continue
		}
		all.Go(func() {
			if err := r.grants.AfterHalt(ctx, c.iid, c.done); err != nil && ctx.Err() == nil {
				r.log.Error("addons v3: not all is told of what the host did", "addon", c.iid, "err", err)
			}
		})
	}
	all.Wait()
}

// failedStart is the build of w as the host tells that it did not bring it up, by the rev of its slot and
// its manifest; false when it tells of another one, or that this one came up. Two refusals are none of a
// start: that of the build in force while it runs on, as the host would not start it anew with what
// changed of its grant, and that of an entry it cannot read of an installation that is not to run, which
// it looks at anew in each want.json.
func (s hostState) failedStart(w v3store.Wanted) (v3auth.FailedStart, bool) {
	last := s.last[w.IID]
	if !last.failed() || last.Rev != w.Build.Rev || last.ManifestSHA256 != w.Build.ManifestSHA256 {
		return v3auth.FailedStart{}, false
	}
	refused := last.State == OutcomeRefused
	runsOn := !w.Update && s.toRun(w.IID)
	if refused && (runsOn || !w.Run && last.Code == CodeWantInvalid) {
		return v3auth.FailedStart{}, false
	}
	return v3auth.FailedStart{Rev: last.Rev, ManifestSHA256: last.ManifestSHA256, Refused: refused, StartFailure: v3auth.StartFailure{
		Version: w.Build.Version, Code: spec.CleanLine(last.Code, outcomeCodeMax), Error: spec.CleanLine(last.Error, outcomeErrorMax)}}, true
}

// toRun: the host runs iid, or a start of it is on its way.
func (s hostState) toRun(iid string) bool {
	return s.status[iid] == StatusRunning || s.status[iid] == StatusStarting
}

// startedSince: the start the state of iid tells of came after the stop of mark, which the panel asked
// for. Before this process of the panel's asked for a stop it changed the state, so what the state says
// now is later. A stop asked for before this process started may be later than the state, when a
// restore brought the database back: the want.json that was there as it started tells whether a start
// was asked for after that stop.
func (h *Host) startedSince(iid string, mark Stop) bool {
	if strings.HasPrefix(mark.Req, h.requests) {
		return true
	}
	in := h.found.Installs[iid]
	return in.Run && (in.Lift == mark.ID || 0 < mark.ReqAt && mark.ReqAt < h.found.Gen)
}
