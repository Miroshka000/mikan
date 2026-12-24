package v3store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

// Runtimes keeps addon_runtime: what the panel knows of the processes of the installations
// (§12.2, §12.4) and what it has still to tell them (§12.3). Each call is one statement. Those
// that go with a change of something else, the settings or an approval, take the caller's
// transaction q.
type Runtimes struct {
	q *db.Queries
}

// NewRuntimes reads and writes the runtimes through q.
func NewRuntimes(q *db.Queries) *Runtimes {
	return &Runtimes{q: q}
}

// List is what the panel knows of the processes of iids, in one query whatever their number. An
// installation the panel knows nothing of, as one that has made no handshake yet, is not there,
// and neither is one of protocol 1 or 2.
func (s *Runtimes) List(ctx context.Context, iids []string) ([]v3auth.Runtime, error) {
	rows, err := s.q.ListAddonRuntimes(ctx, iids)
	if err != nil {
		return nil, fmt.Errorf("v3store: runtimes of %d installations: %w", len(iids), err)
	}
	runtimes := make([]v3auth.Runtime, len(rows))
	for i, row := range rows {
		if runtimes[i], err = runtimeOf(row); err != nil {
			return nil, fmt.Errorf("v3store: runtime of %q: %w", row.AddonRuntime.Iid, err)
		}
	}
	return runtimes, nil
}

func runtimeOf(row db.ListAddonRuntimesRow) (v3auth.Runtime, error) {
	r := row.AddonRuntime
	rt := v3auth.Runtime{
		IID:   r.Iid,
		State: v3auth.InstallState(row.State),
		Session: v3auth.RuntimeSession{At: unixOrZero(r.LastSessionAt), Epoch: r.SessionEpoch, SDK: r.Sdk,
			Features: r.Features, Lanes: r.Lanes, GrantRev: r.GrantRevSeen},
		Report:      v3auth.AddonReport{Status: v3auth.ReportStatus(r.ReportedStatus), Code: r.ReportedCode, At: unixOrZero(r.ReportedAt)},
		Check:       v3auth.CheckOutcome{Status: v3auth.CheckStatus(r.CheckStatus), At: unixOrZero(r.CheckAt)},
		Refusal:     v3auth.HandshakeRefusal{Code: r.RefusedCode, At: unixOrZero(r.RefusedAt)},
		Failure:     v3auth.StartFailure{Version: r.FailedVersion, Code: r.FailedCode, Error: r.FailedError, At: unixOrZero(r.FailedAt)},
		UnreadSince: unixOrZero(row.UnreadSince),
	}
	// The version the data are of is the running one's again once they were moved to it.
	if r.MigrateFrom != "" && r.MigrateFrom != row.Version {
		rt.Migration = v3auth.Migration{From: r.MigrateFrom, To: row.Version, Failures: int(r.MigrateFailures), Code: r.MigrateCode}
	}
	if err := json.Unmarshal(r.ReportedMessage, &rt.Report.Message); err != nil {
		return v3auth.Runtime{}, fmt.Errorf("the message reported: %w", err)
	}
	if err := json.Unmarshal(r.CheckProblems, &rt.Check.Problems); err != nil {
		return v3auth.Runtime{}, fmt.Errorf("the problems of the check: %w", err)
	}
	return rt, nil
}

// ControlDue is what the addons of iids have not been told of yet, for those that have anything
// to hear.
func (s *Runtimes) ControlDue(ctx context.Context, iids []string) ([]v3auth.ControlDue, error) {
	rows, err := s.q.ListAddonControlDue(ctx, db.ListAddonControlDueParams{FailuresMax: v3auth.MigrateFailuresMax, Iids: iids})
	if err != nil {
		return nil, fmt.Errorf("v3store: what %d installations are to be told: %w", len(iids), err)
	}
	due := make([]v3auth.ControlDue, len(rows))
	for i, row := range rows {
		due[i] = v3auth.ControlDue{IID: row.Iid, GrantRev: row.GrantRev, SettingsRev: row.SettingsRev,
			MigrateFrom: row.MigrateFrom, MigrateTo: row.Version, ApprovedAt: time.Unix(row.ApprovedAt, 0)}
	}
	return due, nil
}

