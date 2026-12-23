package egresslog

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"mikan/internal/egress"
	"mikan/internal/pace"
)

const (
	// roundEvery is how often the panel looks into the spool: the proxy writes as often.
	roundEvery = 5 * time.Second
	// filesPerRound bounds the files of a round, and so what a proxy gone wrong has the panel write:
	// the backlog of a full spool is in within a minute and a half.
	filesPerRound = 64
	// relogEvery is how long the log is spared the same trouble, round after round.
	relogEvery = 10 * time.Minute
)

// Ingester takes in what the egress proxy leaves in its spool: Run, one worker of the panel.
type Ingester struct {
	store *Store
	dir   string
	log   *slog.Logger
	// How a file is read and removed; the tests have both fail.
	read   func(dir, name string, now time.Time) (egress.Batch, error)
	remove func(path string) error

	// What the rounds since the last line of the log did not take in, and when that line was.
	missed taken
	why    error
	logged time.Time
}

// NewIngester takes the files of dir into s.
func NewIngester(s *Store, dir string, log *slog.Logger) *Ingester {
	return &Ingester{store: s, dir: dir, log: log, read: egress.ReadSpool, remove: os.Remove}
}

// taken is what became of the files of a round.
type taken struct {
	// files is how many are in, unread how many could not be read.
	files, unread int
	// bad counts the lines that were not the journal's, unknown the rows, readings and
	// closed names of no installation, lost the records the proxy itself had no room for.
	bad, unknown int
	lost         int64
}

func (t *taken) add(o taken) {
	t.files, t.unread = t.files+o.files, t.unread+o.unread
	t.bad, t.unknown, t.lost = t.bad+o.bad, t.unknown+o.unknown, t.lost+o.lost
}

// whole says that nothing is missing from what the files held.
func (t *taken) whole() bool { return t.unread == 0 && t.bad == 0 && t.unknown == 0 && t.lost == 0 }

// Run takes the spool in every roundEvery until ctx ends, now to begin with: what the proxy wrote
// while the panel was down waits there.
func (in *Ingester) Run(ctx context.Context) {
	in.tick(ctx)
	pace.Tick(ctx, roundEvery, in.tick)
}

// tick is a round of Run. What is not in the journal goes to the log, a line every relogEvery at most
// with the counts since the line before it.
func (in *Ingester) tick(ctx context.Context) {
	t, err := in.round(ctx)
	if ctx.Err() != nil {
		return // the panel stops: the file it was at waits in the spool
	}
	in.missed.add(t)
	if err != nil {
		in.why = err
	}
	now := in.store.now()
	if in.why == nil && in.missed.whole() || now.Sub(in.logged) < relogEvery {
		return
	}
	log := in.log
	if in.why != nil {
		log = log.With("err", in.why)
	}
	log.Warn("addons v3: not everything the egress proxy wrote down is in the journal", "unread_files", in.missed.unread,
		"bad_lines", in.missed.bad, "of_no_installation", in.missed.unknown, "lost_by_the_proxy", in.missed.lost)
	in.missed, in.why, in.logged = taken{}, nil, now
}

// round takes in the finished files of the spool, the oldest first, filesPerRound at most: each in a
// transaction of its own that knows it by its name, so that a file met again adds nothing, and removes
// it then. A file that cannot be read is removed as well, or it would lie there for good. The error is
// the first one of a file that could not be read or removed, which holds up no other, or the
// database's or one of the server's own want (isPassing), which ends the round: its file waits with the
// rest for the next one.
func (in *Ingester) round(ctx context.Context) (taken, error) {
	var t taken
	names, err := egress.SpoolFiles(in.dir)
	if err != nil {
		return t, fmt.Errorf("egresslog: the spool: %w", err)
	}
	var fileErr error
	for _, name := range names[:min(len(names), filesPerRound)] {
		batch, err := in.read(in.dir, name, in.store.now())
		if isPassing(err) {
			return t, fmt.Errorf("egresslog: the spool: %w", err)
		}
		if err != nil {
			t.unread++
			fileErr = cmp.Or(fileErr, err)
		} else if err := in.take(ctx, name, batch, &t); err != nil {
			return t, fmt.Errorf("egresslog: the file %s: %w", name, err)
		}
		if err := in.remove(filepath.Join(in.dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			fileErr = cmp.Or(fileErr, err)
		}
	}
	if fileErr != nil {
		return t, fmt.Errorf("egresslog: the spool: %w", fileErr)
	}
	return t, nil
}

// isPassing: the server has no memory or no descriptor left to read a file with. The file is as good as
// ever.
func isPassing(err error) bool {
	return slices.ContainsFunc([]error{syscall.EMFILE, syscall.ENFILE, syscall.ENOMEM, syscall.EINTR}, func(want error) bool { return errors.Is(err, want) })
}

// take brings what the file name holds into the database and counts it in t.
func (in *Ingester) take(ctx context.Context, name string, b egress.Batch, t *taken) error {
	a, err := in.store.addFile(ctx, name, b)
	if err != nil {
		return err
	}
	t.files++
	if a.fresh {
		t.add(taken{bad: b.Bad, unknown: a.unknown, lost: b.Lost})
		in.store.tellClosed(ctx, a.closed)
	}
	// A file taken in before is told of as well: the panel may have stopped between the two.
	today := egress.Day(in.store.now())
	in.store.tellExhausted(ctx, today, refusedByBudget(b, today)...)
	return nil
}

// refusedByBudget are the installations the proxy cut off on the day that begins at today, as their
// budget was used up. A day that is over has a whole budget after it: nothing is left to tell.
func refusedByBudget(b egress.Batch, today int64) []string {
	var iids []string
	for _, r := range b.Rows {
		if r.Result == egress.CodeBudget && egress.Day(time.Unix(r.Hour, 0)) == today {
			iids = append(iids, r.IID)
		}
	}
	slices.Sort(iids)
	return slices.Compact(iids)
}
