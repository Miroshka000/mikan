package v3auth

import "time"

// What the host of addons v3 has done with an installation by itself, for v3store.Grants to take into
// its state and its grant (§4.9, §11.4, §11.5): v3host.Reconciler reads it from the host's files.

// StopReason is why an installation is stopped (§11.4), its state_reason then.
type StopReason string

const (
	// StopAdmin: the admin stopped it.
	StopAdmin StopReason = "admin"
	// StopStartFailed: the host started its build and got no handshake in time, with no other build to
	// go back to. Runtime.Failure says why.
	StopStartFailed StopReason = "start_failed"
	// StopHostRefused: the host would not start its build. Runtime.Failure says why.
	StopHostRefused StopReason = "host_refused"
	// StopHost: the host holds it stopped, and the panel knows of no stop: a restore brought back its
	// database of before that stop.
	StopHost StopReason = "host"
)

// HostHalt is a stop of an installation that the host holds by a mark (§4.9), of an installation the
// panel wanted to run.
type HostHalt struct {
	// State is what the installation goes to, InstallCrashloop or InstallStopped, and Reason is why,
	// of a stopped one alone.
	State  InstallState
	Reason StopReason
	// Mark is the id of the mark: a start takes that one off. "" for a mark that does not read.
	Mark string
}

// FailedStart is a build of an installation that the host was to run and did not bring up (§11.5).
type FailedStart struct {
	// Rev and ManifestSHA256 name the build by the slot that approved it (GrantRecord.AskedRev).
	Rev            int64
	ManifestSHA256 string
	// Refused: the host would not start it. Otherwise it made no handshake in time.
	Refused bool
	StartFailure
}

// StartFailure is why the host did not bring up a build. The zero one is of an installation whose
// builds all came up.
type StartFailure struct {
	// Version is the build's.
	Version string
	// Code is the host's own (host.yaml, outcome_codes) or, of the chain of trust, one of errors.yaml.
	// A newer host may say one the panel does not know, and Error tells what happened: a line of plain
	// text for the admin, which whoever shows it escapes.
	Code, Error string
	// At is when the panel took it in.
	At time.Time
}
