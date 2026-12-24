package v3auth

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/spec"
)

// ApprovalKind is how a grant came about (addon_grants_v3.approval).
type ApprovalKind string

const (
	// ApprovedByAdmin is an admin's consent in a window (§4.8).
	ApprovedByAdmin ApprovalKind = "admin"
	// ApprovedAutoInstall: the panel installed the official bot by itself, within its ceiling (§16.3).
	ApprovedAutoInstall ApprovalKind = "auto_install"
	// ApprovedMigrated: the rights the admin gave the addon in v2, taken over (§16.7).
	ApprovedMigrated ApprovalKind = "migrated"
)

// Action is the line of the journal of an approval of the kind.
func (k ApprovalKind) Action() string {
	switch k {
	case ApprovedAutoInstall:
		return "addon.auto_installed"
	case ApprovedMigrated:
		return "addon.migrated"
	}
	return "addon.approved"
}

// Approval is the admin's consent to a build of an installation (§4.8, §11.5): the grant of
// the slot current, for the build the installation runs or installs, or of next, for the build
// of an update the host has not started yet. Of Grant the approval takes what the admin
// approved: the build (Digest, ManifestSHA256), the window (ConsentSHA256), the permissions
// with their budgets, segments and contacts, what the handshake tells (DeniedOptional,
// Inactive, Events, UIBundle) and DevUntil; the slot, rev, state, owner, the epoch the host
// runs it in (ApprovedEpoch) and whether it takes payments (PaymentProvider) it sets itself.
type Approval struct {
	IID   string
	Slot  GrantSlot
	Grant GrantRecord
	// ChainFPs are the fingerprints of the publisher's other keys in the chain of rotations the
	// caller verified (§2.6): a manifest signed by one of them is the publisher's still, a
	// version from before a rotation or after it. Without them the manifest is the
	// installation's key's alone, as another key of the same ref is another addon (T9).
	ChainFPs []string
	// Kind is how the approval came about; "" is an admin's.
	Kind ApprovalKind
	// By is the admin who approved it: the grant's owner (§4.6, §2.8). 0 is the panel itself.
	By int64
	// Details are what the line of the journal tells besides the build and its slot, which the
	// approval names itself.
	Details map[string]any
}

// Approved is what an approval leaves: the rev of the slot it wrote, and the build the host is
// to run once the transaction commits. Apply is nil while the installation stays stopped or in
// crashloop (§11.4, В14): the admin's Start runs the approved build then.
type Approved struct {
	Rev   int64
	Apply *HostApply
}

// Suspension is what a suspension did, or what taking in a stop of the host's own or a build it did
// not bring up did (v3store.Grants.AfterHalt). Changed: a slot, the installation's state, its tokens
// or its interactions changed; a repeat of a suspension that holds already changes nothing and
// writes no line of the journal, so the caller tells neither the host nor the admin again.
// InForce: the build in force (current) is among those it ended, so the installation is to
// stop; otherwise it is the approved update's alone (next), which the host is to give up while the
// build in force runs on. Tokens is the number of tokens it dropped. Slot is the slot it suspended,
// current of both, and ManifestSHA256 its build: "" when it found the slots suspended already, or
// ended the installation without suspending any.
type Suspension struct {
	Changed        bool
	InForce        bool
	Tokens         int64
	Slot           GrantSlot
	ManifestSHA256 string
}

// And is s with what other did after it.
func (s Suspension) And(other Suspension) Suspension {
	if s.Slot == "" {
		s.Slot, s.ManifestSHA256 = other.Slot, other.ManifestSHA256
	}
	s.Changed, s.InForce, s.Tokens = s.Changed || other.Changed, s.InForce || other.InForce, s.Tokens+other.Tokens
	return s
}

// Verdict is a suspension the trust scanner decided (§2.7, §4.9): the catalog or the registry
// revoked a version or the addon (revoked), a version is below min_safe_version (outdated), or
// a key of the publisher is revoked (key_revoked). It holds for builds, not for the
// installation: those of the manifests it names by their hex sha256 (Manifests), and those whose
// manifests one of its keys signed (Keys, fingerprints). The scanner names what it judged, the
// build of each slot it found revoked or outdated, so the build of another slot, the update to
// a safe version an admin approved after a revocation, is not the verdict's.
type Verdict struct {
	Reason    SuspendReason
	Manifests []string
	Keys      []string
}

