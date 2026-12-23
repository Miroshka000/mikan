package v3host

import "mikan/internal/panel/addons/v3auth"

// NoticeKind is what the admin is told that the host did.
type NoticeKind string

const (
	// NoticeStop: somebody stopped the addon on the server, by mikan addon stop.
	NoticeStop NoticeKind = "stop"
	// NoticeCrashloop: the addon kept crashing, and the host stopped it.
	NoticeCrashloop NoticeKind = "crashloop"
	// NoticeUpdateFailed: the approved update did not come up and is given up.
	NoticeUpdateFailed NoticeKind = "update-failed"
	// NoticeStartFailed: the host was to start the build in force of an addon at work anew, and it did
	// not come up. A start the admin asked for himself has no notice: he sees how it goes.
	NoticeStartFailed NoticeKind = "start-failed"
	// NoticeIsolationLost: the firewall tables of the addons' bridge are gone and cannot be put back, so
	// the host has stopped every container. It is of no installation (IID), and Failure.Error is why.
	NoticeIsolationLost NoticeKind = "isolation-lost"
	// NoticeIsolationBack: the tables are back, and the containers start again.
	NoticeIsolationBack NoticeKind = "isolation-back"
)

// Notice is something the host did, with an installation or with all of them, that the admin is to hear
// of.
type Notice struct {
	Kind NoticeKind
	IID  string
	// Version is the build's: the one that crashed or did not come up.
	Version string
	// Back is the version to run in place of an update that was given up: the host goes back to it, or
	// after a crashloop the next start does. "" when there is none, and when no update was given up.
	Back string
	// Failure is why the build did not come up, or why the tables did not.
	Failure v3auth.StartFailure
	// Of tells this from another such event of the installation: the id of the mark, the manifest of the
	// build, or the time of the health.json.
	Of string
}
