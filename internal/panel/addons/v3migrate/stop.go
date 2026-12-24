package v3migrate

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/audit"
	"mikan/internal/panel/store/db"
)

// Where an addon of v2 has no owner known as a namespace of v3: nobody's, so no addon of v3 is ever of it.
const legacyNamespace = "legacy/"

// reasonProtocolRemoved is why an addon of v1 or v2 is stopped (addon_installs.state_reason).
const reasonProtocolRemoved = "protocol_removed"

// stop gives an addon of v1 or v2 that does not go over its card, stopped for good. Its KV is searched for
// the panel's credentials later: nothing reads it.
func (m *Mover) stop(ctx context.Context, w move) error {
	return m.d.Store.Tx(ctx, func(q *db.Queries) error {
		_, open, err := m.open(ctx, q, w.iid)
		if err != nil || !open {
			return err
		}
		origin, err := q.GetAddonV2Origin(ctx, w.iid)
		if err != nil {
			return fmt.Errorf("v3migrate: where %q came from: %w", w.iid, err)
		}
		row := stoppedInstall(w, origin)
		pair, err := q.LockAddonInstallOfPair(ctx, db.LockAddonInstallOfPairParams{Ref: row.Ref, PublisherFp: row.PublisherFp})
		if err == nil {
			return &v3store.InstalledError{IID: pair.Iid}
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("v3migrate: the installation of %s: %w", row.Ref, err)
		}
		return m.writeStopped(ctx, q, w, row)
	})
}

func (m *Mover) writeStopped(ctx context.Context, q *db.Queries, w move, row db.AddStoppedAddonInstallParams) error {
	now := m.d.Now()
	row.At = now.Unix()
	if err := q.AddStoppedAddonInstall(ctx, row); err != nil {
		return fmt.Errorf("v3migrate: stop %q: %w", w.iid, err)
	}
	if err := m.settle(ctx, q, w.iid, string(OutcomeStopped), row.Version, "", nil); err != nil {
		return err
	}
	return audit.Write(ctx, q, now, audit.Entry{Action: "addon.stopped", TargetType: "addon", TargetID: w.iid,
		Details: map[string]any{"reason": reasonProtocolRemoved, "ref": row.Ref, "version": row.Version, "protocol": row.Protocol, "source": row.SourceKind, "orphan": w.orphan()}})
}

// stoppedInstall is the row of an addon that stops, by where the panel had it from. An id of both a source
// and the registry is the source's: the other row is what is left of an addon before it.
func stoppedInstall(w move, o db.GetAddonV2OriginRow) db.AddStoppedAddonInstallParams {
	row := db.AddStoppedAddonInstallParams{Iid: w.iid, Protocol: w.protocol(), Version: o.Version}
	custom := true // the panel does not know what an orphan was
	if w.stop != nil {
		row.Version, row.Digest = cmp.Or(w.stop.Version, o.Version), w.stop.Digest
		custom = w.stop.Source != ""
	}
	kind := v3auth.SourceLocal
	switch {
	case o.SourceID != 0:
		kind, row.SourceID = v3auth.SourceThirdParty, sql.NullInt64{Int64: o.SourceID, Valid: true}
		row.Ref, row.PublisherFp = ownedRef(o.SourceUrl, w.iid), fingerprintV2(o.SourceKey)
	case o.Repo != "":
		kind = v3auth.SourceRegistry
		row.Ref, row.PublisherFp = ownedRef(o.Repo, w.iid), fingerprintV2(o.RepoKey)
	case !custom:
		kind, row.Ref = v3auth.SourceCatalog, officialRef(w.iid)
	default:
		row.Ref = "local/" + w.iid
	}
	row.SourceKind, row.Tier = string(kind), string(v3trust.TierOf(kind))
	return row
}

// ownedRef is the ref of the addon id from repo, whose owner is its namespace in v3 when it may be one.
func ownedRef(repo, id string) string {
	ref := ownerOf(repo) + "/" + id
	if !v3trust.ValidRef(ref) || v3trust.CheckNamespace(ref, v3auth.SourceRegistry) != nil {
		return legacyNamespace + id
	}
	return ref
}

// fingerprintV2 is the fingerprint in the form of v3 of a key of v2, "" without one.
func fingerprintV2(key string) string {
	pub, ok := addons.ParseSourceKey(key)
	if !ok {
		return ""
	}
	return addontrust.Fingerprint(pub)
}
