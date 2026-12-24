package v3install

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/bot/holder"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/audit"
	"mikan/internal/panel/store/db"
)

// written is what the transaction of an approval wrote, with what was there before: what takes it back
// (compensate).
type written struct {
	iid  string
	slot v3auth.GrantSlot
	// rev and manifest tell the slot the approval wrote from a later one.
	rev      int64
	manifest string
	apply    *v3auth.HostApply

	// added is a new installation, and removed the row of one the pair took back in its 30 days; was
	// is any other as the approval found it.
	added   bool
	removed *db.AddonInstall
	was     v3auth.Install
	// taken is the installation whose place the version took, nil for none.
	taken *takenOver
	// before is the slot the approval took, nil for an empty one, and migration the move of the data
	// that was planned before an update.
	before    *db.AddonGrantsV3
	migration db.GetAddonMigrationRow
	// waiting is the row of an installation that had no grant: it waited for this consent since the move
	// from v2 (Adopt).
	waiting *db.AddonInstall
	// bot is who the bot was taken from, nil for an approval that does not hold it.
	bot *holder.Eviction
	// lost is who lost the scopes of the bot to an AutoInstall, which does not take the bot itself, nil for nobody.
	lost *v3store.LostHolder
	// unseed is of a new installation, nil when nothing seeds them.
	unseed Unseed
}

// isNew: there was no installation of v3 before the approval.
func (w *written) isNew() bool {
	return w.added || w.removed != nil || w.taken != nil && !w.taken.ended
}

// write is the transaction of an approval. Everything is looked at anew in it: the verdict of the
// documents by the clock of now, the installation, and the window by its hash. confirmed is the level the
// admin confirmed before it.
func (s *Service) write(ctx context.Context, q *db.Queries, o Order, confirmed spec.Danger, hostIDs []string, w *written) error {
	if err := lockInstalls(ctx, q, o.Kept.Transfer); err != nil {
		return err
	}
	a, err := s.approve(ctx, q, o)
	if err != nil {
		return err
	}
	if a.danger > confirmed { // the admin confirmed another level
		return v3auth.ErrStale
	}
	if err := storeManifest(ctx, q, o.Version, s.d.Now().Unix()); err != nil {
		return err
	}
	w.slot, w.manifest = v3auth.SlotCurrent, o.Version.ManifestSHA256
	if err := s.writeInstall(ctx, q, o, a, hostIDs, w); err != nil {
		return err
	}
	if w.bot, err = s.makeWay(ctx, q, o.By, w, a.record); err != nil {
		return err
	}
	approved, err := s.d.Grants.Approve(ctx, q, v3auth.Approval{IID: w.iid, Slot: w.slot, Grant: a.record, ChainFPs: a.chain, By: o.By})
	if err != nil {
		return err
	}
	w.rev, w.apply = approved.Rev, approved.Apply
	if s.d.Seed != nil && w.isNew() {
		if w.unseed, err = s.d.Seed(ctx, q, w.iid); err != nil {
			return err
		}
	}
	if w.bot != nil {
		if _, err := s.d.Bot.Take(ctx, q, w.iid, o.By); err != nil {
			return err
		}
		if err := s.d.Bot.Await(ctx, q, w.iid, w.bot); err != nil {
			return err
		}
	}
	return s.journal(ctx, q, w, o, a)
}

// lockInstalls holds the installations until the transaction ends, and the row of the one whose place the
// version may take, "" for none: whose its data are is judged under the lock.
func lockInstalls(ctx context.Context, q *db.Queries, from string) error {
	if err := q.LockAddonInstalling(ctx); err != nil {
		return fmt.Errorf("v3install: the lock of the installations: %w", err)
	}
	if from == "" {
		return nil
	}
	if _, err := q.LockAddonPredecessor(ctx, from); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("v3install: the lock of %q: %w", from, err)
	}
	return nil
}

// writeInstall writes the row the version of o is approved for by a.
func (s *Service) writeInstall(ctx context.Context, q *db.Queries, o Order, a approval, hostIDs []string, w *written) error {
	switch {
	case a.target != nil:
		return s.writeUpdate(ctx, q, *a.target, o.Version, w)
	case a.takes() != "":
		return s.takeOver(ctx, q, o, *a.from, a.record.HoldsBot(), w)
	}
	return s.writeNew(ctx, q, o, hostIDs, w)
}

// ErrVersionSwapped: the panel has another manifest signed as this version. The refusal of an install says
// so too (*spec.InstallError).
var ErrVersionSwapped = errors.New("v3install: the version is of another manifest")

