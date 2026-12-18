package v3auth

import (
	"errors"
	"slices"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/spec"
)

// Approval is the admin's consent to a build of an installation (§4.8, §11.5): the grant of
// the slot current, for the build the installation runs or installs, or of next, for the build
// of an update the host has not started yet. Of Grant the approval takes what the admin
// approved: the build (Digest, ManifestSHA256), the window (ConsentSHA256), the permissions
// with their budgets, segments and contacts, what the handshake tells (DeniedOptional,
// Inactive, Events, UIBundle) and DevUntil; the slot, rev, state and owner it sets itself.
type Approval struct {
	IID   string
	Slot  GrantSlot
	Grant GrantRecord
	// By is the admin who approved it: the grant's owner (§4.6, §2.8).
	By int64
}

// Change is a new form of the grant of the build an installation runs, which the admin
// approved (§4.9): the scopes as they are to be, so a scope the grant holds and Permissions
// leaves out is taken away, and so is a list, a range or a segment of a scope that Allowlists,
// Ranges or Segments leave out. Narrow takes it only as a narrowing and Raise within what the
// manifest asks: that it is one, the caller decides by the rules of addons/spec (§4.2, §4.8)
// before it asks for the change.
type Change struct {
	Permissions addonauth.Grant
	Allowlists  map[string]map[string][]int64
	Ranges      map[string]map[string]PriceRanges
	Segments    map[string]Segment
	// ContactsWindowDays is contacts.window_days; 0 keeps it.
	ContactsWindowDays int
	// Events are the types of the events the grant gets; nil keeps them.
	Events []string
	// ConsentSHA256 is the hash of the window the admin approved the change in; "" keeps it.
	ConsentSHA256 string
	// DevUntil ends a raise approved in the owner's developer mode (§2.8); zero keeps it.
	DevUntil time.Time
	// By is the admin who approved it.
	By int64
}

// Refusals of the changes of a grant, which the admin's API answers.
var (
	// ErrSlot: a grant is the build's that runs (current) or an update's (next), nothing else.
	ErrSlot = errors.New("v3auth: a grant slot is current or next")
	// ErrEmptySegment: a segment holds no list with anything in it. A list left empty narrows
	// nothing, so it would open every subscription (§4.1).
	ErrEmptySegment = errors.New("v3auth: an empty segment opens every subscription")
	// ErrWidens: a narrowing that names a scope the grant does not hold or lengthens the window
	// of contacts.
	ErrWidens = errors.New("v3auth: the change widens the grant")
	// ErrSlotsDiffer: a narrowing of a scope the approved update holds otherwise than the build
	// that runs. The update takes over with its own form, so the admin narrows it once it runs.
	ErrSlotsDiffer = errors.New("v3auth: the approved update holds the scope otherwise")
)

// StateError: the installation is in a state the transition does not leave (§11.4).
type StateError struct {
	State InstallState
}

func (e *StateError) Error() string { return "v3auth: the installation is " + string(e.State) }

// SuspendedError: the grant is suspended for a reason the transition does not lift (§4.9):
// the admin resumes admin and emergency_stop alone, a revoked or outdated version passes only
// with an update, a revoked key only with removal.
type SuspendedError struct {
	Reason SuspendReason
}

func (e *SuspendedError) Error() string { return "v3auth: the grant is suspended: " + string(e.Reason) }

// Check refuses an approval of no slot or with an empty segment before anything is written.
func (a Approval) Check() error {
	if a.Slot != SlotCurrent && a.Slot != SlotNext {
		return ErrSlot
	}
	return checkSegments(a.Grant.Segments)
}

// checkSegments refuses an empty predicate, which the migration's check refuses as well: a
// refusal here is the admin's 422 rather than a failed statement.
func checkSegments(segments map[string]Segment) error {
	for _, seg := range segments {
		if seg.Empty() {
			return ErrEmptySegment
		}
	}
	return nil
}

// suspendRank orders the reasons by what lifts them (§4.9): the admin (1), a new approval
// in developer mode (2), an update to a version neither revoked nor below min_safe_version (3),
// removal alone (4).
var suspendRank = map[SuspendReason]int{
	SuspendAdmin: 1, SuspendEmergencyStop: 1, SuspendDevMode: 2, SuspendOutdated: 3, SuspendRevoked: 3, SuspendKeyRevoked: 4,
}

// Known: r is a value of grant_suspended in errors.yaml, which the addon reads in
// errors[0].value of the refusal.
func (r SuspendReason) Known() bool {
	return slices.ContainsFunc(spec.Errors[string(addonauth.CodeGrantSuspended)].Values,
		func(v spec.ErrorValue) bool { return v.Name == string(r) })
}

// Resumable: the admin lifts the suspension himself (§4.9).
func (r SuspendReason) Resumable() bool {
	return r == SuspendAdmin || r == SuspendEmergencyStop
}

// Replaces are the reasons a suspension for r takes the place of: those no harder to lift. A
// grant keeps the reason harder to lift, so a suspension the admin could lift never hides a
// revocation or the end of developer mode.
func (r SuspendReason) Replaces() []SuspendReason {
	rank, ok := suspendRank[r]
	if !ok {
		return nil
	}
	var replaced []SuspendReason
	for reason, other := range suspendRank {
		if other <= rank {
			replaced = append(replaced, reason)
		}
	}
	slices.Sort(replaced)
	return replaced
}

// ApprovalLifts: a new approval of a build in slot lifts a suspension for r (§4.9). An
// update in next lifts all but a revoked key, which removal alone lifts; the build approved
// again in current lifts what the admin or the end of developer mode suspended, but not a
// version revoked or outdated, which an update to a safe one lifts.
func (r SuspendReason) ApprovalLifts(slot GrantSlot) bool {
	switch r {
	case SuspendKeyRevoked:
		return false
	case SuspendRevoked, SuspendOutdated:
		return slot == SlotNext
	}
	return true
}

// InstallState is the state a suspension for r puts the installation in (§11.4): revoked by the
// catalog, the registry or the key, outdated below min_safe_version, suspended otherwise.
func (r SuspendReason) InstallState() InstallState {
	switch r {
	case SuspendRevoked, SuspendKeyRevoked:
		return InstallRevoked
	case SuspendOutdated:
		return InstallOutdated
	}
	return InstallSuspended
}

// Halted: the host stopped the installation, or the admin removed it (§11.4): no credential of
// it holds, whatever its grant, until it starts anew.
func (s InstallState) Halted() bool {
	return s == InstallStopped || s == InstallCrashloop || s == InstallRemoved
}

// DevOver: the grant was approved in the owner's developer mode and the mode is over at now
// (§2.8). Such a grant holds scopes of the mode, so from dev_until on it refuses as one
// suspended for dev_mode, before the panel gets to write the suspension.
func (g GrantRecord) DevOver(now time.Time) bool {
	return !g.DevUntil.IsZero() && !now.Before(g.DevUntil)
}

// HandshakeGrant is the slot the build that runs takes at its handshake (§11.5): next when it
// is that build's, the slot the requests go by (Grant) otherwise. So an update of the very
// image that runs takes over at the handshake as well.
func (inst Install) HandshakeGrant() *GrantRecord {
	if inst.Next != nil && inst.Next.Digest == inst.RunningDigest {
		return inst.Next
	}
	return inst.Grant
}
