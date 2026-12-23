package v3store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/audit"
	"mikan/internal/panel/store/db"
)

// defaultContactsWindowDays is contacts.window_days of a grant that names none (§4.1).
const defaultContactsWindowDays = 30

// auditTarget is the target_type of the lines of a grant's changes: the installation by iid.
const auditTarget = "addon"

// Grants changes the grants of addons v3 and the states of their installations (§4.9, §11.4,
// §11.5). Each change goes into the caller's transaction q with its audit line (§6.9): the
// change, what it drops and the line commit together or not at all. Each takes the lock of the
// installation's row first and then reads both slots, the handshake too (Exchange), so the
// changes of one installation follow one another in one order. What follows a change outside
// the database, the policy of egress, the inbox and the host, the caller runs once q commits
// (AfterChange, AfterSuspend, AfterStop).
type Grants struct {
	hooks v3auth.Hooks
	host  HostState
	now   func() time.Time
}

var _ v3auth.Handshake = (*Grants)(nil)

// NewGrants changes grants by the clock now; hooks are what follows a revocation, and host is
// what the host runs, whose epoch an approval keeps (v3auth.Install.RunsNext).
func NewGrants(hooks v3auth.Hooks, host HostState, now func() time.Time) *Grants {
	return &Grants{hooks: hooks, host: host, now: now}
}

// Approve stores the admin's approval of a build in its slot (§4.8, §11.5) and gives the slot's
// rev and the build the host is to run once q commits: current for an installation that
// installs or runs, next for an update's build. The caller wrote the installation's row before
// in q (installing, or taken back from removed). The approval takes the slot whole, a suspended
// one as well: a new approval is what lifts dev_mode (§2.8), and then the host starts the build
// anew. An installation the admin stopped, or the host in crashloop, stays as it is: Start runs
// the approved build. It is refused with a SuspendedError when a suspension holds a new approval
// of the build back: one of current that an approval into the slot does not lift (an update under
// a revoked key, the version revoked or outdated approved again in current), or a verdict of the
// trust scanner on either slot that holds for the build approved as well (checkVerdicts): written
// active, the slot would bring that build back. An update to a build no verdict holds for goes to
// next. An update of the very image that runs is refused with v3auth.ErrHostUnknown while the
// panel does not know the epoch the host runs the installation in (putSlot). An approval in the
// developer mode (DevUntil not zero) goes by the mode of a.By as q sees it: refused with
// v3auth.ErrDevModeOff while it is off, and it ends with the mode, whatever end the caller read
// (§2.8). That the version approved is safe by the documents of trust (revoked[], revoked_keys,
// min_safe_version) the caller checks by Р34 (Ч11): Approve goes by what its slots are suspended
// for alone.
func (s *Grants) Approve(ctx context.Context, q *db.Queries, a v3auth.Approval) (v3auth.Approved, error) {
	if err := a.Check(); err != nil {
		return v3auth.Approved{}, err
	}
	inst, slots, err := lockLive(ctx, q, a.IID)
	if err != nil {
		return v3auth.Approved{}, err
	}
	if err := slots.approvable(inst, a.Slot); err != nil {
		return v3auth.Approved{}, err
	}
	if err := checkVerdicts(ctx, q, slots, a.Grant.ManifestSHA256); err != nil {
		return v3auth.Approved{}, err
	}
	if !a.Grant.DevUntil.IsZero() {
		if a.Grant.DevUntil, err = s.inDevMode(ctx, q, a.By); err != nil {
			return v3auth.Approved{}, err
		}
	}
	if a.Grant.PaymentProvider, err = takesPayments(ctx, q, inst.Tier, a.Grant.ManifestSHA256); err != nil {
		return v3auth.Approved{}, err
	}
	now, rev := s.now(), slots.nextRev()
	if err := s.putSlot(ctx, q, a, slots.current, rev, now); err != nil {
		return v3auth.Approved{}, err
	}
	if a.Slot == v3auth.SlotCurrent {
		if err := startEvents(ctx, q, a.IID, slots.current, a.Grant, now); err != nil {
			return v3auth.Approved{}, err
		}
		if err := carrySecretTerms(ctx, q, a.IID, slots.current, a.Grant.ManifestSHA256); err != nil {
			return v3auth.Approved{}, err
		}
	}
	if err := auditApproval(ctx, q, a, rev, now); err != nil {
		return v3auth.Approved{}, err
	}
	apply, err := approvedRun(ctx, q, inst, a, now)
	if err != nil {
		return v3auth.Approved{}, err
	}
	return v3auth.Approved{Rev: rev, Apply: apply}, nil
}

