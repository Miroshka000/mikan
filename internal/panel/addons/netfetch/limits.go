package netfetch

import (
	"context"
	"sync"

	"mikan/internal/egress"
)

// flights are the requests of the addons the panel makes at the moment.
type flights struct {
	mu    sync.Mutex
	total int
	byIID map[string]map[*flight]struct{}
}

// flight is one of them. It is told apart by its address.
type flight struct {
	end context.CancelCauseFunc
}

// enter takes a place for a request of iid, which Cancel ends through the context it gives; leave
// gives the place back. false: the installation or the panel has as many on their way as it may.
func (f *flights) enter(ctx context.Context, iid string) (_ context.Context, leave func(), ok bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	own := f.byIID[iid]
	if f.total >= egress.FetchesPerPanel || len(own) >= egress.FetchesPerInstall {
		return nil, nil, false
	}
	ctx, end := context.WithCancelCause(ctx)
	if own == nil {
		own = map[*flight]struct{}{}
		if f.byIID == nil {
			f.byIID = map[string]map[*flight]struct{}{}
		}
		f.byIID[iid] = own
	}
	this := &flight{end: end}
	own[this] = struct{}{}
	f.total++
	return ctx, func() { f.leave(iid, this) }, true
}

func (f *flights) leave(iid string, this *flight) {
	f.mu.Lock()
	defer f.mu.Unlock()
	this.end(nil)
	f.total--
	delete(f.byIID[iid], this)
	if len(f.byIID[iid]) == 0 {
		delete(f.byIID, iid)
	}
}