// storeManifest keeps the manifest of a version. A version is the bytes the panel first took signed:
// others signed as the same version are refused (Р26).
func storeManifest(ctx context.Context, q *db.Queries, v v3trust.Verified, at int64) error {
	err := q.AddAddonManifest(ctx, db.AddAddonManifestParams{Sha256: v.ManifestSHA256, Body: v.Body, Sig: v.Sig, Ref: v.Ref, Version: v.Version,
		PublisherFp: v.PublisherFP, CreatedAt: at})
	if err != nil {
		return fmt.Errorf("v3install: keep the manifest of %s %s: %w", v.Ref, v.Version, err)
	}
	_, err = q.HoldAddonManifest(ctx, v.ManifestSHA256)
	if errors.Is(err, sql.ErrNoRows) {
		refused := &spec.InstallError{Code: manifest.CodeInvalid, Value: "/version", Reason: "the panel has another manifest its publisher signed as this version"}
		return fmt.Errorf("%w: %w", ErrVersionSwapped, refused)
	}
	if err != nil {
		return fmt.Errorf("v3install: hold the manifest of %s %s: %w", v.Ref, v.Version, err)
	}
	return nil
}

// writeNew writes the row of a new installation, or takes back that of the pair in its 30 days.
func (s *Service) writeNew(ctx context.Context, q *db.Queries, o Order, hostIDs []string, w *written) error {
	v := o.Version
	pick, err := v3store.PickIID(ctx, q, v3store.IIDRequest{Ref: v.Ref, PublisherFP: v.PublisherFP, SourceKind: v.Kind, Given: v.IID, HostIDs: hostIDs}, s.d.Now)
	if err != nil {
		return err
	}
	w.iid = pick.IID
	at := s.d.Now().Unix()
	if !pick.Removed {
		w.added = true
		return addInstall(ctx, q, w.iid, v, at)
	}
	row, err := q.GetAddonInstallRow(ctx, w.iid)
	if err != nil {
		return fmt.Errorf("v3install: the removed %q: %w", w.iid, err)
	}
	w.removed = &row
	if o.Kept.Discard {
		if err := q.DiscardAddonKept(ctx, w.iid); err != nil {
			return fmt.Errorf("v3install: discard the data of %q: %w", w.iid, err)
		}
	} else if err := v3store.NewRuntimes(q).PlanMigration(ctx, q, w.iid); err != nil {
		// Its KV is of the version it had, so the plan comes before the row takes another.
		return err
	}
	err = q.TakeBackAddonInstall(ctx, db.TakeBackAddonInstallParams{Iid: w.iid, Tier: string(v.Tier), Version: v.Version, Digest: v.Digest,
		SourceKind: string(v.Kind), SourceID: known(v.SourceID), RepoID: known(v.RepoID), OwnerID: known(v.OwnerID), ManifestSha256: v.ManifestSHA256, At: at})
	if err != nil {
		return fmt.Errorf("v3install: take %q back: %w", w.iid, err)
	}
	return nil
}

// addInstall adds the row of an installation of v, which waits for its handshake.
func addInstall(ctx context.Context, q *db.Queries, iid string, v v3trust.Verified, at int64) error {
	err := q.AddAddonInstall(ctx, db.AddAddonInstallParams{Iid: iid, Ref: v.Ref, PublisherFp: v.PublisherFP, Tier: string(v.Tier), Version: v.Version,
		Digest: v.Digest, SourceKind: string(v.Kind), SourceID: known(v.SourceID), RepoID: known(v.RepoID), OwnerID: known(v.OwnerID),
		ManifestSha256: v.ManifestSHA256, At: at})
	if err != nil {
		return fmt.Errorf("v3install: add %q: %w", iid, err)
	}
	return nil
}

// known is an id of a Verified, NULL for 0: what its origin does not tell.
func known(id int64) sql.NullInt64 { return sql.NullInt64{Int64: id, Valid: id != 0} }

// writeUpdate readies the installation for another build in next, whose handshake makes it the one in
// force, or for the build in force approved again.
func (s *Service) writeUpdate(ctx context.Context, q *db.Queries, target v3store.InstallCard, v v3trust.Verified, w *written) error {
	inst := target.Install
	w.iid, w.was = inst.IID, inst
	if inst.Grant == nil {
		return s.writeWaiting(ctx, q, v, w)
	}
	again := inst.Grant.ManifestSHA256 == v.ManifestSHA256
	if again && inst.Next.Waits() {
		return v3auth.ErrUpdateWaits
	}
	if !again {
		w.slot = v3auth.SlotNext
	}
	before, err := q.GetAddonGrantSlot(ctx, db.GetAddonGrantSlotParams{Iid: w.iid, Slot: string(w.slot)})
	switch {
	case err == nil:
		w.before = &before
	case !errors.Is(err, sql.ErrNoRows):
		return fmt.Errorf("v3install: the %s grant of %q: %w", w.slot, w.iid, err)
	}
	if again {
		return nil
	}
	w.migration, err = q.GetAddonMigration(ctx, w.iid)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("v3install: the move of the data of %q: %w", w.iid, err)
	}
	return v3store.NewRuntimes(q).PlanMigration(ctx, q, w.iid)
}