// approvalActions are the lines of the journal of the approvals no admin gives in a window.
var approvalActions = map[v3auth.ApprovalKind]string{
	v3auth.ApprovedAutoInstall: "addon.auto_installed", v3auth.ApprovedMigrated: "addon.migrated",
}

// auditApproval writes the line of the approval a of the slot's rev: what its caller tells of it, and
// the build.
func auditApproval(ctx context.Context, q *db.Queries, a v3auth.Approval, rev int64, now time.Time) error {
	details := map[string]any{}
	maps.Copy(details, a.Details)
	maps.Copy(details, map[string]any{"slot": a.Slot, "rev": rev, "digest": a.Grant.Digest, "consent_sha256": a.Grant.ConsentSHA256})
	action := cmp.Or(approvalActions[a.Kind], "addon.approved")
	return writeAudit(ctx, q, now, a.By, approvalAction(action, a.Grant.DevUntil, details), a.IID, details)
}

// takesPayments: the build of manifest is a payment adapter for an installation of tier. One the
// panel does not hold is none: its approval writes nothing (putSlot).
func takesPayments(ctx context.Context, q *db.Queries, tier addonauth.Tier, manifest string) (bool, error) {
	body, err := q.GetAddonGrantManifest(ctx, manifest)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("v3store: manifest %s: %w", manifest, err)
	}
	return v3auth.ProvidesPayments(body, tier)
}

// approvedRun is what the host is to run once the approval a commits: its build, nil while the
// installation stays stopped or in crashloop. A suspended installation whose build in force the
// approval brings back installs until its handshake.
func approvedRun(ctx context.Context, q *db.Queries, inst v3auth.Install, a v3auth.Approval, now time.Time) (*v3auth.HostApply, error) {
	if inst.State.Halted() {
		return nil, nil
	}
	if a.Slot == v3auth.SlotCurrent && inst.State == v3auth.InstallSuspended {
		if err := setState(ctx, q, a.IID, v3auth.InstallInstalling, "", now); err != nil {
			return nil, err
		}
	}
	approved := a.Grant
	approved.Slot = a.Slot
	apply, err := buildApply(ctx, q, inst, approved)
	if err != nil {
		return nil, err
	}
	return &apply, nil
}

// putSlot writes the slot of the approval a with rev, by the epoch the host runs the
// installation in now. By a host that names no manifest an update of the very image the build in
// force (current) runs takes over only in an epoch past that one (v3auth.Install.RunsNext), so it
// is refused (v3auth.ErrHostUnknown) while the panel does not know the epoch: its memory of the
// host is empty from a restart until the host reports, and approved in an older epoch, the update
// would go to a process the host started anew meanwhile, at that process's next renewal. Another
// approval does not go by the epoch, and is of epoch 0 then. The manifest must be one of the
// installation's ref and its publisher's key (Approval.ChainFPs).
func (s *Grants) putSlot(ctx context.Context, q *db.Queries, a v3auth.Approval, current *v3auth.GrantRecord, rev int64, now time.Time) error {
	rt, known := s.host.Runtime(a.IID)
	if !known && a.Slot == v3auth.SlotNext && current != nil && current.Digest == a.Grant.Digest {
		return v3auth.ErrHostUnknown
	}
	params, err := slotParams(a, rev, now)
	if err != nil {
		return err
	}
	if known {
		params.ApprovedEpoch = rt.Epoch
	}
	written, err := q.PutAddonGrantSlot(ctx, params)
	if err != nil {
		return fmt.Errorf("v3store: approve the %s grant of %q: %w", a.Slot, a.IID, err)
	}
	if written == 0 {
		return fmt.Errorf("v3store: approve the %s grant of %q: manifest %s is no manifest of its ref and key",
			a.Slot, a.IID, a.Grant.ManifestSHA256)
	}
	return nil
}

