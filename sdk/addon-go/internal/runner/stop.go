package runner

import (
	"context"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/transport"
)

const (
	// stopGrace is what the handlers get to finish: docker stop -t 10 kills after ten seconds.
	stopGrace = 8 * time.Second
	// stopRest is what is left for the last answers once the handlers were told to end.
	stopRest = time.Second
	// killWait is how long a container that was asked to stop waits for its SIGTERM. Were it to
	// exit by itself, Docker would start it again before the host stops it.
	killWait = 30 * time.Second
)

// drain waits for the handlers and their answers: for grace as they are, then a moment more with
// their context ended.
func (r *Runner) drain(grace time.Duration) {
	idle := make(chan struct{})
	go func() {
		r.working.Wait()
		close(idle)
	}()
	for _, step := range []time.Duration{grace, stopRest} {
		t := time.NewTimer(step)
		select {
		case <-idle:
			t.Stop()
			return
		case <-t.C:
			r.endHandling()
		}
	}
	r.log.Warn("some handlers did not end in time")
}

// agreeToStop answers the item stop once the handlers are done, or as late as its deadline lets:
// with the answer the panel ends the tokens, and no ack or answer of theirs would get through.
func (r *Runner) agreeToStop(it *Item) {
	r.drain(min(stopGrace, time.Until(it.Deadline)-stopRest-answerTime))
	r.answer(it, nil, nil)
}

// awaitKill keeps the process of a container up until ctx ends.
func (r *Runner) awaitKill(ctx context.Context) {
	if r.options.Contained {
		_ = transport.Sleep(ctx, killWait)
	}
}