// Check refuses a verdict for a reason of the installation, or of no build: it would suspend
// what the scanner never judged.
func (v Verdict) Check() error {
	if !v.Reason.OfBuilds() || len(v.Manifests)+len(v.Keys) == 0 {
		return ErrVerdict
	}
	return nil
}

// Change is a new form of the grant of the build an installation runs, which the admin
// approved (§4.9): the scopes as they are to be, so a scope the grant holds and Permissions
// leaves out is taken away, and so is a list, a range or a segment of a scope that Allowlists,
// Ranges or Segments leave out. Narrow takes it only as a narrowing and Raise within what the
// manifest asks: that it is one, the caller decides by the rules of addons/spec (§4.2, §4.8)
// before it asks for the change, from the grant of rev BaseRev.
type Change struct {
	// BaseRev is the rev of the grant in force the caller read and decided the change by. A
	// grant that changed since, by the handshake of an update's build as well, is another one
	// the decision was not made for: the change is refused (ErrStale) under the lock.
	BaseRev     int64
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
	// Told is what the change does, an entry of spec.GrantDiff a line, for the journal.
	Told []string
	// By is the admin who approved it.
	By int64
}

// Refusals of the changes of a grant, which the admin's API answers.
var (
	// ErrSlot: a grant is the build's that runs (current) or an update's (next), nothing else.
	ErrSlot = errors.New("v3auth: a grant slot is current or next")
	// ErrApprovalKind: an approval of no known kind, or one in the developer mode (§2.8) that no
	// admin gives: the mode is his alone.
	ErrApprovalKind = errors.New("v3auth: an approval of no such kind")
	// ErrEmptySegment: a segment holds no list with anything in it. A list left empty narrows
	// nothing, so it would open every subscription (§4.1).
	ErrEmptySegment = errors.New("v3auth: an empty segment opens every subscription")
	// ErrWidens: a narrowing that names a scope the grant does not hold or lengthens the window
	// of contacts.
	ErrWidens = errors.New("v3auth: the change widens the grant")
	// ErrSlotsDiffer: a narrowing of a scope the approved update holds otherwise than the build
	// that runs. The update takes over with its own form, so the admin narrows it once it runs. A chat
	// is not granted meanwhile either: he has not confirmed it beside what the update reads.
	ErrSlotsDiffer = errors.New("v3auth: the approved update holds the scope otherwise")
	// ErrUpdateWaits: an approved update is to take over with the permissions it was approved with, so
	// what is given to the build in force would be gone within the minute.
	ErrUpdateWaits = errors.New("v3auth: an approved update waits to take over")
	// ErrStale: the grant in force is no longer the one of Change.BaseRev, so the change was
	// decided for another grant; the admin looks at the grant anew.
	ErrStale = errors.New("v3auth: the grant changed since it was read")
	// ErrHostUnknown: an update of the very image that runs is approved in the epoch the host
	// runs the installation in (Install.RunsNext), and the panel does not know that epoch, as
	// between its restart and the host's next report. The caller retries once the host reports.
	ErrHostUnknown = errors.New("v3auth: the host has not reported the epoch it runs the installation in")
	// ErrHostOutdated: the host of this server runs no addons v3, as it lacks their capability
	// (host_features.yaml, addons-v3) or has not reported yet: nobody would take the request.
	ErrHostOutdated = errors.New("v3auth: the host does not run addons v3")
	// ErrMigrationPending: the addons of v1 and v2 are still being moved to v3 (v3migrate), and until the
	// panel knows what becomes of each, nothing is installed over them.
	ErrMigrationPending = errors.New("v3auth: the addons of before v3 are still being moved")
	// ErrVerdict: a suspension for a reason of builds (SuspendReason.OfBuilds) is a Verdict that
	// names the builds it holds for, and a verdict has no other reason.
	ErrVerdict = errors.New("v3auth: a verdict names a reason of builds and the builds it holds for")
)

// StateError: the installation is in a state the transition does not leave (§11.4).
type StateError struct {
	State InstallState
}