// Narrow makes the grant of the build that runs the narrower c, and an approved update's with
// it (v3auth.Narrowed) while that one waits to take over (v3auth.GrantRecord.Waits), from the
// next request on (§4.9). The caller decided that c narrows by the rules of addons/spec from the
// grant of c.BaseRev; a grant that changed since is refused
// (v3auth.ErrStale), and so is what gives more than the grant holds (a scope, an event type, a
// longer window, developer mode longer) or an empty segment. A slot approved in the developer mode
// that holds nothing of it any more no longer ends with it (leaveDevMode).
func (s *Grants) Narrow(ctx context.Context, q *db.Queries, iid string, c v3auth.Change) (int64, error) {
	inst, slots, err := lockChange(ctx, q, iid, c.BaseRev)
	if err != nil {
		return 0, err
	}
	next := slots.next
	if !next.Waits() {
		next = nil
	}
	current, next, err := v3auth.Narrowed(*slots.current, next, c)
	if err != nil {
		return 0, err
	}
	now, rev := s.now(), slots.nextRev()
	for _, g := range []*v3auth.GrantRecord{&current, next} {
		if err := leaveDevMode(ctx, q, inst, g, now); err != nil {
			return 0, err
		}
	}
	if err := setScopes(ctx, q, iid, current, rev, sql.NullInt64{}, sql.NullInt64{}); err != nil {
		return 0, err
	}
	if next != nil {
		if err := setScopes(ctx, q, iid, *next, rev, sql.NullInt64{}, sql.NullInt64{}); err != nil {
			return 0, err
		}
	}
	details := map[string]any{"rev": rev, "denied_optional": current.DeniedOptional, "next": next != nil}
	if current.DevUntil.IsZero() && !slots.current.DevUntil.IsZero() {
		details["left_dev_mode"] = true
	}
	if err := leaveChats(ctx, q, iid, slots.current, &current, details); err != nil {
		return 0, err
	}
	return rev, writeAudit(ctx, q, now, c.By, "addon.grant_narrowed", iid, withTold(details, c.Told))
}

// leaveChats takes the chats granted to iid when its grant in force, was before, is now one without
// bot:chats: given the scope again, it has none (§8.9). details are of the line of the journal.
func leaveChats(ctx context.Context, q *db.Queries, iid string, was, now *v3auth.GrantRecord, details map[string]any) error {
	if !was.HasChats() || now.HasChats() {
		return nil
	}
	chats, err := q.TakeAddonChats(ctx, iid)
	if err != nil {
		return fmt.Errorf("v3store: take the chats of %q: %w", iid, err)
	}
	if len(chats) > 0 {
		details["chats"] = len(chats)
	}
	return nil
}

// leaveDevMode takes the end of the developer mode off g, a slot of inst just narrowed or nil, once it
// holds nothing of the mode by its own manifest (v3auth.GrantRecord.OutlivesDevMode).
func leaveDevMode(ctx context.Context, q *db.Queries, inst v3auth.Install, g *v3auth.GrantRecord, now time.Time) error {
	if g == nil || g.DevUntil.IsZero() {
		return nil
	}
	body, err := q.GetAddonGrantManifest(ctx, g.ManifestSHA256)
	if err != nil {
		return fmt.Errorf("v3store: the manifest of the %s grant of %q: %w", g.Slot, inst.IID, err)
	}
	outlives, err := g.OutlivesDevMode(inst, body, now)
	if err != nil {
		return err
	}
	if outlives {
		g.DevUntil = time.Time{}
	}
	return nil
}

