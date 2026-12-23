package addon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/contract"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/redact"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/runner"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/session"
)

// App is an addon: its handlers, and then its Run. The handlers are given before Run, and one kind
// of work has one. Handlers run in parallel, but for the events and the notices, which come one by
// one in their order.
type App struct {
	options  options
	handlers map[string]handler
	events   map[string]handler // of the kind event, by the event's type
	loops    []loop
	faults   []error // mistakes in what the author gave, which Run tells

	started atomic.Bool
	live    atomic.Pointer[run] // once there is a session
	stderr  io.Writer
}

type handler func(*Ctx, *Item) (any, error)

type loop struct {
	name string
	run  func(*Ctx) error
}

// New is an addon with the manifest mikan.addon.json beside the program, or in the working folder,
// and the panel the host names in the environment.
func New(opts ...Option) *App {
	return &App{options: optionsOf(opts), handlers: map[string]handler{}, events: map[string]handler{}, stderr: os.Stderr}
}

// Run works until ctx ends, the process gets SIGTERM or an interrupt, or the panel asks it to stop.
// It takes no new work then, gives the handlers 8 seconds to finish and returns nil.
//
// An error is why the addon cannot work: a mistake in it, a refusal of the panel only the admin or
// the author can lift, or the failure of a loop. Run has written it to stderr, where the admin
// finds it, so the program has but to exit with 1. An App runs once.
func (a *App) Run(ctx context.Context) error {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := a.run(ctx)
	if err != nil {
		_, _ = fmt.Fprintln(a.stderr, reasonOf(err))
	}
	return err
}

// reasonOf is the line for stderr. A refusal of the panel has the code of the reference in it.
func reasonOf(err error) string {
	var fatal *session.Fatal
	if errors.As(err, &fatal) {
		return redact.Text(fatal.Error())
	}
	return "mikan: " + redact.Text(err.Error())
}

func (a *App) run(ctx context.Context) error {
	if a.started.Swap(true) {
		return errors.New("an App runs once")
	}
	r, err := a.assemble()
	if err != nil {
		return err
	}
	return r.runner.Run(ctx)
}

// Go runs f beside the items for as long as the addon works: the loop of getUpdates, a timetable.
// It starts once the addon has a session. The context ends when the addon is to stop, and f has 8
// seconds to return. An error of f stops the addon, and Run gives it; nil ends f alone.
//
// Settings of its Ctx are always those in force.
func (a *App) Go(name string, f func(*Ctx) error) {
	a.loops = append(a.loops, loop{name, f})
}

// Item is an item of the queue as Handle gives it.
type Item struct {
	// ID is the same in every delivery. Seq is the number of an item of the events lane, 0 in others.
	ID   string
	Seq  int64
	Lane string
	Kind string
	// Ctx is what the panel says of the item, and Body the item itself, by the kind's entry in the
	// reference of the queue.
	Ctx, Body []byte
}

// Handle takes the items of a kind as they come. What h gives is the result of the answer; an error
// of Fail says its code, and any other is a failure that may be tried again. The kinds that have a
// method of App are easier by it, and stop the SDK answers itself.
func (a *App) Handle(kind string, h func(*Ctx, *Item) (any, error)) {
	switch _, known := contract.Kinds[kind]; {
	case !known:
		a.fault("Handle: %q is no kind of the queue", kind)
	case kind == kindStop:
		a.fault("Handle: the SDK answers %s itself: watch the end of the context", kind)
	case a.handlers[kind] != nil:
		a.fault("%s has two handlers", kind)
	default:
		a.handlers[kind] = h
	}
}

func (a *App) fault(format string, args ...any) {
	a.faults = append(a.faults, fmt.Errorf(format, args...))
}

// Fail is an error with the code of the answer to an item: a-z, 0-9, _ and ., up to 64 characters.
// retry tells that the item may succeed later. For an event, which nobody waits an answer of,
// retry has it come again, and without it the event is passed over. The reason err goes into the
// journal alone.
func Fail(code string, retry bool, err error) error {
	return &runner.Failure{Code: code, Retry: retry, Err: err}
}
