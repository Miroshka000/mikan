package runner

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/bundle"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/contract"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/session"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/transport"
)

// The lanes the runtime serves. Their polls together are 6 of the 8 the panel lets wait.
const (
	laneInteractive = "interactive"
	lanePayments    = "payments"
	laneEvents      = "events"
	laneControl     = "control"
)

var servedLanes = []string{laneControl, laneInteractive, lanePayments, laneEvents}

// Options are what a Runner needs besides its handlers.
type Options struct {
	Log *slog.Logger
	// Bundle is the addon's pages, nil without any.
	Bundle *bundle.Bundle
	// Contained: the process is a container of the host (session.Contained).
	Contained bool
	// Started is called once there is a session, before any item and any loop. Its context is what
	// the handlers work under: on a stop it lives on until they had their time to finish.
	Started func(handling context.Context)
	// Loops are the author's own work beside the items. Their context ends when the addon takes no
	// more work, and a stop waits for them as it does for the handlers. An error of one before that
	// ends the run with it.
	Loops []func(ctx context.Context) error
}

// Runner is one run of an addon.
type Runner struct {
	session   *session.Session
	transport *transport.Transport
	handlers  map[string]Handler
	options   Options
	log       *slog.Logger
	status    *Status

	// work is the life of the run: requests to the panel go with it. handling is the handlers',
	// and ends before it when a stop runs out of time.
	work        context.Context
	handling    context.Context
	endHandling context.CancelFunc
	working     sync.WaitGroup // the polls and the handlers
	asked       chan *Item     // the item stop, for serve to answer
}

// New is a run of the addon of s with a handler for each kind it takes. A kind the contract does
// not have is a mistake of the author's.
func New(s *session.Session, t *transport.Transport, handlers map[string]Handler, o Options) (*Runner, error) {
	for kind := range handlers {
		if _, known := contract.Kinds[kind]; !known {
			return nil, fmt.Errorf("a handler for %q, which is no kind of the inbox", kind)
		}
	}
	status := &Status{transport: t, session: s, log: o.Log, news: make(chan struct{}, 1)}
	return &Runner{session: s, transport: t, handlers: handlers, options: o, log: o.Log, status: status, asked: make(chan *Item)}, nil
}

// Status is where the addon tells of its troubles.
func (r *Runner) Status() *Status { return r.status }

// Run works until ctx ends, the panel asks the addon to stop or the session ends for good, with
// its *session.Fatal then. When ctx ends, the items at hand are finished first. It runs once.
func (r *Runner) Run(ctx context.Context) error {
	work, cancel := context.WithCancel(context.WithoutCancel(ctx))
	r.work = work
	r.handling, r.endHandling = context.WithCancel(work)
	var life sync.WaitGroup
	defer life.Wait()
	defer cancel()
	defer r.endHandling()
	life.Go(func() { _ = r.session.Run(work) }) // serve gives the *session.Fatal it may end with
	if !r.awaitSession(ctx) {
		return r.session.Err()
	}
	life.Go(func() { r.status.run(work) })
	life.Go(func() { r.giveBundle(work) })
	if r.options.Started != nil {
		r.options.Started(r.handling)
	}
	return r.serve(ctx)
}

// awaitSession waits for the first session for as long as the panel is silent; false: ctx or the
// session ended before there was one.
func (r *Runner) awaitSession(ctx context.Context) bool {
	for ctx.Err() == nil && r.session.Err() == nil {
		if _, err := r.session.Token(ctx); err == nil {
			return true
		}
	}
	return false
}

// serve polls the lanes of the grant, whatever they come to be, until the run is over.
func (r *Runner) serve(ctx context.Context) error {
	intake, stopIntake := context.WithCancel(ctx)
	defer stopIntake()
	served := map[string]*service{}
	failed := r.startLoops(intake)
	for {
		changed := r.session.Changed()
		r.serveLanes(intake, served, r.session.State().Lanes)
		select {
		case <-changed:
		case <-r.session.Dead():
			stopIntake()
			r.endHandling()
			r.drain(0)
			return r.session.Err()
		case it := <-r.asked:
			stopIntake()
			r.agreeToStop(it)
			r.awaitKill(ctx)
			return nil
		case err := <-failed:
			stopIntake()
			r.drain(stopGrace)
			if ended := r.session.Err(); ended != nil {
				return ended // which is why the loop failed
			}
			return err
		case <-ctx.Done():
			r.drain(stopGrace)
			return nil
		}
	}
}

// startLoops starts the author's loops and gives where the first failure of one comes.
func (r *Runner) startLoops(intake context.Context) <-chan error {
	failed := make(chan error, len(r.options.Loops))
	for _, loop := range r.options.Loops {
		r.working.Go(func() {
			if err := loop(intake); err != nil && intake.Err() == nil {
				failed <- err
			}
		})
	}
	return failed
}

// service is the polls of one lane; done is closed once they have ended.
type service struct {
	stop    context.CancelFunc
	stopped bool
	done    chan struct{}
}

// serveLanes starts the polls of the lanes given that have none and ends those of the others.
func (r *Runner) serveLanes(intake context.Context, served map[string]*service, given []string) {
	for _, lane := range servedLanes {
		now, wanted := served[lane], slices.Contains(given, lane)
		switch {
		case !wanted && now != nil:
			now.stop()
			now.stopped = true
		case wanted && (now == nil || now.stopped):
			served[lane] = r.serveLane(intake, lane, now)
		}
	}
}

// serveLane polls lane after the polls of before have ended: two loops of the events lane would
// break its order.
func (r *Runner) serveLane(intake context.Context, lane string, before *service) *service {
	ctx, cancel := context.WithCancel(intake)
	s := &service{stop: cancel, done: make(chan struct{})}
	r.working.Go(func() {
		defer close(s.done)
		if before != nil {
			<-before.done
		}
		switch lane {
		case laneControl:
			r.pollControl(ctx)
		case laneEvents:
			r.pollEvents(ctx)
		default:
			r.pollSyncLane(ctx, lane)
		}
	})
	return s
}

func (r *Runner) pollSyncLane(ctx context.Context, lane string) {
	var polls sync.WaitGroup
	running := new(atomic.Int64)
	for range syncPolls {
		polls.Go(func() { r.pollSync(ctx, lane, running) })
	}
	polls.Wait()
}
