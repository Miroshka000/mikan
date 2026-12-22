package runner

import (
	"context"
	"errors"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/transport"
)

const (
	// pauseMax bounds the pause after a failed poll of a lane nobody waits for.
	pauseMax = 30 * time.Second
	// hasty is an empty answer that did not wait: a panel about to stop lets its polls go, and
	// without a pause they would all come back at once.
	hasty = 500 * time.Millisecond
)

// pacer keeps the polls of a lane going, with a growing pause while they fail.
type pacer struct {
	runner *Runner
	lane   string
	pauses transport.Backoff
}

func (r *Runner) pacer(lane string, longest time.Duration) *pacer {
	return &pacer{runner: r, lane: lane, pauses: transport.Backoff{Max: longest}}
}

// poll gives the items of one poll, none after a failure and its pause.
func (p *pacer) poll(ctx context.Context, most int) []*Item {
	began := time.Now()
	items, err := p.runner.poll(ctx, p.lane, most)
	if !p.passed(ctx, err) {
		return nil
	}
	if len(items) == 0 && time.Since(began) < hasty {
		_ = transport.Sleep(ctx, hasty)
	}
	return items
}

// passed tells whether err is nil; if not, it returns after the pause.
func (p *pacer) passed(ctx context.Context, err error) bool {
	if err == nil {
		p.pauses.Reset()
		return true
	}
	if p.runner.session.Err() != nil {
		<-ctx.Done() // the run ends with the session
	}
	if ctx.Err() != nil {
		return false
	}
	pause := p.pauses.Next()
	var refused *transport.Problem
	if errors.As(err, &refused) {
		pause = min(max(pause, refused.RetryAfter), p.pauses.Max)
	}
	p.runner.log.Warn("the lane is not served", "lane", p.lane, "reason", err, "again_in", pause)
	_ = transport.Sleep(ctx, pause)
	return false
}