func (e *StateError) Error() string { return "v3auth: the installation is " + string(e.State) }

// SuspendedError: the grant is suspended for a reason the transition does not lift (§4.9):
// the admin resumes admin and emergency_stop alone, a revoked or outdated version passes only
// with an update, a revoked key only with removal, or of an official addon with an update
// another key signed.
type SuspendedError struct {
	Reason SuspendReason
}

func (e *SuspendedError) Error() string { return "v3auth: the grant is suspended: " + string(e.Reason) }

// Check refuses an approval of no slot, of no kind, of a scope without the one it needs or with an empty
// segment before anything is written.
func (a Approval) Check() error {
	if a.Slot != SlotCurrent && a.Slot != SlotNext {
		return ErrSlot
	}
	switch a.Kind {
	case "", ApprovedByAdmin:
	case ApprovedAutoInstall, ApprovedMigrated:
		if !a.Grant.DevUntil.IsZero() {
			return ErrApprovalKind
		}
	default:
		return ErrApprovalKind
	}
	if err := a.Grant.checkNeeds(); err != nil {
		return err
	}
	return checkSegments(a.Grant.Segments)
}

// checkNeeds refuses a grant with a scope that does nothing without another one g does not hold
// (spec.MissingScope): the admin gives the two together.
func (g GrantRecord) checkNeeds() error {
	for _, scope := range slices.Sorted(maps.Keys(g.Permissions)) {
		if needed := spec.MissingScope(scope, g.holds); needed != "" {
			return fmt.Errorf("%w: %s without %s", ErrNeedsScope, scope, needed)
		}
	}
	return nil
}

