package v3migrate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/audit"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

// Unmoved is an addon of v1 or v2 that is no installation of v3, for its card: it stopped for good, or it did
// not go over (Code).
type Unmoved struct {
	// Install is its row in addon_installs, or for one that failed what the row would be.
	Install db.ListStoppedAddonsOfV2Row
	// Code is why it did not go over, "" for one that stopped.
	Code string
}

// Unmoved are the addons without a version of v3, by iid, those that stopped first; of iid alone when it is
// not "".
func (d *Desk) Unmoved(ctx context.Context, iid string) ([]Unmoved, error) {
	q, of := d.m.d.Store.Q, sql.NullString{String: iid, Valid: iid != ""}
	stopped, err := q.ListStoppedAddonsOfV2(ctx, of)
	if err != nil {
		return nil, fmt.Errorf("v3migrate: the addons that stopped: %w", err)
	}
	failed, err := q.ListFailedAddonMoves(ctx, of)
	if err != nil {
		return nil, fmt.Errorf("v3migrate: the addons that did not go over: %w", err)
	}
	out := make([]Unmoved, 0, len(stopped)+len(failed))
	for _, row := range stopped {
		out = append(out, Unmoved{Install: row})
	}
	for _, f := range failed {
		row := failedInstall(f)
		out = append(out, Unmoved{Code: f.Code, Install: db.ListStoppedAddonsOfV2Row{Iid: f.Iid, Ref: row.Ref, PublisherFp: row.PublisherFp, Tier: row.Tier,
			Protocol: row.Protocol, Version: row.Version, SourceKind: row.SourceKind, CreatedAt: f.At, UpdatedAt: f.At, SourceTitle: f.SourceTitle}})
	}
	return out, nil
}

// failedInstall is what the row of an addon that did not go over would be, had it stopped.
func failedInstall(f db.ListFailedAddonMovesRow) db.AddStoppedAddonInstallParams {
	row := stoppedInstall(move{iid: f.Iid}, db.GetAddonV2OriginRow{SourceID: f.SourceID, SourceUrl: f.SourceUrl, SourceKey: f.SourceKey, Repo: f.Repo,
		RepoKey: f.RepoKey, Version: f.Version})
	row.Protocol = f.Protocol
	if f.FromVersion != "" {
		row.Version = f.FromVersion
	}
	if f.Official {
		row.Ref, row.SourceID = officialRef(f.Iid), sql.NullInt64{}
		row.SourceKind, row.Tier = string(v3auth.SourceCatalog), string(v3trust.TierOf(v3auth.SourceCatalog))
	}
	return row
}

// KVBytes is how much the data iid keeps in its KV take.
func (d *Desk) KVBytes(ctx context.Context, iid string) (int64, error) {
	n, err := d.m.d.Store.Q.AddonKVSizeExcept(ctx, db.AddonKVSizeExceptParams{AddonID: iid, Keys: []string{}})
	if err != nil {
		return 0, fmt.Errorf("v3migrate: the data of %q: %w", iid, err)
	}
	return n, nil
}

// Remove removes the addon iid that stopped or did not go over, by the word of the admin by in q. All that v1
// and v2 left of it goes at once, the provider's keys of an adapter among it, and its KV 30 days later with
// the row (v3store.RemovedKeep). v3auth.ErrNotFound: it is an installation of v3, or none.
// v3auth.ErrMigrationPending: its KV was not searched for the panel's credentials yet.
func (d *Desk) Remove(ctx context.Context, q *db.Queries, iid string, by int64) error {
	if err := q.LockAddonInstalling(ctx); err != nil {
		return err
	}
	row, err := q.GetAddonInstallRow(ctx, iid)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return d.removeFailed(ctx, q, iid, by)
	case err != nil:
		return fmt.Errorf("v3migrate: the installation %q: %w", iid, err)
	case row.Protocol == 3 || v3auth.InstallState(row.State) == v3auth.InstallRemoved:
		return v3auth.ErrNotFound
	}
	if err := searched(ctx, q, iid); err != nil {
		return err
	}
	if err := d.markRemoved(ctx, q, iid); err != nil {
		return err
	}
	return d.forget(ctx, q, iid, by, map[string]any{"ref": row.Ref, "version": row.Version, "protocol": row.Protocol})
}

