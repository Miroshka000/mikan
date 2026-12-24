package v3install

import (
	"context"
	"errors"
	"fmt"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/bot/holder"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

// takenOver is an installation whose place a version took (§2.6, §16.7), as it was.
type takenOver struct {
	row db.AddonInstall
	// v2 is what else the panel had of an addon of v1 or v2.
	v2 db.GetAddonV2RowsRow
	// ended: it was of v3 and lost its grant, and gaveBot: with it the bot.
	ended, gaveBot bool
}

// takes is the iid of the installation whose row the version takes, "" for none. A removed one of the pair
// is taken back instead (writeNew).
func (a approval) takes() string {
	if a.from == nil || a.from.Removed {
		return ""
	}
	return a.from.IID
}

// takeOver gives the version of o the row of the installation from, with the iid and all that is kept under
// it: the KV, the handles of the accounts and the keys of what it gave are not copied. What it may do is of
// this approval alone, and it reads the feed from now on.
func (s *Service) takeOver(ctx context.Context, q *db.Queries, o Order, from predecessor, holds bool, w *written) error {
	w.iid = from.IID
	row, err := q.GetAddonInstallRow(ctx, w.iid)
	if err != nil {
		return fmt.Errorf("v3install: %q, whose place is taken: %w", w.iid, err)
	}
	w.taken = &takenOver{row: row}
	if err := s.clearPair(ctx, q, o.Version, w.iid); err != nil {
		return err
	}
	dataOf, state := row.Version, v3auth.InstallInstalling
	if row.Protocol == protocolV3 {
		// Nothing puts its grant back, so an approval that is undone leaves it waiting for another one.
		state = v3auth.InstallPendingConsent
		w.was = v3auth.Install{IID: w.iid, Version: row.Version, State: state}
		dataOf, err = s.endFormer(ctx, q, o, holds, w)
	} else if w.taken.v2, err = q.GetAddonV2Rows(ctx, w.iid); err == nil {
		// Those of an official adapter have its keys of the provider, and go over with its data (Seed).
		keep := o.Version.Kind == v3auth.SourceCatalog && !o.Kept.Discard
		err = q.DropAddonV2Rows(ctx, db.DropAddonV2RowsParams{Iid: w.iid, KeepSettings: keep})
	}
	if err != nil {
		return fmt.Errorf("v3install: what %q had: %w", w.iid, err)
	}
	if err := s.replaceRow(ctx, q, w.iid, o.Version, state); err != nil {
		return err
	}
	if o.Kept.Discard {
		if err := q.DiscardAddonKept(ctx, w.iid); err != nil {
			return fmt.Errorf("v3install: discard the data of %q: %w", w.iid, err)
		}
		return nil
	}
	if dataOf == "" { // an addon of the admin's own told no version in v2
		return nil
	}
	return v3store.NewRuntimes(q).DataOf(ctx, q, w.iid, dataOf)
}

// clearPair makes way for the installation iid to become the pair's of v. The one the pair had was removed,
// and its data would have waited for the pair: the admin chose others.
func (s *Service) clearPair(ctx context.Context, q *db.Queries, v v3trust.Verified, iid string) error {
	back, err := v3store.TakePair(ctx, q, v3store.IIDRequest{Ref: v.Ref, PublisherFP: v.PublisherFP, SourceKind: v.Kind}, s.d.Now)
	var installed *v3store.InstalledError
	switch {
	case errors.As(err, &installed) && installed.IID == iid:
		return nil
	case err != nil:
		return err
	case !back.Removed:
		return nil
	}
	if err := q.DeleteAddonData(ctx, back.IID); err != nil {
		return fmt.Errorf("v3install: the KV of the removed %q: %w", back.IID, err)
	}
	if err := q.DeleteAddonInstall(ctx, back.IID); err != nil {
		return fmt.Errorf("v3install: the removed %q: %w", back.IID, err)
	}
	return nil
}

func (s *Service) replaceRow(ctx context.Context, q *db.Queries, iid string, v v3trust.Verified, state v3auth.InstallState) error {
	err := q.ReplaceAddonInstall(ctx, db.ReplaceAddonInstallParams{Iid: iid, Ref: v.Ref, PublisherFp: v.PublisherFP, Tier: string(v.Tier), Version: v.Version,
		Digest: v.Digest, SourceKind: string(v.Kind), SourceID: known(v.SourceID), State: string(state), ManifestSha256: v.ManifestSHA256,
		RepoID: known(v.RepoID), OwnerID: known(v.OwnerID), At: s.d.Now().Unix()})
	if err != nil {
		return fmt.Errorf("v3install: %s in the place of %q: %w", v.Ref, iid, err)
	}
	return nil
}

// endFormer ends all that the installation of w has by another key of its publisher (§2.6): its sessions,
// its grant, its secrets and the bot, unless holds, as the version takes that over. Its settings stay as far
// as the form of the version takes them. dataOf is the version its data are of.
func (s *Service) endFormer(ctx context.Context, q *db.Queries, o Order, holds bool, w *written) (dataOf string, err error) {
	runtimes := v3store.NewRuntimes(q)
	if err := runtimes.PlanMigration(ctx, q, w.iid); err != nil { // of the version before, while a move is not over
		return "", err
	}
	move, err := q.GetAddonMigration(ctx, w.iid)
	if err != nil {
		return "", err
	}
	w.taken.ended = true
	form := o.Version.Manifest.Settings
	if err := s.d.Grants.EndFormer(ctx, q, w.iid, func(values map[string]any) map[string]any { return carried(form, values) }); err != nil {
		return "", err
	}
	slot, err := holder.Slot(ctx, settings.New(q))
	if err != nil || slot != w.iid {
		return move.MigrateFrom, err
	}
	w.taken.gaveBot = true
	if holds {
		return move.MigrateFrom, s.d.Bot.Release(ctx, q, w.iid)
	}
	_, err = s.d.Bot.GiveUp(ctx, q, s.d.Grants, w.iid, true, o.By)
	return move.MigrateFrom, err
}

// carried are the values of another publisher's form that this form takes. A host the admin let that one
// reach is not in the window he approved, so he enters it anew.
func carried(form *manifest.Settings, values map[string]any) map[string]any {
	kept := form.Fitting(values)
	for _, h := range form.OpenedHosts(kept) {
		delete(kept, h.Field)
	}
	return kept
}

// putBackTaken returns the installation whose place w took to where it was stopped. Data the admin told it
// to discard do not come back.
func putBackTaken(ctx context.Context, q *db.Queries, w written) error {
	if err := q.DeleteAddonInstallData(ctx, w.iid); err != nil {
		return err
	}
	r, v2 := w.taken.row, w.taken.v2
	err := q.PutBackAddonInstall(ctx, db.PutBackAddonInstallParams{Iid: r.Iid, Ref: r.Ref, PublisherFp: r.PublisherFp, Tier: r.Tier, Protocol: r.Protocol,
		Version: r.Version, Digest: r.Digest, ManifestSha256: r.ManifestSha256, SourceKind: r.SourceKind, SourceID: r.SourceID, State: r.State,
		StateReason: r.StateReason, FormerFps: r.FormerFps, UpdatedAt: r.UpdatedAt, RepoID: r.RepoID, OwnerID: r.OwnerID})
	if err != nil {
		return err
	}
	return q.PutBackAddonV2Rows(ctx, db.PutBackAddonV2RowsParams{Iid: r.Iid, Version: v2.Version, Permissions: v2.Permissions, ApprovedBy: v2.ApprovedBy,
		ApprovedAt: v2.ApprovedAt, SourceID: v2.SourceID, Repo: v2.Repo, RepoKey: v2.RepoKey, LastID: v2.LastID, CursorAt: v2.CursorAt, Settings: v2.Settings})
}

// tookOver follows a committed approval that took the place of another installation. What another
// publisher's build was doing ends with it: its calls, its tunnels and its container, and the bot it held.
// The build of w may start only after it.
func (s *Service) tookOver(ctx context.Context, w written) {
	if w.taken == nil {
		return
	}
	settings.Touch() // the settings of an adapter of v1 went
	if !w.taken.ended {
		return
	}
	if w.taken.gaveBot {
		if err := s.d.Bot.Moved(ctx, w.iid); err != nil {
			s.d.Log.Warn("the commands or the menu button of the bot's holder before are left", "addon", w.iid, "err", err)
		}
		s.d.Grants.AfterChange() // the official bot may have the bot again
	}
	if err := s.d.Grants.AfterStop(ctx, w.iid); err != nil {
		s.d.Log.Warn("an addon whose place another publisher's took may still run", "addon", w.iid, "err", err)
	}
}