// Raise makes the grant of the build that runs c, a wider one the admin approved within what
// the manifest of the grant of c.BaseRev asks (§4.8); the caller asked for the password where
// the danger wants it. A grant that changed since is refused (v3auth.ErrStale): the build of
// another manifest may run by now. An approved update keeps the consent it was approved with.
// c.By becomes the owner of the whole grant, so one that holds scopes of the developer mode, or
// gets them now, is raised in his own mode alone, as Approve does (§2.8): by the end of another
// admin's mode, which goes by the owner, it would be missed. One whose mode ended is a
// SuspendedError (v3auth.GrantRecord.DevEnded): a new approval alone brings it back.
func (s *Grants) Raise(ctx context.Context, q *db.Queries, iid string, c v3auth.Change) (int64, error) {
	_, slots, err := lockChange(ctx, q, iid, c.BaseRev)
	if err != nil {
		return 0, err
	}
	if slots.current.DevEnded(s.now()) {
		return 0, &v3auth.SuspendedError{Reason: v3auth.SuspendDevMode}
	}
	if !c.DevUntil.IsZero() || !slots.current.DevUntil.IsZero() {
		if c.DevUntil, err = s.inDevMode(ctx, q, c.By); err != nil {
			return 0, err
		}
	}
	current, err := v3auth.Raised(*slots.current, c)
	if err != nil {
		return 0, err
	}
	now, rev := s.now(), slots.nextRev()
	err = setScopes(ctx, q, iid, current, rev, nullID(c.By), sql.NullInt64{Int64: now.Unix(), Valid: true})
	if err != nil {
		return 0, err
	}
	if err := startEvents(ctx, q, iid, slots.current, current, now); err != nil {
		return 0, err
	}
	details := map[string]any{"rev": rev, "consent_sha256": current.ConsentSHA256, "denied_optional": current.DeniedOptional}
	return rev, writeAudit(ctx, q, now, c.By, approvalAction("addon.grant_raised", c.DevUntil, details), iid, withTold(details, c.Told))
}

// toldMax bounds what a line of the journal tells of a change: a list of a budget may be long.
const toldMax = 50

// withTold adds what a change does (v3auth.Change.Told) to the details of its line.
func withTold(details map[string]any, told []string) map[string]any {
	if len(told) == 0 {
		return details
	}
	details["changes"] = told[:min(len(told), toldMax)]
	if len(told) > toldMax {
		details["more_changes"] = len(told) - toldMax
	}
	return details
}

// approvalAction is the action of the line of an approval: one in the owner's developer mode,
// which ends at devUntil, is an action of its own (§2.8), with the end among its details.
func approvalAction(action string, devUntil time.Time, details map[string]any) string {
	if devUntil.IsZero() {
		return action
	}
	details["dev_until"] = devUntil.Unix()
	return action + "_in_dev_mode"
}

// AfterChange runs what follows a Narrow or a Raise, GrantRequest among them, once the caller's
// transaction committed: the host is told of the new rev and holder (v3auth.Hooks.Changed). The addon
// hears of its grant through the inbox (inbox.Control.Wake).
func (s *Grants) AfterChange() { s.hooks.Changed() }

// AfterSuspend runs what follows the suspension done of iid once the caller's transaction committed.
// The build in force among those it suspended ends the installation's ways out and stops it
// (v3auth.Hooks.Revoked); an update suspended alone the host gives up, while the build in force runs
// on (v3auth.Hooks.Retracted). One that changed nothing was told of before. An error is of what is
// outside the database: the suspension stands, and the caller tells the admin.
func (s *Grants) AfterSuspend(ctx context.Context, iid string, done v3auth.Suspension) error {
	switch {
	case !done.Changed:
		return nil
	case done.InForce:
		return s.hooks.Revoked(ctx, iid)
	}
	return s.hooks.Retracted(ctx, iid)
}