func (g GrantRecord) holds(scope string) bool {
	_, held := g.Permissions[scope]
	return held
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

// What lifts a suspension (§4.9), from the easiest: the admin himself, a new approval of the
// build (in developer mode), an update to a version neither revoked nor below
// min_safe_version, removal alone. What lifts a reason is all the rules of reasons go by.
const (
	liftedByAdmin = iota + 1
	liftedByApproval
	liftedByUpdate
	liftedByRemoval
)

// liftedBy is what lifts each reason of grant_suspended.
var liftedBy = map[SuspendReason]int{
	SuspendAdmin: liftedByAdmin, SuspendEmergencyStop: liftedByAdmin, SuspendDevMode: liftedByApproval,
	SuspendOutdated: liftedByUpdate, SuspendRevoked: liftedByUpdate, SuspendKeyRevoked: liftedByRemoval,
}

// Known: r is a value of grant_suspended in errors.yaml, which the addon reads in
// errors[0].value of the refusal.
func (r SuspendReason) Known() bool {
	return slices.ContainsFunc(spec.Errors[string(addonauth.CodeGrantSuspended)].Values,
		func(v spec.ErrorValue) bool { return v.Name == string(r) })
}

// Resumable: the admin lifts the suspension himself (§4.9).
func (r SuspendReason) Resumable() bool {
	return liftedBy[r] == liftedByAdmin
}

// OfBuilds: a suspension for r is the trust scanner's verdict on builds (§2.7): their version
// revoked or below min_safe_version, or their key revoked. The admin's own reasons hold for the
// installation, both slots of its grant, and the end of a developer mode for the slots approved
// in it (GrantRecord.DevUntil).
func (r SuspendReason) OfBuilds() bool {
	switch r {
	case SuspendRevoked, SuspendOutdated, SuspendKeyRevoked:
		return true
	}
	return false
}

// Replaces are the reasons a suspension for r takes the place of: those no harder to lift. A
// grant keeps the reason harder to lift, so a suspension the admin could lift never hides a
// revocation or the end of developer mode.
func (r SuspendReason) Replaces() []SuspendReason {
	lift, ok := liftedBy[r]
	if !ok {
		return nil
	}
	var replaced []SuspendReason
	for reason, other := range liftedBy {
		if other <= lift {
			replaced = append(replaced, reason)
		}
	}
	slices.Sort(replaced)
	return replaced
}

// ApprovalLifts: a new approval of a build in slot lifts a suspension for r (§4.9). An
// update in next lifts all but a revoked key, which removal alone lifts; the build approved
// again in current lifts what the admin or the end of developer mode suspended, but not a
// version revoked or outdated, which an update to a safe one lifts. Of an official addon an
// update lifts a revoked key too (Install.ApprovalLifts).
func (r SuspendReason) ApprovalLifts(slot GrantSlot) bool {
	lift, ok := liftedBy[r]
	if slot == SlotNext {
		return ok && lift <= liftedByUpdate
	}
	return ok && lift <= liftedByApproval
}

// ApprovalLifts: a new approval of a build of inst in slot lifts a suspension for r. Under a new key
// any other addon is a new installation (T9), so a revoked key ends the one it signed. An official
// addon is getmikan's whatever the key (§2.4): when the key is stolen, a release of mikan pins
// another, and the update it signed brings the installation back with its iid and its data. An
// update the revoked key signed as well brings nothing back: the verdict holds for it too
// (v3store.Grants.Approve).
func (inst Install) ApprovalLifts(r SuspendReason, slot GrantSlot) bool {
	if r == SuspendKeyRevoked && slot == SlotNext && OfficialRef(inst.Ref, inst.SourceKind) {
		return true
	}
	return r.ApprovalLifts(slot)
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

// DevEnded: the grant was approved in the owner's developer mode and that mode ended by now
// (§2.8), whether the panel suspended the grant for it, by its term or by the admin turning it
// off, or is yet to (DevOver). A new approval in the mode alone brings it back, and writes it
// whole: nothing is added to it until then.
func (g GrantRecord) DevEnded(now time.Time) bool {
	return g.Reason == SuspendDevMode || g.DevOver(now)
}

// DevOver: the grant was approved in the owner's developer mode and the mode is over at now
// (§2.8). Such a grant holds scopes of the mode, so from dev_until on it refuses as one
// suspended for dev_mode, before the panel gets to write the suspension.
func (g GrantRecord) DevOver(now time.Time) bool {
	return !g.DevUntil.IsZero() && !now.Before(g.DevUntil)
}

// Waits: the approved update of the slot g, nil without one, is still to take over: it is active, or
// suspended for a reason the admin lifts himself. Past any other suspension only a new approval goes,
// which writes the slot whole, so such an update holds nothing back of the build in force.
func (g *GrantRecord) Waits() bool {
	return g != nil && (g.State == GrantActive || g.Reason.Resumable())
}

// CheckResume refuses to lift the suspension of g, the grant in force of an installation in state,
// that the admin does not lift himself (§4.9): a StateError when it is not suspended, and otherwise a
// SuspendedError. A revoked or outdated version passes only with an update, a revoked key only with
// removal, developer mode only with a new approval in it.
func (g GrantRecord) CheckResume(state InstallState, now time.Time) error {
	switch {
	case g.State != GrantSuspended:
		return &StateError{State: state}
	case !g.Reason.Resumable():
		return &SuspendedError{Reason: g.Reason}
	case g.DevOver(now):
		return &SuspendedError{Reason: SuspendDevMode}
	}
	return nil
}

// RunsNext: the host runs the build of the approved update in next (§11.5); its handshake makes
// next current. A build is its image by its manifest, so an update of the manifest alone runs once
// the host says it runs the image by that manifest, and no longer once it went back to the build
// before, whatever the epoch. By a host that names no manifest an update of the very image the
// build before runs is that build only in an epoch past the one it was approved in: until the host
// starts it anew, with what the new manifest sets up, the process that runs is the build before,
// renewing its token included.
func (inst Install) RunsNext() bool {
	n := inst.Next
	if n == nil || n.Digest != inst.RunningDigest {
		return false
	}
	if inst.RunningManifestSHA256 != "" {
		return inst.RunningManifestSHA256 == n.ManifestSHA256
	}
	sameImage := inst.Grant != nil && inst.Grant.Slot == SlotCurrent && inst.Grant.Digest == n.Digest
	return !sameImage || inst.Epoch > n.ApprovedEpoch
}

// HandshakeGrant is the slot the build that runs takes at its handshake, which its bot token
// goes by as well, as it needs no handshake: next when it runs that build, the slot the
// requests with a mat_ go by (Grant) otherwise.
func (inst Install) HandshakeGrant() *GrantRecord {
	if inst.RunsNext() {
		return inst.Next
	}
	return inst.Grant
}