// removeFailed removes the addon iid that did not go over. It gets a row for the 30 days when it has a KV,
// and without one leaves its name free: an adapter the admin installs again has the address its provider
// knows.
func (d *Desk) removeFailed(ctx context.Context, q *db.Queries, iid string, by int64) error {
	failed, err := q.ListFailedAddonMoves(ctx, sql.NullString{String: iid, Valid: true})
	if err != nil {
		return fmt.Errorf("v3migrate: the move of %q: %w", iid, err)
	}
	if len(failed) == 0 {
		return v3auth.ErrNotFound
	}
	row := failedInstall(failed[0])
	stored, err := q.HasAddonKV(ctx, iid)
	if err != nil {
		return fmt.Errorf("v3migrate: the data of %q: %w", iid, err)
	}
	if stored {
		if err := searched(ctx, q, iid); err != nil {
			return err
		}
		if err := d.keepRow(ctx, q, row); err != nil {
			return err
		}
	}
	return d.forget(ctx, q, iid, by, map[string]any{"ref": row.Ref, "version": row.Version, "protocol": row.Protocol, "code": failed[0].Code})
}

// searched refuses to remove iid before its KV was rid of the panel's credentials: a version of v3 installed
// within the 30 days takes the row back with the KV, and nobody searches that of an installation of v3.
func searched(ctx context.Context, q *db.Queries, iid string) error {
	row, err := q.LockAddonMove(ctx, iid)
	if err != nil {
		return fmt.Errorf("v3migrate: the move of %q: %w", iid, err)
	}
	if !row.Scanned {
		return v3auth.ErrMigrationPending
	}
	return nil
}

// keepRow writes row, removed. The pair may be another installation's, which is why the addon did not go
// over: this one is nobody's then.
func (d *Desk) keepRow(ctx context.Context, q *db.Queries, row db.AddStoppedAddonInstallParams) error {
	_, err := q.LockAddonInstallOfPair(ctx, db.LockAddonInstallOfPairParams{Ref: row.Ref, PublisherFp: row.PublisherFp})
	switch {
	case err == nil:
		row.Ref, row.PublisherFp = legacyNamespace+row.Iid, ""
	case !errors.Is(err, sql.ErrNoRows):
		return fmt.Errorf("v3migrate: the installation of %s: %w", row.Ref, err)
	}
	row.At = d.m.d.Now().Unix()
	if err := q.AddStoppedAddonInstall(ctx, row); err != nil {
		return fmt.Errorf("v3migrate: keep the data of %q: %w", row.Iid, err)
	}
	return d.markRemoved(ctx, q, row.Iid)
}

func (d *Desk) markRemoved(ctx context.Context, q *db.Queries, iid string) error {
	if err := q.RemoveAddonInstall(ctx, db.RemoveAddonInstallParams{Iid: iid, At: d.m.d.Now().Unix()}); err != nil {
		return fmt.Errorf("v3migrate: remove %q: %w", iid, err)
	}
	return nil
}

// forget deletes what v1 and v2 left of iid besides its KV and settles its move as removed.
func (d *Desk) forget(ctx context.Context, q *db.Queries, iid string, by int64, details map[string]any) error {
	if err := q.ForgetAddonV2(ctx, iid); err != nil {
		return fmt.Errorf("v3migrate: what v2 left of %q: %w", iid, err)
	}
	if err := q.SetAddonMoveRemoved(ctx, iid); err != nil {
		return fmt.Errorf("v3migrate: the move of %q: %w", iid, err)
	}
	settings.Touch() // before the commit, as settings.Set does
	return audit.Write(ctx, q, d.m.d.Now(), audit.Entry{AdminID: by, Action: "addon.removed", TargetType: "addon", TargetID: iid, Details: details})
}

// DropLeftover deletes the settings of the adapter iid that was gone before the move, the provider's keys
// among them. v3auth.ErrNotFound: iid left none, or it is there.
func (d *Desk) DropLeftover(ctx context.Context, iid string, by int64) error {
	return d.m.d.Store.Tx(ctx, func(q *db.Queries) error {
		if err := q.LockAddonInstalling(ctx); err != nil {
			return err
		}
		row, err := q.LockAddonMove(ctx, iid)
		if errors.Is(err, sql.ErrNoRows) || err == nil && row.Outcome != outcomeLeftover {
			return v3auth.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("v3migrate: the move of %q: %w", iid, err)
		}
		return d.forget(ctx, q, iid, by, map[string]any{"leftover": true})
	})
}