// AfterStop runs what follows a stop or a removal of iid once the caller's transaction committed: as
// after a suspension of the build in force (AfterSuspend).
func (s *Grants) AfterStop(ctx context.Context, iid string) error {
	return s.hooks.Revoked(ctx, iid)
}

// approvable: slot of inst takes a new approval. An update wants a grant to update, and a
// suspension a new approval does not lift holds it back.
func (s grantSlots) approvable(inst v3auth.Install, slot v3auth.GrantSlot) error {
	cur := s.current
	switch {
	case cur == nil && slot == v3auth.SlotNext:
		return v3auth.ErrNotFound
	case cur != nil && cur.State == v3auth.GrantSuspended && !inst.ApprovalLifts(cur.Reason, slot):
		return &v3auth.SuspendedError{Reason: cur.Reason}
	}
	return nil
}

// checkVerdicts refuses the approval of the build of manifest when a verdict of the trust scanner
// that holds a slot of the installation suspended, whichever slot, holds for that build as well
// (holdsFor; §2.7, §4.9). The approval writes its slot active, so the build would run past the
// verdict, which only an update to a safe version lifts, or for a revoked key the removal alone,
// of an official addon an update another key signed (v3auth.Install.ApprovalLifts).
func checkVerdicts(ctx context.Context, q *db.Queries, slots grantSlots, manifest string) error {
	judged := slices.DeleteFunc(slots.held(), func(g *v3auth.GrantRecord) bool {
		return g.State != v3auth.GrantSuspended || !g.Reason.OfBuilds()
	})
	if len(judged) == 0 {
		return nil
	}
	manifests := []string{manifest}
	for _, g := range judged {
		manifests = append(manifests, g.ManifestSHA256)
	}
	rows, err := q.GetAddonManifestBuilds(ctx, manifests)
	if err != nil {
		return fmt.Errorf("v3store: the builds of manifests %q: %w", manifests, err)
	}
	builds := make(map[string]db.GetAddonManifestBuildsRow, len(rows))
	for _, b := range rows {
		builds[b.Sha256] = b
	}
	for _, g := range judged {
		if holdsFor(g.Reason, builds[g.ManifestSHA256], builds[manifest]) {
			return &v3auth.SuspendedError{Reason: g.Reason}
		}
	}
	return nil
}

// holdsFor: the verdict that suspended the build judged for reason holds for the build proposed
// as well (§2.7). That is the build itself; for revoked and outdated, which judge its version
// (revoked the whole addon too, which Р34 of the caller sees), a build of the same version of the
// ref, as one another key of the publisher's chain re-signed; for key_revoked a build its key
// signed. A manifest the panel does not hold is none of them: its approval writes nothing
// (putSlot).
func holdsFor(reason v3auth.SuspendReason, judged, proposed db.GetAddonManifestBuildsRow) bool {
	switch {
	case proposed.Sha256 == "":
		return false
	case judged.Sha256 == proposed.Sha256:
		return true
	case reason == v3auth.SuspendKeyRevoked:
		return judged.PublisherFp != "" && judged.PublisherFp == proposed.PublisherFp
	}
	return judged.Ref == proposed.Ref && judged.Version == proposed.Version
}

// nextRev is the rev a write of a slot takes: past both slots', so the grant in force never
// goes back to a rev the addon has seen, next taking over included.
func (s grantSlots) nextRev() int64 {
	var rev int64
	if s.current != nil {
		rev = s.current.Rev
	}
	if s.next != nil {
		rev = max(rev, s.next.Rev)
	}
	return rev + 1
}

