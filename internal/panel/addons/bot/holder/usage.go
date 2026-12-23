package holder

import (
	"cmp"
	"context"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"mikan/internal/pace"
	"mikan/internal/panel/store/db"
)

const (
	// useWriteEvery is how often the counts go to the database.
	useWriteEvery = time.Minute
	// useStopTime bounds the last writing, as the panel stops.
	useStopTime = 5 * time.Second
)

// UseKind is what is counted of an installation's work as the bot (addon_bot_use).
type UseKind string

const (
	UseSent    UseKind = "sent"
	UseEdited  UseKind = "edited"
	UseDeleted UseKind = "deleted"
	// useRefused begins the kinds of the refusals.
	useRefused = "refused:"
)

// UseRefused is the kind of the calls refused with why: a code of errors.yaml or a status, never a word
// of the addon's, so an hour has few kinds.
func UseRefused(why string) UseKind { return UseKind(useRefused + why) }

// Uses counts what installations do as the bot, by the hour: in memory, written once a minute (Run).
type Uses struct {
	q   *db.Queries
	log *slog.Logger
	now func() time.Time

	mu     sync.Mutex
	counts map[use]int64
}

type use struct {
	iid  string
	hour int64
	kind UseKind
}

// NewUses counts into q.
func NewUses(q *db.Queries, log *slog.Logger, now func() time.Time) *Uses {
	return &Uses{q: q, log: log, now: now, counts: map[use]int64{}}
}

// Add counts n of kind for iid.
func (u *Uses) Add(iid string, kind UseKind, n int) {
	if n <= 0 {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.counts[use{iid, u.now().Truncate(time.Hour).Unix(), kind}] += int64(n)
}

// Run writes the counts every minute until ctx ends, and what is left then.
func (u *Uses) Run(ctx context.Context) {
	pace.Tick(ctx, useWriteEvery, u.write)
	last, cancel := context.WithTimeout(context.WithoutCancel(ctx), useStopTime)
	defer cancel()
	u.write(last)
}

// write puts the counts into the database; those it did not take wait for the next time.
func (u *Uses) write(ctx context.Context) {
	u.mu.Lock()
	counts := u.counts
	u.counts = map[use]int64{}
	u.mu.Unlock()
	if len(counts) == 0 {
		return
	}
	var p db.AddAddonBotUseParams
	for _, k := range slices.SortedFunc(maps.Keys(counts), func(a, b use) int {
		return cmp.Or(cmp.Compare(a.iid, b.iid), cmp.Compare(a.hour, b.hour), cmp.Compare(a.kind, b.kind))
	}) {
		p.Iids, p.Hours = append(p.Iids, k.iid), append(p.Hours, k.hour)
		p.Kinds, p.Counts = append(p.Kinds, string(k.kind)), append(p.Counts, counts[k])
	}
	err := u.q.AddAddonBotUse(ctx, p)
	if err == nil {
		return
	}
	u.log.Error("addons v3: what the bot's holder did is not counted yet", "err", err)
	u.mu.Lock()
	defer u.mu.Unlock()
	for k, n := range counts {
		u.counts[k] += n
	}
}
