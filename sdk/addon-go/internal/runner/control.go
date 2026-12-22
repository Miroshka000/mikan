package runner

import (
	"context"
	"encoding/json"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/contract"
)

// The kinds the runtime itself knows.
const (
	kindConfigure       = "configure"
	kindCheck           = "check"
	kindSettingsChanged = "settings.changed"
	kindGrantChanged    = "grant.changed"
	kindMigrate         = "lifecycle.migrate"
	kindStop            = "stop"
	kindNotice          = "bot.notice"
	kindGap             = "gap"
)

// pollControl takes the items of the control lane one by one until intake ends or the panel asks
// the addon to stop.
func (r *Runner) pollControl(intake context.Context) {
	p := r.pacer(laneControl, pauseMax)
	for intake.Err() == nil {
		for _, it := range p.poll(intake, 1) {
			switch it.Kind {
			case kindStop:
				// The answer goes first: the panel stops the container once it has it.
				r.answer(it, struct{}{}, nil)
				close(r.asked)
				return
			case kindMigrate:
				r.takeMigration(it)
			case kindGrantChanged:
				r.takeGrant(it)
			default:
				r.takeSync(it)
			}
		}
	}
}

// takeGrant has the new grant in force before the author's handler looks at it.
func (r *Runner) takeGrant(it *Item) {
	var body struct {
		Rev int64 `json:"rev"`
	}
	if err := json.Unmarshal(it.Body, &body); err != nil {
		r.answer(it, nil, &Failure{Code: codeFailed, Err: err})
		return
	}
	ctx, cancel := context.WithDeadline(r.handling, it.Deadline.Add(-answerTime))
	err := r.session.Refresh(ctx, body.Rev)
	cancel()
	if err != nil {
		r.answer(it, nil, err)
		return
	}
	r.takeSync(it)
}

// takeMigration gives the author's migration as long as the lane lets a lease live.
func (r *Runner) takeMigration(it *Item) {
	longest := time.Duration(contract.Lanes[laneControl].ExtendMaxMS) * time.Millisecond
	ctx, cancel := context.WithTimeout(r.handling, longest-answerTime)
	defer cancel()
	l := r.keep(it.Lease, it.Deadline, longest, cancel) // without its lease the migration comes again
	result, err := r.handle(ctx, it)
	it.Deadline = l.release()
	r.answer(it, result, err)
}