// GrantSeen notes that iid's addon knows its grant of rev: grant.changed is due for a later one
// alone.
func (s *Runtimes) GrantSeen(ctx context.Context, iid string, rev int64) error {
	if err := s.q.SetAddonGrantSeen(ctx, db.SetAddonGrantSeenParams{Iid: iid, Rev: rev}); err != nil {
		return fmt.Errorf("v3store: the grant %q has seen: %w", iid, err)
	}
	return nil
}

// SettingsSaved notes, in the transaction q that saves iid's settings as rev, that its addon has
// to hear of them (settings.changed), whatever they were saved as: verified, forced or unchecked.
func (s *Runtimes) SettingsSaved(ctx context.Context, q *db.Queries, iid string, rev int64) error {
	if err := q.SetAddonSettingsDue(ctx, db.SetAddonSettingsDueParams{Iid: iid, Rev: rev}); err != nil {
		return fmt.Errorf("v3store: the settings %q is to hear of: %w", iid, err)
	}
	return nil
}

// SettingsSeen notes that iid's addon has heard of its settings of rev; those saved since are due
// still.
func (s *Runtimes) SettingsSeen(ctx context.Context, iid string, rev int64) error {
	if err := s.q.ClearAddonSettingsDue(ctx, db.ClearAddonSettingsDueParams{Iid: iid, Rev: rev}); err != nil {
		return fmt.Errorf("v3store: the settings %q has heard of: %w", iid, err)
	}
	return nil
}

// DataOf notes, in the transaction q that writes the installation iid, that its data are of version, one of
// before v3: the build that runs moves them (lifecycle.migrate).
func (s *Runtimes) DataOf(ctx context.Context, q *db.Queries, iid, version string) error {
	if err := q.SetAddonDataVersion(ctx, db.SetAddonDataVersionParams{Iid: iid, Version: version}); err != nil {
		return fmt.Errorf("v3store: the version the data of %q are of: %w", iid, err)
	}
	return nil
}

// PlanMigration makes the build of an update or a rollback of iid move the addon's data from the
// version that runs now (lifecycle.migrate), in the transaction q that approves that build. It is
// told once its handshake made it the build that runs. While the move to the version that runs
// has not finished, the new build moves the data from the version before that one, where they are.
func (s *Runtimes) PlanMigration(ctx context.Context, q *db.Queries, iid string) error {
	if err := q.PlanAddonMigration(ctx, iid); err != nil {
		return fmt.Errorf("v3store: plan the move of the data of %q: %w", iid, err)
	}
	return nil
}

// Migrated notes that iid's addon moved its data from the version from to to. A move planned
// meanwhile goes on from to.
func (s *Runtimes) Migrated(ctx context.Context, iid, from, to string) error {
	if err := s.q.FinishAddonMigration(ctx, db.FinishAddonMigrationParams{Iid: iid, MovedFrom: from, Version: to}); err != nil {
		return fmt.Errorf("v3store: the data of %q moved from %s to %s: %w", iid, from, to, err)
	}
	return nil
}

// MigrationFailed counts the failure f and gives how many there are. One of a build that an
// update has replaced meanwhile, or is about to, counts for nothing: the build of the update
// moves the data with failures of its own.
func (s *Runtimes) MigrationFailed(ctx context.Context, f v3auth.MigrationFailure) (int, error) {
	failures := int32(1)
	if f.Final {
		failures = v3auth.MigrateFailuresMax
	}
	n, err := s.q.FailAddonMigration(ctx, db.FailAddonMigrationParams{Iid: f.IID, MovedFrom: f.From, Version: f.To, Code: f.Code,
		Failures: failures, FailuresMax: v3auth.MigrateFailuresMax})
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("v3store: a failed move of the data of %q: %w", f.IID, err)
	}
	return int(n), nil
}

