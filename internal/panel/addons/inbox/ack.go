package inbox

import (
	"context"
	"fmt"
)

// AckSource is a LaneSource whose items an ack counts as handled, all up to one of them at once
// (ack of inbox.yaml): the events lane.
type AckSource interface {
	LaneSource
	// Ack counts the items of the lane up to upTo as handled by g and gives where the lane stands
	// for it now: never behind where it stood, nor past what g was given. free: g has nothing of
	// the lane to ack any more, so the next items may go out.
	Ack(ctx context.Context, g Grantee, upTo int64) (at int64, free bool, err error)
}

// Ack takes the items of lane up to upTo as handled by g's installation and gives where the lane
// stands for it now. The next batch may go to a poll that waits already. The lane need not be
// one of g's: what an addon got before its grant narrowed it may still ack, which opens nothing.
// A lane without acks is the caller's mistake.
func (d *Dispatcher) Ack(ctx context.Context, g Grantee, lane string, upTo int64) (int64, error) {
	src, ok := d.sources[lane].(AckSource)
	if !ok {
		return 0, fmt.Errorf("inbox: the %q lane takes no ack", lane)
	}
	at, free, err := src.Ack(ctx, g, upTo)
	if err != nil {
		return 0, fmt.Errorf("inbox: ack of the %s lane: %w", lane, err)
	}
	if free {
		d.wakeInstall(g.Principal.IID, lane)
	}
	return at, nil
}

// wakeInstall is Wake for the installation iid alone.
func (d *Dispatcher) wakeInstall(iid, lane string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	inst := d.installs[iid]
	if inst == nil {
		return
	}
	l := inst.lanes[lane]
	if l == nil || l.active == 0 {
		return // no poll serves the lane: the next one looks first thing
	}
	l.news = true
	inst.wakeOne(lane)
}
