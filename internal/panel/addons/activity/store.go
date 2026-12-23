package activity

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"time"

	"mikan/internal/pace"
	"mikan/internal/panel/store/db"
)

const (
	// writeEvery is how often the counts go to the database.
	writeEvery = time.Minute
	// lastWriteTime bounds a writing as the panel stops.
	lastWriteTime = 5 * time.Second
)

// Run writes the counts every minute until ctx ends, and what is left then.
func (r *Recorder) Run(ctx context.Context) {
	pace.Tick(ctx, writeEvery, r.write)
	r.writeLast(ctx)
}

// Flush writes what is counted so far: the listener of the addons calls it once its last request is
// over, which may be after Run has ended.
func (r *Recorder) Flush() { r.writeLast(context.Background()) }

// writeLast writes them though ctx is over.
func (r *Recorder) writeLast(ctx context.Context) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lastWriteTime)
	defer cancel()
	r.write(ctx)
}

// write puts the counts into the database in one statement; those it did not take wait for the next
// time.
func (r *Recorder) write(ctx context.Context) {
	counts := r.take()
	if len(counts) == 0 {
		return
	}
	if err := r.q.AddAddonActivity(ctx, paramsOf(counts)); err != nil {
		r.log.Error("addons v3: what the addons read and were refused is not written yet", "err", err)
		r.giveBack(counts)
	}
}

func (r *Recorder) take() map[row]tally {
	r.mu.Lock()
	defer r.mu.Unlock()
	counts := r.counts
	r.counts = map[row]tally{}
	return counts
}

func (r *Recorder) giveBack(counts map[row]tally) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for k, n := range counts {
		r.counts[k] = r.counts[k].plus(n)
	}
}

func paramsOf(counts map[row]tally) db.AddAddonActivityParams {
	var p db.AddAddonActivityParams
	for _, k := range slices.SortedFunc(maps.Keys(counts), compareRows) {
		n := counts[k]
		p.Iids, p.Hours, p.Kinds = append(p.Iids, k.iid), append(p.Hours, k.hour), append(p.Kinds, string(k.kind))
		p.Whats, p.Details = append(p.Whats, k.what), append(p.Details, k.detail)
		p.Calls, p.Objects = append(p.Calls, n.calls), append(p.Objects, n.objects)
	}
	return p
}

func compareRows(a, b row) int {
	return cmp.Or(cmp.Compare(a.iid, b.iid), cmp.Compare(a.hour, b.hour), cmp.Compare(a.kind, b.kind), cmp.Compare(a.what, b.what), cmp.Compare(a.detail, b.detail))
}