// SaveSession notes a handshake of iid that went through and the grant its answer told. What the
// addon reported of itself in another epoch goes: another process said it. It tells whether the
// handshake is news, the first of its epoch or one of a grant the addon has not seen, which the
// caller writes to the journal in the same transaction q; the others only renew the token. An
// installation removed meanwhile keeps nothing, and nothing is there to know its handshake by: it
// is news.
func (s *Runtimes) SaveSession(ctx context.Context, q *db.Queries, iid string, rs v3auth.RuntimeSession) (news bool, err error) {
	news, err = q.SaveAddonSession(ctx, db.SaveAddonSessionParams{Iid: iid, GrantRev: rs.GrantRev, At: rs.At.Unix(), Epoch: rs.Epoch,
		Sdk: rs.SDK, Features: orEmpty(rs.Features), Lanes: orEmpty(rs.Lanes)})
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("v3store: the session of %q: %w", iid, err)
	}
	return news, nil
}

// SaveRefusal notes the code a handshake of iid was refused with at at. One of an installation
// removed or unknown leaves nothing.
func (s *Runtimes) SaveRefusal(ctx context.Context, q *db.Queries, iid, code string, at time.Time) error {
	if err := q.SaveAddonRefusal(ctx, db.SaveAddonRefusalParams{Iid: iid, Code: code, At: at.Unix()}); err != nil {
		return fmt.Errorf("v3store: the refusal of %q: %w", iid, err)
	}
	return nil
}

// SaveReport notes what iid's addon reports of itself. noted: that changed its status or code and
// is one of the lines the journal has room for (v3auth.ReportLines), which the caller writes in the
// same transaction q with unnoted, the changes of the hour before it did not. A report less than
// v3auth.ReportEvery after the one before is not taken (v3auth.ErrReportTooSoon), nor one of an epoch
// that another has followed.
func (s *Runtimes) SaveReport(ctx context.Context, q *db.Queries, iid string, epoch int64, r v3auth.AddonReport) (noted bool, unnoted int, err error) {
	message, err := json.Marshal(byLanguage(r.Message))
	if err != nil {
		return false, 0, fmt.Errorf("v3store: the message %q reports: %w", iid, err)
	}
	line, err := q.SaveAddonReport(ctx, db.SaveAddonReportParams{Iid: iid, Epoch: epoch, Status: string(r.Status), Code: r.Code,
		Message: string(message), At: r.At.Unix(), Before: r.At.Add(-v3auth.ReportEvery).Unix(),
		HourBefore: r.At.Add(-v3auth.ReportLinesEvery).Unix(), Lines: v3auth.ReportLines})
	if errors.Is(err, sql.ErrNoRows) {
		return false, 0, v3auth.ErrReportTooSoon
	}
	if err != nil {
		return false, 0, fmt.Errorf("v3store: the report of %q: %w", iid, err)
	}
	return line.Noted, int(line.Unnoted), nil
}

// SaveCheck notes the outcome of the admin's check of iid (§12.5) in place of the one before.
func (s *Runtimes) SaveCheck(ctx context.Context, iid string, c v3auth.CheckOutcome) error {
	problems, err := json.Marshal(orEmpty(c.Problems))
	if err != nil {
		return fmt.Errorf("v3store: the problems of the check of %q: %w", iid, err)
	}
	err = s.q.SaveAddonCheck(ctx, db.SaveAddonCheckParams{Iid: iid, Status: string(c.Status), Problems: string(problems), At: c.At.Unix()})
	if err != nil {
		return fmt.Errorf("v3store: the check of %q: %w", iid, err)
	}
	return nil
}

// unixOrZero is a column of unix seconds where 0 is no time.
func unixOrZero(sec int64) time.Time {
	if sec == 0 {
		return time.Time{}
	}
	return time.Unix(sec, 0)
}

// byLanguage is a text by language as its column keeps it: {} for none, never null.
func byLanguage(text map[string]string) map[string]string {
	if text == nil {
		return map[string]string{}
	}
	return text
}
