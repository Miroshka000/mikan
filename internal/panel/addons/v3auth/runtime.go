package v3auth

import (
	"errors"
	"time"
)

// Runtime is what the panel knows of an installation's process (addon_runtime): its health goes
// by it (§12.4). A part the panel knows nothing of is zero.
type Runtime struct {
	IID string
	// State is the installation's as the panel stores it (§11.4).
	State     InstallState
	Session   RuntimeSession
	Report    AddonReport
	Check     CheckOutcome
	Refusal   HandshakeRefusal
	Migration Migration
	// Failure is the last build the host did not bring up (§11.5): an update it went back from, or the
	// build an installation is stopped for.
	Failure StartFailure
	// UnreadSince is when the oldest event of the feed came that the installation has not read
	// (§7.3): how far behind it is. Zero for one that has read them all or has no events lane.
	UnreadSince time.Time
}

// RuntimeSession is a handshake of an installation that went through (§12.2).
type RuntimeSession struct {
	At time.Time
	// Epoch is the host's of the process that made it: one of another epoch is another process.
	Epoch int64
	// SDK is the addon's own word of what it runs on, such as go/1.0.0. The handler that takes it
	// bounds its length and characters.
	SDK string
	// Features are the capabilities both sides have, Lanes the lanes of the inbox the answer gave
	// (inbox.lanes).
	Features, Lanes []string
	// GrantRev is the rev of the grant the answer told: grant.changed for it is not due to the
	// process that begins with it. Of a session read back, the latest one the addon has taken in.
	GrantRev int64
}

// ReportStatus is what an addon says of itself (POST /api/v1/addon/status in addon_api.yaml).
type ReportStatus string

const (
	ReportOK       ReportStatus = "ok"
	ReportDegraded ReportStatus = "degraded"
)

// AddonReport is the last thing an addon said of itself in its epoch (§12.4); no Status: nothing.
type AddonReport struct {
	Status ReportStatus
	// Code is the addon's own under the rules of inbox.yaml problems.code, and Message its text
	// for the admin by language: plain text, whoever shows it escapes it.
	Code    string
	Message map[string]string
	At      time.Time
}

// ReportEvery is how often an addon may report of itself (addon_api.yaml, report-addon-status).
const ReportEvery = 10 * time.Second

// The journal has the first ReportLines changes of an addon's report in ReportLinesEvery; the next
// line past them counts those it has not. An addon that turned from degraded to ok and back with
// every report would push all the rest out of the journal; its card has the last one anyway.
const (
	ReportLines      = 4
	ReportLinesEvery = time.Hour
)

// ErrReportTooSoon: the addon's last report is less than ReportEvery old, so this one is not
// taken: 429 rate_limited.
var ErrReportTooSoon = errors.New("v3auth: the addon reported of itself a moment ago")

// CheckStatus is the outcome of the admin's «Check» (inbox.yaml, check).
type CheckStatus string

const (
	CheckOK   CheckStatus = "ok"
	CheckWarn CheckStatus = "warn"
	CheckFail CheckStatus = "fail"
)

// CheckOutcome is what an addon answered the last check with (§12.5); no Status: no check yet.
type CheckOutcome struct {
	Status   CheckStatus
	Problems []AddonProblem
	At       time.Time
}

// AddonProblem is what an addon tells the admin of the settings in answer to configure or check
// (inbox.yaml, problems).
type AddonProblem struct {
	// Field is a field of the form itself, "" for the form as a whole. The form may have no such
	// field: the name is the addon's.
	Field string `json:"field"`
	Code  string `json:"code"`
	// Message is a text by language, as AddonReport.Message.
	Message map[string]string `json:"message"`
}

// HandshakeRefusal is the last refusal of a handshake of an installation, by its code in
// errors.yaml; no Code: none.
type HandshakeRefusal struct {
	Code string
	At   time.Time
}

// MigrateFailuresMax is how many failures end the move of an addon's data (inbox.yaml,
// lifecycle.migrate): the installation is degraded then until an update.
const MigrateFailuresMax = 3

// Migration is the move of an addon's data an installation waits for after an update or a
// rollback (lifecycle.migrate): from the version they are of to the one that runs. No From: the
// data are the running version's.
type Migration struct {
	From, To string
	Failures int
	// Code is the last failure's: the addon's own, or addon_timeout when it did not answer.
	Code string
}

// Failed: the addon does not get the item again.
func (m Migration) Failed() bool { return m.From != "" && m.Failures >= MigrateFailuresMax }

// MigrationFailure is a failure of the build of To to move the data of IID from the version From.
type MigrationFailure struct {
	IID, From, To string
	Code          string // as Migration.Code
	// Final: the addon wants no other try, so the failures are MigrateFailuresMax at once.
	Final bool
}

// ControlDue is what an installation has not been told of yet that the panel derives from its
// database (§12.3).
type ControlDue struct {
	IID string
	// GrantRev is the rev of its grant (grant.changed) and SettingsRev that of its settings
	// (settings.changed), 0 for nothing new.
	GrantRev, SettingsRev int64
	// MigrateFrom is the version its data are of when the build that runs, of MigrateTo, has to
	// move them (lifecycle.migrate); "" for no move.
	MigrateFrom, MigrateTo string
	// ApprovedAt is when the build that runs was approved: it tells one move of the data from
	// another between the same versions.
	ApprovedAt time.Time
}