// lock takes the lock of the row of iid of protocol 3 in q and reads it with both slots.
func lock(ctx context.Context, q *db.Queries, iid string) (v3auth.Install, grantSlots, error) {
	if _, err := q.LockAddonInstallV3(ctx, iid); errors.Is(err, sql.ErrNoRows) {
		return v3auth.Install{}, grantSlots{}, v3auth.ErrNotFound
	} else if err != nil {
		return v3auth.Install{}, grantSlots{}, fmt.Errorf("v3store: lock %q: %w", iid, err)
	}
	rows, err := q.GetAddonInstallV3(ctx, iid)
	if err != nil {
		return v3auth.Install{}, grantSlots{}, fmt.Errorf("v3store: install %q: %w", iid, err)
	}
	if len(rows) == 0 {
		return v3auth.Install{}, grantSlots{}, v3auth.ErrNotFound
	}
	inst, slots, err := installOf(rows)
	if err != nil {
		return v3auth.Install{}, grantSlots{}, fmt.Errorf("v3store: install %q: %w", iid, err)
	}
	return inst, slots, nil
}

// lockLive is lock of an installation that is not removed: a removed one changes no more, until
// the pair installs again and takes the row back.
func lockLive(ctx context.Context, q *db.Queries, iid string) (v3auth.Install, grantSlots, error) {
	inst, slots, err := lock(ctx, q, iid)
	if err == nil && inst.State == v3auth.InstallRemoved {
		return v3auth.Install{}, grantSlots{}, v3auth.ErrNotFound
	}
	return inst, slots, err
}

// lockGranted is lockLive of an installation with a grant: one without is not found.
func lockGranted(ctx context.Context, q *db.Queries, iid string) (v3auth.Install, grantSlots, error) {
	inst, slots, err := lockLive(ctx, q, iid)
	if err == nil && slots.current == nil {
		return v3auth.Install{}, grantSlots{}, v3auth.ErrNotFound
	}
	return inst, slots, err
}

// lockChange is lockGranted for a change of the grant in force that the caller decided from the
// grant of baseRev. Every write of the scopes of current takes a new rev, the handshake that
// makes next current too, so another rev is another grant: the change is refused rather than
// laid over it, where a narrowing of the build before could widen the update's grant.
func lockChange(ctx context.Context, q *db.Queries, iid string, baseRev int64) (v3auth.Install, grantSlots, error) {
	inst, slots, err := lockGranted(ctx, q, iid)
	switch {
	case err != nil:
		return v3auth.Install{}, grantSlots{}, err
	case slots.current.Rev != baseRev:
		return v3auth.Install{}, grantSlots{}, v3auth.ErrStale
	}
	return inst, slots, nil
}

// slotParams is the row of the slot an approval writes.
func slotParams(a v3auth.Approval, rev int64, now time.Time) (db.PutAddonGrantSlotParams, error) {
	g := a.Grant
	perms, segments, err := scopeDocs(g)
	if err != nil {
		return db.PutAddonGrantSlotParams{}, err
	}
	inactive, err := json.Marshal(orEmpty(g.Inactive))
	if err != nil {
		return db.PutAddonGrantSlotParams{}, fmt.Errorf("v3store: inactive of %q: %w", a.IID, err)
	}
	return db.PutAddonGrantSlotParams{
		Iid: a.IID, Slot: string(a.Slot), Rev: rev, Digest: g.Digest, ManifestSha256: g.ManifestSHA256, ChainFps: orEmpty(a.ChainFPs),
		ConsentSha256: g.ConsentSHA256, Permissions: perms, Segments: segments, ContactsWindowDays: int32(contactsWindow(g.ContactsWindowDays)),
		DeniedOptional: orEmpty(g.DeniedOptional), Inactive: string(inactive), Events: orEmpty(g.Events), UiBundle: g.UIBundle,
		PaymentProvider: g.PaymentProvider, Approval: string(cmp.Or(a.Kind, v3auth.ApprovedByAdmin)), ApprovedBy: nullID(a.By),
		ApprovedAt: now.Unix(), DevUntil: nullTime(g.DevUntil),
	}, nil
}

