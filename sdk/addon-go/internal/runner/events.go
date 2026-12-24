package runner

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/api"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/contract"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/redact"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/transport"
)

const (
	// An event that fails again and again holds up all after it, so it is passed over after so
	// many deliveries or so long.
	eventTries = 10
	eventAge   = time.Hour
	// budgetPauseMax is the longest the lane waits for a spent budget before it looks again.
	budgetPauseMax = 15 * time.Minute

	statusSkipped = "event_skipped"
	statusBudget  = "budget_exhausted"
	statusWaiting = "events_waiting"
)

// feed is where the events lane stands.
type feed struct {
	handled int64 // the last event handled and not acked yet, 0 for none
	failing int64 // the event at the head that failed
	tries   int
	since   time.Time // its first failure, later by the time it waited since then
	waits   time.Time // since when the event at the head waits, zero when it does not
}

// wait has the time until the next failure count for nothing.
func (f *feed) wait() {
	if f.waits.IsZero() {
		f.waits = time.Now()
	}
}

// verdict is what becomes of an event after its handler.
type verdict struct {
	done  bool
	pause time.Duration // before the next poll, on top of the lease
}

// pollEvents takes the events in the order of the feed until intake ends.
func (r *Runner) pollEvents(intake context.Context) {
	f := &feed{}
	p := r.pacer(laneEvents, pauseMax)
	for intake.Err() == nil {
		// An ack that failed goes before the next poll: the panel would give what was handled again.
		if f.handled > 0 && !p.passed(intake, r.ackHandled(f)) {
			continue
		}
		items := p.poll(intake, contract.Lanes[laneEvents].InFlight)
		if len(items) == 0 {
			continue
		}
		again := r.takeBatch(intake, f, items)
		if err := r.ackHandled(f); err != nil {
			r.log.Warn("the events are not acked yet", "upto", f.handled, "reason", err)
		}
		_ = transport.Sleep(intake, time.Until(again))
	}
}

// ackHandled acks what was handled. It goes on past the end of intake: a stop waits for it.
func (r *Runner) ackHandled(f *feed) error {
	if f.handled == 0 {
		return nil
	}
	if err := r.ack(r.work, f.handled); err != nil {
		return err
	}
	f.handled = 0
	return nil
}

// takeBatch handles the items of one lease in order, up to the first that is to come again, and
// gives when to poll next: the zero time for at once.
func (r *Runner) takeBatch(intake context.Context, f *feed, items []*Item) time.Time {
	longest := time.Duration(contract.Lanes[laneEvents].ExtendMaxMS) * time.Millisecond
	ctx, cancel := context.WithTimeout(r.handling, longest)
	defer cancel()
	l := r.keep(items[0].Lease, items[0].Deadline, longest, nil)
	defer l.release()
	for i, it := range items {
		if intake.Err() != nil {
			return time.Time{}
		}
		v := r.takeEvent(ctx, f, it)
		if !v.done {
			// Nothing comes before the lease of the batch ends.
			again := time.Now().Add(v.pause)
			if ends := l.release(); ends.After(again) {
				again = ends
			}
			return again
		}
		// An event and its notice have one id, and one ack is of both.
		if i+1 == len(items) || items[i+1].Seq != it.Seq {
			f.handled = it.Seq
		}
	}
	return time.Time{}
}

func (r *Runner) takeEvent(ctx context.Context, f *feed, it *Item) verdict {
	_, err := r.handle(ctx, it)
	if err == nil {
		r.status.Clear(statusBudget)
		r.status.Clear(statusWaiting)
		return verdict{done: true}
	}
	if r.handling.Err() != nil || r.session.Err() != nil {
		return verdict{} // the addon stops: the event is for its next start
	}
	reason := redact.Text(err.Error())
	var unseen *Unseen
	if errors.As(err, &unseen) {
		r.log.Warn("the event waits for its handler", "kind", it.Kind, "item", it.ID, "reason", reason)
		r.status.Report(statusWaiting, unseen.Message)
		f.wait()
		return verdict{}
	}
	r.status.Clear(statusWaiting)
	var refused *api.Error
	overBudget := errors.As(err, &refused) && refused.Code == string(addonauth.CodeBudgetExhausted)
	waitsForBudget := overBudget && refused.Status == http.StatusTooManyRequests && refused.RetryAfter > 0
	if !waitsForBudget {
		r.status.Clear(statusBudget)
	}
	switch {
	case !comesAgain(err):
		r.log.Error("the event is refused for good and passed over", "kind", it.Kind, "item", it.ID, "reason", reason)
		if overBudget { // the admin alone changes it
			r.status.Report(statusSkipped, skippedMessage)
		}
		return verdict{done: true}
	case waitsForBudget:
		r.log.Warn("the event waits for a spent budget", "kind", it.Kind, "item", it.ID, "reason", reason)
		r.status.Report(statusBudget, budgetMessage)
		f.wait()
		return verdict{pause: min(refused.RetryAfter, budgetPauseMax)}
	}
	return r.failedEvent(f, it, reason)
}

// failedEvent counts a failure that may pass. The count is of the process: a restart begins anew.
func (r *Runner) failedEvent(f *feed, it *Item, reason string) verdict {
	switch {
	case f.failing != it.Seq:
		f.failing, f.tries, f.since = it.Seq, 0, time.Now()
	case !f.waits.IsZero():
		f.since = f.since.Add(time.Since(f.waits))
	}
	f.waits = time.Time{}
	f.tries++
	if f.tries < eventTries && time.Since(f.since) < eventAge {
		r.log.Warn("the event failed and comes again", "kind", it.Kind, "item", it.ID, "try", f.tries, "reason", reason)
		return verdict{}
	}
	r.log.Error("the event fails again and again and is passed over", "kind", it.Kind, "item", it.ID, "tries", f.tries, "reason", reason)
	r.status.Report(statusSkipped, skippedMessage)
	return verdict{done: true}
}

// comesAgain tells a failure another delivery of the event may not meet.
func comesAgain(err error) bool {
	var f *Failure
	if errors.As(err, &f) {
		return f.Retry
	}
	var refused *api.Error
	if errors.As(err, &refused) {
		return refused.Temporary()
	}
	return !errors.Is(err, api.ErrScope) && !errors.Is(err, api.ErrUnsupported) && !errors.Is(err, api.ErrKey)
}

// What the admin reads on the card of the addon.
var (
	skippedMessage = map[string]string{
		"ru": "Аддон не смог обработать событие и пропустил его. Причина — в журнале аддона",
		"en": "The addon could not handle an event and passed it over. The reason is in its journal",
	}
	budgetMessage = map[string]string{
		"ru": "Бюджет прав исчерпан: события ждут, пока он откроется снова",
		"en": "A budget of the grant is used up: the events wait until it opens again",
	}
)
