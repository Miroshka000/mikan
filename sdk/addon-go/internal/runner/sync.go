package runner

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"runtime/debug"
	"sync/atomic"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/contract"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/item"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/redact"
)

const (
	// syncPolls is how many polls of a synchronous lane wait at once: while one brings an item,
	// the other takes the next.
	syncPolls = 2
	// syncPauseMax bounds the pause after a failed poll of a synchronous lane: past 5 seconds
	// without one the panel counts the addon as unavailable (§12.4).
	syncPauseMax = 3 * time.Second
	// crowd is how many times the lane's limit of handlers may run. The panel gives no more items
	// than the limit, so past it are only handlers that ignore the end of their context.
	crowd = 2
	// answerTime is what a handler leaves of the deadline for its answer to arrive.
	answerTime = 500 * time.Millisecond
)

// Codes of the runtime in the answers to items.
const (
	codeFailed      = "failed"
	codeTimeout     = "timeout"
	codeBusy        = "busy"
	codeUnsupported = "unsupported_kind"
)

// ErrUnhandled of a handler is as if the kind had none: the application behind the relay is asked
// before anybody knows what it takes.
var ErrUnhandled = errors.New("the kind has no handler")

// errPanic is a handler that panicked: the item may be tried again.
var errPanic = errors.New("the handler panicked")

// pollSync polls a synchronous lane until intake ends; the items are handled in parallel.
func (r *Runner) pollSync(intake context.Context, lane string, running *atomic.Int64) {
	limit := contract.Lanes[lane].InFlight
	p := r.pacer(lane, syncPauseMax)
	for intake.Err() == nil {
		free := limit - int(running.Load())
		// With no room a poll still waits, or the panel would take the addon for a silent one.
		for _, it := range p.poll(intake, max(free, 1)) {
			if running.Load() >= int64(crowd*limit) {
				r.answer(it, nil, &Failure{Code: codeBusy, Retry: true})
				continue
			}
			running.Add(1)
			r.working.Go(func() {
				defer running.Add(-1)
				r.takeSync(it)
			})
		}
	}
}

func (r *Runner) takeSync(it *Item) {
	left := time.Until(it.Deadline)
	ctx, cancel := context.WithTimeout(r.handling, left-min(answerTime, left/4))
	defer cancel()
	result, err := r.handle(ctx, it)
	r.answer(it, result, err)
}

// handle has the author's handler take it, or answers for a kind without one.
func (r *Runner) handle(ctx context.Context, it *Item) (result any, err error) {
	h := r.handlers[it.Kind]
	if h == nil {
		return r.unhandled(it)
	}
	defer func() {
		if p := recover(); p != nil {
			r.panicked(it, p)
			result, err = nil, errPanic
		}
	}()
	call := item.Of(it.ID, it.interaction())
	if it.Lane == laneEvents {
		call = item.Event(it.Seq, it.interaction())
	}
	if result, err = h(item.With(ctx, call), it); errors.Is(err, ErrUnhandled) {
		return r.unhandled(it)
	}
	return result, err
}

// panicked puts what the author's code panicked with in the journal; it is for his deferred recover.
func (r *Runner) panicked(it *Item, p any) {
	r.log.Error("the handler panicked", "kind", it.Kind, "item", it.ID, "panic", redact.Text(fmt.Sprint(p)), "stack", redact.Text(string(debug.Stack())))
}

// unhandled is the answer to a kind the author does not handle: what the panel may take for
// nothing to do, and a refusal for a call somebody waits a result of. An event is passed over.
func (r *Runner) unhandled(it *Item) (any, error) {
	if it.Kind == kindGap {
		r.log.Warn("events are gone before the addon took them, and it does not handle the gap", "item", it.ID)
	}
	if it.Lane == laneEvents {
		return nil, nil
	}
	switch it.Kind {
	case kindConfigure:
		return map[string]any{"ok": true}, nil
	case kindCheck:
		return map[string]any{"status": "ok"}, nil
	case kindSettingsChanged, kindGrantChanged, kindMigrate:
		return struct{}{}, nil
	}
	return nil, &Failure{Code: codeUnsupported}
}

var codes = regexp.MustCompile(contract.CodePattern)

// refusal is the answer to an item whose handler failed; the reason goes to the journal alone.
func (r *Runner) refusal(it *Item, err error) answerBody {
	a := answerError{Code: codeFailed, Retry: true}
	var f *Failure
	var refused *api.Error
	switch {
	case errors.As(err, &f):
		a = answerError{Code: f.Code, Retry: f.Retry}
	case errors.As(err, &refused) && refused.Code != "":
		a = answerError{Code: refused.Code, Retry: refused.Temporary()}
	case errors.Is(err, context.DeadlineExceeded):
		a.Code = codeTimeout
	}
	if !codes.MatchString(a.Code) {
		a.Code = codeFailed
	}
	r.log.Warn("the item failed", "kind", it.Kind, "item", it.ID, "code", a.Code, "reason", redact.Text(err.Error()))
	return answerBody{Error: &a}
}