// setScopes writes the scopes of g into its slot with rev; a raise names who approved it and
// when, a narrowing keeps them (NULL).
func setScopes(ctx context.Context, q *db.Queries, iid string, g v3auth.GrantRecord, rev int64, by, at sql.NullInt64) error {
	perms, segments, err := scopeDocs(g)
	if err != nil {
		return err
	}
	n, err := q.SetAddonGrantScopes(ctx, db.SetAddonGrantScopesParams{
		Iid: iid, Slot: string(g.Slot), Rev: rev, ConsentSha256: g.ConsentSHA256, Permissions: perms, Segments: segments,
		ContactsWindowDays: int32(contactsWindow(g.ContactsWindowDays)), DeniedOptional: orEmpty(g.DeniedOptional),
		Events: orEmpty(g.Events), DevUntil: nullTime(g.DevUntil), ApprovedBy: by, ApprovedAt: at,
	})
	if err != nil {
		return fmt.Errorf("v3store: the %s grant of %q: %w", g.Slot, iid, err)
	}
	if n != 1 {
		return fmt.Errorf("v3store: the %s grant of %q is gone under its lock", g.Slot, iid)
	}
	return nil
}

// scopeDocs are the permissions and segments of g as the grant's columns keep them: what
// addonauth decides by with the allowlist and range budgets of each scope beside it, and the
// predicates by scope, {} for none (the column refuses null). A budget or a predicate of a scope
// g does not hold goes: a scope taken away takes them along.
func scopeDocs(g v3auth.GrantRecord) (permissions, segments string, err error) {
	stored := make(map[string]StoredPermission, len(g.Permissions))
	segs := map[string]v3auth.Segment{}
	for scope, p := range g.Permissions {
		stored[scope] = StoredPermission{Objects: orEmpty(p.Objects), Fields: orEmpty(p.Fields), Limits: p.Limits,
			Lists: g.Allowlists[scope], Ranges: g.Ranges[scope]}
		if seg, ok := g.Segments[scope]; ok {
			segs[scope] = seg
		}
	}
	perms, err := json.Marshal(stored)
	if err != nil {
		return "", "", fmt.Errorf("v3store: permissions: %w", err)
	}
	doc, err := json.Marshal(segs)
	if err != nil {
		return "", "", fmt.Errorf("v3store: segments: %w", err)
	}
	return string(perms), string(doc), nil
}

// contactsWindow is days, or the default for none.
func contactsWindow(days int) int {
	if days == 0 {
		return defaultContactsWindowDays
	}
	return days
}

// setState puts the installation in state for reason.
func setState(ctx context.Context, q *db.Queries, iid string, state v3auth.InstallState, reason string, now time.Time) error {
	err := q.SetAddonInstallState(ctx, db.SetAddonInstallStateParams{Iid: iid, State: string(state), StateReason: reason, UpdatedAt: now.Unix()})
	if err != nil {
		return fmt.Errorf("v3store: %q to %s: %w", iid, state, err)
	}
	return nil
}

// writeAudit writes the line of a change in the change's own transaction q (§6.9): the
// installation is the target, the admin who decided the actor, 0 the panel itself.
func writeAudit(ctx context.Context, q *db.Queries, now time.Time, by int64, action, iid string, details map[string]any) error {
	err := audit.Write(ctx, q, now, audit.Entry{AdminID: by, Action: action, TargetType: auditTarget, TargetID: iid, Details: details})
	if err != nil {
		return fmt.Errorf("v3store: audit %s of %q: %w", action, iid, err)
	}
	return nil
}

// nullID is an admin's id, NULL for none (0: the panel itself).
func nullID(id int64) sql.NullInt64 {
	return sql.NullInt64{Int64: id, Valid: id != 0}
}

// nullTime is t in unix seconds, NULL for the zero time.
func nullTime(t time.Time) sql.NullInt64 {
	if t.IsZero() {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: t.Unix(), Valid: true}
}
