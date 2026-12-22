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
	missed Taken
	why    error
	logged time.Time
}

// NewIngester takes the files of dir into s.
func NewIngester(s *Store, dir string, log *slog.Logger) *Ingester {
	return &Ingester{store: s, dir: dir, log: log, read: egress.ReadSpool, remove: os.Remove}
}

// Taken is what became of the files of a round.
type Taken struct {
	// Files is how many are in and gone from the spool, Unread how many could not be read and are
	// gone too.
	Files, Unread int
	// Bad counts the lines that were not the journal's, Unknown the rows and readings of no
	// installation, Lost the records the proxy itself had no room for.
	Bad, Unknown int
	Lost         int64
}

func (t *Taken) add(o Taken) {
	t.Files, t.Unread = t.Files+o.Files, t.Unread+o.Unread
	t.Bad, t.Unknown, t.Lost = t.Bad+o.Bad, t.Unknown+o.Unknown, t.Lost+o.Lost
}

// whole says that nothing is missing from what the files held.
func (t *Taken) whole() bool { return t.Unread == 0 && t.Bad == 0 && t.Unknown == 0 && t.Lost == 0 }

// Run takes the spool in every roundEvery until ctx ends, now to begin with: what the proxy wrote
// while the panel was down waits there.
func (in *Ingester) Run(ctx context.Context) {
	in.round(ctx)
	pace.Tick(ctx, roundEvery, in.round)
}

// round is a round of Run. What is not in the journal goes to the log, a line every relogEvery at
// most with the counts since the line before it.
func (in *Ingester) round(ctx context.Context) {
	taken, err := in.Round(ctx)
	if ctx.Err() != nil {
		return // the panel stops: the file it was at waits in the spool
	}
	in.missed.add(taken)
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
	log.Warn("addons v3: not everything the egress proxy wrote down is in the journal", "unread_files", in.missed.Unread,
		"bad_lines", in.missed.Bad, "of_no_installation", in.missed.Unknown, "lost_by_the_proxy", in.missed.Lost)
	in.missed, in.why, in.logged = Taken{}, nil, now
}

// Round takes in the finished files of the spool, the oldest first, filesPerRound at most: each in a
// transaction of its own that knows it by its name, so that a file met again adds nothing, and removes
// it then. A file that cannot be read is removed as well, or it would lie there for good. The error is
// the first one of a file that could not be read or removed, which holds up no other, or the
// database's, which ends the round: its file waits with the rest for the next one.
func (in *Ingester) Round(ctx context.Context) (Taken, error) {
	var taken Taken
	names, err := egress.SpoolFiles(in.dir)
	if err != nil {
		return taken, fmt.Errorf("egresslog: the spool: %w", err)
	}
	var fileErr error
	for _, name := range names[:min(len(names), filesPerRound)] {
		batch, err := in.read(in.dir, name, in.store.now())
		if err != nil {
			taken.Unread++
			fileErr = cmp.Or(fileErr, err)
		} else if err := in.take(ctx, name, batch, &taken); err != nil {
			return taken, fmt.Errorf("egresslog: the file %s: %w", name, err)
		}
		if err := in.remove(filepath.Join(in.dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			fileErr = cmp.Or(fileErr, err)
		}
	}
	if fileErr != nil {
		return taken, fmt.Errorf("egresslog: the spool: %w", fileErr)
	}
	return taken, nil
}

func (in *Ingester) take(ctx context.Context, name string, b egress.Batch, taken *Taken) error {
	fresh, unknown, err := in.store.addFile(ctx, name, b)
	if err != nil {
		return err
	}
	taken.Files++
	if fresh {
		taken.add(Taken{Bad: b.Bad, Unknown: unknown, Lost: b.Lost})
	}
	return nil
}
