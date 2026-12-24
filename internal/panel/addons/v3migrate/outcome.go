package v3migrate

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

// Desk is where the admin reads what came of the move and does what is left to him (spec §16.8).
type Desk struct {
	m *Mover
	r *Runner
}

// NewDesk makes a Desk over the database of m. r is nil where nothing carries the move out: the panel has no
// host that takes addons v3.
func NewDesk(m *Mover, r *Runner) *Desk { return &Desk{m: m, r: r} }

// Progress is how far the move is for the admin.
type Progress string

// The values of Progress.
const (
	ProgressNone    Progress = "none" // there was nothing to move
	ProgressWaiting Progress = "waiting_host"
	ProgressRunning Progress = "running"
	ProgressDone    Progress = "done" // what failed is tried again all the same
)

// Summary is what came of the move, of all its runs together.
type Summary struct {
	Progress Progress
	// Code is why the plan the host gave last is of no use, with ProgressWaiting alone.
	Code string
	// FromRelease and Release are the panel before the update and after it, "" where no plan tells.
	FromRelease, Release string
	// FinishedAt is when the last run was over, zero before that.
	FinishedAt time.Time
	// Dismissed: the admin has closed the summary, and nothing has come up since.
	Dismissed bool
	Addons    []MovedAddon
	Found     []FoundCredential
	Webhooks  []RunWebhook
	// OldBackups: the copies of the database from before hold the keys of the payment providers in the open.
	OldBackups bool
}

// MovedAddon is what became of an addon of v1 or v2.
type MovedAddon struct {
	IID string
	// Ref is of its installation, "" without one.
	Ref string
	// Outcome is pending, moved, pending_consent, stopped, failed, leftover, replaced or removed.
	Outcome string
	// Code is why it failed (Code), "" for any other outcome.
	Code     string
	Protocol int
	// Orphan: the host had no such addon, only the panel had data of it.
	Orphan   bool
	From, To string
	Warnings []Warning
}

// FoundCredential is a credential of the panel that an addon had, or may have.
type FoundCredential struct {
	ID     int64
	IID    string // "" for one found by the address it was used from
	Source string
	Kind   string
	// Key is of a key of the API alone.
	Key FoundKey
	// Count is how many times it was found.
	Count   int
	FoundAt time.Time
}

// FoundKey is a key of the API as the list of keys shows it.
type FoundKey struct {
	Name, Prefix, Scope string
	// Live: it still opens the API.
	Live     bool
	Decision string
}

// Undecided: the summary does not close before the admin's word on the key. One he has deleted since needs
// none.
func (k FoundKey) Undecided() bool { return k.Live && k.Decision == decisionPending }

// The admin's decision on a key (addon_found_credentials.decision).
const (
	decisionPending = "pending"
	decisionRevoked = "revoked"
	decisionKept    = "kept"
)

// Summary reads what came of the move.
func (d *Desk) Summary(ctx context.Context) (Summary, error) {
	q := d.m.d.Store.Q
	runs, err := q.ListAddonMoveRuns(ctx)
	if err != nil {
		return Summary{}, fmt.Errorf("v3migrate: the runs of the move: %w", err)
	}
	rows, err := q.ListAddonMoveOutcomes(ctx)
	if err != nil {
		return Summary{}, fmt.Errorf("v3migrate: what became of the addons: %w", err)
	}
	found, err := q.ListFoundCredentials(ctx)
	if err != nil {
		return Summary{}, fmt.Errorf("v3migrate: the credentials the addons had: %w", err)
	}
	s := Summary{Addons: make([]MovedAddon, 0, len(rows)), Found: foundOf(found)}
	for _, row := range rows {
		addon, err := movedOf(row)
		if err != nil {
			return Summary{}, err
		}
		s.Addons = append(s.Addons, addon)
		s.OldBackups = s.OldBackups || addon.Protocol == 1
	}
	if err := s.readRuns(runs); err != nil {
		return Summary{}, err
	}
	s.Dismissed = s.dismissed(runs, rows)
	s.Progress, s.Code, err = d.progress(ctx)
	if s.Progress == ProgressDone && len(s.Addons)+len(s.Found)+len(s.Webhooks) == 0 {
		s.Progress = ProgressNone
	}
	return s, err
}

func movedOf(row db.ListAddonMoveOutcomesRow) (MovedAddon, error) {
	addon := MovedAddon{IID: row.Iid, Ref: row.Ref, Outcome: row.Outcome, Code: row.Code, Protocol: int(row.Protocol), Orphan: row.Orphan,
		From: row.FromVersion, To: row.ToVersion}
	if err := json.Unmarshal([]byte(row.Warnings), &addon.Warnings); err != nil {
		return addon, fmt.Errorf("v3migrate: the warnings of %q: %w", row.Iid, err)
	}
	return addon, nil
}