// writeWaiting gives the installation of w, which has no grant and runs nothing, the build of v to run by
// the grant of this approval. The version its data are of stays: the build moves them.
func (s *Service) writeWaiting(ctx context.Context, q *db.Queries, v v3trust.Verified, w *written) error {
	row, err := q.GetAddonInstallRow(ctx, w.iid)
	if err != nil {
		return fmt.Errorf("v3install: %q, which waits for a consent: %w", w.iid, err)
	}
	w.waiting = &row
	return setWaitingBuild(ctx, q, w.iid, v.Version, v.Digest, v.ManifestSHA256, s.d.Now().Unix())
}

func setWaitingBuild(ctx context.Context, q *db.Queries, iid, version, digest, manifest string, at int64) error {
	err := q.SetAddonWaitingBuild(ctx, db.SetAddonWaitingBuildParams{Iid: iid, Version: version, Digest: digest, ManifestSha256: manifest, At: at})
	if err != nil {
		return fmt.Errorf("v3install: the build of %q: %w", iid, err)
	}
	return nil
}

// checkHolder refuses the approval a of a grant that holds the bot, the one scope one installation alone
// holds, while another addon has it: that one loses it by the admin's word alone (Р37), and never to an
// installation that stays stopped, whatever his word.
func (s *Service) checkHolder(ctx context.Context, q *db.Queries, o Order, a approval) error {
	if !a.record.HoldsBot() {
		return nil
	}
	var target v3auth.Install // zero for a new one
	if a.target != nil {
		target = a.target.Install
	}
	held, err := s.d.Bot.HeldBesides(ctx, q, cmp.Or(target.IID, a.takes()))
	switch {
	case err != nil:
		return err
	case held == "":
		return nil
	case target.State.Halted():
		return &v3auth.StateError{State: target.State}
	case !o.TakeHolder:
		return v3store.HolderTaken(held)
	}
	return nil
}

// makeWay readies the bot for the grant g of the installation of w, by the word of the admin by, which
// checkHolder asked for: it is taken from the addon that holds it. nil: the bot stays where it is, as g does
// not hold it or the installation stays stopped, which gets the bot by its start (holder.Reclaim).
func (s *Service) makeWay(ctx context.Context, q *db.Queries, by int64, w *written, g v3auth.GrantRecord) (*holder.Eviction, error) {
	if !g.HoldsBot() || !w.isNew() && w.was.State.Halted() {
		return nil, nil
	}
	return s.d.Bot.Evict(ctx, q, s.d.Grants, w.iid, by)
}

// auditTarget is the target_type of the lines of an installation, as v3store writes them.
const auditTarget = "addon"

// journal writes what was installed and by what word of the admin, in the transaction that does it. The
// line of the grant itself is Approve's.
func (s *Service) journal(ctx context.Context, q *db.Queries, w *written, o Order, a approval) error {
	v := o.Version
	details := map[string]any{"ref": v.Ref, "version": v.Version, "tier": v.Tier, "source": v.Kind, "publisher_fp": v.PublisherFP,
		"manifest_sha256": v.ManifestSHA256, "danger": a.danger.String(), "ack": o.Ack}
	if v.SourceID != 0 {
		details["source_id"] = v.SourceID
	}
	if w.removed != nil || w.taken != nil {
		details["kept_data"] = o.Kept.outcome()
	}
	if w.taken != nil {
		was := w.taken.row
		details["in_place_of"] = map[string]any{"ref": was.Ref, "version": was.Version, "protocol": was.Protocol, "publisher_fp": was.PublisherFp, "proof": a.from.Proof}
	}
	action := "addon.installed"
	if !w.isNew() && w.taken == nil {
		action, details["from"] = "addon.version_approved", w.was.Version
	}
	return s.audit(ctx, q, o.By, action, w.iid, details)
}

func (s *Service) audit(ctx context.Context, q *db.Queries, by int64, action, iid string, details map[string]any) error {
	if err := audit.Write(ctx, q, s.d.Now(), audit.Entry{AdminID: by, Action: action, TargetType: auditTarget, TargetID: iid, Details: details}); err != nil {
		return fmt.Errorf("v3install: the journal of %q: %w", iid, err)
	}
	return nil
}