func foundOf(rows []db.ListFoundCredentialsRow) []FoundCredential {
	out := make([]FoundCredential, 0, len(rows))
	for _, f := range rows {
		out = append(out, FoundCredential{ID: f.ID, IID: f.Iid, Source: f.Source, Kind: f.Kind, Count: int(f.Count), FoundAt: time.Unix(f.FoundAt, 0),
			Key: FoundKey{Name: f.KeyName, Prefix: f.KeyPrefix, Scope: f.KeyScope, Live: f.Live, Decision: f.Decision}})
	}
	return out
}

// readRuns takes what the runs tell, the oldest first. A run the host was asked for later names no release
// before it, and an endpoint two of them met is as the later one left it.
func (s *Summary) readRuns(runs []db.ListAddonMoveRunsRow) error {
	hooks := map[int64]RunWebhook{}
	for _, run := range runs {
		s.Release, s.FromRelease = run.Release, cmp.Or(s.FromRelease, run.FromRelease)
		if run.FinishedAt != 0 {
			s.FinishedAt = time.Unix(run.FinishedAt, 0)
		}
		list, err := webhooksOf(run)
		if err != nil {
			return err
		}
		for _, w := range list {
			hooks[w.ID] = w
		}
	}
	s.Webhooks = slices.SortedFunc(maps.Values(hooks), func(a, b RunWebhook) int { return cmp.Compare(a.ID, b.ID) })
	return nil
}

func webhooksOf(run db.ListAddonMoveRunsRow) (list []RunWebhook, err error) {
	if err := json.Unmarshal([]byte(run.Webhooks), &list); err != nil {
		return nil, fmt.Errorf("v3migrate: the webhooks of the run %s: %w", run.ID, err)
	}
	return list, nil
}

// dismissed: he closed it, and since then no addon has gone over, stopped or left settings, and no key waits
// for his word. One that fails again and again, by a new plan each day too, is no news.
func (s *Summary) dismissed(runs []db.ListAddonMoveRunsRow, rows []db.ListAddonMoveOutcomesRow) bool {
	var at int64
	for _, run := range runs {
		at = max(at, run.DismissedAt)
	}
	news := func(r db.ListAddonMoveOutcomesRow) bool {
		settled := []string{string(OutcomeMoved), string(OutcomePendingConsent), string(OutcomeStopped), outcomeLeftover}
		return r.At > at && slices.Contains(settled, r.Outcome)
	}
	return at > 0 && !slices.ContainsFunc(rows, news) && !slices.ContainsFunc(s.Found, func(f FoundCredential) bool { return f.Key.Undecided() })
}

// progress is how far the move is, and why the host's last plan is of no use while the panel waits for one.
func (d *Desk) progress(ctx context.Context) (Progress, string, error) {
	s, err := d.m.stand(ctx)
	switch {
	case err != nil:
		return "", "", err
	case !s.incomplete() && !s.unfinished():
		return ProgressDone, "", nil
	case d.r == nil:
		return ProgressWaiting, string(addonauth.CodeHostOutdated), nil
	case d.r.moving.Load():
		return ProgressRunning, "", nil
	}
	// A mark that is not there, or does not read, asks for nothing.
	if mark, err := readStatus(d.r.d.Dir); err == nil && mark.State == StateNeedPlan {
		return ProgressWaiting, mark.Code, nil
	}
	return ProgressRunning, "", nil
}

// ErrKeysUndecided: a live key of the API the data of an addon held waits for the admin's decision.
var ErrKeysUndecided = errors.New("v3migrate: a key waits for a decision")

// Dismiss closes the summary: ErrKeysUndecided while a key waits, v3auth.ErrMigrationPending while the move is
// not over, as it may find more.
func (d *Desk) Dismiss(ctx context.Context) error {
	progress, _, err := d.progress(ctx)
	if err != nil {
		return err
	}
	if progress != ProgressDone {
		return v3auth.ErrMigrationPending
	}
	return d.m.d.Store.Tx(ctx, func(q *db.Queries) error {
		n, err := q.CountUndecidedAddonKeys(ctx)
		if err != nil {
			return fmt.Errorf("v3migrate: the keys that wait for a decision: %w", err)
		}
		if n > 0 {
			return ErrKeysUndecided
		}
		return q.DismissAddonMoveRuns(ctx, d.m.d.Now().Unix())
	})
}

// Retry is Runner.Retry; v3auth.ErrHostOutdated where nothing carries the move out.
func (d *Desk) Retry(ctx context.Context, iid string) error {
	if d.r == nil {
		return v3auth.ErrHostOutdated
	}
	return d.r.Retry(ctx, iid)
}
